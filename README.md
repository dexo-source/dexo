# Dexo

Dexo 是面向团队的开发命令行工具，通过交互菜单和项目配置，固化项目接入、凭据管理与 Git 工作流。

项目目前处于开发阶段，已实现本地功能分支工作流（`local-feature`）及程序版本查询、自更新。项目发布和服务端功能尚未实现。

## 当前能力

- 凭据管理：添加、查询、更新、删除、验证 GitHub / GitLab Token，为当前项目绑定凭据。
- 项目初始化：选择已有 GitHub 仓库并克隆，或创建个人 / 已有组织下的仓库后克隆，生成或读取 `dexo.yaml`。
- 功能开发：从 dev 创建本地功能分支，通过 rebase 同步开发进度，将功能提交集成并推送到 dev。
- 线上修复：从远端 Tag 创建修复分支，在本地提交修复，完成后同步到 main 和 dev。
- 主干提升：将 dev 合入 main，支持快进和普通合并。
- 交互与直接调用：支持 `dexo`、`dexo auth`、`dexo git` 菜单，以及具体子命令。

Git 操作使用系统安装的 Git。网络远端当前使用 HTTPS 和项目绑定的 Token，平台地址固定为 `github.com`、`gitlab.com`。GitLab 已支持认证及 Git 网络操作，仓库查询、创建和 init 接入暂未实现。

## 环境与构建

需要 Go 1.26.3 或更高版本（以 `go.mod` 为准），以及可从 `PATH` 调用的 Git。

在源码根目录执行：

```bash
go mod download
go build -o ./bin/dexo ./cmd/dexo
./bin/dexo --help
```

也可以安装到 Go 的可执行文件目录：

```bash
go install ./cmd/dexo
```

将安装目录加入 `PATH` 后，即可直接使用下文的 `dexo` 命令。安装目录由 `GOBIN` 决定，未设置时默认为 `GOPATH/bin`。

一次构建用于 GitHub Release 的多平台发布包：

```bash
bash scripts/build-release.sh v0.1.0
```

脚本需要 Bash、Go、tar、zip，以及 shasum 或 sha256sum。可从任意目录通过脚本路径调用；不传版本号时使用 `dev`。版本号同时用于发布包命名和程序版本信息。

安装后可通过以下命令核对版本，两种方式输出一致，例如 `dexo v0.1.0-beta.3`。直接使用 `go run` 或普通 `go build` 构建时默认显示 `dexo dev`。

```bash
dexo version
dexo --version
```

通过 GitHub Release 更新已安装的 Dexo：

```bash
dexo update                # 更新到最新稳定版
dexo update --prerelease   # 允许更新到测试版
dexo version              # 检查安装后的版本
```

更新会选择官方仓库 `dexo-source/dexo` 已发布且适用于当前系统、架构的更高版本，下载并校验 `checksums.txt` 后替换当前可执行文件，不自动降级，也不安装 Release 草稿。`--prerelease` 同时允许稳定版和测试版，按版本号选择。开发构建（`dev`）需先手动安装 Release 版本。

更新需要网络连接和安装目录的写入权限。下载或校验失败时不会替换程序，替换失败时尝试回滚；如提示回滚失败，请手动重新安装。程序更新不重建本地数据库，已有凭据和项目配置继续保留，数据库仍在需要它的命令启动时执行版本迁移。

产物位于 `dist/v0.1.0/`，覆盖 macOS（darwin）、Linux、Windows 的 amd64 和 arm64，共六个包。macOS 和 Linux 使用 `.tar.gz`，Windows 使用 `.zip`，每个包包含可执行文件和 README，另生成 `checksums.txt`。全部构建成功后才输出产物，重复构建会覆盖同版本的同名文件。

将六个压缩包和 `checksums.txt` 上传到 GitHub Release 的 Assets 即可。构建关闭 CGO，无需交叉 C 编译器；使用者仍需自行安装 Git。在下载目录可执行 `shasum -a 256 -c checksums.txt` 或 `sha256sum -c checksums.txt` 校验文件。

也可以通过 GitHub Actions 自动准备 Release 草稿。先提交并推送包含 `.github/workflows/release.yml` 的代码，再为需要发布的提交创建并推送版本 Tag：

```bash
# 测试版示例；稳定版改用 v0.1.0
git tag v0.1.0-beta.1
git push origin v0.1.0-beta.1
```

工作流使用 Tag 对应的代码和 `go.mod` 指定的 Go 版本，先运行测试，再调用上述构建脚本，上传六个压缩包和校验文件，自动生成版本说明。`v0.1.0` 为稳定版草稿，`v0.1.0-beta.1`、`v0.1.0-rc.1` 等带预发布后缀的版本为 Pre-release 草稿；不支持 `+` 构建元数据。

