// Package migrations 管理客户端数据库的版本迁移。
package migrations

import (
	"embed"
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"gorm.io/gorm"
)

//go:embed *.sql
var files embed.FS

// Run 按顺序执行尚未应用的迁移，不打开或关闭数据库连接。
// 已发布的迁移必须保留且不再修改，后续变更通过追加迁移实现。
func Run(database *gorm.DB) error {
	source, err := iofs.New(files, ".")
	if err != nil {
		return fmt.Errorf("读取迁移文件失败: %w", err)
	}
	defer source.Close()
	sqlDB, err := database.DB()
	if err != nil {
		return fmt.Errorf("获取数据库连接失败: %w", err)
	}
	driver, err := sqlite.WithInstance(sqlDB, &sqlite.Config{})
	if err != nil {
		return fmt.Errorf("初始化迁移驱动失败: %w", err)
	}
	migrator, err := migrate.NewWithInstance("iofs", source, "sqlite", driver)
	if err != nil {
		return fmt.Errorf("初始化迁移器失败: %w", err)
	}
	// 不调用 migrator.Close：它会关闭调用方仍需使用的共享数据库连接。
	if err := migrator.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("数据库版本迁移失败: %w", err)
	}
	return nil
}
