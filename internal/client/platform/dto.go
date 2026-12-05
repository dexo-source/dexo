package platform

// GetRepositoryInput 使用平台命名空间和仓库名称定位仓库。
// Namespace 在 GitHub 中是个人或组织账号，在 GitLab 中可以是群组路径。
type GetRepositoryInput struct {
	Namespace string
	Name      string // 仓库名称，不包含克隆地址中的 .git 后缀。
}

type ListRepositoriesInput struct {
	Page    int // 0 使用第 1 页。
	PerPage int // 0 使用每页 30 条，GitHub 最多 100 条。
}

type ListRepositoriesResult struct {
	Repositories []Repository
	Page         int
	PerPage      int
	HasNext      bool
}

type CreateRepositoryInput struct {
	Namespace   string // 留空表示当前账号；GitHub 非空时表示组织名称。
	Name        string
	Description string
	Private     bool
}

// Repository 是平台无关的仓库信息，不包含 Token 或平台响应中的临时凭据。
type Repository struct {
	Name          string
	FullName      string
	CloneURL      string // HTTPS 克隆地址。
	WebURL        string
	DefaultBranch string
	Private       bool
}

type Organization struct {
	Name string // 用于 API 路径的组织标识，GitHub 对应 login。
}

type ListOrganizationsInput struct {
	Page    int
	PerPage int
}

type ListOrganizationsResult struct {
	Organizations []Organization
	Page          int
	PerPage       int
	HasNext       bool
}
