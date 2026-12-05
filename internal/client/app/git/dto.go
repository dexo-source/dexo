package git

// StartInput 表达任务类型和名称，起点分支或 Tag 及完整分支名由工作流决定。
type StartInput struct {
	Type TaskType
	Name string
}

// FinishInput 操作当前任务；hotfix 始终保留分支，清理由发布流程负责。
type FinishInput struct {
	DeleteBranch bool   // 仅对 feature 生效，全部成功后按选择删除本地功能分支。
	BaseTag      string // hotfix 必填：创建修复分支时的原始 Tag，不是发布后的新 Tag。
}

// SubmitInput 描述本地提交；feature 随后将已有提交集成到开发分支。
type SubmitInput struct {
	Message string   // 创建本地 commit 时必填；feature 没有待提交修改时可留空。
	Files   []string // 暂存区为空时使用的文件选择，路径相对于项目根目录。
}

// StartResult 返回创建任务的实际结果。
type StartResult struct {
	Type           TaskType
	Branch         string
	BaseBranch     string
	BaseTag        string // 从 Tag 创建时填写，BaseBranch 留空。
	CompletedSteps []string
}

// SyncResult 返回当前任务的同步结果。
// Changed 表示已完成的同步步骤是否创建或更新了本地开发分支、功能分支的提交。
type SyncResult struct {
	Type           TaskType
	Branch         string
	BaseBranch     string
	Changed        bool
	CompletedSteps []string
}

// SubmitResult 返回提交结果：feature 集成并推送后返回功能分支，hotfix 仅创建本地提交。
// 失败时仍可描述已经完成的步骤。
type SubmitResult struct {
	Type            TaskType
	Branch          string
	CommitID        string // 本次生成的本地提交 ID；仅集成已有提交时留空。
	StashID         string // feature 为剩余修改保留的 stash；成功恢复并清理后留空。
	ChangesRestored bool   // 已将 stash 中的剩余修改恢复到功能分支。
	IntegratedInto  []string
	Pushes          []PushResult
	CompletedSteps  []string
}

// FinishResult 返回任务完成情况；失败时仍可描述已经完成的集成和推送。
type FinishResult struct {
	Type           TaskType
	Branch         string
	IntegratedInto []string // 已完成集成的本地目标分支，允许工作流集成到多个分支。
	Pushes         []PushResult
	BranchDeleted  bool
	NextAction     NextAction
	CompletedSteps []string
}

// PromoteResult 返回开发分支提升到主干的结果；失败时保留已完成的本地集成和推送信息。
type PromoteResult struct {
	SourceBranch   string
	TargetBranch   string
	Integrated     bool // 本地主干已经包含提升结果，不表示已推送。
	Pushes         []PushResult
	CompletedSteps []string
}

// PushResult 描述一个远端分支的推送目标和结果；Pushed 仅在推送成功时为 true。
type PushResult struct {
	Remote string
	Branch string
	Pushed bool
}

// NextAction 表示工作流之后的业务动作，空值表示无需后续操作。
type NextAction string

const NextActionPublish NextAction = "publish"

type CloneInput struct {
	URL      string
	Username string
	Token    string `json:"-"`
}

type InitializeInput struct {
	ConfigFile string
	Remote     string
	MainBranch string
	DevBranch  string
}

type InitializeResult struct {
	CompletedSteps []string
}

// networkCredential 只在本次执行中使用，不写入 Git 配置。
type networkCredential struct {
	Host     string
	Username string
	Token    string `json:"-"`
}
