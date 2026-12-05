package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"
)

// 只替代平台 API；交互使用真实表单。
type initRepositoryPlatform struct {
	platform.Platform
	pages     map[int]*platform.ListRepositoriesResult
	requested []int
	tokens    []string
	err       error
}

func (p *initRepositoryPlatform) ListRepositories(ctx context.Context, token string, input platform.ListRepositoriesInput) (*platform.ListRepositoriesResult, error) {
	p.requested = append(p.requested, input.Page)
	p.tokens = append(p.tokens, token)
	if p.err != nil {
		return nil, p.err
	}
	return p.pages[input.Page], nil
}

func TestPromptInitRepository(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		pages             []int
	}{
		{name: "first_page", input: "2\n", want: "team/b", pages: []int{1}},
		{name: "next_page", input: "3\n1\n", want: "team/c", pages: []int{1, 2}},
		{name: "previous_page", input: "3\n2\n1\n", want: "team/a", pages: []int{1, 2, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			client := &initRepositoryPlatform{pages: map[int]*platform.ListRepositoriesResult{
				1: {Repositories: []platform.Repository{{FullName: "team/a"}, {FullName: "team/b"}}, HasNext: true},
				2: {Repositories: []platform.Repository{{FullName: "team/c"}}},
			}}
			var output, prompts bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			cmd.SetOut(&output)
			cmd.SetErr(&prompts)
			const token = "secret-test-token"
			repository, err := promptInitRepository(cmd, client, token)
			if err != nil || repository == nil || repository.FullName != tc.want {
				t.Fatalf("选择仓库失败: %+v / %v", repository, err)
			}
			if !slices.Equal(client.requested, tc.pages) {
				t.Fatalf("分页请求错误: %v", client.requested)
			}
			for _, got := range client.tokens {
				if got != token {
					t.Fatal("应使用选中凭据的 Token")
				}
			}
			if strings.Contains(prompts.String(), token) || output.Len() != 0 {
				t.Fatal("不能输出 Token 或克隆成功提示")
			}
			if !strings.Contains(prompts.String(), "选择要克隆的仓库") {
				t.Fatal("应展示仓库选择菜单")
			}
		})
	}
}

func TestPromptInitRepositoryErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		apiError error
		want     string
	}{
		{name: "empty", want: "没有可选择的仓库"},
		{name: "invalid_token", apiError: platform.ErrInvalidToken, want: "查询仓库列表失败"},
		{name: "rate_limit", apiError: platform.ErrRateLimited, want: "查询仓库列表失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &initRepositoryPlatform{err: tc.apiError, pages: map[int]*platform.ListRepositoriesResult{1: {}}}
			var output bytes.Buffer
			cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
			cmd.SetContext(context.Background())
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			repository, err := promptInitRepository(cmd, client, "test-token")
			if repository != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应停止仓库选择: %+v / %v", repository, err)
			}
			if tc.apiError != nil && !errors.Is(err, tc.apiError) {
				t.Fatalf("应保留平台错误链: %v", err)
			}
			if output.String() != "正在查询仓库列表…\n" {
				t.Fatal("错误时只能显示查询进度，不能显示选择菜单或成功信息")
			}
		})
	}
}

func TestPromptInitRepositoryCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &initRepositoryPlatform{}
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(ctx)
	repository, err := promptInitRepository(cmd, client, "test-token")
	if repository != nil || !errors.Is(err, context.Canceled) || len(client.requested) != 0 {
		t.Fatalf("取消后不能请求平台: %+v / %v", repository, err)
	}
}

func TestInitCloneRepositoryRejectsGitLab(t *testing.T) {
	cmd := NewInitCommand(slog.New(slog.NewTextHandler(io.Discard, nil)))
	cmd.SetContext(context.Background())
	repository, err := cloneInitRepository(cmd, nil, &model.Credential{Platform: model.PlatformGitLab}, t.TempDir())
	if repository != nil || err == nil || !strings.Contains(err.Error(), "GitLab") {
		t.Fatalf("GitLab 应明确提示尚未接入: %+v / %v", repository, err)
	}
}
