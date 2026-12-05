package auth

import (
	"context"
	"errors"
	"fmt"

	"dexo/internal/client/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Storage 负责凭据数据读写，不管理数据库连接和迁移。
type Storage struct {
	db *gorm.DB
}

// NewStorage 使用调用方已打开并完成迁移的数据库。
func NewStorage(db *gorm.DB) *Storage {
	return &Storage{db: db}
}

// Create 新增凭据，成功后将生成的 ID 和时间回填到 credential。
// 同名凭据由数据库唯一约束拒绝，不覆盖已有记录。
func (s *Storage) Create(ctx context.Context, credential *model.Credential) error {
	if err := gorm.G[model.Credential](s.db).Create(ctx, credential); err != nil {
		return fmt.Errorf("新增凭据失败: %w", err)
	}
	return nil
}

// GetByName 按名称查询完整凭据，包含 Token，供需要认证的操作使用。
// 未找到时返回的错误可通过 errors.Is(err, gorm.ErrRecordNotFound) 判断。
func (s *Storage) GetByName(ctx context.Context, name string) (*model.Credential, error) {
	credential, err := gorm.G[model.Credential](s.db).Where("name = ?", name).Take(ctx)
	if err != nil {
		return nil, fmt.Errorf("查询凭据失败: %w", err)
	}
	return &credential, nil
}

// List 按名称排序返回凭据列表，不读取 Token，该字段在结果中为空。
func (s *Storage) List(ctx context.Context) ([]model.Credential, error) {
	credentials, err := gorm.G[model.Credential](s.db).
		Select("id", "name", "platform", "username", "created_at", "updated_at").
		Order("name ASC").
		Find(ctx)
	if err != nil {
		return nil, fmt.Errorf("查询凭据列表失败: %w", err)
	}
	return credentials, nil
}

// Update 按 credential.Name 更新平台、账号和 Token，自动维护更新时间。
// 不修改 ID、名称和创建时间，也不会为不存在的名称创建记录。
func (s *Storage) Update(ctx context.Context, credential *model.Credential) error {
	if credential == nil {
		return fmt.Errorf("更新凭据失败: %w", gorm.ErrInvalidData)
	}
	rowsAffected, err := gorm.G[model.Credential](s.db).
		Where("name = ?", credential.Name).
		Select("platform", "username", "token").
		Updates(ctx, model.Credential{
			Platform: credential.Platform,
			Username: credential.Username,
			Token:    credential.Token,
		})
	if err != nil {
		return fmt.Errorf("更新凭据失败: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("更新凭据失败: %w", gorm.ErrRecordNotFound)
	}
	return nil
}

// Delete 按名称永久删除本地凭据，不撤销平台上的 Token。
func (s *Storage) Delete(ctx context.Context, name string) error {
	rowsAffected, err := gorm.G[model.Credential](s.db).Where("name = ?", name).Delete(ctx)
	if err != nil {
		return fmt.Errorf("删除凭据失败: %w", err)
	}
	if rowsAffected == 0 {
		return fmt.Errorf("删除凭据失败: %w", gorm.ErrRecordNotFound)
	}
	return nil
}

// BindProject 在事务内查找凭据并保存绑定，同一项目只保留一个凭据 ID。
func (s *Storage) BindProject(ctx context.Context, projectDir, name string) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		credential, err := gorm.G[model.Credential](tx).Select("id").Where("name = ?", name).Take(ctx)
		if err != nil {
			return err
		}
		binding := model.ProjectCredential{ProjectDir: projectDir, CredentialID: credential.ID}
		return gorm.G[model.ProjectCredential](tx, clause.OnConflict{
			Columns:   []clause.Column{{Name: "project_dir"}},
			DoUpdates: clause.AssignmentColumns([]string{"credential_id", "updated_at"}),
		}).Create(ctx, &binding)
	})
	if err != nil {
		return fmt.Errorf("保存项目凭据绑定失败: %w", err)
	}
	return nil
}

// GetProjectCredential 通过凭据 ID 读取项目绑定，包含网络认证所需的 Token。
func (s *Storage) GetProjectCredential(ctx context.Context, projectDir string) (*model.Credential, error) {
	credential, err := gorm.G[model.Credential](s.db).
		Where("id = (SELECT credential_id FROM project_credentials WHERE project_dir = ?)", projectDir).Take(ctx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("当前项目未绑定可用凭据，请执行 dexo auth use: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("读取项目凭据失败: %w", err)
	}
	return &credential, nil
}
