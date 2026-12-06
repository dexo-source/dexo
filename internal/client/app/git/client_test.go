package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
		{"proxy_credentials", "fatal: unsupported proxy socks5://other:password@proxy.example:8080", "socks5://[REDACTED]@proxy.example:8080"},
		{"authorization", "fatal: request failed\r\nAuthorization: Basic " + basic + "\r\nauthorization: Bearer another-secret\r\n", "Authorization: [REDACTED]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(gitDir, "git"), []byte("#!/bin/sh\nif [ \"$2\" = --get-url ]; then printf '%s\\n' \"$4\"; exit 0; fi\nprintf '%s' \"$DEXO_TEST_CLONE_ERROR\" >&2\nexit 128\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", gitDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("DEXO_TEST_CLONE_ERROR", tc.stderr)
			err := NewClient(t.TempDir()).Clone(context.Background(), CloneInput{
				URL: "https://github.com/acme/demo.git", Username: "x-access-token", Token: token,
			})
			var commandErr *CommandError
			var exitErr *exec.ExitError
			if !errors.As(err, &commandErr) || commandErr.Operation != "clone" || !errors.As(err, &exitErr) || exitErr.ExitCode() != 128 {
				t.Fatalf("应保留克隆错误及退出码: %v", err)
			}
			if !strings.Contains(commandErr.Stderr, tc.want) {
				t.Fatalf("应保留脱敏后的 Git 诊断: %q", commandErr.Stderr)
			}
			for _, secret := range []string{token, url.QueryEscape(token), url.PathEscape(token), basic, "other:password", "another-secret"} {
				if strings.Contains(commandErr.Stderr+string(exitErr.Stderr)+err.Error(), secret) {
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
	var commandErr *CommandError
	if !errors.As(err, &commandErr) || !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("Git 未安装时也应保留底层启动错误: %v", err)
	}
}

func TestCloneCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := NewClient(t.TempDir()).Clone(ctx, CloneInput{
		URL: "https://github.com/acme/demo.git", Username: "x-access-token", Token: "selected-secret",
	})
	var commandErr *CommandError
	if !errors.Is(err, context.Canceled) || errors.As(err, &commandErr) {
		t.Fatalf("取消不能变成克隆失败日志: %v", err)
	}
}

