package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"dexo/internal/client/platform"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestVerifyGitHubToken(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		headers http.Header
		want    string
		wantErr error
	}{
		{name: "认证成功", status: 200, body: `{"login":"alice","id":123}`, want: "alice"},
		{name: "无效 Token", status: 401, body: `{"message":"test-token"}`, wantErr: platform.ErrInvalidToken},
		{name: "访问被拒绝", status: 403},
		{name: "请求限流", status: 403, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, wantErr: platform.ErrRateLimited},
		{name: "频率过高", status: 429, wantErr: platform.ErrRateLimited},
		{name: "平台错误", status: 500, body: "test-token"},
		{name: "响应格式异常", status: 200, body: "not json"},
		{name: "缺少账号名", status: 200, body: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.String() != "https://api.github.com/user" {
					t.Fatal("应请求固定的 GitHub 当前账号接口")
				}
				if req.Header.Get("Authorization") != "Bearer test-token" ||
					req.Header.Get("Accept") != "application/vnd.github+json" ||
					req.Header.Get("X-GitHub-Api-Version") != "2026-03-10" || req.UserAgent() != "dexo" {
					t.Fatal("GitHub 请求头不完整")
				}
				return &http.Response{StatusCode: tc.status, Header: tc.headers, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			var client platform.Platform = &Client{transport: transport}
			username, err := client.VerifyToken(context.Background(), " test-token ")
			if username != tc.want {
				t.Fatalf("账号名应为 %q，实际为 %q", tc.want, username)
			}
			if tc.want != "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("异常响应应返回错误")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("错误类型不符: %v", err)
			}
			if tc.status != 401 && errors.Is(err, platform.ErrInvalidToken) {
				t.Fatal("不应将其他错误判断为 Token 无效")
			}
			if strings.Contains(err.Error(), "test-token") {
				t.Fatal("错误信息不应包含 Token 或原始响应正文")
			}
		})
	}
}

func TestVerifyGitHubTokenRejectsEmptyToken(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatal("无效输入不应发送请求")
		return nil, nil
	})
	for _, token := range []string{"", " \n", "test\ntoken"} {
		if _, err := (&Client{transport: transport}).VerifyToken(context.Background(), token); err == nil {
			t.Fatal("空 Token 或包含换行的 Token 应被拒绝")
		}
	}
}

func TestVerifyGitHubTokenDoesNotFollowRedirect(t *testing.T) {
	calls := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {"https://example.com/user"}},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	if _, err := (&Client{transport: transport}).VerifyToken(context.Background(), "test-token"); err == nil {
		t.Fatal("重定向应返回错误")
	}
	if calls != 1 {
		t.Fatal("认证请求不应跟随重定向")
	}
}

func TestVerifyGitHubTokenNetworkError(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})
	_, err := (&Client{transport: transport}).VerifyToken(context.Background(), "test-token")
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, platform.ErrInvalidToken) {
		t.Fatalf("网络超时应保留原始错误类型: %v", err)
	}
}

const githubRepositoryResponse = `{"name":"dexo","full_name":"acme/dexo","clone_url":"https://github.com/acme/dexo.git","html_url":"https://github.com/acme/dexo","default_branch":"main","private":true,"temp_clone_token":"temporary-secret"}`

type repositoryResponseBody struct {
	io.Reader
	read   int
	closed bool
}

func (b *repositoryResponseBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += n
	return n, err
}

func (b *repositoryResponseBody) Close() error {
	b.closed = true
	return nil
}

