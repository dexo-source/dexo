package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"dexo/internal/client/platform"
)

// Client 实现 github.com 的平台接口，零值可直接使用。
type Client struct {
	transport http.RoundTripper
}

// VerifyToken 验证 Token 并返回账号名，不代表拥有建库或推送权限。
func (g *Client) VerifyToken(ctx context.Context, token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return "", fmt.Errorf("GitHub Token 为空或包含无效换行")
	}
	response, err := platform.NewHTTPClient(g.transport).R().
		SetContext(ctx).
		SetAuthToken(token).
		SetHeader("Accept", "application/vnd.github+json").
		SetHeader("X-GitHub-Api-Version", "2026-03-10").
		SetDoNotParseResponse(true).
		Get("https://api.github.com/user")
	if err != nil {
		return "", fmt.Errorf("请求 GitHub API 失败: %w", err)
	}
	defer response.RawBody().Close()

	switch response.StatusCode() {
	case http.StatusOK:
		var account userResponse
		if err := json.NewDecoder(io.LimitReader(response.RawBody(), 1<<20)).Decode(&account); err != nil {
			return "", fmt.Errorf("解析 GitHub 账号信息失败: %w", err)
		}
		if strings.TrimSpace(account.Login) == "" {
			return "", fmt.Errorf("GitHub 响应缺少账号名")
		}
		return account.Login, nil
	case http.StatusUnauthorized:
		return "", fmt.Errorf("GitHub 认证失败: %w", platform.ErrInvalidToken)
	case http.StatusForbidden:
		if response.Header().Get("X-RateLimit-Remaining") == "0" || response.Header().Get("Retry-After") != "" {
			return "", fmt.Errorf("GitHub 认证请求失败: %w", platform.ErrRateLimited)
		}
		return "", fmt.Errorf("GitHub 拒绝访问，请检查账号权限或平台限制（HTTP 403）")
	case http.StatusTooManyRequests:
		return "", fmt.Errorf("GitHub 认证请求失败: %w", platform.ErrRateLimited)
	default:
		// 不将平台响应正文输出到错误中。
		return "", fmt.Errorf("GitHub API 返回异常状态（HTTP %d）", response.StatusCode())
	}
}

// GetRepository 查询 github.com 上指定的仓库。
func (g *Client) GetRepository(ctx context.Context, token string, input platform.GetRepositoryInput) (*platform.Repository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, fmt.Errorf("GitHub Token 为空或包含无效换行")
	}
	input.Namespace = strings.TrimSpace(input.Namespace)
	input.Name = strings.TrimSpace(input.Name)
	fields := []struct{ name, value string }{
		{"命名空间", input.Namespace},
		{"仓库名称", input.Name},
	}
	for _, field := range fields {
		if field.value == "" || field.value == "." || field.value == ".." || strings.ContainsAny(field.value, "/\\\r\n") {
			return nil, fmt.Errorf("GitHub %s 无效", field.name)
		}
	}
	endpoint := "https://api.github.com/repos/" + url.PathEscape(input.Namespace) + "/" + url.PathEscape(input.Name)
	response, err := platform.NewHTTPClient(g.transport).R().
		SetContext(ctx).
		SetAuthToken(token).
		SetHeader("Accept", "application/vnd.github+json").
		SetHeader("X-GitHub-Api-Version", "2026-03-10").
		SetDoNotParseResponse(true).
		Get(endpoint)
	if err != nil {
		return nil, fmt.Errorf("请求 GitHub API 失败: %w", err)
	}
	defer response.RawBody().Close()

	switch response.StatusCode() {
	case http.StatusOK:
		var repository repositoryResponse
		if err := json.NewDecoder(io.LimitReader(response.RawBody(), 1<<20)).Decode(&repository); err != nil {
			return nil, fmt.Errorf("解析 GitHub 仓库信息失败: %w", err)
		}
		return repository.toRepository()
	case http.StatusNotFound:
		return nil, fmt.Errorf("GitHub 仓库查询失败: %w", platform.ErrRepositoryNotFound)
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("GitHub 认证失败: %w", platform.ErrInvalidToken)
	case http.StatusForbidden:
		if response.Header().Get("X-RateLimit-Remaining") == "0" || response.Header().Get("Retry-After") != "" {
			return nil, fmt.Errorf("GitHub 仓库查询失败: %w", platform.ErrRateLimited)
		}
		return nil, fmt.Errorf("GitHub 拒绝查询仓库，请检查 Token 权限或账号限制（HTTP 403）")
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub 仓库查询失败: %w", platform.ErrRateLimited)
	default:
		return nil, fmt.Errorf("GitHub API 返回异常状态（HTTP %d）", response.StatusCode())
	}
}

