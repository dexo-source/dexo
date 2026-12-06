package database

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"dexo/internal/client/database/migrations"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	_ "modernc.org/sqlite"
)

// Open 打开用户配置目录下的 dexo/dexo.db，首次使用时创建目录和文件。
// 调用方通过 Close 关闭连接；需要同时执行迁移时使用 Init。
func Open() (*gorm.DB, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("获取用户配置目录失败: %w", err)
	}
	return open(filepath.Join(dir, "dexo", "dexo.db"))
}

// Init 打开数据库并执行版本迁移，失败时释放已打开的连接。
func Init() (*gorm.DB, error) {
	db, err := Open()
	if err != nil {
		return nil, err
	}
	if err := migrations.Run(db); err != nil {
		return nil, errors.Join(err, Close(db))
	}
	return db, nil
}

// Close 关闭 GORM 使用的底层数据库连接池。
func Close(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("获取数据库连接失败: %w", err)
	}
	if err := sqlDB.Close(); err != nil {
		return fmt.Errorf("关闭数据库失败: %w", err)
	}
	return nil
}

func open(path string) (*gorm.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("解析数据库路径失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("创建数据库目录失败: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("打开数据库文件失败: %w", err)
	}
	permissionErr := file.Chmod(0600)
	closeErr := file.Close()
	if permissionErr != nil {
		return nil, fmt.Errorf("设置数据库文件权限失败: %w", permissionErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("关闭数据库文件失败: %w", closeErr)
	}

	sqlDB, err := sql.Open("sqlite", sqliteDSN(filepath.ToSlash(path)))
	if err != nil {
		return nil, fmt.Errorf("打开数据库连接失败: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	// 读取元信息以验证文件格式；损坏时只报错，不重建或覆盖原文件。
	var version int
	if err := sqlDB.QueryRow("PRAGMA schema_version").Scan(&version); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("读取数据库失败: %w", err)
	}
	database, err := gorm.Open(sqlite.New(sqlite.Config{
		DriverName: "sqlite",
		Conn:       sqlDB,
	}), &gorm.Config{
		// 业务错误由调用方处理，避免 SQL 日志输出 Token 等参数。
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("初始化 GORM 失败: %w", err)
	}
	return database, nil
}

// sqliteDSN 将使用正斜杠的绝对路径转换为 SQLite URI，保留特殊字符转义。
func sqliteDSN(path string) string {
	// Windows 盘符前必须有 /，否则 URL.String 会将盘符放进 authority。
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	dsn := url.URL{Scheme: "file", Path: path}
	query := dsn.Query()
	query.Set("_pragma", "busy_timeout(5000)")
	dsn.RawQuery = query.Encode()
	return dsn.String()
}
