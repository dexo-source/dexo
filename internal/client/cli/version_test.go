package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}, {"-d", "version"}, {"version", "extra"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root := NewRootCommand()
			var output, diagnostics bytes.Buffer
			root.SetOut(&output)
			root.SetErr(&diagnostics)
			root.SetArgs(args)
			err := root.ExecuteContext(context.Background())
			if args[len(args)-1] == "extra" {
				if err == nil || output.Len() != 0 {
					t.Fatalf("版本命令不能接受额外参数: %v / %q", err, output.String())
				}
				return
			}
			if err != nil || output.String() != "dexo "+version+"\n" || diagnostics.Len() != 0 {
				t.Fatalf("应只输出版本信息: %v / %q / %q", err, output.String(), diagnostics.String())
			}
		})
	}
}
