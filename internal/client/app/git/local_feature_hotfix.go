package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func (w *LocalFeatureWorkflow) startHotfix(ctx context.Context, input StartInput) (*StartResult, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, errors.New("任务名称不能为空")
	}
	branch := "hotfix/" + name
	if branch == w.config.LocalDevBranch || branch == w.config.LocalMainBranch {
		return nil, errors.New("修复分支不能与目标分支同名")
	}
	root, err := w.client.RepositoryRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Git 工作区失败: %w", err)
	}
	client := NewClient(root)
	if err := client.CheckBranchName(ctx, branch); err != nil {
		return nil, fmt.Errorf("修复分支名称无效: %w", err)
	}
	result := &StartResult{Type: TaskTypeHotfix, Branch: branch, CompletedSteps: []string{"check_repository"}}
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	exists, err := client.RefExists(ctx, "refs/heads/"+branch)
	if err != nil {
		return result, err
	}
	if exists {
		return result, ErrBranchExists
	}
	result.CompletedSteps = append(result.CompletedSteps, "check_worktree")
	w.logger.DebugContext(ctx, "开始创建修复分支", "branch", branch)
	tag, err := client.LatestRemoteTag(ctx, w.config.Remote)
	if err != nil {
		return result, fmt.Errorf("读取远端最新 Tag 失败: %w", err)
	}
	result.BaseTag = tag
	result.CompletedSteps = append(result.CompletedSteps, "read_latest_tag")
	if err := client.FetchTag(ctx, w.config.Remote, tag); err != nil {
		return result, fmt.Errorf("获取远端 Tag 失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "fetch_tag")
	commit, err := client.CommitID(ctx, "refs/tags/"+tag)
	if err != nil {
		return result, fmt.Errorf("Tag 未指向有效提交: %w", err)
	}
	if err := client.CreateAndSwitchBranch(ctx, branch, commit); err != nil {
		return result, fmt.Errorf("创建修复分支失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "create_branch")
	w.logger.InfoContext(ctx, "修复分支创建成功", "branch", branch, "base_tag", tag)
	return result, nil
}
