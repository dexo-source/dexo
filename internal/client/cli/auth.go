package cli

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"dexo/internal/client/app/auth"
	gitapp "dexo/internal/client/app/git"
	"dexo/internal/client/database"
	"dexo/internal/client/model"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
)

// NewAuthCommand 创建认证命令分组。
func NewAuthCommand(logger *slog.Logger) *cobra.Command {
	command := &cobra.Command{
		Use:   "auth",
		Short: "管理平台凭据",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAuth(cmd, logger)
		},
	}
	command.AddCommand(
		NewAddCommand(logger),
		NewListCommand(logger),
		NewDeleteCommand(logger),
		NewUpdateCommand(logger),
		NewStatusCommand(logger),
		NewUseCommand(logger),
	)
	return command
}

func runAuth(cmd *cobra.Command, logger *slog.Logger) error {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	var action string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("选择凭据操作").Options(
			huh.NewOption("添加凭据", "add"),
			huh.NewOption("查看凭据列表", "list"),
			huh.NewOption("更新凭据", "update"),
			huh.NewOption("删除凭据", "delete"),
			huh.NewOption("验证凭据状态", "status"),
			huh.NewOption("绑定当前项目凭据", "use"),
		).Value(&action),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return fmt.Errorf("选择凭据操作中断: %w", err)
	}
	switch action {
	case "add":
		return runAdd(cmd, logger)
	case "list":
		return runList(cmd, logger)
	case "update":
		return runUpdate(cmd, logger)
	case "delete":
		return runDelete(cmd, logger)
	case "status":
		return runStatus(cmd, logger)
	case "use":
		return runUse(cmd, nil, logger)
	default:
		return errors.New("未选择有效的凭据操作")
	}
}

// NewUseCommand 将当前项目绑定到一个本地凭据。
func NewUseCommand(logger *slog.Logger) *cobra.Command {
	return &cobra.Command{
		Use:   "use [name]",
		Short: "绑定当前项目使用的平台凭据",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUse(cmd, args, logger)
		},
	}
}

func runUse(cmd *cobra.Command, args []string, logger *slog.Logger) (err error) {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	projectDir, err := gitapp.NewClient(".").RepositoryRoot(cmd.Context())
	if err != nil {
		return fmt.Errorf("请在 Git 项目目录中执行 dexo auth use: %w", err)
	}
	projectDir, err = filepath.EvalSymlinks(projectDir)
	if err != nil {
		return fmt.Errorf("解析项目根目录失败: %w", err)
	}
	db, err := database.Init()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.Close(db)) }()
	manager := auth.NewManager(auth.NewStorage(db), logger)
	var name string
	if len(args) > 0 {
		name = strings.TrimSpace(args[0])
	} else {
		credentials, err := manager.List(cmd.Context())
		if err != nil {
			return err
		}
		name, err = promptUseCredential(cmd, credentials)
		if err != nil {
			return err
		}
	}
	if err := manager.Use(cmd.Context(), auth.UseDTO{ProjectDir: projectDir, CredentialName: name}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "项目 %q 已绑定凭据 %q。\n", projectDir, name)
	return err
}

func promptUseCredential(cmd *cobra.Command, credentials []model.Credential) (string, error) {
	if err := cmd.Context().Err(); err != nil {
		return "", err
	}
	if len(credentials) == 0 {
		return "", errors.New("暂无凭据，请先执行 dexo auth add 添加")
	}
	options := make([]huh.Option[string], 0, len(credentials))
	for _, credential := range credentials {
		options = append(options, huh.NewOption(fmt.Sprintf("%s（%s / %s）", credential.Name, credential.Platform, credential.Username), credential.Name))
	}
	var name string
	form := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().Title("选择当前项目使用的凭据").Options(options...).Value(&name))).
		WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return "", fmt.Errorf("选择项目凭据中断: %w", err)
	}
	return name, cmd.Context().Err()
}

// NewAddCommand 创建凭据添加命令并绑定 Logger。
func NewAddCommand(logger *slog.Logger) *cobra.Command {
	return &cobra.Command{
		Use:   "add",
		Short: "验证并添加平台凭据",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAdd(cmd, logger)
		},
	}
}

func runAdd(cmd *cobra.Command, logger *slog.Logger) (err error) {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	input, err := promptCredential(cmd)
	if err != nil {
		return fmt.Errorf("输入凭据失败: %w", err)
	}
	db, err := database.Init()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.Close(db)) }()
	manager := auth.NewManager(auth.NewStorage(db), logger)
	credential, err := manager.Register(cmd.Context(), input)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "凭据 %q 添加成功（%s / %s）\n", credential.Name, credential.Platform, credential.Username)
	return err
}

// NewListCommand 创建本地凭据列表命令，不请求平台 API。
func NewListCommand(logger *slog.Logger) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "查看本地凭据列表",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(cmd, logger)
		},
	}
}

func runList(cmd *cobra.Command, logger *slog.Logger) (err error) {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	db, err := database.Init()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.Close(db)) }()
	manager := auth.NewManager(auth.NewStorage(db), logger)
	credentials, err := manager.List(cmd.Context())
	if err != nil {
		return err
	}
	if len(credentials) == 0 {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "暂无凭据，请先运行 dexo auth add 添加。")
		return err
	}
	writer := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(writer, "NAME\tPLATFORM\tUSERNAME"); err != nil {
		return err
	}
	for _, credential := range credentials {
		if _, err := fmt.Fprintf(writer, "%s\t%s\t%s\n", credential.Name, credential.Platform, credential.Username); err != nil {
			return err
		}
	}
	return writer.Flush()
}

