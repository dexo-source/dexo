package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"dexo/internal/client/model"
	"dexo/internal/client/platform"
	"dexo/internal/client/platform/github"
	"dexo/internal/client/platform/gitlab"

	"gorm.io/gorm"
)

var ErrCredentialExists = errors.New("凭据名称已存在")

// Manager 编排认证和凭据存储，不处理终端交互。
type Manager struct {
	storage   *Storage
	logger    *slog.Logger
	platforms map[model.Platform]platform.Platform
}

func NewManager(storage *Storage, logger *slog.Logger) *Manager {
	return &Manager{
		storage: storage,
		logger:  logger.With("module", "auth"),
		platforms: map[model.Platform]platform.Platform{
			model.PlatformGitHub: &github.Client{},
			model.PlatformGitLab: &gitlab.Client{},
		},
	}
}

// Register 验证 Token、获取账号名，再将凭据保存到本地。
// 同名凭据不会被覆盖，平台或数据库错误保留原始错误链。
func (m *Manager) Register(ctx context.Context, input RegisterDTO) (*model.Credential, error) {
	name := strings.TrimSpace(input.Name)
	token := strings.TrimSpace(input.Token)
	kind := input.Platform
	if name == "" || strings.ContainsAny(name, "\r\n") {
		return nil, fmt.Errorf("凭据名称为空或包含无效换行")
	}
	if _, err := m.storage.GetByName(ctx, name); err == nil {
		return nil, ErrCredentialExists
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("检查凭据名称失败: %w", err)
	}

	username, err := m.verifyToken(ctx, kind, token)
	if err != nil {
		return nil, fmt.Errorf("注册凭据失败: %w", err)
	}
	credential := &model.Credential{
		Name: name, Platform: kind, Username: username, Token: token,
	}
	if err := m.storage.Create(ctx, credential); err != nil {
		return nil, fmt.Errorf("保存注册凭据失败: %w", err)
	}
	m.logger.InfoContext(ctx, "凭据注册成功", "credential", name, "platform", kind)
	return credential, nil
}

// Update 使用凭据原有的平台验证新 Token，成功后更新 Token 和账号名。
// 不更改凭据名称或平台；验证或保存失败时保留数据库中的原凭据。
func (m *Manager) Update(ctx context.Context, name, token string) error {
	name = strings.TrimSpace(name)
	token = strings.TrimSpace(token)
	credential, err := m.storage.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("读取待更新凭据失败: %w", err)
	}
	username, err := m.verifyToken(ctx, credential.Platform, token)
	if err != nil {
		return fmt.Errorf("更新凭据验证失败: %w", err)
	}
	credential.Token = token
	credential.Username = username
	if err := m.storage.Update(ctx, credential); err != nil {
		return err
	}
	m.logger.InfoContext(ctx, "凭据更新成功", "credential", name)
	return nil
}

// List 查询本地凭据列表，不读取 Token，也不请求平台验证。
func (m *Manager) List(ctx context.Context) ([]model.Credential, error) {
	return m.storage.List(ctx)
}

// Use 绑定项目与已注册凭据，不请求平台 API，也不修改 Git 配置。
func (m *Manager) Use(ctx context.Context, input UseDTO) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := strings.TrimSpace(input.CredentialName)
	if name == "" {
		return errors.New("凭据名称不能为空")
	}
	if !filepath.IsAbs(input.ProjectDir) {
		return errors.New("项目目录必须是绝对路径")
	}
	projectDir := filepath.Clean(input.ProjectDir)
	if err := m.storage.BindProject(ctx, projectDir, name); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("凭据 %q 不存在，请先执行 dexo auth add 添加: %w", name, err)
		}
		return err
	}
	m.logger.InfoContext(ctx, "项目凭据绑定成功", "project_dir", projectDir, "credential", name)
	return nil
}

// Delete 按名称删除本地凭据，不撤销平台上的 Token。
// 记录不存在时可通过 errors.Is(err, gorm.ErrRecordNotFound) 判断。
func (m *Manager) Delete(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if err := m.storage.Delete(ctx, name); err != nil {
		return err
	}
	m.logger.InfoContext(ctx, "凭据删除成功", "credential", name)
	return nil
}

// Status 使用本地保存的 Token 验证身份，返回平台当前的账号名。
// 不修改本地凭据；验证失败也不会删除或清空原记录。
func (m *Manager) Status(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	credential, err := m.storage.GetByName(ctx, name)
	if err != nil {
		return "", fmt.Errorf("读取待验证凭据失败: %w", err)
	}
	username, err := m.verifyToken(ctx, credential.Platform, credential.Token)
	if err != nil {
		return "", err
	}
	m.logger.DebugContext(ctx, "凭据验证成功", "credential", name)
	return username, nil
}

func (m *Manager) verifyToken(ctx context.Context, kind model.Platform, token string) (string, error) {
	m.logger.DebugContext(ctx, "验证平台身份", "platform", kind)
	client, ok := m.platforms[kind]
	if !ok {
		return "", fmt.Errorf("不支持的平台: %q", kind)
	}
	username, err := client.VerifyToken(ctx, token)
	if err != nil && !errors.Is(err, context.Canceled) {
		m.logger.WarnContext(ctx, "平台身份验证失败", "platform", kind)
	}
	return username, err
}
