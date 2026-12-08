// instance_windows_test.go 使用独立 Windows 内核对象验证就绪竞争、配置冲突和固定唤醒事件。
package desktop

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestInstanceReadyWakeAndConfigurationConflict(t *testing.T) {
	base, sid, err := instanceName()
	if err != nil {
		t.Fatal(err)
	}
	name := base + ".test." + rand.Text()
	o := Options{Data: t.TempDir(), Listen: "127.0.0.1:8183"}
	first, err := claim(name, sid, o, 50*time.Millisecond)
	if err != nil || first == nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err = claim(name, sid, o, 30*time.Millisecond); err == nil {
		t.Fatal("unready instance accepted")
	}
	if err = first.Ready(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	opened := make(chan struct{}, 1)
	go func() { defer close(done); first.Watch(ctx, func() { opened <- struct{}{} }) }()
	defer func() { cancel(); <-done }()
	second, err := claim(name, sid, o, time.Second)
	if err != nil || second != nil {
		t.Fatal(second, err)
	}
	select {
	case <-opened:
	case <-time.After(time.Second):
		t.Fatal("existing instance not awakened")
	}
	changed := o
	changed.Data = t.TempDir()
	changed.ExplicitData = true
	if _, err = claim(name, sid, changed, 30*time.Millisecond); err == nil {
		t.Fatal("conflicting data directory ignored")
	}
	first.Stopping()
	if _, err = claim(name, sid, o, 30*time.Millisecond); err == nil {
		t.Fatal("stopping instance accepted")
	}
}

func TestInstanceChild(t *testing.T) {
	name := os.Getenv("BHT_TEST_INSTANCE_NAME")
	if name == "" {
		return
	}
	_, sid, err := instanceName()
	if err != nil {
		t.Fatal(err)
	}
	first, err := claim(name, sid, Options{Data: os.Getenv("BHT_TEST_INSTANCE_DATA"), Listen: "127.0.0.1:8183"}, time.Second)
	if err != nil || first == nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err = first.Ready(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	opened, done := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(done)
		first.Watch(ctx, func() {
			select {
			case opened <- struct{}{}:
			default:
			}
		})
	}()
	defer func() { cancel(); <-done }()
	fmt.Println("ready")
	select {
	case <-opened:
		fmt.Println("opened")
	case <-ctx.Done():
		t.Fatal("cross-process wake timed out")
	}
}

func TestWakeAcrossProcesses(t *testing.T) {
	base, sid, err := instanceName()
	if err != nil {
		t.Fatal(err)
	}
	name := base + ".child." + rand.Text()
	data := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInstanceChild$")
	child.Env = append(os.Environ(), "BHT_TEST_INSTANCE_NAME="+name, "BHT_TEST_INSTANCE_DATA="+data)
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = child.Wait() }()
	reader := bufio.NewReader(output)
	line, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatal(line, err)
	}
	second, err := claim(name, sid, Options{Data: data, Listen: "127.0.0.1:8183"}, time.Second)
	if err != nil || second != nil {
		t.Fatal(second, err)
	}
	line, err = reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "opened" {
		t.Fatal(line, err)
	}
	if err = child.Wait(); err != nil {
		t.Fatal(err)
	}
}
