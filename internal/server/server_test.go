package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rexagamer/matn"
)

func newTestServer(t *testing.T, cfg Config) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shop.idx")
	idx, err := matn.Open(path, matn.WithFieldWeights(map[string]float64{
		"title":       3.0,
		"category":    2.5,
		"description": 1.0,
	}))
	if err != nil {
		t.Fatalf("matn.Open failed: %v", err)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	srv, err := New(idx, cfg)
	if err != nil {
		t.Fatalf("server.New failed: %v", err)
	}
	return srv, path
}

func doReq(t *testing.T, h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, bodyReader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestNewNilIndex(t *testing.T) {
	if _, err := New(nil, Config{}); !errors.Is(err, ErrNilIndex) {
		t.Fatalf("New(nil) error = %v, want ErrNilIndex", err)
	}
}

func TestCRUDMultiFieldSearchSuggestAndSave(t *testing.T) {
	srv, idxPath := newTestServer(t, Config{})

	// 1. Batch upsert multi-field products.
	batchBody := `{
		"docs": [
			{
				"id": "101",
				"fields": {
					"title": "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت",
					"category": "گوشی موبایل",
					"description": "پرچمدار سامسونگ با نمایشگر امولد"
				}
			},
			{
				"id": "103",
				"fields": {
					"title": "قاب سیلیکونی اصلی گوشی‌های سامسونگ گلکسی S24",
					"category": "لوازم جانبی موبایل",
					"description": "محافظ ضد ضربه مناسب گوشی سامسونگ"
				}
			}
		]
	}`
	rec := doReq(t, srv, http.MethodPost, "/v1/docs/batch", batchBody, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/docs/batch status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var batchResp batchUpsertResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &batchResp); err != nil || batchResp.Indexed != 2 {
		t.Fatalf("batch response = %+v (err=%v), want Indexed=2", batchResp, err)
	}

	// 2. Single PUT upsert (single-field document).
	rec = doReq(t, srv, http.MethodPut, "/v1/docs/106", `{"text": "لپ‌تاپ مک‌بوک ایر مناسب برنامه‌نویسی"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /v1/docs/106 status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 3. Healthz reports 3 docs and dirty=true before saving.
	rec = doReq(t, srv, http.MethodGet, "/healthz", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d", rec.Code)
	}
	var health healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("unmarshal healthz failed: %v", err)
	}
	if health.Status != "ok" || health.DocCount != 3 || !health.Dirty {
		t.Fatalf("unexpected healthz payload: %+v", health)
	}

	// 4. GET /v1/search with Arabic letter variant + typo ranks phone (101) above case (103).
	searchURL := "/v1/search?q=" + url.QueryEscape("گوشي سامسنگ") + "&limit=5"
	rec = doReq(t, srv, http.MethodGet, searchURL, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/search status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var sr searchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sr); err != nil {
		t.Fatalf("unmarshal search failed: %v", err)
	}
	if sr.Total != 2 || sr.Hits[0].ID != "101" {
		t.Fatalf("GET search hits = %+v, want 2 hits with 101 ranked first", sr)
	}

	// 5. GET /v1/search with field scoping targets category only.
	scopedURL := "/v1/search?q=" + url.QueryEscape("گوشی") + "&fields=category"
	rec = doReq(t, srv, http.MethodGet, scopedURL, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("scoped GET /v1/search status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var scopedResp searchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &scopedResp); err != nil {
		t.Fatalf("unmarshal scoped search failed: %v", err)
	}
	if scopedResp.Total != 1 || scopedResp.Hits[0].ID != "101" {
		t.Fatalf("scoped search = %+v, want only ID 101", scopedResp)
	}

	// 6. POST /v1/search with per-query field_weights override boosts description (103 > 101).
	postSearch := `{
		"query": "گوشی",
		"limit": 5,
		"field_weights": {"title": 0.1, "category": 0.1, "description": 10.0}
	}`
	rec = doReq(t, srv, http.MethodPost, "/v1/search", postSearch, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/search status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var postResp searchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &postResp); err != nil {
		t.Fatalf("unmarshal POST search failed: %v", err)
	}
	if postResp.Total < 2 || postResp.Hits[0].ID != "103" {
		t.Fatalf("POST search with weight override = %+v, want 103 first", postResp)
	}

	// 7. GET /v1/suggest returns normalized autocomplete terms.
	rec = doReq(t, srv, http.MethodGet, "/v1/suggest?prefix="+url.QueryEscape("سا")+"&limit=5", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/suggest status = %d", rec.Code)
	}
	var sugResp suggestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sugResp); err != nil {
		t.Fatalf("unmarshal suggest failed: %v", err)
	}
	if !reflect.DeepEqual(sugResp.Suggestions, []string{"سامسونگ"}) {
		t.Fatalf("suggest = %+v, want [سامسونگ]", sugResp)
	}

	// 8. DELETE /v1/docs/106 removes document and reports deleted=true, then false on repeat.
	rec = doReq(t, srv, http.MethodDelete, "/v1/docs/106", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /v1/docs/106 status = %d", rec.Code)
	}
	var delResp deleteDocResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &delResp); err != nil || !delResp.Deleted {
		t.Fatalf("first DELETE response = %+v, want Deleted=true", delResp)
	}
	rec = doReq(t, srv, http.MethodDelete, "/v1/docs/106", "", nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &delResp)
	if delResp.Deleted {
		t.Fatalf("second DELETE returned Deleted=true, want false")
	}

	// 9. POST /v1/save persists to disk, clears dirty flag, and survives matn.Open reload.
	rec = doReq(t, srv, http.MethodPost, "/v1/save", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/save status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if srv.Dirty() {
		t.Fatalf("expected Dirty() == false immediately after POST /v1/save")
	}

	reloaded, err := matn.Open(idxPath)
	if err != nil {
		t.Fatalf("matn.Open reload failed: %v", err)
	}
	if reloaded.Count() != 2 {
		t.Fatalf("reloaded Count() = %d, want 2", reloaded.Count())
	}
}

func TestAPIKeyProtection(t *testing.T) {
	srv, _ := newTestServer(t, Config{APIKey: "top-secret-key"})
	validHeaders := map[string]string{"X-API-Key": "top-secret-key"}
	wrongHeaders := map[string]string{"X-API-Key": "wrong-key"}

	// Read endpoints remain open without an API key.
	readCases := []struct {
		method string
		target string
		body   string
	}{
		{http.MethodGet, "/healthz", ""},
		{http.MethodGet, "/v1/search?q=test", ""},
		{http.MethodPost, "/v1/search", `{"query":"test"}`},
		{http.MethodGet, "/v1/suggest?prefix=te", ""},
	}
	for _, tc := range readCases {
		rec := doReq(t, srv, tc.method, tc.target, tc.body, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("read %s %s without API key returned %d, want 200", tc.method, tc.target, rec.Code)
		}
	}

	// Write endpoints require a valid X-API-Key header.
	writeCases := []struct {
		method string
		target string
		body   string
	}{
		{http.MethodPut, "/v1/docs/1", `{"text":"گوشی سامسونگ"}`},
		{http.MethodPost, "/v1/docs/batch", `{"docs":[{"id":"2","text":"ایفون"}]}`},
		{http.MethodDelete, "/v1/docs/1", ""},
		{http.MethodPost, "/v1/save", ""},
	}
	for _, tc := range writeCases {
		if rec := doReq(t, srv, tc.method, tc.target, tc.body, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("write %s %s without key = %d, want 401", tc.method, tc.target, rec.Code)
		}
		if rec := doReq(t, srv, tc.method, tc.target, tc.body, wrongHeaders); rec.Code != http.StatusUnauthorized {
			t.Errorf("write %s %s with wrong key = %d, want 401", tc.method, tc.target, rec.Code)
		}
		if rec := doReq(t, srv, tc.method, tc.target, tc.body, validHeaders); rec.Code != http.StatusOK {
			t.Errorf("write %s %s with valid key = %d, want 200 (body: %s)", tc.method, tc.target, rec.Code, rec.Body.String())
		}
	}
}

func TestCORSMiddleware(t *testing.T) {
	srv, _ := newTestServer(t, Config{
		CORSOrigin: "https://shop.example.com",
		APIKey:     "secret",
	})

	// Preflight OPTIONS succeeds with 204 even when APIKey is enabled.
	rec := doReq(t, srv, http.MethodOptions, "/v1/docs/1", "", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://shop.example.com" {
		t.Errorf("Allow-Origin = %q, want https://shop.example.com", got)
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "X-API-Key") {
		t.Errorf("Allow-Headers = %q, expected X-API-Key", rec.Header().Get("Access-Control-Allow-Headers"))
	}
	if got := rec.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Vary = %q, want Origin", got)
	}

	// Regular GET response also carries Access-Control-Allow-Origin.
	rec = doReq(t, srv, http.MethodGet, "/healthz", "", nil)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://shop.example.com" {
		t.Errorf("GET Allow-Origin = %q, want https://shop.example.com", got)
	}
}

func TestValidationAndPayloadLimits(t *testing.T) {
	// Use an in-memory index (no path) with a small MaxBodyBytes limit.
	srv, err := New(matn.New(), Config{MaxBodyBytes: 64})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	cases := []struct {
		name       string
		method     string
		target     string
		body       string
		wantStatus int
	}{
		{
			name:       "invalid_limit_query",
			method:     http.MethodGet,
			target:     "/v1/search?q=test&limit=-1",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "invalid_fuzzy_query",
			method:     http.MethodGet,
			target:     "/v1/search?q=test&fuzzy=invalid",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_json_field",
			method:     http.MethodPost,
			target:     "/v1/search",
			body:       `{"qeury":"typo"}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "both_text_and_fields",
			method:     http.MethodPut,
			target:     "/v1/docs/1",
			body:       `{"text":"a","fields":{"t":"b"}}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "empty_doc_payload",
			method:     http.MethodPut,
			target:     "/v1/docs/1",
			body:       `{}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "payload_exceeds_max_body_bytes",
			method:     http.MethodPut,
			target:     "/v1/docs/1",
			body:       fmt.Sprintf(`{"text":"%s"}`, strings.Repeat("a", 128)),
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "save_without_bound_path",
			method:     http.MethodPost,
			target:     "/v1/save",
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReq(t, srv, tc.method, tc.target, tc.body, nil)
			if rec.Code != tc.wantStatus {
				t.Errorf("%s: status = %d, want %d (body: %s)", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestAutoSaveAndConcurrency(t *testing.T) {
	srv, idxPath := newTestServer(t, Config{
		SaveInterval: 15 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := srv.StartAutoSave(ctx)

	var wg sync.WaitGroup
	// Concurrent writers via HTTP.
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				id := fmt.Sprintf("p-%d-%d", worker, i)
				body := fmt.Sprintf(`{"fields":{"title":"گوشی موبایل سامسونگ مدل %d","category":"گوشی موبایل"}}`, i)
				rec := doReq(t, srv, http.MethodPut, "/v1/docs/"+id, body, nil)
				if rec.Code != http.StatusOK {
					t.Errorf("PUT %s status = %d", id, rec.Code)
				}
			}
		}(w)
	}

	// Concurrent readers via HTTP.
	for r := 0; r < 3; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				rec := doReq(t, srv, http.MethodGet, "/v1/search?q="+url.QueryEscape("گوشی سامسنگ"), "", nil)
				if rec.Code != http.StatusOK {
					t.Errorf("GET search status = %d", rec.Code)
				}
				rec = doReq(t, srv, http.MethodGet, "/v1/suggest?prefix="+url.QueryEscape("سا"), "", nil)
				if rec.Code != http.StatusOK {
					t.Errorf("GET suggest status = %d", rec.Code)
				}
			}
		}()
	}

	wg.Wait()

	// Wait until the background auto-save ticker flushes the dirty state to disk.
	deadline := time.Now().Add(2 * time.Second)
	for srv.Dirty() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.Dirty() {
		t.Fatalf("auto-save did not flush dirty state before deadline")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("StartAutoSave goroutine did not exit after context cancellation")
	}

	// Verify all 60 documents were persisted to disk by auto-save.
	reloaded, err := matn.Open(idxPath)
	if err != nil {
		t.Fatalf("matn.Open after auto-save failed: %v", err)
	}
	if reloaded.Count() != 60 {
		t.Fatalf("reloaded Count() = %d, want 60", reloaded.Count())
	}
}
