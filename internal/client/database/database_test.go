package database

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSQLiteDSN(t *testing.T) {
	for _, tc := range []struct{ path, wantPath string }{
		{"C:/Users/Alice/AppData/Roaming/dexo/dexo.db", "/C:/Users/Alice/AppData/Roaming/dexo/dexo.db"},
		{"D:/用户/配置 #?%/dexo.db", "/D:/用户/配置 #?%/dexo.db"},
		{"/Users/alice/Library/Application Support/dexo/dexo.db", "/Users/alice/Library/Application Support/dexo/dexo.db"},
		{"/home/alice/.config/dexo/dexo.db", "/home/alice/.config/dexo/dexo.db"},
		{"//server/share/dexo/dexo.db", "//server/share/dexo/dexo.db"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			dsn := sqliteDSN(tc.path)
			parsed, err := url.Parse(dsn)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Scheme != "file" || parsed.Host != "" || parsed.Opaque != "" || parsed.Path != tc.wantPath || parsed.Fragment != "" {
				t.Fatalf("数据库路径应位于 URI path 中，不能成为 authority: %s", dsn)
			}
			if parsed.Query().Get("_pragma") != "busy_timeout(5000)" || len(parsed.Query()) != 1 {
				t.Fatalf("数据库路径不能破坏查询参数: %s", dsn)
			}
		})
	}
}

func TestOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "配置 #%", "dexo.db")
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
