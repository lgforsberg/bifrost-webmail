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
	"github.com/lgforsberg/bifrost-webmail/internal/auth"
	"github.com/lgforsberg/bifrost-webmail/internal/config"
	"github.com/lgforsberg/bifrost-webmail/internal/server"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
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

	if cfg.ModuleConfigured() {
		logger.Warn("the Mail Host management module has been removed; [mailhost] enabled and admin_key are ignored")
	}
	switch {
	case cfg.Mail.AllowOtherServers:
		logger.Warn("allow_other_servers is on: people can sign in to mail servers other than this installation's own")
	case cfg.Mail.IMAPHost == "":
		logger.Error("no mail server is configured, so nobody can sign in: set imap_host under [mail]")
	default:
		logger.Info("signing people in to", "imap", cfg.Mail.IMAPHost, "smtp", cfg.Mail.SMTPHost)
	}
	if err := auth.TrustProxies(cfg.TrustedProxies); err != nil {
		logger.Error("config", "err", err)
		os.Exit(1)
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
