package git

import (
	"context"
	"errors"
	"fmt"
)

// Promote 同步开发分支与主干后，将开发分支合入主干并推送，成功后停留在主干。
// 允许快进和普通合并；冲突时保留标准 merge 现场，不重写历史或自动回滚。
func (w *LocalFeatureWorkflow) Promote(ctx context.Context) (*PromoteResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := w.client.RepositoryRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Git 工作区失败: %w", err)
	}
	client := NewClient(root)
	result := &PromoteResult{SourceBranch: w.config.LocalDevBranch, TargetBranch: w.config.LocalMainBranch,
		CompletedSteps: []string{"check_repository"}}
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	if _, err := client.CurrentBranch(ctx); err != nil {
		return result, err
	}
	targets := []struct{ local, remote string }{
		{w.config.LocalMainBranch, w.config.RemoteMainBranch},
		{w.config.LocalDevBranch, w.config.RemoteDevBranch},
	}
	if targets[0].local == targets[1].local || targets[0].remote == targets[1].remote {
		return result, errors.New("主干与开发分支不能相同")
	}
	for _, target := range targets {
		for _, name := range []string{target.local, target.remote} {
			if err := client.CheckBranchName(ctx, name); err != nil {
				return result, fmt.Errorf("分支 %q 名称无效: %w", name, err)
			}
		}
	}
	result.CompletedSteps = append(result.CompletedSteps, "check_worktree")
	w.logger.DebugContext(ctx, "开始提升开发分支", "source_branch", result.SourceBranch, "target_branch", result.TargetBranch)
	// 先确认两个远端都存在，再更新本地分支。
	for _, target := range targets {
		if err := client.FetchBranch(ctx, w.config.Remote, target.remote); err != nil {
			return result, fmt.Errorf("获取远端分支 %q 失败: %w", target.remote, err)
		}
		result.CompletedSteps = append(result.CompletedSteps, "fetch_"+target.local)
	}
	for _, target := range targets {
		if _, err := syncBranch(ctx, client, target.local, "refs/remotes/"+w.config.Remote+"/"+target.remote); err != nil {
			return result, fmt.Errorf("同步本地分支 %q 失败: %w", target.local, err)
		}
		result.CompletedSteps = append(result.CompletedSteps, "sync_"+target.local)
	}
	if err := client.SwitchBranch(ctx, result.TargetBranch); err != nil {
		return result, err
	}
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	if err := client.Merge(ctx, "refs/heads/"+result.SourceBranch); err != nil {
		return result, fmt.Errorf("将开发分支合入主干失败: %w", err)
	}
	result.Integrated = true
	result.CompletedSteps = append(result.CompletedSteps, "promote_dev_to_main")
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	result.Pushes = []PushResult{{Remote: w.config.Remote, Branch: w.config.RemoteMainBranch}}
	if err := client.PushBranch(ctx, w.config.Remote, result.TargetBranch, w.config.RemoteMainBranch); err != nil {
		return result, fmt.Errorf("推送主干失败: %w", err)
	}
	result.Pushes[0].Pushed = true
	result.CompletedSteps = append(result.CompletedSteps, "push_"+result.TargetBranch)
	w.logger.InfoContext(ctx, "开发分支提升完成", "source_branch", result.SourceBranch, "target_branch", result.TargetBranch)
	return result, nil
}
