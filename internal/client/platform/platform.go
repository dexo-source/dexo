// Package platform 定义代码托管平台的公共接口、数据类型和错误。
package platform

import (
	"context"
	"errors"
)

// Platform 只定义当前已使用的平台能力，具体请求由各平台实现。
type Platform interface {
	// VerifyToken 校验 Token 和平台响应，成功时返回非空账号名，不保存凭据。
	VerifyToken(ctx context.Context, token string) (string, error)
	// GetRepository 查询指定仓库，不创建或修改远端资源。
	GetRepository(ctx context.Context, token string, input GetRepositoryInput) (*Repository, error)
	// ListRepositories 查询当前凭据可访问的一页仓库，不自动请求后续页面。
	ListRepositories(ctx context.Context, token string, input ListRepositoriesInput) (*ListRepositoriesResult, error)
	// CreateRepository 创建空仓库，不生成初始提交，也不执行本地 Git 操作。
	CreateRepository(ctx context.Context, token string, input CreateRepositoryInput) (*Repository, error)
	// ListOrganizations 查询当前凭据可见的一页组织，不代表拥有创建仓库的权限。
	ListOrganizations(ctx context.Context, token string, input ListOrganizationsInput) (*ListOrganizationsResult, error)
}

var (
	ErrInvalidToken = errors.New("Token 无效或已过期")
	ErrRateLimited  = errors.New("API 请求受到限流")
	// ErrRepositoryNotFound 不能用于断言仓库一定不存在，私有仓库无权访问时也可能返回此错误。
	ErrRepositoryNotFound   = errors.New("仓库不存在或当前凭据无权访问")
	ErrUnsupportedOperation = errors.New("平台暂未实现此操作")
)