// NewDeleteCommand 创建本地凭据删除命令，不撤销平台上的 Token。
func NewDeleteCommand(logger *slog.Logger) *cobra.Command {
	return &cobra.Command{
		Use:   "delete",
		Short: "删除本地凭据",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDelete(cmd, logger)
		},
	}
}

func runDelete(cmd *cobra.Command, logger *slog.Logger) (err error) {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	db, err := database.Init()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.Close(db)) }()
	manager := auth.NewManager(auth.NewStorage(db), logger)
	credentials, err := manager.List(cmd.Context())
	if err != nil {
		return err
	}
	if len(credentials) == 0 {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "暂无可删除的凭据。")
		return err
	}
	options := make([]huh.Option[string], 0, len(credentials))
	for _, credential := range credentials {
		label := fmt.Sprintf("%s（%s / %s）", credential.Name, credential.Platform, credential.Username)
		options = append(options, huh.NewOption(label, credential.Name))
	}
	var name string
	var confirmed bool
	form := huh.NewForm(
		huh.NewGroup(huh.NewSelect[string]().Title("选择要删除的凭据").Options(options...).Value(&name)),
		huh.NewGroup(huh.NewConfirm().
			TitleFunc(func() string { return fmt.Sprintf("确认删除凭据 %q？", name) }, &name).
			Description("仅删除本地凭据，不会撤销平台上的 Token。").
			Affirmative("删除").Negative("取消").Value(&confirmed)),
	).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return fmt.Errorf("删除凭据操作中断: %w", err)
	}
	if !confirmed {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "已取消删除。")
		return err
	}
	if err := manager.Delete(cmd.Context(), name); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "凭据 %q 删除成功。\n", name)
	return err
}

// NewUpdateCommand 创建凭据更新命令，验证成功后替换 Token 和账号名。
func NewUpdateCommand(logger *slog.Logger) *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: "更新本地凭据的 Token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUpdate(cmd, logger)
		},
	}
}

func runUpdate(cmd *cobra.Command, logger *slog.Logger) (err error) {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	db, err := database.Init()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.Close(db)) }()
	manager := auth.NewManager(auth.NewStorage(db), logger)
	credentials, err := manager.List(cmd.Context())
	if err != nil {
		return err
	}
	if len(credentials) == 0 {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "暂无可更新的凭据，请先运行 dexo auth add 添加。")
		return err
	}
	options := make([]huh.Option[string], 0, len(credentials))
	for _, credential := range credentials {
		label := fmt.Sprintf("%s（%s / %s）", credential.Name, credential.Platform, credential.Username)
		options = append(options, huh.NewOption(label, credential.Name))
	}
	var name, token string
	form := huh.NewForm(
		huh.NewGroup(huh.NewSelect[string]().Title("选择要更新的凭据").Options(options...).Value(&name)),
		huh.NewGroup(huh.NewInput().
			TitleFunc(func() string { return fmt.Sprintf("输入凭据 %q 的新 Token", name) }, &name).
			EchoMode(huh.EchoModePassword).
			Validate(func(value string) error {
				if strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\r\n") {
					return errors.New("Token 不能为空或包含换行")
				}
				return nil
			}).Value(&token)),
	).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return fmt.Errorf("更新凭据操作中断: %w", err)
	}
	if err := manager.Update(cmd.Context(), name, token); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "凭据 %q 更新成功。\n", name)
	return err
}

// NewStatusCommand 创建凭据状态验证命令，不修改已保存的凭据。
func NewStatusCommand(logger *slog.Logger) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "验证本地凭据并获取当前账号名",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatus(cmd, logger)
		},
	}
}

func runStatus(cmd *cobra.Command, logger *slog.Logger) (err error) {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	db, err := database.Init()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.Close(db)) }()
	manager := auth.NewManager(auth.NewStorage(db), logger)
	credentials, err := manager.List(cmd.Context())
	if err != nil {
		return err
	}
	if len(credentials) == 0 {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "暂无可验证的凭据，请先运行 dexo auth add 添加。")
		return err
	}
	options := make([]huh.Option[string], 0, len(credentials))
	for _, credential := range credentials {
		label := fmt.Sprintf("%s（%s / %s）", credential.Name, credential.Platform, credential.Username)
		options = append(options, huh.NewOption(label, credential.Name))
	}
	var name string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().Title("选择要验证的凭据").Options(options...).Value(&name),
	)).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := form.RunWithContext(cmd.Context()); err != nil {
		return fmt.Errorf("验证凭据操作中断: %w", err)
	}
	username, err := manager.Status(cmd.Context(), name)
	if err != nil {
		return fmt.Errorf("凭据 %q 验证失败: %w", name, err)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "凭据 %q 验证通过，当前账号：%s。\n", name, username)
	return err
}

func promptCredential(cmd *cobra.Command) (auth.RegisterDTO, error) {
	var input auth.RegisterDTO
	required := func(value string) error {
		if strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\r\n") {
			return errors.New("不能为空或包含换行")
		}
		return nil
	}
	form := huh.NewForm(
		huh.NewGroup(huh.NewSelect[model.Platform]().
			Title("选择平台").
			Options(
				huh.NewOption("GitHub", model.PlatformGitHub),
				huh.NewOption("GitLab", model.PlatformGitLab),
			).
			Value(&input.Platform)),
		huh.NewGroup(huh.NewInput().Title("凭据名称").Placeholder("例如 work").Validate(required).Value(&input.Name)),
		huh.NewGroup(huh.NewInput().Title("Token").EchoMode(huh.EchoModePassword).Validate(required).Value(&input.Token)),
	).WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	err := form.RunWithContext(cmd.Context())
	return input, err
}
