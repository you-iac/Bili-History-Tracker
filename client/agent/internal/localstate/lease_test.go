// lease_test.go 验证进程锁、指向与迁移目录的完整占用，以及历史状态不遗漏。
package localstate

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLeaseChild(t *testing.T) {
	dir := os.Getenv("BHT_TEST_LEASE_DIRECTORY")
	if dir == "" {
		return
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fmt.Println("locked")
	_, _ = bufio.NewReader(os.Stdin).ReadByte()
}

func TestLeaseAcrossProcessesAndAfterRelease(t *testing.T) {
	dir := t.TempDir()
	child := exec.Command(os.Args[0], "-test.run=^TestLeaseChild$")
	child.Env = append(os.Environ(), "BHT_TEST_LEASE_DIRECTORY="+dir)
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { input.Close(); child.Wait() }()
	line, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatal(line, err)
	}
	if s, err := Open(dir); err == nil {
		s.Close()
		t.Fatal("cross-process lease bypassed")
	}
	input.Close()
	if err = child.Wait(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
}

func TestOwnedMigrationLocksAnchorAndActiveDirectoryAndKeepsHistory(t *testing.T) {
	root := t.TempDir()
	anchor, target := filepath.Join(root, "old"), filepath.Join(root, "new")
	s, err := Open(anchor)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.SaveHistory(map[string]int{"version": 1, "count": 7}); err != nil {
		t.Fatal(err)
	}
	occupied := filepath.Join(root, "occupied")
	other, err := Open(occupied)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err = s.SwitchDirectory(occupied); err == nil {
		t.Fatal("migration wrote occupied directory")
	}
	if err = s.SwitchDirectory(target); err != nil {
		t.Fatal(err)
	}
	paths := []string{anchor, target}
	if runtime.GOOS == "windows" {
		paths = append(paths, strings.ToUpper(target))
	}
	for _, path := range paths {
		if second, err := Open(path); err == nil {
			second.Close()
			t.Fatal("alias or migrated lease bypassed", path)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(anchor)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var history map[string]int
	if err = reopened.LoadHistory(&history); err != nil || history["count"] != 7 {
		t.Fatal(history, err)
	}
	if reopened.DirectoryInfo().Directory != target {
		t.Fatal("pointer was not retained")
	}
}
