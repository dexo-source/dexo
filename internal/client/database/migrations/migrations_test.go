package migrations

import (
	"errors"
	"path/filepath"
	"testing"

	"dexo/internal/client/model"

	"github.com/golang-migrate/migrate/v4"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	_ "modernc.org/sqlite"
)

func openTestDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	database, err := gorm.Open(sqlite.New(sqlite.Config{
		DriverName: "sqlite",
		DSN:        filepath.Join(t.TempDir(), "dexo.db"),
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return database
}

func TestRun(t *testing.T) {
	database := openTestDatabase(t)
	if err := Run(database); err != nil {
		t.Fatal(err)
	}
	credential := model.Credential{
		Name: "work", Platform: model.PlatformGitHub, Username: "alice", Token: "test-token",
	}
	if err := database.Create(&credential).Error; err != nil {
		t.Fatal(err)
	}
	if credential.ID == 0 || credential.CreatedAt.IsZero() || credential.UpdatedAt.IsZero() {
		t.Fatal("应自动生成本地 ID、创建时间和更新时间")
	}
	if err := Run(database); err != nil {
		t.Fatal(err)
	}
	var state struct {
		Version uint
		Dirty   bool
	}
	if err := database.Table("schema_migrations").Take(&state).Error; err != nil {
		t.Fatal(err)
	}
	if state.Version != 2 || state.Dirty {
		t.Fatalf("迁移应完成且版本为 2，实际为 %+v", state)
	}
	var saved model.Credential
	if err := database.First(&saved, credential.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Name != credential.Name || saved.Platform != credential.Platform ||
		saved.Username != credential.Username || saved.Token != credential.Token ||
		!saved.CreatedAt.Equal(credential.CreatedAt) || !saved.UpdatedAt.Equal(credential.UpdatedAt) {
		t.Fatal("重复初始化后凭据内容应保持不变")
	}

	for _, tc := range []struct {
		name       string
		credential model.Credential
	}{
		{"名称重复", model.Credential{Name: "work", Platform: model.PlatformGitLab, Token: "another-token"}},
		{"名称为空", model.Credential{Name: " ", Platform: model.PlatformGitHub, Token: "test-token"}},
		{"平台不支持", model.Credential{Name: "other", Platform: "unknown", Token: "test-token"}},
		{"Token 为空", model.Credential{Name: "empty-token", Platform: model.PlatformGitHub, Token: " "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := database.Create(&tc.credential).Error; err == nil {
				t.Fatal("应由数据库约束拒绝写入")
			}
		})
	}
}

func TestRunRejectsUnknownVersion(t *testing.T) {
	database := openTestDatabase(t)
	if err := Run(database); err != nil {
		t.Fatal(err)
	}
	if err := database.Exec("UPDATE schema_migrations SET version = 999").Error; err != nil {
		t.Fatal(err)
	}
	if err := Run(database); err == nil {
		t.Fatal("应拒绝未知的数据库版本")
	}
}

func TestRunRollsBackOnFailure(t *testing.T) {
	database := openTestDatabase(t)
	if err := database.Exec("CREATE TABLE existing_records (name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	// 模拟迁移中的第二条 SQL 失败，第一条 SQL 的建表也应回滚。
	if err := database.Exec("CREATE INDEX idx_credentials_name ON existing_records (name)").Error; err != nil {
		t.Fatal(err)
	}
	if err := Run(database); err == nil {
		t.Fatal("迁移失败应返回错误")
	}
	if database.Migrator().HasTable("credentials") {
		t.Fatal("凭据表的创建应随事务回滚")
	}
	var dirty bool
	if err := database.Raw("SELECT dirty FROM schema_migrations").Scan(&dirty).Error; err != nil {
		t.Fatal(err)
	}
	if !dirty {
		t.Fatal("迁移失败应保留 dirty 标记")
	}
	var dirtyErr migrate.ErrDirty
	if err := Run(database); !errors.As(err, &dirtyErr) {
		t.Fatalf("再次执行应拒绝未完成的迁移，实际为 %v", err)
	}
}

func TestUpgradeFromCredentialSchema(t *testing.T) {
	database := openTestDatabase(t)
	initialSQL, err := files.ReadFile("000001_create_credentials.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Exec(string(initialSQL)).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.Exec("CREATE TABLE schema_migrations (version uint64 NOT NULL PRIMARY KEY, dirty bool NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	if err := database.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (1, false)").Error; err != nil {
		t.Fatal(err)
	}
	credential := model.Credential{Name: "existing", Platform: model.PlatformGitHub, Username: "alice", Token: "existing-secret"}
	if err := database.Create(&credential).Error; err != nil {
		t.Fatal(err)
	}
	if err := Run(database); err != nil {
		t.Fatal(err)
	}
	if !database.Migrator().HasTable(&model.ProjectCredential{}) {
		t.Fatal("升级应新增项目绑定表")
	}
	var saved model.Credential
	if err := database.First(&saved, credential.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.ID != credential.ID || saved.Name != credential.Name ||
		saved.Platform != credential.Platform || saved.Username != credential.Username ||
		saved.Token != credential.Token || !saved.CreatedAt.Equal(credential.CreatedAt) ||
		!saved.UpdatedAt.Equal(credential.UpdatedAt) {
		t.Fatal("从旧版本升级不能改动已有凭据")
	}
}
