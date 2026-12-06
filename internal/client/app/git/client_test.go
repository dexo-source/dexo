package git

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloneFailureDiagnostics(t *testing.T) {
	const token = "secret+token/part?value=yes"
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	for _, tc := range []struct{ name, stderr, want string }{
		{"windows_tls", "fatal: schannel: InitializeSecurityContext failed (0x80090302)\r\n", "schannel: InitializeSecurityContext failed (0x80090302)"},
		{"raw_token", "fatal: helper failed: " + token, "helper failed: [REDACTED]"},
		{"query_encoded_token", "fatal: helper failed: " + url.QueryEscape(token), "helper failed: [REDACTED]"},
		{"path_encoded_token", "fatal: helper failed: " + url.PathEscape(token), "helper failed: [REDACTED]"},
		{"basic_value", "fatal: helper failed: " + basic, "helper failed: [REDACTED]"},
		{"url_credentials", "fatal: unable to access https://other:password@github.com/acme/demo.git", "https://[REDACTED]@github.com/acme/demo.git"},
		{"authorization", "fatal: request failed\r\nAuthorization: Basic " + basic + "\r\nauthorization: Bearer another-secret\r\n", "Authorization: [REDACTED]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(gitDir, "git"), []byte("#!/bin/sh\nprintf '%s' \"$DEXO_TEST_CLONE_ERROR\" >&2\nexit 128\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", gitDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("DEXO_TEST_CLONE_ERROR", tc.stderr)
			err := NewClient(t.TempDir()).Clone(context.Background(), CloneInput{
				URL: "https://github.com/acme/demo.git", Username: "x-access-token", Token: token,
			})
			var cloneErr *CloneError
			var exitErr *exec.ExitError
			if !errors.As(err, &cloneErr) || !errors.As(err, &exitErr) || exitErr.ExitCode() != 128 {
				t.Fatalf("应保留克隆错误及退出码: %v", err)
			}
			if !strings.Contains(cloneErr.Stderr, tc.want) {
				t.Fatalf("应保留脱敏后的 Git 诊断: %q", cloneErr.Stderr)
			}
			for _, secret := range []string{token, url.QueryEscape(token), url.PathEscape(token), basic, "other:password", "another-secret"} {
				if strings.Contains(cloneErr.Stderr+string(exitErr.Stderr)+err.Error(), secret) {
					t.Fatal("诊断及错误链中不能保留认证信息")
				}
			}
		})
	}
}

func TestCloneStartFailure(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := NewClient(t.TempDir()).Clone(context.Background(), CloneInput{
		URL: "https://github.com/acme/demo.git", Username: "x-access-token", Token: "selected-secret",
	})
	var cloneErr *CloneError
	if !errors.As(err, &cloneErr) || !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("Git 未安装时也应保留底层启动错误: %v", err)
	}
}

func TestCloneCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := NewClient(t.TempDir()).Clone(ctx, CloneInput{
		URL: "https://github.com/acme/demo.git", Username: "x-access-token", Token: "selected-secret",
	})
	var cloneErr *CloneError
	if !errors.Is(err, context.Canceled) || errors.As(err, &cloneErr) {
		t.Fatalf("取消不能变成克隆失败日志: %v", err)
	}
}

