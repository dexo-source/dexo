package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func (w *LocalFeatureWorkflow) finishHotfix(ctx context.Context, client *Client, branch string, input FinishInput) (*FinishResult, error) {
	result := &FinishResult{Type: TaskTypeHotfix, Branch: branch, CompletedSteps: []string{"check_repository", "check_worktree"}}
	baseTag := strings.TrimSpace(input.BaseTag)
	if baseTag == "" {
		return result, errors.New("完成修复需要指定创建分支时的 BaseTag")
	}
	if err := client.CheckTagName(ctx, baseTag); err != nil {
		return result, fmt.Errorf("起点 Tag 名称无效: %w", err)
	}
	type targetBranch struct {
		local  string
		remote string
	}
	targets := []targetBranch{
		{local: w.config.LocalMainBranch, remote: w.config.RemoteMainBranch},
		{local: w.config.LocalDevBranch, remote: w.config.RemoteDevBranch},
	}
	if targets[0].local == targets[1].local || targets[0].remote == targets[1].remote {
		return result, errors.New("主干与开发分支不能相同")
	}
	for _, target := range targets {
		if target.local == branch || target.remote == branch {
			return result, errors.New("修复分支不能与目标分支同名")
		}
		for _, name := range []string{target.local, target.remote} {
			if err := client.CheckBranchName(ctx, name); err != nil {
				return result, fmt.Errorf("目标分支名称无效: %w", err)
			}
		}
	}
	if err := client.FetchTag(ctx, w.config.Remote, baseTag); err != nil {
		return result, fmt.Errorf("获取起点 Tag 失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "fetch_base_tag")
	base, err := client.CommitID(ctx, "refs/tags/"+baseTag)
	if err != nil {
		return result, err
	}
	sourceRef := "refs/heads/" + branch
	tip, err := client.CommitID(ctx, sourceRef)
	if err != nil {
		return result, err
	}
	ancestor, err := client.IsAncestor(ctx, base, tip)
	if err != nil {
		return result, err
	}
	if !ancestor {
		return result, errors.New("起点 Tag 不在当前修复分支的历史中")
	}
	commits, err := client.LinearCommits(ctx, base, tip)
	if err != nil {
		return result, err
	}
	if len(commits) == 0 {
		return result, errors.New("修复分支没有需要同步的提交")
	}
	result.CompletedSteps = append(result.CompletedSteps, "check_hotfix_commits")
	w.logger.DebugContext(ctx, "开始同步修复提交", "branch", branch, "base_tag", baseTag, "commits", len(commits))
	// 先确认两个远端目标都可获取，避免因配置缺失只完成一侧同步。
	for _, target := range targets {
		if err := client.FetchBranch(ctx, w.config.Remote, target.remote); err != nil {
			return result, fmt.Errorf("获取远端分支 %q 失败: %w", target.remote, err)
		}
		result.CompletedSteps = append(result.CompletedSteps, "fetch_"+target.local)
	}
	// 先完成 main、dev 的本地集成，任一冲突或分叉都不推送任何分支。
	for _, target := range targets {
		if err := checkWorktree(ctx, client); err != nil {
			return result, err
		}
		remoteRef := "refs/remotes/" + w.config.Remote + "/" + target.remote
		if _, err := syncBranch(ctx, client, target.local, remoteRef); err != nil {
			return result, fmt.Errorf("同步本地分支 %q 失败: %w", target.local, err)
		}
		result.CompletedSteps = append(result.CompletedSteps, "sync_"+target.local)
		localRef := "refs/heads/" + target.local
		pending, err := client.UnappliedCommits(ctx, base, tip, localRef, commits)
		if err != nil {
			return result, err
		}
		if err := client.CherryPick(ctx, pending); err != nil {
			return result, fmt.Errorf("将修复同步到 %q 失败: %w", target.local, err)
		}
		result.IntegratedInto = append(result.IntegratedInto, target.local)
		result.CompletedSteps = append(result.CompletedSteps, "cherry_pick_"+target.local)
		w.logger.InfoContext(ctx, "修复已集成到本地分支", "branch", branch, "target", target.local)
	}
	// 主干最后推送；失败时保留本地集成及已完成的远端更新，不强推或回滚。
	pushTargets := []targetBranch{{local: branch, remote: branch}, targets[1], targets[0]}
	for _, target := range pushTargets {
		if err := checkWorktree(ctx, client); err != nil {
			return result, err
		}
		result.Pushes = append(result.Pushes, PushResult{Remote: w.config.Remote, Branch: target.remote})
		if err := client.PushBranch(ctx, w.config.Remote, target.local, target.remote); err != nil {
			return result, fmt.Errorf("推送分支 %q 失败: %w", target.remote, err)
		}
		result.Pushes[len(result.Pushes)-1].Pushed = true
		step := "push_" + target.local
		if target.local == branch {
			step = "push_hotfix_branch"
		}
		result.CompletedSteps = append(result.CompletedSteps, step)
		w.logger.InfoContext(ctx, "修复分支推送成功", "branch", branch, "target", target.local, "remote_branch", target.remote)
	}
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	if err := client.SwitchBranch(ctx, branch); err != nil {
		return result, fmt.Errorf("分支已推送，但返回修复分支 %q 失败: %w", branch, err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "return_hotfix_branch")
	w.logger.InfoContext(ctx, "修复同步完成", "branch", branch)
	return result, nil
}
