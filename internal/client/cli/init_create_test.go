package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"
)

type initCreatePlatform struct {
	platform.Platform
	calls                        []string
	tokens                       []string
	getInput                     platform.GetRepositoryInput
	createInput                  platform.CreateRepositoryInput
	verifyErr, getErr, createErr error
	repository                   *platform.Repository
	afterCreate                  func()
	organizationPages            map[int]*platform.ListOrganizationsResult
	organizationErr              error
	organizationRequests         []int
}

func (p *initCreatePlatform) VerifyToken(ctx context.Context, token string) (string, error) {
	p.calls = append(p.calls, "verify")
	p.tokens = append(p.tokens, token)
	return "alice", p.verifyErr
}

func (p *initCreatePlatform) GetRepository(ctx context.Context, token string, input platform.GetRepositoryInput) (*platform.Repository, error) {
	p.calls = append(p.calls, "get")
	p.tokens = append(p.tokens, token)
	p.getInput = input
	return p.repository, p.getErr
}

func (p *initCreatePlatform) CreateRepository(ctx context.Context, token string, input platform.CreateRepositoryInput) (*platform.Repository, error) {
	p.calls = append(p.calls, "create")
	p.tokens = append(p.tokens, token)
	p.createInput = input
	if p.afterCreate != nil {
		p.afterCreate()
	}
	return p.repository, p.createErr
}

func (p *initCreatePlatform) ListOrganizations(ctx context.Context, token string, input platform.ListOrganizationsInput) (*platform.ListOrganizationsResult, error) {
	p.calls = append(p.calls, "organizations")
	p.tokens = append(p.tokens, token)
	p.organizationRequests = append(p.organizationRequests, input.Page)
	if p.organizationErr != nil {
		return nil, p.organizationErr
	}
	if p.organizationPages != nil {
		return p.organizationPages[input.Page], nil
	}
	return &platform.ListOrganizationsResult{Organizations: []platform.Organization{{Name: "acme"}}}, nil
}

func TestInitCreateAndCloneRepository(t *testing.T) {
	for _, tc := range []struct {
		name, input, namespace, owner string
		private                       bool
		calls                         []string
	}{
		{name: "personal_private", input: "1\ndemo\nproject description\n1\n", owner: "alice", private: true, calls: []string{"verify", "get", "create"}},
		{name: "organization_public", input: "2\n1\ndemo\nproject description\n2\n", namespace: "acme", owner: "acme", calls: []string{"organizations", "get", "create"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			source := filepath.Join(root, "empty.git")
			command := exec.Command(realGit, "init", "--bare", "--initial-branch=main", source)
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("准备空远端失败: %v / %s", err, output)
			}
			projectDir := filepath.Join(root, "project")
			if err := os.Mkdir(projectDir, 0700); err != nil {
				t.Fatal(err)
			}
			repository := &platform.Repository{FullName: tc.owner + "/demo", CloneURL: "https://github.com/" + tc.owner + "/demo.git"}
			client := &initCreatePlatform{getErr: platform.ErrRepositoryNotFound, repository: repository}
			t.Setenv("DEXO_TEST_GIT", realGit)
			t.Setenv("DEXO_TEST_SOURCE", (&url.URL{Scheme: "file", Path: source}).String())
			t.Setenv("DEXO_TEST_REMOTE", repository.CloneURL)
			installInitCreateGit(t, `
[ "$DEXO_GIT_TOKEN" = selected-token ] || exit 81
GIT_ALLOW_PROTOCOL=file exec "$DEXO_TEST_GIT" -c "url.$DEXO_TEST_SOURCE.insteadOf=$DEXO_TEST_REMOTE" -c protocol.file.allow=always "$@"
`)
			var output, prompts bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			cmd.SetOut(&output)
			cmd.SetErr(&prompts)
			selected, err := createAndCloneInitRepository(cmd, client, &model.Credential{Token: "selected-token", Username: "old-cached-account"}, projectDir)
			if err != nil || selected != repository {
				t.Fatalf("创建并克隆失败: %+v / %v / %s", selected, err, prompts.String())
			}
			menu := prompts.String()
			if !strings.Contains(menu, "个人仓库") || !strings.Contains(menu, "组织仓库") || strings.Index(menu, "选择仓库类型") > strings.Index(menu, "仓库名称") {
				t.Fatalf("应先选择仓库类型再填写信息: %s", menu)
			}
			if tc.namespace == "" && strings.Contains(menu, "选择所属组织") {
				t.Fatal("个人仓库不应查询或选择组织")
			}
			if tc.namespace != "" && (!strings.Contains(menu, "选择所属组织") || strings.Index(menu, "选择所属组织") > strings.Index(menu, "仓库名称")) {
				t.Fatal("组织仓库应先选择已有组织，再填写仓库信息")
			}
			if !slices.Equal(client.calls, tc.calls) {
				t.Fatalf("操作顺序错误: %v", client.calls)
			}
			if client.getInput.Namespace != tc.owner || client.getInput.Name != "demo" {
				t.Fatalf("应使用当前账号或选中的组织查询: %+v", client.getInput)
			}
			wantInput := platform.CreateRepositoryInput{Namespace: tc.namespace, Name: "demo", Description: "project description", Private: tc.private}
			if client.createInput != wantInput {
				t.Fatalf("创建参数错误: %+v", client.createInput)
			}
			for _, token := range client.tokens {
				if token != "selected-token" {
					t.Fatal("应始终使用选中的凭据")
				}
			}
			config, err := os.ReadFile(filepath.Join(projectDir, ".git", "config"))
			if err != nil || !strings.Contains(string(config), repository.CloneURL) || strings.Contains(string(config), "selected-token") {
				t.Fatal("应在当前目录克隆并保存不含 Token 的 origin")
			}
			if _, err := os.Stat(filepath.Join(projectDir, "dexo.yaml")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("暂不生成 dexo.yaml")
			}
			if !strings.Contains(output.String(), "已创建") || strings.Contains(output.String()+prompts.String(), "selected-token") {
				t.Fatal("应展示创建结果，不泄露凭据")
			}
		})
	}
}

