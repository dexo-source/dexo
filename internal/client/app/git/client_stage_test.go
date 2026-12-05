package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClientListsAndStagesSelectedFilesLiterally(t *testing.T) {
	f := newStartFixture(t)
	commitTestFile(t, f.dir, ".gitignore", "ignored.txt\n")
	commitTestFile(t, f.dir, "deleted.txt", "delete me\n")
	if err := os.Remove(filepath.Join(f.dir, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"README.md", "literal*.txt", "literal-other.txt", ":(glob)*.txt", "中文 空格.txt", "line\nbreak.txt", "ignored.txt"} {
		writeHotfixTestFile(t, f.dir, file, "changed\n")
	}
	client := NewClient(f.dir)
	files, err := client.UnstagedFiles(context.Background())
	want := []string{"deleted.txt", "README.md", "literal*.txt", "literal-other.txt", ":(glob)*.txt", "中文 空格.txt", "line\nbreak.txt"}
	slices.Sort(want)
	if err != nil || !slices.Equal(files, want) {
		t.Fatalf("应列出可提交的修改与删除，去重并忽略 ignored.txt: %q / %v", files, err)
	}
	selected := []string{"deleted.txt", "literal*.txt", ":(glob)*.txt", "line\nbreak.txt"}
	if err := client.StageFiles(context.Background(), selected); err != nil {
		t.Fatal(err)
	}
	output := testGit(t, f.dir, "diff", "--cached", "--name-only", "-z")
	staged := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	slices.Sort(selected)
	if !slices.Equal(staged, selected) {
		t.Fatalf("只能暂存所选文件，不能展开文件名中的 pathspec: %q", staged)
	}
	if err := client.StageFiles(context.Background(), nil); err == nil {
		t.Fatal("不能将空选择作为成功暂存")
	}
}

func TestClientDropsOnlyOwnStash(t *testing.T) {
	f := newStartFixture(t)
	client := NewClient(f.dir)
	saved := []string{}
	for _, file := range []string{"older.txt", "ours.txt", "newer.txt"} {
		writeHotfixTestFile(t, f.dir, file, file+"\n")
		stash, err := client.SaveChanges(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, stash)
	}
	if err := client.ApplyStash(context.Background(), saved[1]); err != nil {
		t.Fatal(err)
	}
	if err := client.DropStash(context.Background(), saved[1]); err != nil {
		t.Fatal(err)
	}
	if testGit(t, f.dir, "stash", "list", "--format=%H") != saved[2]+"\n"+saved[0] {
		t.Fatal("不能删除后来创建或原有的其他 stash")
	}
	if data, err := os.ReadFile(filepath.Join(f.dir, "ours.txt")); err != nil || string(data) != "ours.txt\n" {
		t.Fatal("应恢复本次 stash 中的修改")
	}
}