在仓库 Actions 页面确认执行成功后，进入 Releases 检查草稿和附件，再手动点击发布。Tag 推送入口重跑时会更新同版本草稿的同名附件并保留版本说明，已经发布的版本会拒绝覆盖。草稿及其附件在上传失败时可能不完整，请确认工作流成功后再发布。

也支持直接在 GitHub 页面创建 Release：选择或创建版本 Tag，确认它指向需要发布的提交；测试版勾选 Pre-release，然后点击 **Publish release**。Actions 中的 **Release** 工作流会测试、构建，并向该 Release 上传六个压缩包和 `checksums.txt`，保留你填写的标题和说明。仅保存草稿不会触发；此方式在构建完成前只会显示源码包，构建成功后再通知用户下载。

发布所用 Tag 对应的提交必须包含上述 Release 事件配置；旧 Tag 不会自动使用后续提交中新增的工作流触发配置。

网页发布入口发现七个构建附件已齐全时会保留原附件；如果仅有部分构建附件，会停止上传，需检查并清理该版本的构建附件后重跑，避免压缩包和校验文件来自不同构建。网页先发布、后上传的方式要求仓库未启用不可变 Release；启用后请使用上述先生成完整草稿、再手动发布的流程。

工作流使用 GitHub 自动提供的 `GITHUB_TOKEN` 和 `contents: write` 权限，无需配置个人 Token，也不读取 Dexo 本地保存的凭据；仓库需启用 GitHub Actions，组织策略需允许该工作流及写权限。

创建提交前，请配置 Git 身份：

```bash
git config --global user.name "Your Name"
git config --global user.email "you@example.com"
```

在被管理项目的目录中运行 Dexo；开发时也可以在源码根目录使用 `go run ./cmd/dexo` 启动。

## 凭据管理

```bash
dexo auth add
dexo auth list
dexo auth status
```

`add` 会交互选择平台、输入凭据名称和 Token，验证账号后保存到本地。

| 命令 | 作用 |
| --- | --- |
| `dexo auth` | 打开凭据管理菜单 |
| `dexo auth add` | 添加并验证凭据 |
| `dexo auth list` | 查看已注册凭据 |
| `dexo auth update` | 验证并更新 Token，验证失败时保留原记录 |
| `dexo auth delete` | 删除本地凭据，不撤销平台上的 Token |
| `dexo auth status` | 使用 Token 验证当前账号 |
| `dexo auth use [name]` | 为当前 Git 项目选择或指定凭据 |

在已有项目中绑定凭据：

```bash
dexo auth use work
```

项目绑定以本机项目根目录为标识，不写入项目配置；更换本地路径后需要重新绑定。网络操作会读取当前绑定的凭据，Token 不写入远端 URL 或 Git 配置。Token 验证通过表示可以获取账号信息，具体操作仍需具有目标仓库的相应权限。

## 初始化项目

### 创建新仓库

在空目录中执行：

```bash
dexo init
```

选择“创建新仓库”，再选择已注册凭据、个人或组织仓库，填写仓库信息。目前组织仓库只支持选择已有组织。

初始化会依次执行：

1. 创建 GitHub 空仓库，克隆到当前目录。
2. 自动绑定本次选择的凭据。
3. 选择工作流并生成 `dexo.yaml`。
4. 将 `dexo.yaml` 作为首次提交推送到 main，并设置上游。
5. 创建并推送 dev，设置上游，最后停留在 dev。

当前目录中的隐藏文件和子目录也计入空目录检查。没有已注册凭据时，需先执行 `dexo auth add`。

### 克隆已有仓库

同样在空目录执行 `dexo init`，选择“克隆已有仓库”，再选择凭据和仓库。

- 克隆后自动绑定所选凭据。
- 已有 `dexo.yaml`：读取配置，创建或复用本地开发分支，关联配置指定的远端开发分支并切换过去。远端分支不存在时提示检查。
- 没有 `dexo.yaml`：交互生成默认配置，保留当前分支，由用户按实际项目情况手动对齐远端、分支和上游关系。

克隆已有仓库不会自动提交或推送生成的配置。

HTTPS Git 网络操作（clone、fetch、push 等）直接继承系统 Git 的配置和网络环境，包括 SSL 后端、CA、代理、自定义 DNS 和证书策略。Dexo 仅为本次子进程覆盖目标仓库的 Token 凭据 helper、额外请求头、交互提示与协议限制，不再清空配置后重建网络白名单。Git 自带的认证跟踪输出在该子进程中禁用，错误由 Dexo 统一脱敏记录。

若 `url.*.insteadOf` 或 `pushInsteadOf` 把所选仓库改写为其他地址，Dexo 会明确提示不兼容，需先调整相应规则再重试；不会自动修改用户 Git 配置。电脑上存在 SSH Key 本身不会影响 HTTPS Token 操作。

### 接入已有本地项目

