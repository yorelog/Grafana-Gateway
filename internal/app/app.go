// Package app wires the gateway dependencies and owns the process lifecycle.
//
// It is the only place that knows how config, storage, the Grafana client, the
// invite service, the HTTP gateway and the optional child-process supervisor fit
// together; cmd/grafana-gateway only handles flags, logging and the exit code.
package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"bfe/grafana-gateway/internal/config"
	"bfe/grafana-gateway/internal/gateway"
	"bfe/grafana-gateway/internal/grafana"
	"bfe/grafana-gateway/internal/invites"
	"bfe/grafana-gateway/internal/setup"
	"bfe/grafana-gateway/internal/store"
	"bfe/grafana-gateway/internal/supervisor"
)

// Options are the inputs required to run the gateway.
type Options struct {
	Config *config.Config
	Logger *slog.Logger
	Stdout io.Writer // receives the supervised Grafana stdout (usually the process stdout)
	Stderr io.Writer // receives the supervised Grafana stderr
}

// Run starts the gateway (and optionally a supervised Grafana) and blocks until
// a termination signal arrives, the HTTP server fails or the child exits.
// The returned value is the process exit code.
func Run(parent context.Context, opts Options) int {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	cfg := opts.Config

	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	// 1) Optional: supervise Grafana (single-container mode, gateway is PID 1).
	var sup *supervisor.Supervisor
	if cfg.StartGrafana {
		sup = supervisor.New(supervisor.Options{
			Command:   cfg.GrafanaCommand,
			Upstream:  cfg.Upstream,
			Stdout:    opts.Stdout,
			Stderr:    opts.Stderr,
			LogPrefix: os.Getenv("BFE_GATEWAY_GRAFANA_LOG_PREFIX"),
			Logger:    logger,
		})
		if err := sup.Start(); err != nil {
			logger.Error("启动 grafana 失败", "err", err)
			return 1
		}
	}

	// 2) Storage: opened lazily so we never touch the db during Grafana migrations.
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Error("打开 grafana 数据库失败", "path", cfg.DBPath, "err", err)
		stopSupervisor(sup, 10*time.Second)
		return 2
	}
	defer func() { _ = st.Close() }()

	// Admin credentials come from the environment only (BFE_INVITE_ADMIN_* →
	// GF_SECURITY_ADMIN_* → admin/admin). They are never read back from
	// bfe_gateway_config: a stale stored password only produces 401s that look
	// like "create user failed".
	gf := grafana.New(cfg.Upstream, cfg.SubPath, cfg.AdminUser, cfg.AdminPassword, cfg.AdminAuth)
	if !gf.HasAdminCredentials() {
		logger.Warn("未配置 Grafana 管理员账号，接受邀请时无法写入团队成员",
			"hint", "设置 BFE_INVITE_ADMIN_USER/BFE_INVITE_ADMIN_PASSWORD，或复用 GF_SECURITY_ADMIN_USER/GF_SECURITY_ADMIN_PASSWORD")
	}

	// Optional first-start password setup; disabled unless explicitly enabled.
	var setupSvc *setup.Service
	if cfg.PasswordSetup {
		setupSvc = setup.New(st, gf, cfg.AdminUser)
	}

	// Readiness probe: while Grafana is starting we answer with a start page
	// instead of surfacing "connection refused".
	ready := gateway.NewReadiness(cfg.Upstream)
	go ready.Poll(ctx, time.Second, cfg.GrafanaReadyTimeout)

	svc := invites.New(st, gf, cfg.OrgID, cfg.InviteTTL, cfg.SubPath)
	srv := gateway.New(gateway.Options{
		Config: cfg, Grafana: gf, Invites: svc, Setup: setupSvc, Ready: ready, Supervisor: sup,
	})

	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		logger.Info("grafana-gateway 已启动",
			"listen", cfg.Listen, "upstream", cfg.Upstream, "managesGrafana", cfg.StartGrafana,
			"db", cfg.DBPath, "org", cfg.OrgID, "subPath", cfg.SubPath)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("监听失败", "err", err)
			cancel()
		}
	}()

	// 3) A supervised Grafana exit means the container should restart, so the
	// gateway exits too and forwards the child's exit code.
	grafanaExited := make(chan int, 1)
	if sup != nil {
		go func() {
			waitErr := sup.Wait()
			if waitErr != nil {
				logger.Error("grafana 进程异常退出", "err", waitErr)
			} else {
				logger.Info("grafana 进程正常退出")
			}
			grafanaExited <- exitCode(waitErr)
		}()
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(stop)

	select {
	case sig := <-stop:
		logger.Info("收到停止信号，开始优雅退出", "signal", sig.String())
	case code := <-grafanaExited:
		logger.Warn("grafana 已退出，网关随之退出", "exitCode", code)
		shutdown(httpSrv, nil)
		return code
	case <-ctx.Done():
	}

	cancel()
	shutdown(httpSrv, sup)
	logger.Info("grafana-gateway 已退出")
	return 0
}

func shutdown(httpSrv *http.Server, sup *supervisor.Supervisor) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		slog.Warn("关闭 HTTP 服务时出错", "err", err)
	}
	stopSupervisor(sup, 15*time.Second)
}

func stopSupervisor(sup *supervisor.Supervisor, timeout time.Duration) {
	if sup != nil {
		sup.Stop(timeout)
	}
}

// exitCode maps a child process error to a process exit code.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}