func TestGetGitHubRepository(t *testing.T) {
	for _, tc := range []struct {
		name          string
		body          string
		private       bool
		defaultBranch string
	}{
		{name: "private", body: githubRepositoryResponse, private: true, defaultBranch: "main"},
		{name: "public", body: strings.Replace(githubRepositoryResponse, `"private":true`, `"private":false`, 1), defaultBranch: "main"},
		{name: "no_default_branch", body: strings.Replace(githubRepositoryResponse, `"default_branch":"main"`, `"default_branch":null`, 1), private: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &repositoryResponseBody{Reader: strings.NewReader(tc.body)}
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.String() != "https://api.github.com/repos/acme/dexo" {
					t.Fatal("应只查询固定 GitHub 平台上的指定仓库")
				}
				if req.Header.Get("Authorization") != "Bearer test-token" || req.Header.Get("Accept") != "application/vnd.github+json" ||
					req.Header.Get("X-GitHub-Api-Version") != "2026-03-10" || req.UserAgent() != "dexo" {
					t.Fatal("仓库查询应沿用 GitHub 认证及版本请求头")
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}, nil
			})
			var client platform.Platform = &Client{transport: transport}
			repository, err := client.GetRepository(context.Background(), " test-token ", platform.GetRepositoryInput{Namespace: " acme ", Name: " dexo "})
			want := platform.Repository{Name: "dexo", FullName: "acme/dexo", CloneURL: "https://github.com/acme/dexo.git", WebURL: "https://github.com/acme/dexo",
				DefaultBranch: tc.defaultBranch, Private: tc.private}
			if err != nil || repository == nil || *repository != want {
				t.Fatalf("应转换为统一仓库信息: %+v / %v", repository, err)
			}
			data, err := json.Marshal(repository)
			if err != nil || strings.Contains(string(data), "temporary-secret") || strings.Contains(string(data), "test-token") {
				t.Fatal("查询结果不能携带 Token 或平台临时凭据")
			}
			if !body.closed {
				t.Fatal("查询完成后必须关闭响应体")
			}
		})
	}
}

func TestGetGitHubRepositoryErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		headers http.Header
		wantErr error
	}{
		{name: "not_found_or_inaccessible", status: 404, body: "test-token", wantErr: platform.ErrRepositoryNotFound},
		{name: "invalid_token", status: 401, body: "test-token", wantErr: platform.ErrInvalidToken},
		{name: "forbidden", status: 403, body: "test-token"},
		{name: "rate_limit", status: 403, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, wantErr: platform.ErrRateLimited},
		{name: "secondary_limit", status: 403, headers: http.Header{"Retry-After": {"60"}}, wantErr: platform.ErrRateLimited},
		{name: "too_many_requests", status: 429, wantErr: platform.ErrRateLimited},
		{name: "server_error", status: 500, body: "test-token"},
		{name: "invalid_json", status: 200, body: "not json"},
		{name: "missing_repository_info", status: 200, body: `{}`},
		{name: "missing_clone_url", status: 200, body: strings.Replace(githubRepositoryResponse, `"clone_url":"https://github.com/acme/dexo.git",`, "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &repositoryResponseBody{Reader: strings.NewReader(tc.body)}
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: tc.headers, Body: body}, nil
			})
			repository, err := (&Client{transport: transport}).GetRepository(context.Background(), "test-token", platform.GetRepositoryInput{Namespace: "acme", Name: "dexo"})
			if repository != nil || err == nil || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("异常响应应返回准确错误，不返回部分仓库信息: %+v / %v", repository, err)
			}
			for status, sentinel := range map[int]error{404: platform.ErrRepositoryNotFound, 401: platform.ErrInvalidToken} {
				if tc.status != status && errors.Is(err, sentinel) {
					t.Fatalf("不能将 HTTP %d 误判为 %v", tc.status, sentinel)
				}
			}
			if strings.Contains(err.Error(), "test-token") || strings.Contains(err.Error(), "temporary-secret") || !body.closed {
				t.Fatal("错误不能暴露 Token 或响应正文，且必须关闭响应体")
			}
		})
	}
}

func TestGetGitHubRepositoryRejectsInvalidInput(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("输入无效时不能发送 HTTP 请求")
		return nil, nil
	})
	for _, tc := range []struct{ token, namespace, name string }{
		{"", "acme", "dexo"}, {" \n", "acme", "dexo"}, {"test\ntoken", "acme", "dexo"},
		{"test-token", " ", "dexo"}, {"test-token", "acme", " "},
		{"test-token", "acme/subgroup", "dexo"}, {"test-token", "acme", "../dexo"},
		{"test-token", "..", "dexo"}, {"test-token", "acme", "."},
		{"test-token", "acme", "de\nxo"}, {"test-token", "acme", "de\\xo"},
	} {
		if _, err := (&Client{transport: transport}).GetRepository(context.Background(), tc.token, platform.GetRepositoryInput{Namespace: tc.namespace, Name: tc.name}); err == nil {
			t.Fatal("应拒绝无效 Token、空仓库标识和非法路径")
		}
	}
}

