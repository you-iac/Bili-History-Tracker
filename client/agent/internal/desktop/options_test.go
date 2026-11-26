// options_test.go 验证移动程序不改变默认目录、显式旧目录接续与受限诊断文件大小。
package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOptionsKeepUserDirectoryAndExplicitOverrides(t *testing.T) {
	root := t.TempDir()
	o, err := parseOptions(nil, root)
	if err != nil {
		t.Fatal(err)
	}
	if o.Data != filepath.Join(root, "data") || o.Logs != filepath.Join(root, "logs") || !o.OpenBrowser || o.ExplicitData {
		t.Fatal(o)
	}
	old := filepath.Join(root, "existing")
	o, err = parseOptions([]string{"-data", old, "-listen", "127.0.0.1:9000", "-open-browser=false"}, root)
	if err != nil || o.Data != old || !o.ExplicitData || !o.ExplicitListen || o.OpenBrowser {
		t.Fatal(o, err)
	}
	if _, err = parseOptions([]string{"surprise"}, root); err == nil {
		t.Fatal("positional argument silently accepted")
	}
}
func TestLogRotationStaysBounded(t *testing.T) {
	dir := t.TempDir()
	log, err := openLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	message := []byte(strings.Repeat("x", logLimit/2))
	for range 9 {
		if _, err = log.Write(message); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
	for _, entry := range entries {
		info, _ := entry.Info()
		if info.Size() > logLimit {
			t.Fatal("unbounded log", info.Size())
		}
	}
}