// ListRepositories 查询当前凭据可访问的个人、协作和组织仓库，按完整名称升序分页。
func (g *Client) ListRepositories(ctx context.Context, token string, input platform.ListRepositoriesInput) (*platform.ListRepositoriesResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, fmt.Errorf("GitHub Token 为空或包含无效换行")
	}
	if input.Page == 0 {
		input.Page = 1
	}
	if input.PerPage == 0 {
		input.PerPage = 30
	}
	if input.Page < 1 || input.PerPage < 1 || input.PerPage > 100 {
		return nil, fmt.Errorf("仓库列表页码必须大于 0，每页数量必须在 1 到 100 之间")
	}
	response, err := platform.NewHTTPClient(g.transport).R().
		SetContext(ctx).
		SetAuthToken(token).
		SetHeader("Accept", "application/vnd.github+json").
		SetHeader("X-GitHub-Api-Version", "2026-03-10").
		SetQueryParams(map[string]string{
			"page": strconv.Itoa(input.Page), "per_page": strconv.Itoa(input.PerPage),
			"sort": "full_name", "direction": "asc", "visibility": "all",
			"affiliation": "owner,collaborator,organization_member",
		}).
		SetDoNotParseResponse(true).
		Get("https://api.github.com/user/repos")
	if err != nil {
		return nil, fmt.Errorf("请求 GitHub API 失败: %w", err)
	}
	defer response.RawBody().Close()

	switch response.StatusCode() {
	case http.StatusOK:
		var repositories []repositoryResponse
		// 一页最多 100 条仓库信息，允许比单仓库响应更大的正文。
		if err := json.NewDecoder(io.LimitReader(response.RawBody(), 10<<20)).Decode(&repositories); err != nil {
			return nil, fmt.Errorf("解析 GitHub 仓库列表失败: %w", err)
		}
		if repositories == nil {
			return nil, fmt.Errorf("GitHub 响应缺少仓库列表")
		}
		result := &platform.ListRepositoriesResult{
			Repositories: make([]platform.Repository, 0, len(repositories)),
			Page:         input.Page, PerPage: input.PerPage,
			HasNext: githubHasNextPage(strings.Join(response.Header().Values("Link"), ",")),
		}
		for _, repository := range repositories {
			item, err := repository.toRepository()
			if err != nil {
				return nil, err
			}
			result.Repositories = append(result.Repositories, *item)
		}
		return result, nil
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("GitHub 认证失败: %w", platform.ErrInvalidToken)
	case http.StatusForbidden:
		if response.Header().Get("X-RateLimit-Remaining") == "0" || response.Header().Get("Retry-After") != "" {
			return nil, fmt.Errorf("GitHub 仓库列表查询失败: %w", platform.ErrRateLimited)
		}
		return nil, fmt.Errorf("GitHub 拒绝查询仓库列表，请检查 Token 权限或账号限制（HTTP 403）")
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub 仓库列表查询失败: %w", platform.ErrRateLimited)
	default:
		return nil, fmt.Errorf("GitHub API 返回异常状态（HTTP %d）", response.StatusCode())
	}
}

func githubHasNextPage(header string) bool {
	for _, link := range strings.Split(header, ",") {
		_, params, _ := strings.Cut(link, ">")
		for _, param := range strings.Split(params, ";") {
			name, value, ok := strings.Cut(strings.TrimSpace(param), "=")
			relations := strings.Fields(strings.Trim(strings.TrimSpace(value), `"`))
			if ok && strings.EqualFold(strings.TrimSpace(name), "rel") && slices.Contains(relations, "next") {
				return true
			}
		}
	}
	return false
}

