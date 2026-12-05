package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"dexo/internal/client/platform"
)

// Client 实现 gitlab.com 的平台接口，零值可直接使用。
type Client struct {
	transport http.RoundTripper
}

// ListOrganizations 尚未实现，不发送平台请求。
func (g *Client) ListOrganizations(ctx context.Context, token string, input platform.ListOrganizationsInput) (*platform.ListOrganizationsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("GitLab 组织查询暂未实现: %w", platform.ErrUnsupportedOperation)
}

// CreateRepository 尚未实现，不发送平台请求。
func (g *Client) CreateRepository(ctx context.Context, token string, input platform.CreateRepositoryInput) (*platform.Repository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("GitLab 仓库创建暂未实现: %w", platform.ErrUnsupportedOperation)
}

// GetRepository 尚未实现，不发送平台请求。
func (g *Client) GetRepository(ctx context.Context, token string, input platform.GetRepositoryInput) (*platform.Repository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("GitLab 仓库查询暂未实现: %w", platform.ErrUnsupportedOperation)
}

// ListRepositories 尚未实现，不发送平台请求。
func (g *Client) ListRepositories(ctx context.Context, token string, input platform.ListRepositoriesInput) (*platform.ListRepositoriesResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("GitLab 仓库列表查询暂未实现: %w", platform.ErrUnsupportedOperation)
}

// VerifyToken 验证 Token 并返回账号名，不代表拥有建库或推送权限。
func (g *Client) VerifyToken(ctx context.Context, token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return "", fmt.Errorf("GitLab Token 为空或包含无效换行")
	}
	response, err := platform.NewHTTPClient(g.transport).R().
		SetContext(ctx).
		SetHeader("PRIVATE-TOKEN", token).
		SetHeader("Accept", "application/json").
		SetDoNotParseResponse(true).
		Get("https://gitlab.com/api/v4/user")
	if err != nil {
		return "", fmt.Errorf("请求 GitLab API 失败: %w", err)
	}
	defer response.RawBody().Close()

	switch response.StatusCode() {
	case http.StatusOK:
		var account userResponse
		if err := json.NewDecoder(io.LimitReader(response.RawBody(), 1<<20)).Decode(&account); err != nil {
			return "", fmt.Errorf("解析 GitLab 账号信息失败: %w", err)
		}
		if strings.TrimSpace(account.Username) == "" {
			return "", fmt.Errorf("GitLab 响应缺少账号名")
		}
		return account.Username, nil
	case http.StatusUnauthorized:
		return "", fmt.Errorf("GitLab 认证失败: %w", platform.ErrInvalidToken)
	case http.StatusForbidden:
		if response.Header().Get("RateLimit-Remaining") == "0" || response.Header().Get("Retry-After") != "" {
			return "", fmt.Errorf("GitLab 认证请求失败: %w", platform.ErrRateLimited)
		}
		return "", fmt.Errorf("GitLab 拒绝访问，请检查 Token 权限或账号限制（HTTP 403）")
	case http.StatusTooManyRequests:
		return "", fmt.Errorf("GitLab 认证请求失败: %w", platform.ErrRateLimited)
	default:
		// 不将平台响应正文输出到错误中。
		return "", fmt.Errorf("GitLab API 返回异常状态（HTTP %d）", response.StatusCode())
	}
}