func TestGitCommandError(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := t.TempDir()
	testGit(t, dir, "init", "--quiet")
	client := NewClient(dir)
	_, err := client.run(context.Background(), "-c", "color.ui=false", "rev-parse", "--verify", "refs/heads/missing")
	var commandErr *CommandError
	var exitErr *exec.ExitError
	if !errors.As(err, &commandErr) || !errors.As(err, &exitErr) || commandErr.Operation != "rev-parse" || commandErr.Dir != dir || commandErr.Stderr == "" {
		t.Fatalf("本地命令应返回包含目录、操作和诊断的统一错误: %v", err)
	}
	if string(exitErr.Stderr) != commandErr.Stderr {
		t.Fatal("诊断和底层错误链中的 stderr 应保持一致")
	}
	if exists, err := client.RefExists(context.Background(), "refs/heads/missing"); err != nil || exists {
		t.Fatalf("条件查询的退出码 1 应继续解释为不存在: %v / %v", exists, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.run(ctx, "status")
	if !errors.Is(err, context.Canceled) || errors.As(err, &commandErr) {
		t.Fatalf("取消操作不能变成 Git 执行错误: %v", err)
	}
}

func TestRemoteAddressesAndRewriteChecks(t *testing.T) {
	for _, remote := range []string{"origin", "team.backup"} {
		t.Run(remote, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			global := filepath.Join(t.TempDir(), "gitconfig")
			if err := os.WriteFile(global, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_GLOBAL", global)
			dir := t.TempDir()
			testGit(t, dir, "init", "--quiet")
			const first = "https://github.com/team/first.git"
			const second = "https://github.com/team/second.git"
			testGit(t, dir, "remote", "add", remote, first)
			testGit(t, dir, "config", "--add", "remote."+remote+".url", second)
			client := NewClient(dir)
			for _, tc := range []struct {
				push bool
				want []string
			}{
				{false, []string{first}},
				{true, []string{first, second}},
			} {
				if got, err := client.remoteAddresses(context.Background(), remote, tc.push); err != nil || !slices.Equal(got, tc.want) {
					t.Fatalf("应使用原始 HTTPS 地址并保留 fetch/push 选择规则: %v / %v", got, err)
				}
			}
			const pushURL = "https://github.com/team/publish.git"
			testGit(t, dir, "config", "--add", "remote."+remote+".pushurl", pushURL)
			testGit(t, dir, "config", "--add", "remote."+remote+".pushurl", second)
			if got, err := client.remoteAddresses(context.Background(), remote, true); err != nil || !slices.Equal(got, []string{pushURL, second}) {
				t.Fatalf("显式 pushurl 应优先于 url: %v / %v", got, err)
			}
			if _, err := client.remoteAddresses(context.Background(), "missing", false); err == nil {
				t.Fatal("未配置远端时应明确报错")
			}
			if err := os.WriteFile(global, []byte("[url \"git@github.com:\"]\n insteadOf = https://github.com/\n pushInsteadOf = https://github.com/\n"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, push := range []bool{false, true} {
				if _, err := client.remoteAddresses(context.Background(), remote, push); !errors.Is(err, ErrURLRewritten) {
					t.Fatalf("应明确拒绝与所选仓库不一致的重写: %v", err)
				}
			}
			testGit(t, dir, "config", "--unset-all", "remote."+remote+".pushurl")
			if err := os.WriteFile(global, []byte("[url \"git@github.com:\"]\n pushInsteadOf = https://github.com/\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := client.remoteAddresses(context.Background(), remote, false); err != nil {
				t.Fatalf("只影响 push 的重写不应阻止 fetch: %v", err)
			}
			if _, err := client.remoteAddresses(context.Background(), remote, true); !errors.Is(err, ErrURLRewritten) {
				t.Fatalf("应识别只影响 push 的重写: %v", err)
			}
		})
	}
}

func TestCloneRejectsRewrites(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[url \"git@github.com:\"]\n insteadOf = https://github.com/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	dir := t.TempDir()
	err := NewClient(dir).Clone(context.Background(), CloneInput{URL: "https://github.com/team/project.git", Username: "x-access-token", Token: "selected-secret"})
	if !errors.Is(err, ErrURLRewritten) {
		t.Fatalf("clone 应在连接前明确拒绝地址重写: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("地址重写检查不能初始化目录或修改仓库")
	}
}

func TestAuthenticatedCommandHTTPSOnly(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("LC_ALL", "C")
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[protocol \"ssh\"]\n allow = always\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	// 即使测试失败也只会调用 git --version，不会建立 SSH 连接。
	t.Setenv("GIT_SSH_COMMAND", "git --version")
	u, _ := url.Parse("https://github.com/team/project.git")
	client := NewClient(t.TempDir())
	credential := networkCredential{Username: "x-access-token", Token: "selected-secret"}
	command := client.authenticatedCommand(context.Background(), u, credential, "ls-remote", "--", "ssh://example.invalid/repo.git")
	_, err := client.execute(context.Background(), command, credential)
	var commandErr *CommandError
	if !errors.As(err, &commandErr) || !strings.Contains(commandErr.Stderr, "not allowed") {
		t.Fatalf("本次 HTTPS 协议限制必须覆盖继承的 SSH 放行配置: %v", err)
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
			globalConfig := filepath.Join(t.TempDir(), "gitconfig")
			if err := os.WriteFile(globalConfig, []byte("[http]\nsslBackend = openssl\n"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
			installNetworkTestGit(t, `
[ "$DEXO_GIT_TOKEN" = selected-secret ] || exit 81
[ "$DEXO_GIT_PATH" = team/project.git ] || exit 82
[ "$("$DEXO_TEST_GIT" config --get http.sslBackend)" = openssl ] || exit 84
for arg do
    case "$arg" in *selected-secret*) exit 83 ;; esac
done
GIT_ALLOW_PROTOCOL=file exec "$DEXO_TEST_GIT" -c "url.$DEXO_TEST_SOURCE.insteadOf=$DEXO_TEST_REMOTE" -c protocol.file.allow=always "$@"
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
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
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
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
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

func TestCloneCredentialHelper(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	u, err := url.Parse("https://github.com/team/project.git")
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(t.TempDir())
	// 与 clone 一致使用 x-access-token；特殊字符必须作为数据传递，不能被 shell 展开。
	credential := networkCredential{Username: "x-access-token", Token: "test+$value=literal;'quoted'`text`"}
	for _, operation := range []string{"fill", "approve", "reject"} {
		t.Run(operation, func(t *testing.T) {
			command := client.authenticatedCommand(context.Background(), u, credential, "credential", operation)
			request := "protocol=https\nhost=github.com\npath=team/project.git\n"
			if operation != "fill" {
				request += "username=" + credential.Username + "\npassword=" + credential.Token + "\n"
			}
			command.Stdin = strings.NewReader(request + "\n")
			output, err := command.Output()
			if err != nil {
				t.Fatalf("Git credential %s 失败: %v", operation, err)
			}
			if operation != "fill" {
				if len(output) != 0 {
					t.Fatal("approve/reject 不应输出或保存凭据")
				}
				return
			}
			fields := map[string]string{}
			for _, line := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n") {
				if key, value, ok := strings.Cut(line, "="); ok {
					fields[key] = value
				}
			}
			if fields["username"] != credential.Username || fields["password"] != credential.Token {
				t.Fatal("helper 必须原样提供 clone 选中的账号和 Token")
			}
			for _, arg := range command.Args {
				if strings.Contains(arg, credential.Token) {
					t.Fatal("Token 不能进入进程参数")
				}
			}
		})
	}
}

func TestNetworkHTTPConfig(t *testing.T) {
	for _, name := range []string{"no_config", "url_scoped_transport", "invalid_config"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_COUNT", "0")
			configPath := filepath.Join(t.TempDir(), "gitconfig")
			content := ""
			if name == "url_scoped_transport" {
				content = `[http]
    sslBackend = schannel
    sslVerify = false
    proxy = http://proxy-user:proxy-secret@proxy.example:8080
    extraHeader = Authorization: Basic stale-secret
[http "https://github.com"]
    sslBackend = openssl
    sslCAInfo = C:/Test CA/roots.pem
    curloptResolve = github.com:443:192.0.2.1
    version = HTTP/1.1
[http "https://gitlab.com"]
    sslBackend = schannel
[credential]
    username = stale-account
    helper = "!echo stale-helper-invoked >&2; exit 97"
[credential "https://github.com"]
    helper = "!echo scoped-helper-invoked >&2; exit 98"
`
			}
			if name == "invalid_config" {
				content = "[invalid\n"
			}
			if err := os.WriteFile(configPath, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_GLOBAL", configPath)
			t.Setenv("GIT_SSL_CAINFO", "C:/Environment CA/roots.pem")
			t.Setenv("GIT_SSL_NO_VERIFY", "true")
			t.Setenv("GIT_TRACE_CURL", filepath.Join(t.TempDir(), "trace.txt"))
			t.Setenv("GIT_CURL_VERBOSE", "1")
			t.Setenv("GIT_ALLOW_PROTOCOL", "ssh:file")
			const address = "https://github.com/team/project.git"
			client := NewClient(t.TempDir())
			u, _ := url.Parse(address)
			command := client.authenticatedCommand(context.Background(), u, networkCredential{Username: "x-access-token", Token: "selected-secret"}, "config", "--null", "--list")
			output, err := command.Output()
			if name == "invalid_config" {
				if err == nil {
					t.Fatal("配置损坏时应报错，不能静默换用其他 TLS 设置")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			settings := map[string]string{}
			for _, entry := range strings.Split(string(output), "\x00") {
				if key, value, ok := strings.Cut(entry, "\n"); ok {
					settings[key] = value
				}
			}
			if name == "url_scoped_transport" && (settings["http.https://github.com.sslbackend"] != "openssl" || settings["http.https://github.com.sslcainfo"] != "C:/Test CA/roots.pem" || settings["http.proxy"] != "http://proxy-user:proxy-secret@proxy.example:8080" || settings["http.https://github.com.curloptresolve"] == "" || settings["http.https://github.com.version"] != "HTTP/1.1" || settings["http.sslverify"] != "false") {
				t.Fatal("应直接继承 Git 的网络配置，包括自定义 DNS 和 HTTP 版本，不重建白名单")
			}
			if name == "no_config" && settings["http.sslbackend"] != "" {
				t.Fatal("未配置时应保持 Git 默认后端")
			}
			if settings["credential."+address+".helper"] != credentialHelper {
				t.Fatal("应只覆盖目标仓库的凭据 helper")
			}
			env := command.Environ()
			if !slices.Contains(env, "GIT_SSL_CAINFO=C:/Environment CA/roots.pem") || !slices.Contains(env, "GIT_SSL_NO_VERIFY=true") || !slices.Contains(env, "GIT_ALLOW_PROTOCOL=https") {
				t.Fatal("应继承网络环境，仅明确限制本次 Git 协议")
			}
			for _, entry := range env {
				if strings.HasPrefix(entry, "GIT_TRACE") || strings.HasPrefix(entry, "GIT_CURL_VERBOSE=") {
					t.Fatal("网络子进程不能另行输出未经脱敏的认证跟踪")
				}
			}
			credential := networkCredential{Username: "x-access-token", Token: "selected-secret"}
			fill := client.authenticatedCommand(context.Background(), u, credential, "credential", "fill")
			fill.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=team/project.git\n\n")
			var diagnostics bytes.Buffer
			fill.Stderr = &diagnostics
			filled, err := fill.Output()
			if err != nil || !strings.Contains(string(filled), "username=x-access-token") || !strings.Contains(string(filled), "password=selected-secret") || diagnostics.Len() != 0 {
				t.Fatal("目标仓库只能使用本次 Token，不得调用已有凭据 helper")
			}
			headers := client.authenticatedCommand(context.Background(), u, credential, "config", "--get-urlmatch", "http.extraHeader", address)
			if effective, err := headers.Output(); err != nil || strings.TrimSpace(string(effective)) != "" {
				t.Fatal("目标仓库不能沿用旧 Authorization 请求头")
			}
			for _, arg := range command.Args {
				if strings.Contains(arg, "proxy-secret") || strings.Contains(arg, "selected-secret") {
					t.Fatal("凭据不能进入进程参数")
				}
			}
			if after, err := os.ReadFile(configPath); err != nil || string(after) != content {
				t.Fatal("不能修改用户 Git 配置")
			}
		})
	}
}