// CreateRepository 在当前账号或指定组织下创建空仓库，不自动重试创建请求。
// 存在性检查由业务流程编排，不能把查询 404 当作仓库不存在的确定证明。
func (g *Client) CreateRepository(ctx context.Context, token string, input platform.CreateRepositoryInput) (*platform.Repository, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, fmt.Errorf("GitHub Token 为空或包含无效换行")
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Namespace = strings.TrimSpace(input.Namespace)
	fields := []struct{ name, value string }{
		{"仓库名称", input.Name},
	}
	if input.Namespace != "" {
		fields = append(fields, struct{ name, value string }{"组织名称", input.Namespace})
	}
	for _, field := range fields {
		if field.value == "" || field.value == "." || field.value == ".." || strings.ContainsAny(field.value, "/\\\r\n\x00") {
			return nil, fmt.Errorf("GitHub %s 无效", field.name)
		}
	}
	endpoint := "https://api.github.com/user/repos"
	if input.Namespace != "" {
		endpoint = "https://api.github.com/orgs/" + url.PathEscape(input.Namespace) + "/repos"
	}
	body := createRepositoryRequest{Name: input.Name, Description: input.Description, Private: input.Private}
	response, err := platform.NewHTTPClient(g.transport).R().
		SetContext(ctx).
		SetAuthToken(token).
		SetHeader("Accept", "application/vnd.github+json").
		SetHeader("X-GitHub-Api-Version", "2026-03-10").
		SetBody(body).
		SetDoNotParseResponse(true).
		Post(endpoint)
	if err != nil {
		return nil, fmt.Errorf("GitHub 创建请求失败，远端可能已创建仓库，请先检查再重试: %w", err)
	}
	defer response.RawBody().Close()

	switch response.StatusCode() {
	case http.StatusCreated:
		var repository repositoryResponse
		if err := json.NewDecoder(io.LimitReader(response.RawBody(), 1<<20)).Decode(&repository); err != nil {
			return nil, fmt.Errorf("GitHub 已创建仓库，但解析响应失败，请先检查远端再重试: %w", err)
		}
		result, err := repository.toRepository()
		if err != nil {
			return nil, fmt.Errorf("GitHub 已创建仓库，但响应缺少仓库信息，请先检查远端再重试")
		}
		return result, nil
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("GitHub 认证失败: %w", platform.ErrInvalidToken)
	case http.StatusForbidden:
		if response.Header().Get("X-RateLimit-Remaining") == "0" || response.Header().Get("Retry-After") != "" {
			return nil, fmt.Errorf("GitHub 仓库创建失败: %w", platform.ErrRateLimited)
		}
		return nil, fmt.Errorf("GitHub 拒绝创建仓库，请检查 Token 的创建权限或组织策略（HTTP 403）")
	case http.StatusNotFound:
		return nil, fmt.Errorf("GitHub 创建目标不存在或当前凭据无权访问（HTTP 404）")
	case http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("GitHub 仓库创建校验失败，仓库名称可能已存在、输入无效或请求过于频繁（HTTP 422）")
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub 仓库创建失败: %w", platform.ErrRateLimited)
	default:
		return nil, fmt.Errorf("GitHub 创建请求返回异常状态（HTTP %d），请先检查远端再重试", response.StatusCode())
	}
}

// ListOrganizations 查询当前 Token 可见的组织；细粒度 Token 可能返回空列表。
func (g *Client) ListOrganizations(ctx context.Context, token string, input platform.ListOrganizationsInput) (*platform.ListOrganizationsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, fmt.Errorf("GitHub Token 为空或包含无效换行")
	}
	if input.Page == 0 {
		input.Page = 1
	}
	if input.PerPage == 0 {
		input.PerPage = 30
	}
	if input.Page < 1 || input.PerPage < 1 || input.PerPage > 100 {
		return nil, fmt.Errorf("组织列表页码必须大于 0，每页数量必须在 1 到 100 之间")
	}
	response, err := platform.NewHTTPClient(g.transport).R().
		SetContext(ctx).SetAuthToken(token).
		SetHeader("Accept", "application/vnd.github+json").
		SetHeader("X-GitHub-Api-Version", "2026-03-10").
		SetQueryParams(map[string]string{"page": strconv.Itoa(input.Page), "per_page": strconv.Itoa(input.PerPage)}).
		SetDoNotParseResponse(true).Get("https://api.github.com/user/orgs")
	if err != nil {
		return nil, fmt.Errorf("请求 GitHub API 失败: %w", err)
	}
	defer response.RawBody().Close()
	switch response.StatusCode() {
	case http.StatusOK:
		var organizations []organizationResponse
		if err := json.NewDecoder(io.LimitReader(response.RawBody(), 1<<20)).Decode(&organizations); err != nil {
			return nil, fmt.Errorf("解析 GitHub 组织列表失败: %w", err)
		}
		if organizations == nil {
			return nil, fmt.Errorf("GitHub 响应缺少组织列表")
		}
		result := &platform.ListOrganizationsResult{
			Organizations: make([]platform.Organization, 0, len(organizations)),
			Page:          input.Page, PerPage: input.PerPage,
			HasNext: githubHasNextPage(strings.Join(response.Header().Values("Link"), ",")),
		}
		for _, organization := range organizations {
			if strings.TrimSpace(organization.Login) == "" {
				return nil, fmt.Errorf("GitHub 响应缺少组织名称")
			}
			result.Organizations = append(result.Organizations, platform.Organization{Name: organization.Login})
		}
		return result, nil
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("GitHub 认证失败: %w", platform.ErrInvalidToken)
	case http.StatusForbidden:
		if response.Header().Get("X-RateLimit-Remaining") == "0" || response.Header().Get("Retry-After") != "" {
			return nil, fmt.Errorf("GitHub 组织查询失败: %w", platform.ErrRateLimited)
		}
		return nil, fmt.Errorf("GitHub 拒绝查询组织，请检查 Token 的组织读取权限或账号限制（HTTP 403）")
	case http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub 组织查询失败: %w", platform.ErrRateLimited)
	default:
		return nil, fmt.Errorf("GitHub API 返回异常状态（HTTP %d）", response.StatusCode())
	}
}
