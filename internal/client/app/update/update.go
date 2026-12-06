// Package update 负责从官方 GitHub Release 更新 Dexo 可执行文件。
package update

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/creativeprojects/go-selfupdate"
	apply "github.com/creativeprojects/go-selfupdate/update"
)

type Manager struct {
	updater *selfupdate.Updater
	logger  *slog.Logger
}

type Result struct {
	Version string
	Updated bool
}

func NewManager(prerelease bool, logger *slog.Logger) (*Manager, error) {
	extension := ".tar.gz"
	if runtime.GOOS == "windows" {
		extension = ".zip"
	}
	updater, err := selfupdate.NewUpdater(selfupdate.Config{
		Prerelease: prerelease,
		Validator:  checksumValidator{},
		Filters: []string{
			`^dexo_v.+_` + regexp.QuoteMeta(runtime.GOOS+"_"+runtime.GOARCH+extension) + `$`,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("初始化更新器失败: %w", err)
	}
	return &Manager{updater: updater, logger: logger.With("module", "update")}, nil
}

// Update 仅在发现更高版本时校验发布包并替换指定的可执行文件。
// 下载或校验失败时不修改程序，替换失败由更新库尝试回滚。
func (m *Manager) Update(ctx context.Context, current, executable string) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := semver.StrictNewVersion(strings.TrimPrefix(current, "v")); err != nil {
		return nil, errors.New("当前为开发构建，请先下载安装带版本号的 Release，再使用 dexo update")
	}
	m.logger.DebugContext(ctx, "检查 Dexo 更新", "current_version", current)
	release, found, err := m.updater.DetectLatest(ctx, selfupdate.NewRepositorySlug("dexo-source", "dexo"))
	if err != nil {
		return nil, fmt.Errorf("检查更新失败: %w", err)
	}
	if !found {
		return nil, fmt.Errorf("未找到适用于 %s/%s 的已发布版本，请确认 Release 已发布并包含对应附件；测试版请使用 --prerelease", runtime.GOOS, runtime.GOARCH)
	}
	result := &Result{Version: current}
	if !release.GreaterThan(current) {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.updater.UpdateTo(ctx, release, executable); err != nil {
		if rollbackErr := apply.RollbackError(err); rollbackErr != nil {
			return nil, fmt.Errorf("更新失败且回滚失败，请从 GitHub Release 手动重新安装: %w", errors.Join(err, rollbackErr))
		}
		return nil, fmt.Errorf("更新失败，请检查网络、发布包校验及安装目录的写入权限: %w", err)
	}
	result.Version, result.Updated = "v"+release.Version(), true
	m.logger.InfoContext(ctx, "Dexo 更新完成", "previous_version", current, "version", result.Version)
	return result, nil
}

// checksumValidator 同时兼容发布脚本生成的 ./文件名与不带路径的校验记录。
type checksumValidator struct{}

func (checksumValidator) GetValidationAssetName(string) string { return "checksums.txt" }

func (checksumValidator) Validate(name string, release, checksums []byte) error {
	validator := &selfupdate.ChecksumValidator{UniqueFilename: "checksums.txt"}
	err := validator.Validate(name, release, checksums)
	if errors.Is(err, selfupdate.ErrHashNotFound) {
		return validator.Validate("./"+name, release, checksums)
	}
	return err
}