func TestGetGitHubRepositoryEscapesPath(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.github.com/repos/acme/de%20xo%3F%23" || req.URL.RawQuery != "" || req.URL.Fragment != "" {
			t.Fatal("仓库名必须作为路径参数编码，不能变成查询参数或片段")
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	_, err := (&Client{transport: transport}).GetRepository(context.Background(), "test-token", platform.GetRepositoryInput{Namespace: "acme", Name: "de xo?#"})
	if !errors.Is(err, platform.ErrRepositoryNotFound) {
		t.Fatal(err)
	}
}

func TestGetGitHubRepositoryDoesNotFollowRedirect(t *testing.T) {
	calls := 0
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusMovedPermanently, Header: http.Header{"Location": {"https://example.com/repos/acme/dexo"}}, Body: io.NopCloser(strings.NewReader("test-token"))}, nil
	})
	_, err := (&Client{transport: transport}).GetRepository(context.Background(), "test-token", platform.GetRepositoryInput{Namespace: "acme", Name: "dexo"})
	if err == nil || calls != 1 || strings.Contains(err.Error(), "test-token") {
		t.Fatalf("不能跟随重定向发送认证信息: %d / %v", calls, err)
	}
}

func TestGetGitHubRepositoryNetworkErrorAndCancellation(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	input := platform.GetRepositoryInput{Namespace: "acme", Name: "dexo"}
	if _, err := (&Client{transport: transport}).GetRepository(context.Background(), "test-token", input); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("网络错误应保留原始错误类型: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("取消后不应发送请求")
		return nil, nil
	})
	if _, err := (&Client{transport: transport}).GetRepository(ctx, "test-token", input); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
}

func TestGetGitHubRepositoryLimitsResponseSize(t *testing.T) {
	body := &repositoryResponseBody{Reader: strings.NewReader(`{"name":"` + strings.Repeat("x", 1<<20) + `"}`)}
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
	})
	_, err := (&Client{transport: transport}).GetRepository(context.Background(), "test-token", platform.GetRepositoryInput{Namespace: "acme", Name: "dexo"})
	if err == nil || body.read > 1<<20 || !body.closed {
		t.Fatalf("应限制响应读取并关闭响应体: %d / %v", body.read, err)
	}
}

const githubPublicRepositoryResponse = `{"name":"tool","full_name":"alice/tool","clone_url":"https://github.com/alice/tool.git","html_url":"https://github.com/alice/tool","default_branch":"dev","private":false}`

