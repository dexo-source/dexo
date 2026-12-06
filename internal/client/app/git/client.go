package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dexo/internal/client/app/auth"
	"dexo/internal/client/database"
	"dexo/internal/client/model"
)

// Client 执行指定目录中的 Git 操作，不包含工作流规则。
type Client struct {
	dir string
}

var ErrDetachedHEAD = errors.New("当前处于 detached HEAD 状态")

var ErrNoTags = errors.New("远端没有可用于修复的 Tag")

// ConflictError 保留冲突文件及 Git 错误，调用方可以展示现场而不自动回滚。
type ConflictError struct {
	Operation string
	Files     []string
	Err       error
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%s 发生冲突: %s", e.Operation, strings.Join(e.Files, ", "))
}

func (e *ConflictError) Unwrap() error { return e.Err }

// CommandError 统一保留 Git 命令失败的操作、目录与脱敏诊断。
type CommandError struct {
	Operation string
	Dir       string
	Stderr    string
	Err       error
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("执行 git %s 失败: %v", e.Operation, e.Err)
}

func (e *CommandError) Unwrap() error { return e.Err }

func NewClient(dir string) *Client {
	return &Client{dir: dir}
}

// Clone 将 HTTPS 仓库克隆到 Client 的当前空目录，不将凭据写入 URL 或 Git 配置。
func (c *Client) Clone(ctx context.Context, input CloneInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	u, err := url.Parse(input.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") == "" || strings.ContainsAny(input.URL, "\r\n") {
		return fmt.Errorf("克隆地址必须是不含凭据的 HTTPS 仓库地址")
	}
	if strings.TrimSpace(input.Username) == "" || strings.TrimSpace(input.Token) == "" || strings.ContainsAny(input.Username+input.Token, "\r\n\x00") {
		return fmt.Errorf("克隆凭据不能为空或包含无效字符")
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return fmt.Errorf("读取克隆目录失败: %w", err)
	}
	if len(entries) != 0 {
		return fmt.Errorf("克隆目录不为空，请在空目录中重试")
	}
	command, err := c.networkCommand(ctx, u, networkCredential{Username: input.Username, Token: input.Token},
		"clone", "--origin", "origin", "--no-recurse-submodules", "--template=", "--", input.URL, ".")
	if err != nil {
		return err
	}
	_, err = c.execute(ctx, command, networkCredential{Username: input.Username, Token: input.Token})
	return err
}

// httpTransportConfig 仅继承目标 URL 的 HTTPS 传输设置，不加载账号或地址重写配置。
func (c *Client) httpTransportConfig(ctx context.Context, address string) ([]string, error) {
	output, err := c.run(ctx, "config", "--null", "--get-urlmatch", "http", address)
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1) {
		return nil, fmt.Errorf("读取 Git HTTPS 配置失败: %w", err)
	}
	var env []string
	count := 0
	for _, entry := range strings.Split(output, "\x00") {
		key, value, ok := strings.Cut(entry, "\n")
		if !ok {
			continue
		}
		switch key {
		case "http.sslbackend", "http.sslcainfo", "http.sslcapath", "http.sslversion", "http.sslcipherlist",
			"http.schannelcheckrevoke", "http.schannelusesslcainfo", "http.proxy", "http.proxyauthmethod":
			env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", count, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", count, value))
			count++
		}
	}
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(count))
	for _, key := range []string{"GIT_SSL_CAINFO", "GIT_SSL_CAPATH", "GIT_SSL_VERSION", "GIT_SSL_CIPHER_LIST"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env, nil
}

