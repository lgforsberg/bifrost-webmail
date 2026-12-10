package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	webmail "github.com/lgforsberg/bifrost-webmail"
	"github.com/lgforsberg/bifrost-webmail/internal/config"
	"github.com/lgforsberg/bifrost-webmail/internal/discover"
	"github.com/lgforsberg/bifrost-webmail/internal/server"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
	"github.com/lgforsberg/bifrost-webmail/modules/mailhost"
)

func main() {
	configPath := flag.String("config", "/etc/bifrost-webmail/config.toml", "path to config file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(1)
	}

	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	store, err := session.NewStore(cfg.DataDir+"/sessions.db", cfg.SessionKey, cfg.SessionIdleTimeout, cfg.SessionAbsoluteTimeout)
	if err != nil {
		logger.Error("session store", "err", err)
		os.Exit(1)
	}
	defer store.Close()

	srv := server.New(cfg, store, logger, webmail.TemplateFS, webmail.StaticFS)

	// Register served domain(s) for login auto-discovery (no-op when unset).
	discover.Configure(cfg.MailHost.Domains, cfg.MailHost.IMAPHost, cfg.MailHost.SMTPHost)

	// Register Mail Host module if configured
	if cfg.MailHost.Enabled {
		mod := mailhost.New(cfg.MailHost.APIAddr, cfg.MailHost.AdminKey, cfg.MailHost.AdminEmails, cfg.MailHost.ShowSecurity, cfg.MailHost.WebmailURL)
		srv.Modules().Register(mod)
		logger.Info("mail host module registered", "api", cfg.MailHost.APIAddr, "admins", len(cfg.MailHost.AdminEmails))
	}

	httpServer := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      srv.Handler(),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 90 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		logger.Info("webmail starting", "addr", cfg.ListenAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error", "err", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	httpServer.Shutdown(ctx)
}
