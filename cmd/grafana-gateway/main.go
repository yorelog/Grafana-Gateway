// Command grafana-gateway runs the invite gateway in front of Grafana.
//
// The command only deals with flags, logging and the process exit code; all
// wiring lives in internal/app.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"bfe/grafana-gateway/internal/app"
	"bfe/grafana-gateway/internal/buildinfo"
	"bfe/grafana-gateway/internal/config"
)

func main() {
	os.Exit(run())
}

func run() int {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "-version", "--version", "version":
			fmt.Println(buildinfo.String())
			return 0
		}
	}

	// A broken container log pipe (EPIPE) raises SIGPIPE and would kill PID 1.
	// The gateway must never die because it cannot write a log line, so the
	// signal is ignored and safeWriter turns write failures into dropped lines.
	signal.Ignore(syscall.SIGPIPE)

	stdout := &safeWriter{w: os.Stdout}
	stderr := &safeWriter{w: os.Stderr}
	logger := slog.New(slog.NewTextHandler(stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("配置错误", "err", err)
		return 2
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	return app.Run(ctx, app.Options{
		Config: cfg,
		Logger: logger,
		Stdout: stdout,
		Stderr: stderr,
	})
}

// safeWriter drops log writes once the underlying writer fails.
// The container stdout is a containerd fifo that can return EPIPE during
// restarts or when the log driver misbehaves.
type safeWriter struct {
	mu     sync.Mutex
	w      io.Writer
	broken bool
}

func (s *safeWriter) Write(b []byte) (int, error) {
	s.mu.Lock()
	broken := s.broken
	s.mu.Unlock()
	if broken {
		return len(b), nil
	}
	n, err := s.w.Write(b)
	if err != nil {
		s.mu.Lock()
		s.broken = true
		s.mu.Unlock()
		return len(b), nil
	}
	return n, nil
}
