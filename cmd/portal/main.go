package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"obrt/internal/portal"
	"obrt/internal/portal/httpapi"
	"obrt/internal/portal/store"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg := portal.LoadConfig()
	if cmd == "migrate" {
		st, err := store.Open(cfg.DBPath, cfg.MasterKey)
		if err != nil {
			log.Fatalf("portal: migrate failed: %v", err)
		}
		if err := st.Close(); err != nil {
			log.Fatalf("portal: close failed: %v", err)
		}
		log.Printf("portal: database ready at %s", cfg.DBPath)
		return
	}
	if cmd != "serve" {
		log.Fatalf("portal: unknown command %q (supported: serve, migrate)", cmd)
	}
	st, err := store.Open(cfg.DBPath, cfg.MasterKey)
	if err != nil {
		log.Fatalf("portal: open database failed: %v", err)
	}
	defer st.Close()
	if err := st.SetMediaDir(cfg.MediaDir); err != nil {
		log.Fatalf("portal: media dir failed: %v", err)
	}
	srv := httpapi.New(st, cfg)
	httpServer := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("portal: listening on %s (db=%s, media=%s)", cfg.Listen, cfg.DBPath, cfg.MediaDir)
	if cfg.TLSCert != "" || cfg.TLSKey != "" {
		if cfg.TLSCert == "" || cfg.TLSKey == "" {
			log.Fatalf("portal: both PORTAL_TLS_CERT and PORTAL_TLS_KEY are required for TLS")
		}
		err = httpServer.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
	} else {
		err = httpServer.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("portal: server error: %v", err)
	}
}