在已有 Git 仓库的项目目录执行 `dexo init`。有效配置会直接复用；没有配置时生成默认配置；无效配置会报错并保留原文件。

随后根据团队实际情况修改配置，并绑定凭据：

```bash
dexo auth use work
```

确认远端、主干、开发分支及其上游关系正确后，将 `dexo.yaml` 提交到团队共享分支，确保参与工作流的分支使用一致的项目配置。此流程不会自动提交、同步或推送已有项目的业务代码。

`dexo init` 始终使用当前目录，只复用当前目录自身的 Git 仓库，不复用父目录仓库。空目录进入克隆或创建仓库流程，支持嵌套项目；非空且尚未初始化 Git 的目录，需要先自行准备 Git 仓库。

## 项目配置

`dexo.yaml` 应与项目代码一起提交，内容示例：

```yaml
git:
  workflow: local-feature
  remote: origin
  branches:
    main: main
    dev: dev
```

对于主干叫 `prod`、开发分支叫 `dev0` 的项目，修改 `git.branches.main` 和 `git.branches.dev` 即可。凭据及 Token 不放入此文件。

配置优先级为：**显式命令行参数 → 项目根目录的配置文件 → 默认值**。配置文件不存在时使用默认值；格式错误或字段无效时会报错。

Git 命令可通过 `--workflow`、`--remote` 以及对应命令提供的 `--local-main`、`--remote-main`、`--local-dev`、`--remote-dev` 覆盖配置。使用子命令的 `--help` 查看可用参数。

## Git 工作流

```bash
dexo git
```

菜单支持开始、同步、提交、完成和提升到主干，也可直接执行下列命令：

| 命令 | 行为 |
| --- | --- |
| `dexo git start [name]` | 选择功能或修复类型，创建本地分支；可用 `--type feature` 或 `--type hotfix` 跳过类型选择 |
| `dexo git sync` | 同步最新 dev，通过 rebase 更新当前功能分支；暂不支持 hotfix |
| `dexo git submit` | 提交所选修改，再按当前分支类型执行后续流程 |
| `dexo git finish` | 根据 `feat/`、`hotfix/` 前缀执行对应完成流程 |
| `dexo git promote` | 将 dev 整体合入 main 并推送，成功后停留在 main |

### 提交消息

创建本地提交时，`submit` 会依次询问提交类型、Header 描述、Body 和 Footer，生成 [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/) 格式的消息：

```text
fix: 修复登录超时

调整重试逻辑，避免重复请求。

Closes #123
```

- 类型提供 `feat`、`fix`、`docs`、`style`、`refactor`、`perf`、`test`、`build`、`ci`、`chore`、`revert` 等常见选项。功能分支默认选中 `feat`，hotfix 默认选中 `fix`，均可修改。
- Header 描述必填，只需输入简短描述，类型前缀会自动拼接。
- Body 和 Footer 可留空。非空部分之间自动空一行；终端中按 Enter 继续或提交，Ctrl+J 换行，Ctrl+E 打开外部编辑器。
- 使用 `-m` 时，直接提供完整消息，跳过消息表单；可自行包含 scope、破坏性变更标记、正文和 Footer。
- 功能分支没有工作区修改、仅集成已有提交时，不会询问新消息。

### 功能开发

```bash
dexo git start login --type feature

# 开发后提交，可反复执行
dexo git submit -m "feat: add login"

# 工作区干净时，同步团队最新开发进度
dexo git sync

# 最后一次集成，交互选择是否删除本地功能分支
dexo git finish

# 团队确认 dev 的整体内容可以进入主干后执行
dexo git promote
```

- `start` 获取远端 dev，准备本地 dev，从它创建 `feat/login`。
- `submit` 已有暂存内容时使用已有选择；暂存区为空且有修改时，可选择全部或多选文件，再填写提交消息（也可用 `-m` 提供完整消息）。
- 创建本地 commit 后，Submit 同步 dev、rebase 功能提交、快进合入 dev 并推送，然后返回功能分支。未选中的剩余修改会自动 stash，成功后恢复，不清理用户原有的其他 stash。
- 功能分支本身不推送到远端。
- `finish` 只集成已有提交，不自动选择文件或创建 commit。工作区需要干净，成功后停留在 dev，可用 `--delete-branch=false` 明确保留功能分支。
- `promote` 允许快进和普通合并，不强制线性历史，不创建临时分支或 rebase 共享分支。它使用同步后的本地 dev；本地领先远端的提交会保留，并可能进入本次提升范围。

### 线上修复

```bash
dexo git start login-fix --type hotfix

# 修复期间只创建本地提交，可反复执行
dexo git submit -m "fix: repair login"

# 假设 start 使用的起点是 v1.2.0，以实际输出为准
dexo git finish --base-tag v1.2.0
```

