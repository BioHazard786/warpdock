// warpdock-hub relays the web app's calls to agents. It never touches Docker.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/BioHazard786/warpdock/engine/internal/hub"
	"github.com/BioHazard786/warpdock/engine/internal/notify"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/secrets"
	"github.com/BioHazard786/warpdock/engine/internal/store"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe this hub's /healthz and exit (the image has no curl)")
	flag.Parse()
	port := env("WARPDOCK_HUB_PORT", "8080")
	if *healthcheck {
		res, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || res.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log, port); err != nil {
		log.Error("warpdock-hub stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, port string) error {
	key, public := os.Getenv("WARPDOCK_INTERNAL_KEY"), os.Getenv("WARPDOCK_PUBLIC_URL")
	if len(key) < 32 {
		return errors.New("WARPDOCK_INTERNAL_KEY must be at least 32 characters (openssl rand -hex 32)")
	}
	if public == "" {
		return errors.New("WARPDOCK_PUBLIC_URL is required: the dashboard's address, e.g. https://dock.example.com")
	}
	s, err := store.Open(env("WARPDOCK_DB_PATH", "/data/warpdock.db"))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for err := s.CheckSchema(ctx); err != nil; err = s.CheckSchema(ctx) {
		log.Warn("waiting for the web app to create the database", "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
	h := hub.New(s, key, public, log)
	// Channel secrets are sealed by the web app with a key derived from the internal key.
	h.Notify = &notify.Sender{Secrets: secrets.New(key), SMTP: notify.SMTPConfig{
		Host: os.Getenv("WARPDOCK_SMTP_HOST"), Port: os.Getenv("WARPDOCK_SMTP_PORT"), Username: os.Getenv("WARPDOCK_SMTP_USERNAME"),
		Password: os.Getenv("WARPDOCK_SMTP_PASSWORD"), From: os.Getenv("WARPDOCK_SMTP_FROM"),
	}}
	srv := &http.Server{Addr: ":" + port, Handler: h.Handler(), ReadHeaderTimeout: 10 * time.Second}
	srv.RegisterOnShutdown(h.Close)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Info("warpdock-hub listening", "port", port, "version", proto.Version)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-drained // ListenAndServe returns as soon as Shutdown starts; open requests still get an answer
	return nil
}
