package gitlab

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"dexo/internal/client/platform"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestVerifyGitLabToken(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		headers http.Header
		want    string
		wantErr error
	}{
		{name: "认证成功", status: 200, body: `{"username":"alice","id":123}`, want: "alice"},
		{name: "无效 Token", status: 401, body: `{"message":"test-token"}`, wantErr: platform.ErrInvalidToken},
		{name: "权限不足", status: 403, body: `{"error":"insufficient_scope"}`},
		{name: "请求限流", status: 403, headers: http.Header{"Ratelimit-Remaining": {"0"}}, wantErr: platform.ErrRateLimited},
		{name: "频率过高", status: 429, wantErr: platform.ErrRateLimited},
		{name: "平台错误", status: 500, body: "test-token"},
		{name: "响应格式异常", status: 200, body: "not json"},
		{name: "缺少账号名", status: 200, body: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.String() != "https://gitlab.com/api/v4/user" {
					t.Fatal("应请求固定的 GitLab 当前账号接口")
				}
				if req.Header.Get("PRIVATE-TOKEN") != "test-token" ||
					req.Header.Get("Accept") != "application/json" || req.UserAgent() != "dexo" {
					t.Fatal("GitLab 请求头不完整")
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

func TestVerifyGitLabTokenRejectsEmptyToken(t *testing.T) {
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

func TestVerifyGitLabTokenDoesNotFollowRedirect(t *testing.T) {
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

func TestVerifyGitLabTokenNetworkError(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})
	_, err := (&Client{transport: transport}).VerifyToken(context.Background(), "test-token")
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, platform.ErrInvalidToken) {
		t.Fatalf("网络超时应保留原始错误类型: %v", err)
	}
}

func TestGetGitLabRepositoryNotImplemented(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("暂未实现 GitLab 仓库查询，不应发送请求")
		return nil, nil
	})
	var client platform.Platform = &Client{transport: transport}
	input := platform.GetRepositoryInput{Namespace: "team/subgroup", Name: "dexo"}
	if repository, err := client.GetRepository(context.Background(), "test-token", input); repository != nil || !errors.Is(err, platform.ErrUnsupportedOperation) {
		t.Fatalf("应明确返回能力暂未实现: %+v / %v", repository, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.GetRepository(ctx, "test-token", input); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消错误应优先返回: %v", err)
	}
}

func TestListGitLabRepositoriesNotImplemented(t *testing.T) {
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("GitLab 仓库列表查询暂未实现，不应发送请求")
		return nil, nil
	})
	var client platform.Platform = &Client{transport: transport}
	if result, err := client.ListRepositories(context.Background(), "test-token", platform.ListRepositoriesInput{}); result != nil || !errors.Is(err, platform.ErrUnsupportedOperation) {
		t.Fatalf("应明确返回能力暂未实现: %+v / %v", result, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ListRepositories(ctx, "test-token", platform.ListRepositoriesInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应优先返回取消错误: %v", err)
	}
}

func TestCreateGitLabRepositoryUnsupported(t *testing.T) {
	client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("GitLab 占位实现不能发送请求")
		return nil, nil
	})}
	_, err := client.CreateRepository(context.Background(), "test-token", platform.CreateRepositoryInput{Name: "dexo"})
	if !errors.Is(err, platform.ErrUnsupportedOperation) {
		t.Fatalf("应明确标识暂未实现: %v", err)
	}
}

func TestCreateRepositoryCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&Client{}).CreateRepository(ctx, "test-token", platform.CreateRepositoryInput{Name: "dexo"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消状态: %v", err)
	}
}

func TestListOrganizationsUnsupported(t *testing.T) {
	client := &Client{transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("尚未实现时不能发送请求")
		return nil, nil
	})}
	if _, err := client.ListOrganizations(context.Background(), "token", platform.ListOrganizationsInput{}); !errors.Is(err, platform.ErrUnsupportedOperation) {
		t.Fatalf("应返回尚未实现: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ListOrganizations(ctx, "token", platform.ListOrganizationsInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消状态: %v", err)
	}
}
