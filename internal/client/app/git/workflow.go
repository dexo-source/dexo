// Package git 定义 Git 工作流及其业务类型，不处理终端交互。
package git

import "context"

// Workflow 按团队规则编排开发操作，具体实现决定分支和执行步骤。
// 操作失败时可以同时返回部分结果和错误；结果中的 CompletedSteps 记录已完成的步骤标识。
// Context 取消应向上传递；实现不负责打印结果、退出程序或持久化执行进度。
type Workflow interface {
	Describe() WorkflowDescription
	Start(ctx context.Context, input StartInput) (*StartResult, error)
	Sync(ctx context.Context) (*SyncResult, error)
	Submit(ctx context.Context, input SubmitInput) (*SubmitResult, error)
	Finish(ctx context.Context, input FinishInput) (*FinishResult, error)
	Promote(ctx context.Context) (*PromoteResult, error)
}

// TaskType 是可扩展的任务类型，实际支持的类型由工作流描述声明。
type TaskType string

const (
	TaskTypeFeature TaskType = "feature"
	TaskTypeHotfix  TaskType = "hotfix"
	TaskTypeRelease TaskType = "release"
)

// WorkflowOperation 表示工作流提供的开发操作。
type WorkflowOperation string

const (
	OperationStart   WorkflowOperation = "start"
	OperationSync    WorkflowOperation = "sync"
	OperationSubmit  WorkflowOperation = "submit"
	OperationFinish  WorkflowOperation = "finish"
	OperationPromote WorkflowOperation = "promote"
)

// WorkflowDescription 描述工作流的静态能力，不代表当前仓库满足执行条件。
type WorkflowDescription struct {
	ID         string
	Name       string
	TaskTypes  []TaskTypeDescription
	Operations []WorkflowOperation // 项目级操作，不绑定某一种任务分支。
}

// TaskTypeDescription 供 CLI 展示任务类型及其可用操作。
type TaskTypeDescription struct {
	Type              TaskType
	Name              string
	Operations        []WorkflowOperation
	CanDeleteOnFinish bool
}
