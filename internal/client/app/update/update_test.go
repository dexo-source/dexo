package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/creativeprojects/go-selfupdate"
	"github.com/google/go-github/v93/github"
)

type releaseSource struct {
	releases  []selfupdate.SourceRelease
	assets    map[int64][]byte
	calls     int
	downloads int
	listErr   error
}

func (s *releaseSource) ListReleases(ctx context.Context, repository selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	s.calls++
	owner, repo, err := repository.GetSlug()
	if err != nil || owner != "dexo-source" || repo != "dexo" {
		return nil, errors.New("更新源应为官方仓库")
	}
	return s.releases, s.listErr
}

func (s *releaseSource) DownloadReleaseAsset(ctx context.Context, _ *selfupdate.Release, id int64) (io.ReadCloser, error) {
	s.downloads++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, ok := s.assets[id]
	if !ok {
		return nil, errors.New("下载失败")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func addTestRelease(t *testing.T, source *releaseSource, tag string, prerelease, draft bool) {
	t.Helper()
	var archive bytes.Buffer
	binary, extension := "dexo", ".tar.gz"
	if runtime.GOOS == "windows" {
		binary, extension = "dexo.exe", ".zip"
		writer := zip.NewWriter(&archive)
		file, err := writer.Create(binary)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, "updated executable"); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&archive)
		writer := tar.NewWriter(gz)
		body := []byte("updated executable")
		if err := writer.WriteHeader(&tar.Header{Name: binary, Mode: 0755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(body); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	name := fmt.Sprintf("dexo_%s_%s_%s%s", tag, runtime.GOOS, runtime.GOARCH, extension)
	id := int64(len(source.releases)*10 + 1)
	source.assets[id] = archive.Bytes()
	source.assets[id+1] = fmt.Appendf(nil, "%x  ./%s\n", sha256.Sum256(archive.Bytes()), name)
	source.releases = append(source.releases, selfupdate.NewGitHubRelease(&github.RepositoryRelease{
		ID: id, TagName: tag, Prerelease: prerelease, Draft: draft,
		Assets: []*github.ReleaseAsset{
			{ID: github.Ptr(id), Name: github.Ptr(name)},
			{ID: github.Ptr(id + 1), Name: github.Ptr("checksums.txt")},
		},
	}))
}

func TestUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, current, want string
		prerelease, updated bool
		corrupt             bool
	}{
		{name: "stable_skips_draft_and_prerelease", current: "v0.1.0", want: "v0.2.0", updated: true},
		{name: "allow_prerelease", current: "v0.1.0", prerelease: true, want: "v0.3.0-beta.1", updated: true},
		{name: "already_current", current: "v0.2.0", want: "v0.2.0"},
		{name: "no_downgrade", current: "v0.4.0", want: "v0.4.0"},
		{name: "invalid_checksum", current: "v0.1.0", corrupt: true},
		{name: "development_build", current: "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &releaseSource{assets: map[int64][]byte{}}
			addTestRelease(t, source, "v0.2.0", false, false)
			addTestRelease(t, source, "v0.3.0-beta.1", true, false)
			addTestRelease(t, source, "v9.0.0", false, true)
			if tc.corrupt {
				source.assets[2] = []byte(strings.Repeat("0", 64) + string(source.assets[2][64:]))
			}
			updater, err := selfupdate.NewUpdater(selfupdate.Config{Source: source, Prerelease: tc.prerelease, Validator: checksumValidator{}})
			if err != nil {
				t.Fatal(err)
			}
			manager := &Manager{updater: updater, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
			binary := "dexo"
			if runtime.GOOS == "windows" {
				binary += ".exe"
			}
			path := filepath.Join(t.TempDir(), binary)
			if err := os.WriteFile(path, []byte("original executable"), 0755); err != nil {
				t.Fatal(err)
			}
			result, err := manager.Update(context.Background(), tc.current, path)
			wantError := tc.corrupt || tc.current == "dev"
			if (err != nil) != wantError {
				t.Fatalf("更新结果不符: %+v / %v", result, err)
			}
			if !wantError && (result.Version != tc.want || result.Updated != tc.updated) {
				t.Fatalf("版本选择错误: %+v", result)
			}
			if tc.corrupt && !errors.Is(err, selfupdate.ErrChecksumValidationFailed) {
				t.Fatalf("校验失败时应停止替换: %v", err)
			}
			wantBody := "original executable"
			if tc.updated {
				wantBody = "updated executable"
			}
			if body, err := os.ReadFile(path); err != nil || string(body) != wantBody {
				t.Fatalf("可执行文件内容错误: %q / %v", body, err)
			}
			if !tc.updated && !tc.corrupt && source.downloads != 0 {
				t.Fatal("无需更新时不能下载发布包")
			}
			if tc.current == "dev" && source.calls != 0 {
				t.Fatal("开发构建不能发起网络操作")
			}
		})
	}
}

func TestUpdateUnavailable(t *testing.T) {
	for _, name := range []string{"no_release", "missing_checksums", "network_error", "canceled"} {
		t.Run(name, func(t *testing.T) {
			source := &releaseSource{assets: map[int64][]byte{}}
			if name == "missing_checksums" {
				addTestRelease(t, source, "v0.2.0", false, false)
				source.releases[0] = selfupdate.NewGitHubRelease(&github.RepositoryRelease{
					TagName: "v0.2.0", Assets: []*github.ReleaseAsset{
						{ID: github.Ptr(int64(1)), Name: github.Ptr(source.releases[0].GetAssets()[0].GetName())},
					},
				})
			}
			if name == "network_error" {
				source.listErr = errors.New("network unavailable")
			}
			updater, err := selfupdate.NewUpdater(selfupdate.Config{Source: source, Validator: checksumValidator{}})
			if err != nil {
				t.Fatal(err)
			}
			manager := &Manager{updater: updater, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if name == "canceled" {
				cancel()
			}
			if _, err := manager.Update(ctx, "v0.1.0", "unused"); err == nil {
				t.Fatal("缺少可用更新或请求失败时应返回错误")
			}
			if source.downloads != 0 || (name == "canceled" && source.calls != 0) {
				t.Fatal("失败后不能下载或替换程序")
			}
		})
	}
}

func TestChecksumValidator(t *testing.T) {
	for _, prefix := range []string{"", "./"} {
		data := []byte("archive")
		checksums := fmt.Appendf(nil, "%x  %sdexo.tar.gz\n", sha256.Sum256(data), prefix)
		if err := (checksumValidator{}).Validate("dexo.tar.gz", data, checksums); err != nil {
			t.Fatalf("应兼容带路径和不带路径的校验文件: %v", err)
		}
	}
}
