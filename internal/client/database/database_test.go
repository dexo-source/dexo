package database

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "配置 #?", "dexo.db")
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	var tables int
	if err := db.Raw("SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables).Error; err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatal("初始化不应创建业务表")
	}
	var timeout int
	if err := db.Raw("PRAGMA busy_timeout").Scan(&timeout).Error; err != nil {
		t.Fatal(err)
	}
	if timeout != 5000 {
		t.Fatalf("锁等待时间应为 5000ms，实际为 %d", timeout)
	}
	if err := db.Exec("CREATE TABLE test_records (name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO test_records (name) VALUES (?)", "saved").Error; err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	reopenedSQL, err := reopened.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer reopenedSQL.Close()
	var name string
	if err := reopened.Raw("SELECT name FROM test_records").Scan(&name).Error; err != nil {
		t.Fatal(err)
	}
	if name != "saved" {
		t.Fatalf("原有数据被修改: %q", name)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("文件权限应为 0600，实际为 %o", info.Mode().Perm())
		}
	}
}

func TestOpenPreservesInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dexo.db")
	original := []byte("not a sqlite db")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if db, err := open(path); err == nil {
		sqlDB, _ := db.DB()
		sqlDB.Close()
		t.Fatal("损坏的数据库应返回错误")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Fatal("损坏的数据库不应被覆盖")
	}
}

func TestClose(t *testing.T) {
	db, err := open(filepath.Join(t.TempDir(), "dexo.db"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if err := Close(db); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Ping(); err == nil {
		t.Fatal("Close 应关闭底层数据库连接池")
	}
}
