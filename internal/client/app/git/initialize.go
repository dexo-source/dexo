package git

import (
	"context"
	"errors"
	"fmt"
)

// PrepareDevelopmentBranch 复用克隆得到的远端引用，准备并检出本地开发分支，不推送或同步提交。
func PrepareDevelopmentBranch(ctx context.Context, dir, remote, branch string) error {
	client := NewClient(dir)
	if err := client.CheckBranchName(ctx, branch); err != nil {
		return err
	}
	remoteRef := "refs/remotes/" + remote + "/" + branch
	exists, err := client.RefExists(ctx, remoteRef)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("配置的远端开发分支 %q 不存在，请检查 dexo.yaml 和远端分支后重试", remote+"/"+branch)
	}
	exists, err = client.RefExists(ctx, "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if exists {
		err = client.SwitchBranch(ctx, branch)
	} else {
		err = client.CreateAndSwitchBranch(ctx, branch, remoteRef)
	}
	if err != nil {
		return fmt.Errorf("切换开发分支 %q 失败: %w", branch, err)
	}
	if err := client.SetBranchUpstream(ctx, remote, branch); err != nil {
		return fmt.Errorf("设置开发分支 %q 的上游失败: %w", branch, err)
	}
	return nil
}

// InitializeRepository 只为新建空仓库提交配置、准备主干与开发分支，不接管已有历史。
func InitializeRepository(ctx context.Context, dir string, input InitializeInput) (*InitializeResult, error) {
	client := NewClient(dir)
	result := &InitializeResult{}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	hasCommits, err := client.HasCommits(ctx)
	if err != nil {
		return result, err
	}
	if hasCommits {
		return result, errors.New("仓库已有提交，不能按新建空仓库初始化，已有历史已保留")
	}
	if err := client.CheckIdentity(ctx); err != nil {
		return result, err
	}
	if err := client.SetInitialBranch(ctx, input.MainBranch); err != nil {
		return result, err
	}
	if err := client.CommitFile(ctx, input.ConfigFile, "chore: initialize dexo"); err != nil {
		return result, fmt.Errorf("创建初始化提交失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "commit_config")
	if err := client.PushBranchWithUpstream(ctx, input.Remote, input.MainBranch); err != nil {
		return result, fmt.Errorf("推送主干分支 %q 并设置上游失败: %w", input.MainBranch, err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "push_initial_main")
	if err := client.CreateAndSwitchBranch(ctx, input.DevBranch, "refs/heads/"+input.MainBranch); err != nil {
		return result, fmt.Errorf("创建开发分支失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "create_initial_dev")
	if err := client.PushBranchWithUpstream(ctx, input.Remote, input.DevBranch); err != nil {
		return result, fmt.Errorf("推送开发分支 %q 并设置上游失败: %w", input.DevBranch, err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "push_initial_dev")
	return result, nil
}
