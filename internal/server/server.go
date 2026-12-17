// Package server exposes a matn.Index over a zero-dependency net/http JSON API
// with multi-field search, autocomplete, optional X-API-Key write protection,
// CORS support, and dirty-tracked periodic auto-save.
package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rexagamer/matn"
)

const (
	// DefaultMaxBodyBytes caps incoming JSON request bodies at 10 MiB.
	DefaultMaxBodyBytes int64 = 10 << 20
)

// ErrNilIndex is returned by New when a nil *matn.Index is provided.
var ErrNilIndex = errors.New("server: index cannot be nil")

// Config configures the HTTP server behavior.
type Config struct {
	// APIKey, when non-empty, requires write endpoints (PUT/DELETE docs,
	// batch upsert, and save) to present a matching X-API-Key header.
	// Read endpoints (healthz, GET/POST search, and suggest) remain accessible.
	APIKey string

	// CORSOrigin, when non-empty, sets Access-Control-Allow-Origin and handles
	// CORS preflight OPTIONS requests (e.g., "*" or "https://shop.example.com").
	CORSOrigin string

	// MaxBodyBytes caps JSON request payload sizes via http.MaxBytesReader.
	// Zero or negative values default to DefaultMaxBodyBytes (10 MiB).
	MaxBodyBytes int64

	// SaveInterval sets the periodic dirty-tracked auto-save interval.
	// Zero or negative values disable background auto-save.
	SaveInterval time.Duration

	// Logger receives background auto-save error diagnostics.
	// Defaults to slog.Default() when nil.
	Logger *slog.Logger
}

// Server wraps a matn.Index behind a standard net/http.Handler.
type Server struct {
	idx       *matn.Index
	cfg       Config
	mux       *http.ServeMux
	handler   http.Handler
	startedAt time.Time

	dirty  atomic.Bool
	saveMu sync.Mutex
}

// New constructs a Server bound to idx with the provided Config.
func New(idx *matn.Index, cfg Config) (*Server, error) {
	if idx == nil {
		return nil, ErrNilIndex
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	s := &Server{
		idx:       idx,
		cfg:       cfg,
		mux:       http.NewServeMux(),
		startedAt: time.Now(),
	}

	s.registerRoutes()
	s.handler = s.corsMiddleware(s.mux)
	return s, nil
}

// ServeHTTP dispatches HTTP requests to the configured middleware and routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// Dirty reports whether the index has unsaved mutations since the last Save.
func (s *Server) Dirty() bool {
	return s.dirty.Load()
}

// Save atomically persists the index to its bound file path, serializing
// concurrent save requests and clearing the dirty flag on success.
func (s *Server) Save() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	wasDirty := s.dirty.Swap(false)
	if err := s.idx.Save(); err != nil {
		if wasDirty {
			s.dirty.Store(true)
		}
		return err
	}
	return nil
}

// SaveIfDirty persists the index only if mutations occurred since the last
// successful save. It reports whether a save was attempted and succeeded.
func (s *Server) SaveIfDirty() (bool, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	if !s.dirty.Swap(false) {
		return false, nil
	}
	if err := s.idx.Save(); err != nil {
		// Restore dirty flag so subsequent ticks retry persistence.
		s.dirty.Store(true)
		return false, err
	}
	return true, nil
}

// StartAutoSave launches a background goroutine that invokes SaveIfDirty on
// every cfg.SaveInterval tick until ctx is canceled. The returned channel is
// closed once the background goroutine exits cleanly.
// If cfg.SaveInterval <= 0, StartAutoSave returns an already-closed channel.
func (s *Server) StartAutoSave(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if s.cfg.SaveInterval <= 0 {
		close(done)
		return done
	}

	go func() {
		defer close(done)
		ticker := time.NewTicker(s.cfg.SaveInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := s.SaveIfDirty(); err != nil && !errors.Is(err, matn.ErrNoPath) {
					s.cfg.Logger.Error("background auto-save failed", "err", err)
				}
			}
		}
	}()

	return done
}

func (s *Server) registerRoutes() {
	// Read endpoints.
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /v1/search", s.handleSearchGET)
	s.mux.HandleFunc("POST /v1/search", s.handleSearchPOST)
	s.mux.HandleFunc("GET /v1/suggest", s.handleSuggest)

	// Write endpoints guarded by optional X-API-Key authentication.
	s.mux.Handle("PUT /v1/docs/{id}", s.requireAPIKey(http.HandlerFunc(s.handleUpsertDoc)))
	s.mux.Handle("POST /v1/docs/batch", s.requireAPIKey(http.HandlerFunc(s.handleBatchUpsert)))
	s.mux.Handle("DELETE /v1/docs/{id}", s.requireAPIKey(http.HandlerFunc(s.handleDeleteDoc)))
	s.mux.Handle("POST /v1/save", s.requireAPIKey(http.HandlerFunc(s.handleSave)))
}

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	if s.cfg.APIKey == "" {
		return next
	}
	expected := []byte(s.cfg.APIKey)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := []byte(r.Header.Get("X-API-Key"))
		if subtle.ConstantTimeCompare(provided, expected) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized: invalid or missing X-API-Key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	if s.cfg.CORSOrigin == "" {
		return next
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", s.cfg.CORSOrigin)
		if s.cfg.CORSOrigin != "*" {
			h.Add("Vary", "Origin")
		}

		if r.Method == http.MethodOptions {
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, X-API-Key")
			h.Set("Access-Control-Max-Age", "86400")
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
