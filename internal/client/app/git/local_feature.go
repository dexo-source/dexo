package git

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

var (
	ErrUnsupportedOperation = errors.New("工作流暂不支持此操作")
	ErrUnsupportedTaskType  = errors.New("工作流暂不支持此任务类型")
	ErrDirtyWorktree        = errors.New("工作区有未提交修改，请先提交或暂存")
	ErrOperationInProgress  = errors.New("存在未完成的 Git 操作，请先完成或中止该操作")
	ErrBranchExists         = errors.New("本地分支已存在")
	ErrBranchDiverged       = errors.New("本地目标分支与远端分支已分叉，请先处理分叉")
	ErrBranchNotIntegrated  = errors.New("功能分支包含尚未合入开发分支的提交，不能删除")
	ErrNoStagedChanges      = errors.New("没有已暂存的修改，请先使用 git add 选择需要提交的内容")
)

// LocalFeatureConfig 配置远端与本地主干、开发分支的映射。
type LocalFeatureConfig struct {
	Remote           string
	LocalMainBranch  string
	RemoteMainBranch string
	LocalDevBranch   string
	RemoteDevBranch  string
}

type LocalFeatureWorkflow struct {
	client *Client
	config LocalFeatureConfig
	logger *slog.Logger
}

var _ Workflow = (*LocalFeatureWorkflow)(nil)

func NewLocalFeatureWorkflow(client *Client, config LocalFeatureConfig, logger *slog.Logger) *LocalFeatureWorkflow {
	if config.Remote == "" {
		config.Remote = "origin"
	}
	if config.LocalMainBranch == "" {
		config.LocalMainBranch = "main"
	}
	if config.RemoteMainBranch == "" {
		config.RemoteMainBranch = "main"
	}
	if config.LocalDevBranch == "" {
		config.LocalDevBranch = "dev"
	}
	if config.RemoteDevBranch == "" {
		config.RemoteDevBranch = "dev"
	}
	return &LocalFeatureWorkflow{client: client, config: config, logger: logger.With("workflow", "local-feature")}
}

func (w *LocalFeatureWorkflow) Describe() WorkflowDescription {
	return WorkflowDescription{
		ID: "local-feature", Name: "本地功能分支工作流",
		Operations: []WorkflowOperation{OperationPromote},
		TaskTypes: []TaskTypeDescription{
			{Type: TaskTypeFeature, Name: "功能开发", Operations: []WorkflowOperation{OperationStart, OperationSync, OperationSubmit, OperationFinish}, CanDeleteOnFinish: true},
			{Type: TaskTypeHotfix, Name: "线上修复", Operations: []WorkflowOperation{OperationStart, OperationSubmit, OperationFinish}},
		},
	}
}

