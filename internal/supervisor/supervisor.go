// Package supervisor manages the grafana child process (single-container mode:
// the gateway runs as PID 1).
//
// Responsibilities:
//   - start/wait for grafana and propagate its exit code upward (if grafana
//     dies, the container restarts along with it)
//   - log relay: read grafana's stdout/stderr pipes and write them to the
//     container's stdout (visible through docker logs), optionally with a
//     uniform prefix; when the outer log writer is not writable only a warning
//     is emitted and grafana keeps running
//   - graceful stop: send SIGTERM to grafana's process group and SIGKILL it
//     after a timeout (plugin child processes are signalled along with it)
package supervisor

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Options holds the supervision parameters.
type Options struct {
	Command   []string  // e.g. ["/run.sh"]
	Upstream  string    // used for logging/status display only; the readiness probe is owned by gateway.Readiness
	Stdout    io.Writer // destination of grafana's stdout, defaults to os.Stdout (container logs)
	Stderr    io.Writer // destination of grafana's stderr, defaults to os.Stderr
	LogPrefix string    // when non-empty, prefixes every grafana log line, e.g. "grafana | "
	Logger    *slog.Logger
}

// Supervisor supervises one child process per instance.
type Supervisor struct {
	opts Options
	log  *slog.Logger

	mu      sync.Mutex
	cmd     *exec.Cmd
	waitErr error
	started bool

	exited chan struct{}
}

func New(opts Options) *Supervisor {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Supervisor{opts: opts, log: log, exited: make(chan struct{})}
}

// Start launches grafana; logs are relayed through pipes so that a broken or
// backpressuring outer stdout cannot stall or kill grafana via SIGPIPE.
func (s *Supervisor) Start() error {
	if len(s.opts.Command) == 0 {
		return errors.New("未配置 grafana 启动命令")
	}

	cmd := exec.Command(s.opts.Command[0], s.opts.Command[1:]...)
	cmd.Stdin = nil

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("创建 stdout 管道失败: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("创建 stderr 管道失败: %w", err)
	}
	// Dedicated process group: on stop it takes down the plugin child processes
	// spawned by grafana as well.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 grafana 失败: %w", err)
	}

	go s.forward("stdout", stdoutPipe, s.opts.Stdout)
	go s.forward("stderr", stderrPipe, s.opts.Stderr)

	s.mu.Lock()
	s.cmd = cmd
	s.started = true
	s.mu.Unlock()

	s.log.Info("已启动 grafana 进程", "pid", cmd.Process.Pid, "cmd", s.opts.Command, "logPrefix", s.opts.LogPrefix)

	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		s.waitErr = err
		s.mu.Unlock()
		close(s.exited)
	}()
	return nil
}

// forward keeps relaying child output to the destination writer; write failures
// only produce a warning (consumption must not stop, otherwise grafana would
// block).
func (s *Supervisor) forward(stream string, r io.Reader, w io.Writer) {
	if w == nil {
		w = io.Discard
	}
	var out io.Writer = w
	if s.opts.LogPrefix != "" {
		out = &prefixWriter{w: w, prefix: s.opts.LogPrefix, atLineStart: true}
	}

	buf := make([]byte, 32<<10)
	warned := false
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil && !warned {
				s.log.Warn("grafana 日志写入失败，继续消费以免阻塞 grafana", "stream", stream, "err", werr)
				warned = true
			}
		}
		if err != nil {
			return
		}
	}
}

// Exited is closed when the process exits, so callers can select on it.
func (s *Supervisor) Exited() <-chan struct{} { return s.exited }

// Wait blocks until grafana exits and returns the exit error (nil for a clean
// exit).
func (s *Supervisor) Wait() error {
	<-s.exited
	return s.WaitError()
}

// WaitError returns the exit error once the process has exited, nil while it is
// still running.
func (s *Supervisor) WaitError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitErr
}

// State reports the supervision status for /api/status.
func (s *Supervisor) State() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := map[string]any{"running": s.started && !s.isExitedLocked()}
	if s.cmd != nil && s.cmd.Process != nil {
		state["pid"] = s.cmd.Process.Pid
	}
	if s.waitErr != nil {
		state["exitError"] = s.waitErr.Error()
	}
	return state
}

func (s *Supervisor) isExitedLocked() bool {
	select {
	case <-s.exited:
		return true
	default:
		return false
	}
}

// Stop sends SIGTERM to the whole process group first and SIGKILL after the
// timeout, so grafana can close its database connections.
func (s *Supervisor) Stop(timeout time.Duration) {
	s.mu.Lock()
	cmd := s.cmd
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	select {
	case <-s.exited:
		return // already exited
	default:
	}

	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	pid := cmd.Process.Pid
	s.log.Info("正在停止 grafana 进程", "pid", pid)
	_ = syscall.Kill(-pid, syscall.SIGTERM)

	select {
	case <-s.exited:
		s.log.Info("grafana 已退出", "pid", pid)
	case <-time.After(timeout):
		s.log.Warn("grafana 未在超时内退出，强制结束", "pid", pid)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-s.exited
	}
}

// prefixWriter prefixes every log line and flushes to the destination writer
// immediately (no buffering, no newline rewriting).
type prefixWriter struct {
	mu          sync.Mutex
	w           io.Writer
	prefix      string
	atLineStart bool
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]byte, 0, len(b)+len(p.prefix))
	for _, c := range b {
		if p.atLineStart {
			out = append(out, p.prefix...)
			p.atLineStart = false
		}
		out = append(out, c)
		if c == '\n' {
			p.atLineStart = true
		}
	}
	if _, err := p.w.Write(out); err != nil {
		return 0, err
	}
	return len(b), nil
}