func TestListGitHubRepositories(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   platform.ListRepositoriesInput
		body    string
		links   []string
		page    int
		perPage int
		count   int
		hasNext bool
	}{
		{name: "defaults", body: "[" + githubRepositoryResponse + "," + githubPublicRepositoryResponse + "]", page: 1, perPage: 30, count: 2, hasNext: true,
			links: []string{`<https://api.github.com/user/repos?page=2>; rel="next", <https://api.github.com/user/repos?page=5>; rel="last"`}},
		{name: "custom_last_page", input: platform.ListRepositoriesInput{Page: 2, PerPage: 100}, body: "[" + githubRepositoryResponse + "]", page: 2, perPage: 100, count: 1,
			links: []string{`<https://api.github.com/user/repos?page=1>; rel="prev", <https://api.github.com/user/repos?page=1>; rel="first"`}},
		{name: "empty", body: "[]", page: 1, perPage: 30},
		{name: "full_last_page", input: platform.ListRepositoriesInput{PerPage: 1}, body: "[" + githubRepositoryResponse + "]", page: 1, perPage: 1, count: 1},
		{name: "multiple_link_headers", input: platform.ListRepositoriesInput{Page: 2}, body: "[]", page: 2, perPage: 30, hasNext: true,
			links: []string{`<https://api.github.com/user/repos?page=1>; rel="prev"`, `<https://api.github.com/user/repos?page=3>; rel="next"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body := &repositoryResponseBody{Reader: strings.NewReader(tc.body)}
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "api.github.com" || req.URL.Path != "/user/repos" {
					t.Fatal("应查询当前认证用户的仓库列表")
				}
				query := req.URL.Query()
				if query.Get("page") != strconv.Itoa(tc.page) || query.Get("per_page") != strconv.Itoa(tc.perPage) ||
					query.Get("sort") != "full_name" || query.Get("direction") != "asc" || query.Get("visibility") != "all" ||
					query.Get("affiliation") != "owner,collaborator,organization_member" || query.Get("type") != "" {
					t.Fatalf("分页、排序和仓库范围不符: %v", query)
				}
				if req.Header.Get("Authorization") != "Bearer test-token" || req.Header.Get("Accept") != "application/vnd.github+json" ||
					req.Header.Get("X-GitHub-Api-Version") != "2026-03-10" || req.UserAgent() != "dexo" || strings.Contains(req.URL.String(), "test-token") {
					t.Fatal("应沿用 GitHub 请求头，Token 不能进入 URL")
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Link": tc.links}, Body: body}, nil
			})
			var client platform.Platform = &Client{transport: transport}
			result, err := client.ListRepositories(context.Background(), " test-token ", tc.input)
			if err != nil || result == nil || result.Repositories == nil || len(result.Repositories) != tc.count ||
				result.Page != tc.page || result.PerPage != tc.perPage || result.HasNext != tc.hasNext {
				t.Fatalf("分页结果不符: %+v / %v", result, err)
			}
			if calls != 1 || !body.closed {
				t.Fatal("一次调用只查询一页，并关闭响应体")
			}
			if tc.count > 0 {
				want := platform.Repository{Name: "dexo", FullName: "acme/dexo", CloneURL: "https://github.com/acme/dexo.git", WebURL: "https://github.com/acme/dexo", DefaultBranch: "main", Private: true}
				if result.Repositories[0] != want {
					t.Fatalf("列表项应复用统一仓库模型: %+v", result.Repositories[0])
				}
			}
			if tc.count == 2 && (result.Repositories[1].FullName != "alice/tool" || result.Repositories[1].Private) {
				t.Fatal("应同时返回组织私有仓库和个人公开仓库，不在本地过滤或改变顺序")
			}
			encoded, err := json.Marshal(result)
			if err != nil || strings.Contains(string(encoded), "temporary-secret") || strings.Contains(string(encoded), "test-token") {
				t.Fatal("列表结果不应携带 Token 或平台临时凭据")
			}
		})
	}
}

func TestListGitHubRepositoriesErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		headers http.Header
		wantErr error
	}{
		{name: "invalid_token", status: 401, body: "test-token", wantErr: platform.ErrInvalidToken},
		{name: "forbidden", status: 403, body: "test-token"},
		{name: "rate_limit", status: 403, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, wantErr: platform.ErrRateLimited},
		{name: "secondary_limit", status: 403, headers: http.Header{"Retry-After": {"60"}}, wantErr: platform.ErrRateLimited},
		{name: "too_many_requests", status: 429, wantErr: platform.ErrRateLimited},
		{name: "unexpected_not_found", status: 404, body: "test-token"},
		{name: "server_error", status: 500, body: "test-token"},
		{name: "malformed_json", status: 200, body: "not json"},
		{name: "wrong_shape", status: 200, body: `{}`},
		{name: "missing_list", status: 200, body: `null`},
		{name: "invalid_item", status: 200, body: "[" + githubRepositoryResponse + ",{}]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &repositoryResponseBody{Reader: strings.NewReader(tc.body)}
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: tc.headers, Body: body}, nil
			})
			result, err := (&Client{transport: transport}).ListRepositories(context.Background(), "test-token", platform.ListRepositoriesInput{})
			if err == nil || result != nil || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("查询失败不能返回不完整列表: %+v / %v", result, err)
			}
			if errors.Is(err, platform.ErrRepositoryNotFound) || (tc.status != 401 && errors.Is(err, platform.ErrInvalidToken)) {
				t.Fatal("列表请求异常不能被误判为某个仓库不存在或 Token 无效")
			}
			if strings.Contains(err.Error(), "test-token") || strings.Contains(err.Error(), "temporary-secret") || !body.closed {
				t.Fatal("失败时应关闭响应体，且不泄露 Token 或响应正文")
			}
		})
	}
}

func TestListGitHubRepositoriesRejectsInvalidInput(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("无效输入不能发送 HTTP 请求")
		return nil, nil
	})
	for _, tc := range []struct {
		token string
		input platform.ListRepositoriesInput
	}{
		{token: ""}, {token: " \n"}, {token: "test\ntoken"},
		{token: "test-token", input: platform.ListRepositoriesInput{Page: -1}},
		{token: "test-token", input: platform.ListRepositoriesInput{PerPage: -1}},
		{token: "test-token", input: platform.ListRepositoriesInput{PerPage: 101}},
	} {
		if _, err := (&Client{transport: transport}).ListRepositories(context.Background(), tc.token, tc.input); err == nil {
			t.Fatal("应拒绝无效 Token 和分页参数")
		}
	}
}

func TestListGitHubRepositoriesNetworkErrorAndCancellation(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	if _, err := (&Client{transport: transport}).ListRepositories(context.Background(), "test-token", platform.ListRepositoriesInput{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("应保留网络错误类型: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("取消后不应发送 HTTP 请求")
		return nil, nil
	})
	if _, err := (&Client{transport: transport}).ListRepositories(ctx, "test-token", platform.ListRepositoriesInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消错误: %v", err)
	}
}

func TestListGitHubRepositoriesDoesNotFollowRedirect(t *testing.T) {
	calls := 0
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://example.com/user/repos"}}, Body: io.NopCloser(strings.NewReader("test-token"))}, nil
	})
	if _, err := (&Client{transport: transport}).ListRepositories(context.Background(), "test-token", platform.ListRepositoriesInput{}); err == nil || calls != 1 || strings.Contains(err.Error(), "test-token") {
		t.Fatalf("不应跟随重定向发送认证信息: %d / %v", calls, err)
	}
}

func TestListGitHubRepositoriesResponseSize(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    int
		wantErr bool
	}{
		{name: "larger_than_single_repository", size: (1 << 20) + 128},
		{name: "too_large", size: 10 << 20, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := "[" + strings.TrimSuffix(githubRepositoryResponse, "}") + `,"description":"` + strings.Repeat("x", tc.size) + `"}]`
			body := &repositoryResponseBody{Reader: strings.NewReader(payload)}
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
			})
			result, err := (&Client{transport: transport}).ListRepositories(context.Background(), "test-token", platform.ListRepositoriesInput{PerPage: 100})
			if (err != nil) != tc.wantErr || body.read > 10<<20 || !body.closed || (!tc.wantErr && len(result.Repositories) != 1) {
				t.Fatalf("列表响应应有独立大小限制并正确关闭: %d / %v", body.read, err)
			}
		})
	}
}

func TestCreateGitHubRepository(t *testing.T) {
	for _, tc := range []struct {
		name, namespace, endpoint string
		private                   bool
	}{
		{name: "personal_private", endpoint: "https://api.github.com/user/repos", private: true},
		{name: "organization_public", namespace: "acme", endpoint: "https://api.github.com/orgs/acme/repos"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body := &repositoryResponseBody{Reader: strings.NewReader(strings.Replace(githubRepositoryResponse, `"default_branch":"main"`, `"default_branch":null`, 1))}
			client := &Client{transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodPost || req.URL.String() != tc.endpoint {
					t.Fatalf("创建目标错误: %s %s", req.Method, req.URL)
				}
				if req.Header.Get("Authorization") != "Bearer test-token" || req.Header.Get("Accept") != "application/vnd.github+json" || req.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
					t.Fatal("创建请求应携带认证和版本头")
				}
				var payload map[string]any
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if len(payload) != 4 || payload["name"] != "dexo" || payload["description"] != "description" || payload["private"] != tc.private || payload["auto_init"] != false {
					t.Fatalf("应只提交空仓库的创建信息: %+v", payload)
				}
				return &http.Response{StatusCode: http.StatusCreated, Header: make(http.Header), Body: body}, nil
			})}
			repository, err := client.CreateRepository(context.Background(), " test-token ", platform.CreateRepositoryInput{
				Namespace: tc.namespace, Name: " dexo ", Description: "description", Private: tc.private,
			})
			if err != nil || repository == nil || repository.FullName != "acme/dexo" || repository.DefaultBranch != "" {
				t.Fatalf("应返回统一仓库信息: %+v / %v", repository, err)
			}
			if calls != 1 || !body.closed {
				t.Fatal("创建只能发送一次请求并关闭响应体")
			}
			data, err := json.Marshal(repository)
			if err != nil || strings.Contains(string(data), "temporary-secret") || strings.Contains(string(data), "test-token") {
				t.Fatal("结果不能包含凭据")
			}
		})
	}
}

func TestCreateGitHubRepositoryErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		headers  http.Header
		sentinel error
		want     string
	}{
		{name: "unauthorized", status: 401, sentinel: platform.ErrInvalidToken},
		{name: "forbidden", status: 403},
		{name: "limited", status: 403, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, sentinel: platform.ErrRateLimited},
		{name: "secondary_limit", status: 403, headers: http.Header{"Retry-After": {"60"}}, sentinel: platform.ErrRateLimited},
		{name: "not_found", status: 404},
		{name: "validation", status: 422, body: `{"message":"test-token"}`},
		{name: "rate_limit", status: 429, sentinel: platform.ErrRateLimited},
		{name: "server_error", status: 500, want: "先检查远端"},
		{name: "invalid_response", status: 201, body: `{`, want: "已创建仓库"},
		{name: "missing_fields", status: 201, body: `{}`, want: "已创建仓库"},
		{name: "unexpected_200", status: 200, want: "先检查远端"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body := &repositoryResponseBody{Reader: strings.NewReader(tc.body)}
			client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: tc.status, Header: tc.headers, Body: body}, nil
			})}
			repository, err := client.CreateRepository(context.Background(), "test-token", platform.CreateRepositoryInput{Name: "dexo"})
			if repository != nil || err == nil || (tc.sentinel != nil && !errors.Is(err, tc.sentinel)) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应返回准确错误: %+v / %v", repository, err)
			}
			if strings.Contains(err.Error(), "test-token") || calls != 1 || !body.closed {
				t.Fatal("失败时不能重试、泄露响应体或遗留连接")
			}
			if tc.status == 422 && errors.Is(err, platform.ErrRepositoryNotFound) {
				t.Fatal("不能将创建校验错误认作仓库不存在")
			}
		})
	}
}

func TestCreateGitHubRepositoryRejectsInvalidInput(t *testing.T) {
	client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("无效输入不能发送创建请求")
		return nil, nil
	})}
	for _, tc := range []struct{ token, namespace, name string }{
		{"", "", "dexo"}, {"bad\ntoken", "", "dexo"}, {"token", "", " "},
		{"token", "", ".."}, {"token", "", "team/dexo"}, {"token", "", "de\nxo"},
		{"token", "../acme", "dexo"}, {"token", ".", "dexo"},
	} {
		if _, err := client.CreateRepository(context.Background(), tc.token, platform.CreateRepositoryInput{Namespace: tc.namespace, Name: tc.name}); err == nil {
			t.Fatal("应拒绝无效输入")
		}
	}
}

func TestCreateGitHubRepositoryDoesNotFollowRedirect(t *testing.T) {
	calls := 0
	client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://other.example/repos"}}, Body: io.NopCloser(strings.NewReader("test-token"))}, nil
	})}
	_, err := client.CreateRepository(context.Background(), "test-token", platform.CreateRepositoryInput{Name: "dexo"})
	if err == nil || calls != 1 || strings.Contains(err.Error(), "test-token") {
		t.Fatal("创建请求不能跟随重定向或泄露响应正文")
	}
}

func TestCreateGitHubRepositoryTransportFailure(t *testing.T) {
	calls := 0
	failure := errors.New("connection interrupted")
	client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) { calls++; return nil, failure })}
	_, err := client.CreateRepository(context.Background(), "test-token", platform.CreateRepositoryInput{Name: "dexo"})
	if !errors.Is(err, failure) || calls != 1 || !strings.Contains(err.Error(), "远端可能已创建") {
		t.Fatalf("结果不确定时不能重试: %v", err)
	}
}

func TestCreateRepositoryCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("取消后不能发送请求"); return nil, nil })
	client := &Client{transport: transport}
	_, err := client.CreateRepository(ctx, "test-token", platform.CreateRepositoryInput{Name: "dexo"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消状态: %v", err)
	}
}

func TestListOrganizations(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		input      platform.ListOrganizationsInput
		count      int
		next       bool
	}{
		{name: "first_page", body: `[{"login":"acme"}]`, count: 1, next: true},
		{name: "later_page", body: `[{"login":"another"}]`, input: platform.ListOrganizationsInput{Page: 2, PerPage: 100}, count: 1},
		{name: "empty_including_fine_grained_token", body: `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &repositoryResponseBody{Reader: strings.NewReader(tc.body)}
			client := &Client{transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Host != "api.github.com" || req.URL.Path != "/user/orgs" || req.Header.Get("Authorization") != "Bearer test-token" {
					t.Fatal("应使用选中 Token 查询当前用户组织")
				}
				page, perPage := tc.input.Page, tc.input.PerPage
				if page == 0 {
					page = 1
				}
				if perPage == 0 {
					perPage = 30
				}
				if req.URL.Query().Get("page") != strconv.Itoa(page) || req.URL.Query().Get("per_page") != strconv.Itoa(perPage) {
					t.Fatal("分页参数错误")
				}
				header := make(http.Header)
				if tc.next {
					header.Set("Link", `<https://api.github.com/user/orgs?page=2>; rel="next"`)
				}
				return &http.Response{StatusCode: 200, Header: header, Body: body}, nil
			})}
			result, err := client.ListOrganizations(context.Background(), " test-token ", tc.input)
			if err != nil || result == nil || len(result.Organizations) != tc.count || result.HasNext != tc.next || !body.closed {
				t.Fatalf("组织列表错误: %+v / %v", result, err)
			}
			if tc.count > 0 && result.Organizations[0].Name == "" {
				t.Fatal("必须映射组织标识")
			}
		})
	}
}

func TestListOrganizationsErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		headers    http.Header
		sentinel   error
	}{
		{name: "invalid_token", status: 401, body: "test-token", sentinel: platform.ErrInvalidToken},
		{name: "forbidden", status: 403, body: "test-token"},
		{name: "rate_limit", status: 403, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, sentinel: platform.ErrRateLimited},
		{name: "too_many_requests", status: 429, sentinel: platform.ErrRateLimited},
		{name: "server_error", status: 500, body: "test-token"},
		{name: "redirect", status: 302, headers: http.Header{"Location": {"https://other.example/orgs"}}},
		{name: "invalid_json", status: 200, body: "{"},
		{name: "missing_array", status: 200, body: "null"},
		{name: "missing_login", status: 200, body: `[{"login":"acme"},{}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body := &repositoryResponseBody{Reader: strings.NewReader(tc.body)}
			client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: tc.status, Header: tc.headers, Body: body}, nil
			})}
			result, err := client.ListOrganizations(context.Background(), "test-token", platform.ListOrganizationsInput{})
			if result != nil || err == nil || (tc.sentinel != nil && !errors.Is(err, tc.sentinel)) || calls != 1 || !body.closed {
				t.Fatalf("应返回错误，不返回部分列表或重试: %+v / %v", result, err)
			}
			if strings.Contains(err.Error(), "test-token") {
				t.Fatal("不能泄露响应正文")
			}
		})
	}
}

func TestListOrganizationsRejectsInvalidInput(t *testing.T) {
	client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("无效输入不能发送请求")
		return nil, nil
	})}
	for _, tc := range []struct {
		token         string
		page, perPage int
	}{
		{token: ""}, {token: "bad\ntoken"}, {token: "token", page: -1}, {token: "token", perPage: -1}, {token: "token", perPage: 101},
	} {
		if _, err := client.ListOrganizations(context.Background(), tc.token, platform.ListOrganizationsInput{Page: tc.page, PerPage: tc.perPage}); err == nil {
			t.Fatal("应拒绝无效输入")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ListOrganizations(ctx, "token", platform.ListOrganizationsInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消状态: %v", err)
	}
}