func TestInitCreateRepositoryFailures(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		getErr, verifyErr, createErr error
		want                         string
		calls                        []string
	}{
		{name: "exists", want: "已存在", calls: []string{"verify", "get"}},
		{name: "verify_failed", verifyErr: platform.ErrInvalidToken, want: "获取当前 GitHub 账号失败", calls: []string{"verify"}},
		{name: "query_failed", getErr: platform.ErrRateLimited, want: "检查远端仓库失败", calls: []string{"verify", "get"}},
		{name: "create_failed", getErr: platform.ErrRepositoryNotFound, createErr: platform.ErrInvalidToken, want: "Token", calls: []string{"verify", "get", "create"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			// 使用测试身份通过创建前检查，不依赖运行机器上的 Git 配置。
			installInitCreateGit(t, "exit 99")
			dir := t.TempDir()
			client := &initCreatePlatform{getErr: tc.getErr, verifyErr: tc.verifyErr, createErr: tc.createErr}
			var output bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\ndemo\n\n1\n")))
			cmd.SetOut(&output)
			cmd.SetErr(io.Discard)
			repository, err := createAndCloneInitRepository(cmd, client, &model.Credential{Token: "selected-token"}, dir)
			if repository != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应在失败步骤停止: %+v / %v", repository, err)
			}
			if !slices.Equal(client.calls, tc.calls) || output.Len() != 0 {
				t.Fatal("失败后不能执行后续操作或输出成功")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatal("失败后不能写入项目目录")
			}
		})
	}
}

func TestInitCreateRepositoryCloneFailure(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "clone_error", true: "canceled_after_creation"}[canceled], func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			installInitCreateGit(t, "exit 128")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client := &initCreatePlatform{getErr: platform.ErrRepositoryNotFound, repository: &platform.Repository{FullName: "alice/demo", CloneURL: "https://github.com/alice/demo.git"}}
			if canceled {
				client.afterCreate = cancel
			}
			var output, prompts bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(ctx)
			cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\ndemo\n\n1\n")))
			cmd.SetOut(&output)
			cmd.SetErr(&prompts)
			_, err := createAndCloneInitRepository(cmd, client, &model.Credential{Token: "selected-token"}, t.TempDir())
			if err == nil || (canceled && !errors.Is(err, context.Canceled)) {
				t.Fatalf("应保留克隆错误或取消状态: %v", err)
			}
			if !strings.Contains(output.String(), "已创建") || !strings.Contains(prompts.String(), "远端仓库 \"alice/demo\" 已保留") {
				t.Fatal("应清楚展示已创建的远端仓库，供用户继续克隆")
			}
			if !slices.Equal(client.calls, []string{"verify", "get", "create"}) {
				t.Fatal("不能重复创建或删除远端")
			}
		})
	}
}

func TestInitCreateRepositoryRejectsGitLab(t *testing.T) {
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	_, err := createInitRepository(cmd, nil, &model.Credential{Platform: model.PlatformGitLab}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "GitLab") {
		t.Fatalf("应提示尚未接入 GitLab 创建: %v", err)
	}
}