- `start` 从远端按 Git 版本排序的最新 Tag 创建 `hotfix/login-fix`。
- hotfix 上的 `submit` 只创建本地提交，不 fetch 或 push，也不修改 main、dev。
- `finish` 使用原始起点 Tag 之后的线性修复提交，先分别 cherry-pick 到本地 main、dev；全部成功后，依次推送 **hotfix → dev → main**。
- 成功后切回 hotfix，保留本地及远端修复分支。Finish 不创建发布 Tag，也不执行部署。
- 未传 `--base-tag` 时会交互询问。必须填写创建修复分支时的原始 Tag，不能使用修复期间新产生的最新 Tag。

### 冲突与失败恢复

Start、Sync、Finish、Promote 要求工作区干净。存在未完成的 Git 操作时，会先停止并要求处理。

发生冲突后，Dexo 会列出冲突文件，保留 Git 现场。可以在编辑器中解决冲突并 `git add`，再按提示执行 `git rebase --continue`、`git cherry-pick --continue` 或 `git merge --continue`；也可使用对应的 `--abort` 放弃当前原生 Git 操作。

推送失败不会撤销已完成的本地集成，hotfix 的多个远端推送也可能部分成功。处理失败原因后，按提示切回对应任务分支再重试；Promote 可重新执行同一命令。

Feature Submit 失败时，剩余修改可能仍保留在 stash 中。Dexo 会输出 stash ID 和恢复提示；如果恢复 stash 本身发生冲突，应处理当前冲突，不要重复应用同一份 stash。

Dexo 不持久化任务执行进度，恢复依据实际 Git 状态和命令输出。本地分支与其对应远端分支分叉时，不自动重写提交或强推，需要先处理分叉。

## 本地数据与日志

本地数据位于 `os.UserConfigDir()` 返回目录下的 `dexo/` 中；macOS 默认是 `~/Library/Application Support/dexo/`。

```text
dexo/
├── dexo.db                 # SQLite 凭据与项目绑定，Token 按当前方案明文保存
└── logs/
    └── YYYY-MM-DD.txt      # 每行一条 JSON 日志，保留最近 30 天
```

数据库初始化时执行内嵌 SQL 版本迁移。项目的 `dexo.yaml` 与这些本地用户数据分开存储。

控制台默认显示操作反馈及 WARN、ERROR 日志，文件默认记录 INFO 及以上。开启调试后，控制台和文件都记录 DEBUG：

```bash
dexo --debug git promote
dexo -d git sync
```

项目内 Git 日志带有 `project_dir` 字段。终端动效目前用于 init、submit、promote；调试模式或输出重定向时使用普通文本。按 Ctrl+C 会显示“操作终止”，关闭资源后以状态码 130 退出。

所有 Git 子进程统一创建和执行，本地命令与 HTTPS 网络命令统一返回包含操作、目录、脱敏 stderr 的错误。CLI 顶层对最终返回的 Git 执行失败统一记录一条 ERROR 日志：`operation` 标识操作，`project_dir` 标识执行目录，`error` 保留进程错误，`git_stderr` 记录诊断；内部条件查询中的正常“未找到”和 Ctrl+C 中断不会单独记录 ERROR。

写入前会隐藏本次 Token 的明文、常见编码形式、URL 用户信息及 Authorization 头；不记录命令参数、stdout 或环境中的凭据，无需开启 `--debug` 即可查看失败诊断。远端读取会核对原始地址与 Git 的有效地址，明确拒绝不兼容的地址重写。每次命令按需读取配置和凭据，不缓存、不记录执行进度；初始化中已完成的提交和推送结果继续保留。

## 目录结构

```text
cmd/
├── dexo/                   # CLI 入口
└── dexo-server/            # 服务端入口预留
internal/
├── client/
│   ├── app/
│   │   ├── auth/           # 凭据及项目绑定业务
│   │   └── git/            # 工作流与系统 Git 操作
│   ├── cli/               # 命令、菜单与终端交互
│   ├── config/            # dexo.yaml 配置
│   ├── database/          # 数据库初始化与内嵌 SQL 迁移
│   ├── logx/              # 控制台日志、按天文件与保留策略
│   ├── model/             # 数据库模型
│   └── platform/          # GitHub、GitLab 平台接口及实现
└── server/                # 服务端功能预留
```

当前使用一个 Go module。需要数据库的业务在模块内维护存储逻辑，数据库版本变化通过追加 SQL 迁移实现。

## 开发验证

```bash
go test ./...
go vet ./...
```

测试使用临时本地 Git 仓库及模拟 HTTP 请求，无需真实平台 Token。运行 Git 测试需要系统 Git，首次下载 Go 依赖需要网络。

新增数据库迁移时，在 `internal/client/database/migrations/` 中追加新的版本文件，保留已经发布的迁移文件及历史版本。