func (w *LocalFeatureWorkflow) Start(ctx context.Context, input StartInput) (*StartResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if input.Type == TaskTypeHotfix {
		return w.startHotfix(ctx, input)
	}
	if input.Type != TaskTypeFeature {
		return nil, ErrUnsupportedTaskType
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, errors.New("任务名称不能为空")
	}
	branch := "feat/" + name
	if branch == w.config.LocalDevBranch {
		return nil, errors.New("功能分支不能与开发分支同名")
	}
	root, err := w.client.RepositoryRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Git 工作区失败: %w", err)
	}
	// 后续始终从仓库根目录执行，避免切换分支后原来的子目录消失。
	client := NewClient(root)
	if err := client.CheckBranchName(ctx, branch); err != nil {
		return nil, fmt.Errorf("功能分支名称无效: %w", err)
	}
	if err := client.CheckBranchName(ctx, w.config.LocalDevBranch); err != nil {
		return nil, fmt.Errorf("开发分支名称无效: %w", err)
	}
	result := &StartResult{Type: input.Type, Branch: branch, BaseBranch: w.config.LocalDevBranch,
		CompletedSteps: []string{"check_repository"}}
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
	w.logger.DebugContext(ctx, "开始创建功能分支", "branch", branch, "base_branch", w.config.LocalDevBranch)
	if err := client.FetchBranch(ctx, w.config.Remote, w.config.RemoteDevBranch); err != nil {
		return result, fmt.Errorf("获取远端开发分支失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "fetch")
	remoteRef := "refs/remotes/" + w.config.Remote + "/" + w.config.RemoteDevBranch
	if _, err := w.syncBase(ctx, client, remoteRef); err != nil {
		return result, err
	}
	result.CompletedSteps = append(result.CompletedSteps, "sync_base_branch")
	if err := client.CreateAndSwitchBranch(ctx, branch, "refs/heads/"+w.config.LocalDevBranch); err != nil {
		return result, fmt.Errorf("创建功能分支失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "create_branch")
	w.logger.InfoContext(ctx, "功能分支创建成功", "branch", branch, "base_branch", w.config.LocalDevBranch)
	return result, nil
}

func checkWorktree(ctx context.Context, client *Client) error {
	busy, err := client.OperationInProgress(ctx)
	if err != nil {
		return err
	}
	if busy {
		return ErrOperationInProgress
	}
	clean, err := client.IsClean(ctx)
	if err != nil {
		return err
	}
	if !clean {
		return ErrDirtyWorktree
	}
	return nil
}

// syncBase 返回是否创建或快进了本地开发分支，不重写领先或分叉的本地提交。
func (w *LocalFeatureWorkflow) syncBase(ctx context.Context, client *Client, remoteRef string) (bool, error) {
	return syncBranch(ctx, client, w.config.LocalDevBranch, remoteRef)
}

func syncBranch(ctx context.Context, client *Client, branch, remoteRef string) (bool, error) {
	localRef := "refs/heads/" + branch
	exists, err := client.RefExists(ctx, localRef)
	if err != nil {
		return false, err
	}
	if !exists {
		err := client.CreateAndSwitchBranch(ctx, branch, remoteRef)
		return err == nil, err
	}
	behind, err := client.IsAncestor(ctx, localRef, remoteRef)
	if err != nil {
		return false, err
	}
	ahead, err := client.IsAncestor(ctx, remoteRef, localRef)
	if err != nil {
		return false, err
	}
	if !behind && !ahead {
		return false, ErrBranchDiverged
	}
	if err := client.SwitchBranch(ctx, branch); err != nil {
		return false, err
	}
	if err := client.FastForward(ctx, remoteRef); err != nil {
		return false, err
	}
	return behind && !ahead, nil
}

func (w *LocalFeatureWorkflow) Sync(ctx context.Context) (*SyncResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := w.client.RepositoryRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Git 工作区失败: %w", err)
	}
	client := NewClient(root)
	result := &SyncResult{BaseBranch: w.config.LocalDevBranch,
		CompletedSteps: []string{"check_repository"}}
	if err := checkWorktree(ctx, client); err != nil {
		return result, err
	}
	branch, err := client.CurrentBranch(ctx)
	if err != nil {
		return result, err
	}
	result.Branch = branch
	if !strings.HasPrefix(branch, "feat/") || branch == w.config.LocalDevBranch {
		return result, fmt.Errorf("当前分支 %q 不是功能分支: %w", branch, ErrUnsupportedTaskType)
	}
	result.Type = TaskTypeFeature
	if err := client.CheckBranchName(ctx, w.config.LocalDevBranch); err != nil {
		return result, fmt.Errorf("开发分支名称无效: %w", err)
	}
	featureRef := "refs/heads/" + branch
	before, err := client.CommitID(ctx, featureRef)
	if err != nil {
		return result, err
	}
	localRef := "refs/heads/" + w.config.LocalDevBranch
	result.CompletedSteps = append(result.CompletedSteps, "check_worktree")
	w.logger.DebugContext(ctx, "开始同步功能分支", "branch", branch, "base_branch", w.config.LocalDevBranch)
	if err := client.FetchBranch(ctx, w.config.Remote, w.config.RemoteDevBranch); err != nil {
		return result, fmt.Errorf("获取远端开发分支失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "fetch")
	remoteRef := "refs/remotes/" + w.config.Remote + "/" + w.config.RemoteDevBranch
	changed, err := w.syncBase(ctx, client, remoteRef)
	if err != nil {
		return result, err
	}
	result.Changed = changed
	result.CompletedSteps = append(result.CompletedSteps, "sync_base_branch")
	if err := client.SwitchBranch(ctx, branch); err != nil {
		return result, err
	}
	result.CompletedSteps = append(result.CompletedSteps, "switch_feature_branch")
	if err := client.Rebase(ctx, localRef); err != nil {
		return result, err
	}
	result.CompletedSteps = append(result.CompletedSteps, "rebase")
	after, err := client.CommitID(ctx, featureRef)
	if err != nil {
		return result, err
	}
	result.Changed = result.Changed || before != after
	w.logger.InfoContext(ctx, "功能分支同步成功", "branch", branch, "base_branch", w.config.LocalDevBranch, "changed", result.Changed)
	return result, nil
}

func (w *LocalFeatureWorkflow) Finish(ctx context.Context, input FinishInput) (*FinishResult, error) {
	// 先保存根目录，Sync 切换或整理分支后，调用方原来的子目录可能不再存在。
	root, err := w.client.RepositoryRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 Git 工作区失败: %w", err)
	}
	client := NewClient(root)
	if err := checkWorktree(ctx, client); err != nil {
		return &FinishResult{CompletedSteps: []string{"check_repository"}}, err
	}
	branch, err := client.CurrentBranch(ctx)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(branch, "hotfix/") {
		return w.finishHotfix(ctx, client, branch, input)
	}
	submitted, err := w.integrateFeature(ctx, client)
	var result *FinishResult
	if submitted != nil {
		result = &FinishResult{
			Type: submitted.Type, Branch: submitted.Branch,
			IntegratedInto: submitted.IntegratedInto, Pushes: submitted.Pushes,
			CompletedSteps: submitted.CompletedSteps,
		}
	}
	if err != nil {
		return result, err
	}
	branch = submitted.Branch
	featureRef := "refs/heads/" + branch
	if input.DeleteBranch {
		integrated, err := client.IsAncestor(ctx, featureRef, "refs/heads/"+w.config.LocalDevBranch)
		if err != nil {
			return result, err
		}
		if !integrated {
			return result, ErrBranchNotIntegrated
		}
		if err := client.DeleteBranch(ctx, branch); err != nil {
			return result, fmt.Errorf("删除本地功能分支失败: %w", err)
		}
		result.BranchDeleted = true
		result.CompletedSteps = append(result.CompletedSteps, "delete_feature_branch")
	}
	w.logger.InfoContext(ctx, "功能开发完成", "branch", branch, "base_branch", w.config.LocalDevBranch, "branch_deleted", result.BranchDeleted)
	return result, nil
}