func installInitCreateGit(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+`
case "$*" in
    "ls-remote --get-url -- "*) printf '%s\n' "$4"; exit 0 ;;
    *"var GIT_AUTHOR_IDENT"*|*"var GIT_COMMITTER_IDENT"*)
        [ "$DEXO_TEST_IDENTITY_FAILURE" = 1 ] && exit 128
        printf 'Dexo Test <dexo@example.invalid> 0 +0000\n'
        exit 0 ;;
esac
`+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestInitCreateRechecksDirectoryBeforeCreating(t *testing.T) {
	t.Setenv("TERM", "dumb")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "new-file.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	client := &initCreatePlatform{getErr: platform.ErrRepositoryNotFound}
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\ndemo\n\n1\n")))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	_, err := createAndCloneInitRepository(cmd, client, &model.Credential{Token: "selected-token"}, dir)
	if err == nil || !strings.Contains(err.Error(), "不为空") || !slices.Equal(client.calls, []string{"verify", "get"}) {
		t.Fatalf("创建前目录变为非空时必须停止: %v / %v", err, client.calls)
	}
	data, err := os.ReadFile(filepath.Join(dir, "new-file.txt"))
	if err != nil || string(data) != "keep" {
		t.Fatal("不能修改后来加入的文件")
	}
}

func TestInitCreateCanceledBeforeInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &initCreatePlatform{}
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(ctx)
	_, err := createAndCloneInitRepository(cmd, client, &model.Credential{Token: "selected-token"}, t.TempDir())
	if !errors.Is(err, context.Canceled) || len(client.calls) != 0 {
		t.Fatalf("已取消时不能交互或访问远端: %v", err)
	}
}

func TestPromptInitOrganization(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		pages             []int
	}{
		{name: "first", input: "1\n", want: "acme", pages: []int{1}},
		{name: "next", input: "2\n1\n", want: "another", pages: []int{1, 2}},
		{name: "previous", input: "2\n2\n1\n", want: "acme", pages: []int{1, 2, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			client := &initCreatePlatform{organizationPages: map[int]*platform.ListOrganizationsResult{
				1: {Organizations: []platform.Organization{{Name: "acme"}}, HasNext: true},
				2: {Organizations: []platform.Organization{{Name: "another"}}},
			}}
			var prompts bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			cmd.SetErr(&prompts)
			name, err := promptInitOrganization(cmd, client, "selected-token")
			if err != nil || name != tc.want || !slices.Equal(client.organizationRequests, tc.pages) {
				t.Fatalf("组织选择错误: %s / %v / %v", name, err, client.organizationRequests)
			}
			for _, token := range client.tokens {
				if token != "selected-token" {
					t.Fatal("应使用选中 Token 获取组织")
				}
			}
			if !strings.Contains(prompts.String(), "选择所属组织") || strings.Contains(prompts.String(), "新建组织") || strings.Contains(prompts.String(), "手动输入") {
				t.Fatal("应只提供已有组织的选择")
			}
		})
	}
}

func TestInitCreateOrganizationUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{name: "empty", want: "细粒度 Token"},
		{name: "forbidden", err: errors.New("组织读取权限不足"), want: "查询组织列表失败"},
		{name: "unauthorized", err: platform.ErrInvalidToken, want: "查询组织列表失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			client := &initCreatePlatform{organizationErr: tc.err, organizationPages: map[int]*platform.ListOrganizationsResult{1: {}}}
			var prompts, output bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(iotest.OneByteReader(strings.NewReader("2\n")))
			cmd.SetErr(&prompts)
			cmd.SetOut(&output)
			_, err := createAndCloneInitRepository(cmd, client, &model.Credential{Token: "selected-token"}, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !slices.Equal(client.calls, []string{"organizations"}) {
				t.Fatalf("组织查询失败或为空时必须停止: %v / %v", err, client.calls)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatal("应保留平台错误链")
			}
			if output.Len() != 0 || strings.Contains(prompts.String(), "仓库名称") {
				t.Fatal("未选择组织时不能继续填写或创建仓库")
			}
		})
	}
}

func TestInitCreateChecksIdentityBeforeCreatingRemote(t *testing.T) {
	t.Setenv("TERM", "dumb")
	t.Setenv("DEXO_TEST_IDENTITY_FAILURE", "1")
	installInitCreateGit(t, "exit 99")
	client := &initCreatePlatform{getErr: platform.ErrRepositoryNotFound}
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	cmd.SetIn(iotest.OneByteReader(strings.NewReader("1\ndemo\n\n1\n")))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	_, err := createAndCloneInitRepository(cmd, client, &model.Credential{Token: "selected-token"}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "user.name") || !slices.Equal(client.calls, []string{"verify", "get"}) {
		t.Fatalf("缺少提交身份时不能创建远端仓库: %v / %v", err, client.calls)
	}
}
