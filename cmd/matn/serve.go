package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rexagamer/matn"
	"github.com/rexagamer/matn/internal/server"
)

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	indexPath := fs.String("index", "matn.idx", "Path to the .idx file (created on first save if missing)")
	addr := fs.String("addr", ":8080", "HTTP listen address")
	saveInterval := fs.Duration("save-interval", 30*time.Second, "Dirty-tracked auto-save interval (0 disables)")
	apiKey := fs.String("api-key", "", "Optional X-API-Key protecting write endpoints (falls back to MATN_API_KEY env)")
	corsOrigin := fs.String("cors-origin", "", "Optional Access-Control-Allow-Origin header (e.g. * or https://example.com)")
	maxBodyBytes := fs.Int64("max-body-bytes", server.DefaultMaxBodyBytes, "Maximum JSON request body size in bytes")
	weightsSpec := fs.String("weights", "", "Default field weights when creating a new index (e.g. title:3,category:2.5)")
	noStopwords := fs.Bool("no-stopwords", false, "Disable stop-word filtering when creating a new index")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if *indexPath == "" {
		return errors.New("--index path is required")
	}

	key := *apiKey
	if key == "" {
		key = os.Getenv("MATN_API_KEY")
	}

	var openOpts []matn.Option
	if *noStopwords {
		openOpts = append(openOpts, matn.WithoutStopwords())
	}
	if *weightsSpec != "" {
		_, weights, err := parseWeightedFields(*weightsSpec)
		if err != nil {
			return fmt.Errorf("parse --weights: %w", err)
		}
		if len(weights) > 0 {
			openOpts = append(openOpts, matn.WithFieldWeights(weights))
		}
	}

	idx, err := matn.Open(*indexPath, openOpts...)
	if err != nil {
		return fmt.Errorf("open index %q: %w", *indexPath, err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	srv, err := server.New(idx, server.Config{
		APIKey:       key,
		CORSOrigin:   *corsOrigin,
		MaxBodyBytes: *maxBodyBytes,
		SaveInterval: *saveInterval,
		Logger:       logger,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	autoSaveDone := srv.StartAutoSave(ctx)

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("matn server listening",
			"addr", *addr,
			"index", *indexPath,
			"docs", idx.Count(),
			"save_interval", saveInterval.String(),
			"auth_enabled", key != "",
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	var serveErr error
	select {
	case serveErr = <-errCh:
		stop()
	case <-ctx.Done():
		logger.Info("shutdown signal received; draining HTTP connections")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown error", "err", err)
	}

	// Wait for background auto-save goroutine to exit before final flush.
	<-autoSaveDone

	if saved, err := srv.SaveIfDirty(); err != nil {
		logger.Error("final index save failed", "err", err)
		if serveErr == nil {
			serveErr = err
		}
	} else if saved {
		logger.Info("persisted dirty index on shutdown", "index", *indexPath, "docs", idx.Count())
	}

	return serveErr
}