func redactGitDiagnostics(details, username, token string) string {
	var secrets []string
	if token != "" {
		secrets = []string{
			token, url.QueryEscape(token), url.PathEscape(token),
			base64.StdEncoding.EncodeToString([]byte(username + ":" + token)),
		}
	}
	// 先替换较长编码形式，防止明文 Token 是编码字符串的一部分。
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, secret := range secrets {
		if secret != "" {
			details = strings.ReplaceAll(details, secret, "[REDACTED]")
		}
	}
	// 同时隐藏 URL 中的用户信息及完整 Authorization 头。
	details = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\s/]+@`).ReplaceAllString(details, "${1}[REDACTED]@")
	details = regexp.MustCompile(`(?im)(authorization[\t ]*:[\t ]*)[^\r\n]*`).ReplaceAllString(details, "${1}[REDACTED]")
	return strings.TrimSpace(details)
}

func (c *Client) RepositoryRoot(ctx context.Context) (string, error) {
	output, err := c.run(ctx, "rev-parse", "--show-toplevel")
	return strings.TrimSuffix(output, "\n"), err
}

func (c *Client) CurrentBranch(ctx context.Context) (string, error) {
	output, err := c.run(ctx, "symbolic-ref", "--quiet", "HEAD")
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return "", ErrDetachedHEAD
	}
	return strings.TrimPrefix(strings.TrimSuffix(output, "\n"), "refs/heads/"), err
}

func (c *Client) CommitID(ctx context.Context, ref string) (string, error) {
	output, err := c.run(ctx, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(output), err
}

func (c *Client) CheckBranchName(ctx context.Context, name string) error {
	if name == "HEAD" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("分支名称无效: %q", name)
	}
	_, err := c.run(ctx, "check-ref-format", "refs/heads/"+name)
	return err
}

func (c *Client) CheckIdentity(ctx context.Context) error {
	for _, identity := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		if _, err := c.run(ctx, "-c", "user.useConfigOnly=true", "var", identity); err != nil {
			return fmt.Errorf("请先配置 Git 提交身份 user.name 和 user.email: %w", err)
		}
	}
	return nil
}

func (c *Client) HasCommits(ctx context.Context) (bool, error) {
	output, err := c.run(ctx, "rev-list", "--all", "--max-count=1")
	return output != "", err
}

// SetInitialBranch 仅供尚无提交的仓库设置首次提交所在分支。
func (c *Client) SetInitialBranch(ctx context.Context, branch string) error {
	if err := c.CheckBranchName(ctx, branch); err != nil {
		return err
	}
	_, err := c.run(ctx, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	return err
}

// CommitFile 仅提交指定文件，不将其他已暂存或未跟踪的文件混入提交。
func (c *Client) CommitFile(ctx context.Context, file, message string) error {
	if _, err := c.run(ctx, "add", "--", file); err != nil {
		return err
	}
	_, err := c.run(ctx, "commit", "--only", "--message", message, "--", file)
	return err
}

func (c *Client) HasStagedChanges(ctx context.Context) (bool, error) {
	output, err := c.run(ctx, "diff", "--cached", "--name-only", "-z", "--")
	return output != "", err
}

// UnstagedFiles 列出可选择暂存的修改、删除和未跟踪文件，遵守 Git 忽略规则。
func (c *Client) UnstagedFiles(ctx context.Context) ([]string, error) {
	output, err := c.run(ctx, "ls-files", "--modified", "--deleted", "--others", "--exclude-standard", "--full-name", "-z")
	if err != nil {
		return nil, err
	}
	files := []string{}
	seen := make(map[string]bool)
	for _, file := range strings.Split(output, "\x00") {
		if file == "" || seen[file] {
			continue
		}
		seen[file] = true
		files = append(files, file)
	}
	slices.Sort(files)
	return files, nil
}

// StageFiles 仅暂存明确选中的文件，文件名中的通配符不作为 pathspec 表达式展开。
func (c *Client) StageFiles(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return errors.New("请选择至少一个文件")
	}
	args := []string{"add", "--"}
	for _, file := range files {
		args = append(args, ":(literal)"+file)
	}
	_, err := c.run(ctx, args...)
	return err
}

// Commit 只提交暂存区内容，不自动收集未暂存或未跟踪的修改。
func (c *Client) Commit(ctx context.Context, message string) error {
	_, err := c.run(ctx, "commit", "--message", message)
	return err
}

// SaveChanges 将剩余修改及未跟踪文件暂存到 Git stash，返回新建 stash 的提交 ID。
func (c *Client) SaveChanges(ctx context.Context) (string, error) {
	before := ""
	exists, err := c.RefExists(ctx, "refs/stash")
	if err != nil {
		return "", err
	}
	if exists {
		before, err = c.CommitID(ctx, "refs/stash")
		if err != nil {
			return "", err
		}
	}
	if _, err := c.run(ctx, "stash", "push", "--include-untracked", "--message", "dexo submit: remaining changes"); err != nil {
		return "", err
	}
	stash, err := c.CommitID(ctx, "refs/stash")
	if err != nil {
		return "", err
	}
	if stash == before {
		return "", errors.New("未能暂存剩余修改，请检查子模块或嵌套仓库")
	}
	return stash, nil
}

func (c *Client) ApplyStash(ctx context.Context, stash string) error {
	_, err := c.run(ctx, "stash", "apply", "--index", stash)
	if err == nil || ctx.Err() != nil {
		return err
	}
	files, readErr := c.ConflictedFiles(ctx)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if len(files) > 0 {
		return &ConflictError{Operation: "stash apply", Files: files, Err: err}
	}
	return err
}

// DropStash 按提交 ID 查找本次 stash，不假定它仍在栈顶，也不删除其他 stash。
func (c *Client) DropStash(ctx context.Context, stash string) error {
	output, err := c.run(ctx, "stash", "list", "--format=%H")
	if err != nil {
		return err
	}
	for i, commit := range strings.Fields(output) {
		if commit == stash {
			_, err := c.run(ctx, "stash", "drop", "stash@{"+strconv.Itoa(i)+"}")
			return err
		}
	}
	return nil
}

func (c *Client) IsClean(ctx context.Context) (bool, error) {
	output, err := c.run(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none")
	return output == "", err
}

// OperationInProgress 检查 Git 自己保存的操作状态，兼容独立工作区的 gitdir。
func (c *Client) OperationInProgress(ctx context.Context) (bool, error) {
	output, err := c.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false, err
	}
	gitDir := strings.TrimSuffix(output, "\n")
	for _, name := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "BISECT_LOG"} {
		if _, err := os.Stat(filepath.Join(gitDir, name)); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("读取 Git 操作状态失败: %w", err)
		}
	}
	return false, nil
}

func (c *Client) RefExists(ctx context.Context, ref string) (bool, error) {
	return c.predicate(ctx, "show-ref", "--verify", "--quiet", ref)
}

func (c *Client) IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	return c.predicate(ctx, "merge-base", "--is-ancestor", ancestor, descendant)
}

// FetchBranch 只获取指定开发分支，不推送代码，也不更改本地开发分支。
func (c *Client) FetchBranch(ctx context.Context, remote, branch string) error {
	refspec := "refs/heads/" + branch + ":refs/remotes/" + remote + "/" + branch
	_, err := c.runNetwork(ctx, remote, false, "fetch", "--no-tags", "--recurse-submodules=no", "--", remote, refspec)
	return err
}

// LatestRemoteTag 按 Git 版本号倒序选择远端 Tag，不使用本地未发布的 Tag。
func (c *Client) LatestRemoteTag(ctx context.Context, remote string) (string, error) {
	output, err := c.runNetwork(ctx, remote, false, "ls-remote", "--tags", "--refs", "--sort=-version:refname", "--", remote)
	if err != nil {
		return "", err
	}
	if output == "" {
		return "", ErrNoTags
	}
	line, _, _ := strings.Cut(output, "\n")
	_, ref, ok := strings.Cut(line, "\t")
	if !ok || !strings.HasPrefix(ref, "refs/tags/") {
		return "", errors.New("远端 Tag 信息格式无效")
	}
	return strings.TrimPrefix(ref, "refs/tags/"), nil
}

// FetchTag 只获取选中的 Tag；同名本地 Tag 不一致时交给 Git 拒绝，不强制覆盖。
func (c *Client) FetchTag(ctx context.Context, remote, tag string) error {
	ref := "refs/tags/" + tag
	_, err := c.runNetwork(ctx, remote, false, "fetch", "--no-tags", "--recurse-submodules=no", "--", remote, ref+":"+ref)
	return err
}

func (c *Client) SwitchBranch(ctx context.Context, branch string) error {
	_, err := c.run(ctx, "switch", "--no-guess", "--no-overwrite-ignore", "--", branch)
	return err
}

// CreateAndSwitchBranch 显式关闭上游跟踪，不依赖用户的自动跟踪配置。
func (c *Client) CreateAndSwitchBranch(ctx context.Context, branch, startPoint string) error {
	_, err := c.run(ctx, "switch", "--no-track", "--no-overwrite-ignore", "--create", branch, startPoint)
	return err
}

func (c *Client) FastForward(ctx context.Context, ref string) error {
	_, err := c.run(ctx, "merge", "--ff-only", "--no-edit", "--no-autostash", "--no-overwrite-ignore", "--", ref)
	return err
}

// Merge 能快进时快进，分叉时生成普通合并提交，冲突时保留 Git merge 现场。
func (c *Client) Merge(ctx context.Context, ref string) error {
	_, err := c.run(ctx, "merge", "--ff", "--commit", "--no-squash", "--no-edit", "--no-autostash", "--no-overwrite-ignore", "--", ref)
	if err == nil || ctx.Err() != nil {
		return err
	}
	files, readErr := c.ConflictedFiles(ctx)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if len(files) > 0 {
		return &ConflictError{Operation: "merge", Files: files, Err: err}
	}
	return err
}

// PushBranch 只推送显式指定的分支，不强制推送、不跟随标签或镜像配置。
func (c *Client) PushBranch(ctx context.Context, remote, localBranch, remoteBranch string) error {
	refspec := "refs/heads/" + localBranch + ":refs/heads/" + remoteBranch
	return c.pushRef(ctx, remote, refspec)
}

func (c *Client) pushRef(ctx context.Context, remote, refspec string) error {
	_, err := c.runNetwork(ctx, remote, true, "-c", "remote."+remote+".mirror=false", "push", "--no-force", "--no-mirror", "--no-follow-tags", "--recurse-submodules=no", "--", remote, refspec)
	return err
}

func (c *Client) PushBranchWithUpstream(ctx context.Context, remote, branch string) error {
	commit, err := c.CommitID(ctx, "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if err := c.pushRef(ctx, remote, commit+":refs/heads/"+branch); err != nil {
		return err
	}
	// 通过实际 URL 推送后，显式记录原远端名称对应的跟踪引用和上游。
	if _, err := c.run(ctx, "update-ref", "refs/remotes/"+remote+"/"+branch, commit); err != nil {
		return fmt.Errorf("分支已推送，但记录远端跟踪引用失败: %w", err)
	}
	if err := c.SetBranchUpstream(ctx, remote, branch); err != nil {
		return fmt.Errorf("分支已推送，但设置上游失败: %w", err)
	}
	return nil
}

func (c *Client) SetBranchUpstream(ctx context.Context, remote, branch string) error {
	_, err := c.run(ctx, "branch", "--set-upstream-to="+remote+"/"+branch, "--", branch)
	return err
}

func (c *Client) DeleteBranch(ctx context.Context, branch string) error {
	_, err := c.run(ctx, "branch", "--delete", "--", branch)
	return err
}

func (c *Client) Rebase(ctx context.Context, ref string) error {
	_, err := c.run(ctx, "rebase", "--no-autostash", "--no-update-refs", "--no-rebase-merges", "--no-fork-point", ref)
	if err == nil || ctx.Err() != nil {
		return err
	}
	files, readErr := c.ConflictedFiles(ctx)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if len(files) > 0 {
		return &ConflictError{Operation: "rebase", Files: files, Err: err}
	}
	return err
}

func (c *Client) ConflictedFiles(ctx context.Context) ([]string, error) {
	output, err := c.run(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil || output == "" {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(output, "\x00"), "\x00"), nil
}

func (c *Client) predicate(ctx context.Context, args ...string) (bool, error) {
	_, err := c.run(ctx, args...)
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func (c *Client) run(ctx context.Context, args ...string) (string, error) {
	return c.execute(ctx, c.command(ctx, args...), networkCredential{})
}

func (c *Client) command(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "git", args...)
	command.Dir = c.dir
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return command
}

// execute 是所有 Git 子进程的执行入口；不记录参数、stdout 或环境中的凭据。
func (c *Client) execute(ctx context.Context, command *exec.Cmd, credential networkCredential) (string, error) {
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		details := redactGitDiagnostics(stderr.String(), credential.Username, credential.Token)
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitErr.Stderr = []byte(details)
		}
		args := command.Args[1:]
		index := 0
		for index+2 < len(args) && args[index] == "-c" {
			index += 2
		}
		dir := c.dir
		if absolute, pathErr := filepath.Abs(dir); pathErr == nil {
			dir = absolute
		}
		return "", &CommandError{Operation: args[index], Dir: dir, Stderr: details, Err: err}
	}
	return string(output), nil
}

func (c *Client) CheckTagName(ctx context.Context, tag string) error {
	_, err := c.run(ctx, "check-ref-format", "refs/tags/"+tag)
	return err
}

// LinearCommits 按先后顺序返回起点之后的提交，拒绝需要指定主线的合并提交。
func (c *Client) LinearCommits(ctx context.Context, base, tip string) ([]string, error) {
	merges, err := c.run(ctx, "rev-list", "--min-parents=2", base+".."+tip, "--")
	if err != nil {
		return nil, err
	}
	if merges != "" {
		return nil, errors.New("修复范围包含合并提交，请先整理为线性提交")
	}
	output, err := c.run(ctx, "rev-list", "--reverse", "--topo-order", base+".."+tip, "--")
	return strings.Fields(output), err
}

// UnappliedCommits 保持输入顺序，排除目标分支已有的提交及等价补丁。
func (c *Client) UnappliedCommits(ctx context.Context, base, tip, target string, commits []string) ([]string, error) {
	output, err := c.run(ctx, "cherry", target, tip, base)
	if err != nil {
		return nil, err
	}
	missing := make(map[string]bool)
	for line := range strings.SplitSeq(output, "\n") {
		if commit, ok := strings.CutPrefix(line, "+ "); ok {
			missing[commit] = true
		}
	}
	var result []string
	for _, commit := range commits {
		if missing[commit] {
			result = append(result, commit)
		}
	}
	return result, nil
}

func (c *Client) CherryPick(ctx context.Context, commits []string) error {
	if len(commits) == 0 {
		return nil
	}
	_, err := c.run(ctx, append([]string{"cherry-pick", "--no-edit", "--"}, commits...)...)
	if err == nil || ctx.Err() != nil {
		return err
	}
	files, readErr := c.ConflictedFiles(ctx)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if len(files) > 0 {
		return &ConflictError{Operation: "cherry-pick", Files: files, Err: err}
	}
	return err
}

// credentialHelper 仅响应指定 HTTPS 仓库的 get，不保存或删除系统凭据。
// 脚本本身不含 Token，秘密通过本次 Git 子进程的环境提供。
const credentialHelper = `!f() {
	[ "$1" = get ] || return 0
	while IFS='=' read -r key value; do
		case "$key" in
			protocol) protocol=$value ;;
			host) host=$value ;;
			path) path=$value ;;
		esac
	done
	[ "$protocol" = https ] && [ "$host" = "$DEXO_GIT_HOST" ] && [ "$path" = "$DEXO_GIT_PATH" ] || return 0
	printf '%s\n' "username=$DEXO_GIT_USERNAME" "password=$DEXO_GIT_TOKEN"
}; f`

func (c *Client) remoteAddresses(ctx context.Context, remote string, push bool) ([]string, error) {
	// 读取原始地址，避免在认证隔离之前被 insteadOf / pushInsteadOf 改写。
	pattern := `^remote\.` + regexp.QuoteMeta(remote) + `\.(url|pushurl)$`
	output, err := c.run(ctx, "config", "--null", "--get-regexp", pattern)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, errors.New("远端未配置仓库地址")
		}
		return nil, err
	}
	var urls, pushURLs []string
	for _, entry := range strings.Split(output, "\x00") {
		key, value, ok := strings.Cut(entry, "\n")
		if !ok {
			continue
		}
		if strings.HasSuffix(key, ".pushurl") {
			pushURLs = append(pushURLs, value)
		} else {
			urls = append(urls, value)
		}
	}
	if push && len(pushURLs) > 0 {
		urls = pushURLs
	}
	if len(urls) == 0 || slices.Contains(urls, "") {
		return nil, errors.New("远端未配置仓库地址")
	}
	if !push {
		urls = urls[:1]
	}
	return urls, nil
}

// networkURL 的 nil 返回值表示本地路径，不使用或传递平台 Token。
func networkURL(address string) (*url.URL, error) {
	if strings.ContainsAny(address, "\r\n\x00") {
		return nil, errors.New("远端仓库地址包含无效字符")
	}
	if filepath.IsAbs(address) {
		return nil, nil
	}
	u, err := url.Parse(address)
	if err == nil && (u.Scheme == "file" || (u.Scheme == "" && !strings.Contains(address, ":"))) {
		return nil, nil
	}
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") == "" || strings.ContainsAny(u.Path, "\r\n\x00") {
		return nil, errors.New("项目 Token 认证需要不含凭据的 HTTPS 仓库地址，请检查远端配置（不支持 SSH 或 HTTP 地址）")
	}
	return u, nil
}

func (c *Client) runNetwork(ctx context.Context, remote string, push bool, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	addresses, err := c.remoteAddresses(ctx, remote, push)
	if err != nil {
		return "", err
	}
	var output strings.Builder
	for _, address := range addresses {
		commandArgs := append([]string(nil), args...)
		for i, arg := range commandArgs {
			if arg == "--" && i+1 < len(commandArgs) {
				commandArgs[i+1] = address
				break
			}
		}
		u, err := networkURL(address)
		if err != nil {
			return "", err
		}
		if u == nil {
			localArgs := append([]string{"-c", "protocol.allow=never", "-c", "protocol.file.allow=always"}, commandArgs...)
			part, err := c.run(ctx, localArgs...)
			if err != nil {
				return "", err
			}
			output.WriteString(part)
			continue
		}
		stored, err := c.projectCredential(ctx)
		if err != nil {
			return "", err
		}
		credential := networkCredential{Username: stored.Username, Token: stored.Token}
		switch stored.Platform {
		case model.PlatformGitHub:
			credential.Host = "github.com"
		case model.PlatformGitLab:
			credential.Host = "gitlab.com"
		default:
			return "", errors.New("项目凭据的平台不受支持，请执行 dexo auth use 重新绑定")
		}
		command, err := c.networkCommand(ctx, u, credential, commandArgs...)
		if err != nil {
			return "", err
		}
		part, err := c.execute(ctx, command, credential)
		if err != nil {
			return "", err
		}
		output.WriteString(part)
	}
	return output.String(), nil
}

// networkCommand 让 clone、fetch、push 等 HTTPS 操作使用同一套传输配置。
func (c *Client) networkCommand(ctx context.Context, u *url.URL, credential networkCredential, args ...string) (*exec.Cmd, error) {
	transportEnv, err := c.httpTransportConfig(ctx, u.String())
	if err != nil {
		return nil, err
	}
	command := c.authenticatedCommand(ctx, u, credential, args...)
	command.Env = append(command.Env, transportEnv...)
	return command, nil
}

func (c *Client) projectCredential(ctx context.Context) (_ *model.Credential, err error) {
	projectDir, err := c.RepositoryRoot(ctx)
	if err != nil {
		return nil, err
	}
	projectDir, err = filepath.EvalSymlinks(projectDir)
	if err != nil {
		return nil, fmt.Errorf("解析项目根目录失败: %w", err)
	}
	db, err := database.Init()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, database.Close(db)) }()
	return auth.NewStorage(db).GetProjectCredential(ctx, projectDir)
}

func (c *Client) authenticatedCommand(ctx context.Context, u *url.URL, credential networkCredential, args ...string) *exec.Cmd {
	options := []string{
		"-c", "credential.helper=", "-c", "credential.helper=" + credentialHelper,
		"-c", "credential.useHttpPath=true", "-c", "http.followRedirects=false",
		"-c", "http.extraHeader=", "-c", "http." + u.String() + ".extraHeader=",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
	}
	command := c.command(ctx, append(options, args...)...)
	command.Env = nil
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") && !strings.HasPrefix(entry, "DEXO_GIT_") {
			command.Env = append(command.Env, entry)
		}
	}
	host := credential.Host
	if host == "" {
		host = u.Host
	}
	// 用凭据所属平台限定 helper 的目标，不向其他主机提供 Token。
	if strings.EqualFold(u.Hostname(), host) && (u.Port() == "" || u.Port() == "443") {
		host = u.Host
	}
	command.Env = append(command.Env,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=",
		"DEXO_GIT_HOST="+host, "DEXO_GIT_PATH="+strings.TrimPrefix(u.Path, "/"),
		"DEXO_GIT_USERNAME="+credential.Username, "DEXO_GIT_TOKEN="+credential.Token)
	return command
}
