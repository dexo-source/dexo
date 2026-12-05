package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Submit 先创建所选修改的本地提交，再按分支前缀分派：feature 集成并推送到开发分支，hotfix 只保留本地提交。
// 失败时不自动切换或回滚，保留冲突、已完成的集成及推送现场。
func (w *LocalFeatureWorkflow) Submit(ctx context.Context, input SubmitInput) (*SubmitResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 保存根目录，避免 rebase 后调用方原来的子目录消失。
	root, err := w.client.RepositoryRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Git 工作区失败: %w", err)
	}
	client := NewClient(root)
	busy, err := client.OperationInProgress(ctx)
	if err != nil {
		return nil, err
	}
	if busy {
		return &SubmitResult{CompletedSteps: []string{"check_repository"}}, ErrOperationInProgress
	}
	branch, err := client.CurrentBranch(ctx)
	if err != nil {
		return nil, err
	}
	result := &SubmitResult{Branch: branch, CompletedSteps: []string{"check_repository"}}
	switch {
	case strings.HasPrefix(branch, "hotfix/"):
		result.Type = TaskTypeHotfix
	case strings.HasPrefix(branch, "feat/"):
		result.Type = TaskTypeFeature
	default:
		return result, fmt.Errorf("当前分支 %q 不是功能或修复分支: %w", branch, ErrUnsupportedTaskType)
	}
	if branch == w.config.LocalMainBranch || branch == w.config.LocalDevBranch {
		return result, fmt.Errorf("当前分支 %q 是主干或开发分支: %w", branch, ErrUnsupportedTaskType)
	}
	files, err := client.ConflictedFiles(ctx)
	if err != nil {
		return result, err
	}
	if len(files) > 0 {
		return result, &ConflictError{Operation: "commit", Files: files}
	}
	staged, err := client.HasStagedChanges(ctx)
	if err != nil {
		return result, err
	}
	if result.Type == TaskTypeHotfix || staged || len(input.Files) > 0 {
		if err := w.commitSubmitChanges(ctx, client, input, result); err != nil {
			return result, err
		}
	}
	if result.Type == TaskTypeHotfix {
		return result, nil
	}
	clean, err := client.IsClean(ctx)
	if err != nil {
		return result, err
	}
	if !clean && result.CommitID == "" {
		return result, ErrDirtyWorktree
	}
	if !clean {
		result.StashID, err = client.SaveChanges(ctx)
		if err != nil {
			return result, fmt.Errorf("暂存剩余修改失败: %w", err)
		}
		result.CompletedSteps = append(result.CompletedSteps, "stash_remaining_changes")
	}
	integrated, err := w.integrateFeature(ctx, client)
	if integrated != nil {
		result.IntegratedInto, result.Pushes = integrated.IntegratedInto, integrated.Pushes
		// 两阶段共用同一次仓库检查，其余步骤按实际执行顺序记录。
		result.CompletedSteps = append(result.CompletedSteps, integrated.CompletedSteps[1:]...)
	}
	if result.CommitID != "" {
		// rebase 可能改写本次提交，返回功能分支上的实际提交 ID。
		commit, readErr := client.CommitID(ctx, "refs/heads/"+branch)
		if readErr != nil {
			err = errors.Join(err, fmt.Errorf("读取功能分支提交 ID 失败: %w", readErr))
		} else {
			result.CommitID = commit
		}
	}
	if err != nil {
		return result, err
	}
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	if err := client.SwitchBranch(ctx, result.Branch); err != nil {
		return result, fmt.Errorf("开发分支已推送，但返回功能分支 %q 失败: %w", result.Branch, err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "return_feature_branch")
	if result.StashID != "" {
		if err := client.ApplyStash(ctx, result.StashID); err != nil {
			return result, fmt.Errorf("提交已集成并推送，但恢复剩余修改失败: %w", err)
		}
		result.ChangesRestored = true
		result.CompletedSteps = append(result.CompletedSteps, "restore_remaining_changes")
		if err := client.DropStash(ctx, result.StashID); err != nil {
			return result, fmt.Errorf("剩余修改已恢复，但清理 stash 失败: %w", err)
		}
		result.StashID = ""
	}
	w.logger.InfoContext(ctx, "功能提交已集成并返回功能分支", "branch", result.Branch, "base_branch", w.config.LocalDevBranch)
	return result, nil
}

// integrateFeature 供 Submit 和 feature Finish 共用；成功后停留在本地开发分支。
func (w *LocalFeatureWorkflow) integrateFeature(ctx context.Context, client *Client) (*SubmitResult, error) {
	synced, err := w.Sync(ctx)
	var result *SubmitResult
	if synced != nil {
		result = &SubmitResult{Type: synced.Type, Branch: synced.Branch, CompletedSteps: synced.CompletedSteps}
	}
	if err != nil {
		return result, err
	}
	w.logger.DebugContext(ctx, "开始合入功能分支", "branch", result.Branch, "base_branch", w.config.LocalDevBranch)
	if err := client.SwitchBranch(ctx, w.config.LocalDevBranch); err != nil {
		return result, err
	}
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	if err := client.FastForward(ctx, "refs/heads/"+result.Branch); err != nil {
		return result, fmt.Errorf("合入开发分支失败: %w", err)
	}
	result.IntegratedInto = []string{w.config.LocalDevBranch}
	result.CompletedSteps = append(result.CompletedSteps, "merge_feature_branch")
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	result.Pushes = []PushResult{{Remote: w.config.Remote, Branch: w.config.RemoteDevBranch}}
	if err := client.PushBranch(ctx, w.config.Remote, w.config.LocalDevBranch, w.config.RemoteDevBranch); err != nil {
		return result, fmt.Errorf("推送开发分支失败: %w", err)
	}
	result.Pushes[0].Pushed = true
	result.CompletedSteps = append(result.CompletedSteps, "push")
	return result, nil
}
