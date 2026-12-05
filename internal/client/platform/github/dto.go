package github

import (
	"fmt"
	"strings"

	"dexo/internal/client/platform"
)

type userResponse struct {
	Login string `json:"login"`
}

type organizationResponse struct {
	Login string `json:"login"`
}

type repositoryResponse struct {
	Name          string `json:"name"`
	FullName      string `json:"full_name"`
	CloneURL      string `json:"clone_url"`
	HTMLURL       string `json:"html_url"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

func (r repositoryResponse) toRepository() (*platform.Repository, error) {
	if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.FullName) == "" ||
		strings.TrimSpace(r.CloneURL) == "" || strings.TrimSpace(r.HTMLURL) == "" {
		return nil, fmt.Errorf("GitHub 响应缺少仓库信息")
	}
	return &platform.Repository{
		Name: r.Name, FullName: r.FullName,
		CloneURL: r.CloneURL, WebURL: r.HTMLURL,
		DefaultBranch: r.DefaultBranch, Private: r.Private,
	}, nil
}

type createRepositoryRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	AutoInit    bool   `json:"auto_init"`
}