func installNetworkTestGit(t *testing.T, script string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEXO_TEST_GIT", realGit)
	script = `
network_command=false
for arg do
    case "$arg" in fetch|push|ls-remote) network_command=true ;; esac
done
if [ "$network_command" = false ]; then exec "$DEXO_TEST_GIT" "$@"; fi
` + script
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAuthenticatedNetworkCommands(t *testing.T) {
	for _, host := range []string{"github.com", "gitlab.com"} {
		t.Run(host, func(t *testing.T) {
			f := newStartFixture(t)
			testGit(t, f.seed, "tag", "v1.0.0")
			testGit(t, f.seed, "push", "origin", "v1.0.0")
			commitTestFile(t, f.dir, "feature.txt", "feature\n")
			remoteURL := "https://" + host + "/team/project.git"
			testGit(t, f.dir, "remote", "set-url", "origin", remoteURL)
			before, err := os.ReadFile(filepath.Join(f.dir, ".git", "config"))
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("DEXO_TEST_SOURCE", (&url.URL{Scheme: "file", Path: f.remote}).String())
			t.Setenv("DEXO_TEST_REMOTE", remoteURL)
			installNetworkTestGit(t, `
[ "$DEXO_GIT_TOKEN" = selected-secret ] || exit 81
[ "$DEXO_GIT_PATH" = team/project.git ] || exit 82
for arg do
    case "$arg" in *selected-secret*) exit 83 ;; esac
done
exec "$DEXO_TEST_GIT" -c "url.$DEXO_TEST_SOURCE.insteadOf=$DEXO_TEST_REMOTE" -c protocol.file.allow=always "$@"
`)
			client := NewClient(f.dir)
			u, err := url.Parse(remoteURL)
			if err != nil {
				t.Fatal(err)
			}
			credential := networkCredential{Host: host, Username: "alice", Token: "selected-secret"}
			commands := [][]string{
				{"fetch", "--no-tags", "--", remoteURL, "refs/heads/dev:refs/remotes/origin/dev"},
				{"fetch", "--no-tags", "--", remoteURL, "refs/tags/v1.0.0:refs/tags/v1.0.0"},
				{"ls-remote", "--tags", "--refs", "--sort=-version:refname", "--", remoteURL},
				{"push", "--no-force", "--no-mirror", "--no-follow-tags", "--recurse-submodules=no", "--", remoteURL, "refs/heads/dev:refs/heads/dev"},
			}
			for _, args := range commands {
				command := client.authenticatedCommand(context.Background(), u, credential, args...)
				if output, err := command.CombinedOutput(); err != nil {
					t.Fatalf("git %s 认证传递失败: %v / %s", args[0], err, output)
				}
			}
			if testGit(t, f.remote, "show", "dev:feature.txt") != "feature" {
				t.Fatal("应完成实际 Git 推送")
			}
			after, err := os.ReadFile(filepath.Join(f.dir, ".git", "config"))
			if err != nil || string(before) != string(after) || strings.Contains(string(after), credential.Token) {
				t.Fatal("网络认证不能改写仓库配置或保存 Token")
			}
		})
	}
}

func TestNetworkOperationsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := NewClient(t.TempDir())
	for _, operation := range []func() error{
		func() error { return client.FetchBranch(ctx, "origin", "dev") },
		func() error { return client.FetchTag(ctx, "origin", "v1.0.0") },
		func() error { _, err := client.LatestRemoteTag(ctx, "origin"); return err },
		func() error { return client.PushBranch(ctx, "origin", "dev", "dev") },
	} {
		if err := operation(); !errors.Is(err, context.Canceled) {
			t.Fatalf("取消后应在数据库读取和网络操作前停止: %v", err)
		}
	}
}

func TestCredentialHelperRejectsDifferentPlatform(t *testing.T) {
	u, err := url.Parse("https://gitlab.com/team/project.git")
	if err != nil {
		t.Fatal(err)
	}
	command := NewClient(t.TempDir()).authenticatedCommand(context.Background(), u, networkCredential{Host: "github.com", Username: "alice", Token: "selected-secret"}, "credential", "fill")
	command.Stdin = strings.NewReader("protocol=https\nhost=gitlab.com\npath=team/project.git\n\n")
	output, err := command.Output()
	if err == nil || strings.Contains(string(output), "selected-secret") {
		t.Fatal("绑定 GitHub 凭据不能向 GitLab 提供 Token")
	}
}

func TestNetworkURLValidation(t *testing.T) {
	for _, address := range []string{"git@github.com:team/project.git", "ssh://git@github.com/team/project.git", "http://github.com/team/project.git", "https://user:secret@github.com/team/project.git", "https://github.com/team/project.git?token=secret"} {
		if _, err := networkURL(address); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("应拒绝不支持的地址，不暴露内嵌凭据: %v", err)
		}
	}
	for _, address := range []string{"/tmp/local.git", "../local.git", "file:///tmp/local.git"} {
		if u, err := networkURL(address); err != nil || u != nil {
			t.Fatalf("本地文件不需要平台认证: %v / %v", u, err)
		}
	}
}

func TestAuthenticatedCommandCredentialScope(t *testing.T) {
	u, err := url.Parse("https://github.com/team/project.git")
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(t.TempDir())
	credential := networkCredential{Host: "github.com", Username: "alice", Token: "selected-secret"}
	for _, tc := range []struct {
		host, path string
		allowed    bool
	}{
		{host: "github.com", path: "team/project.git", allowed: true},
		{host: "other.example", path: "team/project.git"},
		{host: "github.com", path: "other/project.git"},
	} {
		command := client.authenticatedCommand(context.Background(), u, credential, "credential", "fill")
		command.Stdin = strings.NewReader("protocol=https\nhost=" + tc.host + "\npath=" + tc.path + "\n\n")
		output, err := command.Output()
		if tc.allowed {
			if err != nil || !strings.Contains(string(output), "password=selected-secret") || !strings.Contains(string(output), "username=alice") {
				t.Fatal("临时 helper 应提供选中凭据")
			}
		} else if err == nil || strings.Contains(string(output), "selected-secret") {
			t.Fatal("不能向其他主机或仓库提供 Token")
		}
		for _, arg := range command.Args {
			if strings.Contains(arg, credential.Token) {
				t.Fatal("Token 不能放入进程参数")
			}
		}
	}
}
