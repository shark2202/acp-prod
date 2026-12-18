// Package appserver wires the ACP Prod runtime for both the headless server
// and the integrated app entrypoint.
package appserver

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"acpprod/internal/app"
	channelhost "acpprod/internal/channel-host"
	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
)

// Run starts the runtime and blocks until ctx is cancelled or the server
// stops. wrap may decorate the API handler with additional same-origin
// surfaces (the integrated app mounts the embedded WebUI this way). A nil
// wrap serves the API only.
func Run(ctx context.Context, cfg *Config, wrap func(http.Handler) http.Handler, logger *log.Logger) error {
	if logger == nil {
		logger = log.Default()
	}
	if cfg == nil {
		return errors.New("appserver: nil config")
	}
	if cfg.ConfigRoot != "" {
		logger.Printf("server: config hot_reload enabled=%t debounce=%s poll=%s writeback=atomic",
			cfg.ConfigWatch, cfg.ConfigDebounce, cfg.ConfigPoll)
	}

	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    cfg.ObjectRoot,
		APIBaseURL:    "http://" + cfg.Listen,
		DBPath:        cfg.DBPath,
		Token:         cfg.Token,
		WorkspaceID:   cfg.Workspace,
		EnvironmentID: cfg.Environment,
		Scopes:        cfg.Scopes,
		Keys:          cfg.ExtraKeys,
		RateLimit:     cfg.RateLimit,
		RateWindow:    time.Minute,
		WorkspaceRate: cfg.WorkspaceRate,
		EndpointRate:  cfg.EndpointRate,
		SessionRate:   cfg.SessionRate,
		MaxSessions:   cfg.MaxSessions,
		DailyTurns:    cfg.DailyTurns,
		LogWriter:     logger.Writer(),
	})
	if err != nil {
		return err
	}
	defer access.Close()

	startCtx, cancelStart := context.WithTimeout(context.Background(), 30*time.Second)
	runtime, err := app.NewRuntime(startCtx, runtimeConfig(cfg))
	cancelStart()
	if err != nil {
		return err
	}
	defer runtime.Close()

	handler := access.HandlerWith(runtime)
	if wrap != nil {
		handler = wrap(handler)
	}
	if report, _ := access.Health.Check(context.Background()); report.Status != "up" {
		logger.Printf("server: readiness %s %v", report.Status, report.Checks)
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverErr := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()
	logger.Printf("acp-prod server listening on %s (db=%s agent=%s)", cfg.Listen, cfg.DBPath, cfg.AgentKey)

	select {
	case <-runCtx.Done():
	case err := <-serverErr:
		if err != nil {
			return err
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	<-serverErr
	return nil
}

// runtimeConfig maps the effective server configuration onto the runtime core.
// Extracted from Run so the FR-ENV5 supervisor defaults (deny-all sessions on
// a production server) are testable without binding a listener.
func runtimeConfig(cfg *Config) app.RuntimeConfig {
	out := app.RuntimeConfig{
		DBPath:                            cfg.DBPath,
		ConfigDir:                         cfg.ConfigRoot,
		ConfigWatch:                       &cfg.ConfigWatch,
		ConfigWatchDebounce:               cfg.ConfigDebounce,
		ConfigWatchPoll:                   cfg.ConfigPoll,
		AgentKey:                          cfg.AgentKey,
		AgentArgv:                         buildAgentArgv(cfg.AgentCmd, cfg.AgentArgs),
		AgentEnv:                          cfg.AgentEnv,
		AgentEnvAllow:                     cfg.AgentAllow,
		ACPProtocolVersion:                cfg.ACPProtocolVersion,
		MCPCommand:                        cfg.MCPCommand,
		MCPAPIURL:                         cfg.MCPAPIURL,
		MCPTokenTTL:                       cfg.MCPTokenTTL,
		IdleTTL:                           cfg.IdleTTL,
		MaxResidentSessions:               cfg.MaxResidentSessions,
		ReclaimInterval:                   cfg.ReclaimInterval,
		TurnTimeout:                       cfg.TurnTimeout,
		EventCallbackAllowPrivate:         cfg.EventCallbackAllowPrivate,
		EventSubBuffer:                    cfg.EventSubBuffer,
		SupervisionClassifierURL:          cfg.ClassifierURL,
		SupervisionClassifierModel:        cfg.ClassifierModel,
		SupervisionClassifierAPIKeyRef:    cfg.ClassifierAPIKeyRef,
		SupervisionClassifierTimeout:      cfg.ClassifierTimeout,
		SupervisionClassifierAllowPrivate: cfg.ClassifierAllowPrivate,
		SupervisionCallbackURL:            cfg.SupervisionCallbackURL,
		SupervisionTickInterval:           5 * time.Second,
		ApprovalExpireInterval:            30 * time.Second,
		SenderRate:                        cfg.SenderRate,
		SenderEmailAddr:                   cfg.SenderEmailAddr,
		// FR-ENV5: sessions created without an explicit permission_policy
		// inherit this default (approve-reads in dev, deny-all in production).
		Supervisor: supervisor.Options{DefaultPermissionPolicy: cfg.DefaultPermissionPolicy},
	}
	// The builtin "local" channel backs the public inbound/outbound data plane
	// for dev/test without a platform SDK. It stays out of production: it has no
	// connector trust boundary, so channels:write + local inbound must not be
	// able to inject arbitrary channel turns there. Operators install a real
	// channel module instead.
	if !cfg.IsProduction {
		out.ChannelModules = map[string]func() ports.ChannelModule{
			"local": func() ports.ChannelModule { return channelhost.NewLocalModule() },
		}
	}
	return out
}

// RateSpec is re-exported for callers that want to build a config without
// importing ports. It is intentionally the same type.
type RateSpec = ports.RateSpec
