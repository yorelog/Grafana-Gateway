package supervisor

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// TestLogPassthrough covers log passthrough: Grafana's stdout/stderr goes verbatim to the
// caller's writer (stdout inside the container).
func TestLogPassthrough(t *testing.T) {
	var out, errOut bytes.Buffer
	sup := New(Options{
		Command: []string{"/bin/sh", "-c", "echo hello-out; echo hello-err 1>&2"},
		Stdout:  &out,
		Stderr:  &errOut,
	})
	if err := sup.Start(); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	if err := sup.Wait(); err != nil {
		t.Fatalf("退出错误: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "hello-out") {
		t.Fatalf("stdout 未透传: %q", got)
	}
	if got := errOut.String(); !strings.Contains(got, "hello-err") {
		t.Fatalf("stderr 未透传: %q", got)
	}
}

// TestLogPrefix covers adding a uniform prefix when the source matters, without breaking
// the existing line structure.
func TestLogPrefix(t *testing.T) {
	var out bytes.Buffer
	sup := New(Options{
		Command:   []string{"/bin/sh", "-c", "printf 'a\\nb\\n'"},
		Stdout:    &out,
		Stderr:    &out,
		LogPrefix: "grafana | ",
	})
	if err := sup.Start(); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	if err := sup.Wait(); err != nil {
		t.Fatalf("退出错误: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "grafana | a" || lines[1] != "grafana | b" {
		t.Fatalf("前缀处理不正确: %q", out.String())
	}
}

// TestStop covers shutdown: SIGTERM to the process group, SIGKILL as a timeout fallback,
// and Stop must return.
func TestStop(t *testing.T) {
	sup := New(Options{Command: []string{"/bin/sh", "-c", "sleep 60"}})
	if err := sup.Start(); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	start := time.Now()
	sup.Stop(2 * time.Second)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Stop 耗时过长: %v", elapsed)
	}
	select {
	case <-sup.Exited():
	default:
		t.Fatal("Stop 之后进程应已退出")
	}
	if state := sup.State(); state["running"] == true {
		t.Fatalf("退出后状态不应为 running: %v", state)
	}
}
