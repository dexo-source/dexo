package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestGitCommandProjectLogs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		input     string
		wantError bool
	}{
		{name: "start_feature", args: []string{"git", "start", "login", "--type", "feature"}},
		{name: "start_hotfix", args: []string{"git", "start", "login", "--type", "hotfix"}},
		{name: "sync", args: []string{"git", "sync"}},
		{name: "finish_feature", args: []string{"git", "finish", "--delete-branch=false"}},
		{name: "finish_hotfix", args: []string{"git", "finish", "--base-tag", "v1.0.0"}},
		{name: "promote", args: []string{"git", "promote"}},
		{name: "root_menu", args: []string{}, input: "2\n1\n1\nlogin\n"},
		{name: "fetch_failure", args: []string{"git", "start", "login", "--type", "feature", "--remote", "missing"}, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "dumb")
			var local string
			if tc.name == "finish_hotfix" {
				local, _ = newCLIHotfixFinishRepository(t)
			} else if tc.name == "promote" {
				local, _ = newCLIPromoteRepository(t)
			} else {
				local, _ = newCLIStartRepository(t, "dev")
			}
			switch tc.name {
			case "start_hotfix":
				cliTestGit(t, local, "tag", "v1.0.0")
				cliTestGit(t, local, "push", "origin", "v1.0.0")
			case "sync", "finish_feature":
				cliTestGit(t, local, "switch", "-c", "feat/login")
				cliCommitFile(t, local, "feature.txt", "feature\n")
			}
			wantDir := cliTestGit(t, local, "rev-parse", "--show-toplevel")
			subdir := filepath.Join(local, "子目录", "nested")
			if err := os.MkdirAll(subdir, 0700); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			// 命令构造时尚未进入项目，项目字段应在实际执行时绑定。
			root := NewRootCommand()
			root.AddCommand(NewAuthCommand(logger), NewGitCommand(logger))
			root.SetArgs(tc.args)
			root.SetIn(iotest.OneByteReader(strings.NewReader(tc.input)))
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			t.Chdir(subdir)
			if err := root.ExecuteContext(context.Background()); (err != nil) != tc.wantError {
				t.Fatalf("命令执行结果不符: %v", err)
			}
			logger.Info("全局日志")
			decoder := json.NewDecoder(&logs)
			projectRecords := 0
			for {
				var record map[string]any
				if err := decoder.Decode(&record); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if record["msg"] == "全局日志" {
					if _, ok := record["project_dir"]; ok {
						t.Fatal("绑定项目不能修改供 auth 等全局命令使用的原始 logger")
					}
					continue
				}
				projectRecords++
				if record["project_dir"] != wantDir || record["workflow"] != "local-feature" {
					t.Fatalf("Git 业务日志应记录项目根目录，而不是执行时的子目录: %+v", record)
				}
			}
			if projectRecords == 0 {
				t.Fatal("应验证实际 Git 工作流产生的日志")
			}
		})
	}
}
