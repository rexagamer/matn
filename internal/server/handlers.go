package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rexagamer/matn"
)

type errorResponse struct {
	Error string `json:"error"`
}

type healthResponse struct {
	Status       string             `json:"status"`
	DocCount     int                `json:"doc_count"`
	FieldWeights map[string]float64 `json:"field_weights"`
	Dirty        bool               `json:"dirty"`
	UptimeSec    int64              `json:"uptime_sec"`
}

type searchRequest struct {
	Query         string             `json:"query"`
	Limit         int                `json:"limit"`
	MatchAll      bool               `json:"match_all"`
	Fuzzy         string             `json:"fuzzy"`
	DisablePrefix bool               `json:"disable_prefix"`
	Fields        []string           `json:"fields"`
	FieldWeights  map[string]float64 `json:"field_weights"`
}

type hitItem struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
}

type searchResponse struct {
	Query string    `json:"query"`
	Total int       `json:"total"`
	Hits  []hitItem `json:"hits"`
}

type suggestResponse struct {
	Prefix      string   `json:"prefix"`
	Suggestions []string `json:"suggestions"`
}

type upsertDocRequest struct {
	Text   *string           `json:"text"`
	Fields map[string]string `json:"fields"`
}

type upsertDocResponse struct {
	ID      string `json:"id"`
	Indexed bool   `json:"indexed"`
}

type batchDocItem struct {
	ID     string            `json:"id"`
	Text   *string           `json:"text"`
	Fields map[string]string `json:"fields"`
}

type batchUpsertRequest struct {
	Docs []batchDocItem `json:"docs"`
}

type batchUpsertResponse struct {
	Indexed int `json:"indexed"`
}

type deleteDocResponse struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

type saveResponse struct {
	Saved    bool `json:"saved"`
	DocCount int  `json:"doc_count"`
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{
		Status:       "ok",
		DocCount:     s.idx.Count(),
		FieldWeights: s.idx.FieldWeights(),
		Dirty:        s.dirty.Load(),
		UptimeSec:    int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) handleSearchGET(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	queryStr := q.Get("q")

	opts := &matn.SearchOptions{}

	if rawLimit := q.Get("limit"); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 0 {
			writeError(w, http.StatusBadRequest, "invalid limit parameter: must be a non-negative integer")
			return
		}
		opts.Limit = limit
	}

	if rawMatchAll := q.Get("match_all"); rawMatchAll != "" {
		matchAll, err := strconv.ParseBool(rawMatchAll)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid match_all parameter: must be a boolean")
			return
		}
		opts.MatchAll = matchAll
	}

	if rawFuzzy := q.Get("fuzzy"); rawFuzzy != "" {
		mode, err := parseFuzzyMode(rawFuzzy)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		opts.Fuzzy = mode
	}

	if rawDisablePrefix := q.Get("disable_prefix"); rawDisablePrefix != "" {
		disablePrefix, err := strconv.ParseBool(rawDisablePrefix)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid disable_prefix parameter: must be a boolean")
			return
		}
		opts.DisablePrefix = disablePrefix
	}

	if rawFields := q.Get("fields"); rawFields != "" {
		opts.Fields = parseCSVFields(rawFields)
	}

	hits := s.idx.Search(queryStr, opts)
	writeSearchResponse(w, queryStr, hits)
}

func (s *Server) handleSearchPOST(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if status, err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, status, err.Error())
		return
	}

	if req.Limit < 0 {
		writeError(w, http.StatusBadRequest, "limit must be a non-negative integer")
		return
	}

	mode, err := parseFuzzyMode(req.Fuzzy)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := validateFieldWeights(req.FieldWeights); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	opts := &matn.SearchOptions{
		Limit:         req.Limit,
		MatchAll:      req.MatchAll,
		Fuzzy:         mode,
		DisablePrefix: req.DisablePrefix,
		Fields:        req.Fields,
		FieldWeights:  req.FieldWeights,
	}

	hits := s.idx.Search(req.Query, opts)
	writeSearchResponse(w, req.Query, hits)
}

func (s *Server) handleSuggest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("prefix")

	limit := 0
	if rawLimit := q.Get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "invalid limit parameter: must be a non-negative integer")
			return
		}
		limit = parsed
	}

	suggestions := s.idx.Suggest(prefix, limit)
	if suggestions == nil {
		suggestions = []string{}
	}

	writeJSON(w, http.StatusOK, suggestResponse{
		Prefix:      prefix,
		Suggestions: suggestions,
	})
}

func (s *Server) handleUpsertDoc(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "document id cannot be empty")
		return
	}

	var req upsertDocRequest
	if status, err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, status, err.Error())
		return
	}

	if err := validateDocPayload(req.Text, req.Fields); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var err error
	if req.Fields != nil {
		err = s.idx.AddFields(id, req.Fields)
	} else {
		err = s.idx.Add(id, *req.Text)
	}
	if err != nil {
		writeIndexError(w, err)
		return
	}

	s.dirty.Store(true)
	writeJSON(w, http.StatusOK, upsertDocResponse{
		ID:      id,
		Indexed: true,
	})
}

func (s *Server) handleBatchUpsert(w http.ResponseWriter, r *http.Request) {
	var req batchUpsertRequest
	if status, err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, status, err.Error())
		return
	}
	if req.Docs == nil {
		writeError(w, http.StatusBadRequest, "docs array is required")
		return
	}

	// Pre-validate every item so malformed requests never leave partial writes.
	for i, doc := range req.Docs {
		if strings.TrimSpace(doc.ID) == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("docs[%d]: id cannot be empty", i))
			return
		}
		if err := validateDocPayload(doc.Text, doc.Fields); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("docs[%d]: %v", i, err))
			return
		}
	}

	for _, doc := range req.Docs {
		var err error
		if doc.Fields != nil {
			err = s.idx.AddFields(doc.ID, doc.Fields)
		} else {
			err = s.idx.Add(doc.ID, *doc.Text)
		}
		if err != nil {
			writeIndexError(w, err)
			return
		}
	}

	if len(req.Docs) > 0 {
		s.dirty.Store(true)
	}

	writeJSON(w, http.StatusOK, batchUpsertResponse{
		Indexed: len(req.Docs),
	})
}

func (s *Server) handleDeleteDoc(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "document id cannot be empty")
		return
	}

	deleted := s.idx.Delete(id)
	if deleted {
		s.dirty.Store(true)
	}

	writeJSON(w, http.StatusOK, deleteDocResponse{
		ID:      id,
		Deleted: deleted,
	})
}

func (s *Server) handleSave(w http.ResponseWriter, _ *http.Request) {
	if err := s.Save(); err != nil {
		if errors.Is(err, matn.ErrNoPath) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to save index: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, saveResponse{
		Saved:    true,
		DocCount: s.idx.Count(),
	})
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) (int, error) {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return http.StatusRequestEntityTooLarge, fmt.Errorf("request body exceeds %d bytes", maxErr.Limit)
		}
		if errors.Is(err, io.EOF) {
			return http.StatusBadRequest, errors.New("request body must not be empty")
		}
		return http.StatusBadRequest, fmt.Errorf("invalid JSON payload: %v", err)
	}

	// Reject unexpected trailing tokens after the root JSON object.
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return http.StatusBadRequest, errors.New("request body must contain a single JSON object")
	}

	return http.StatusOK, nil
}

func validateDocPayload(text *string, fields map[string]string) error {
	hasText := text != nil
	hasFields := fields != nil

	if !hasText && !hasFields {
		return errors.New("payload must specify either text or fields")
	}
	if hasText && hasFields {
		return errors.New("payload cannot specify both text and fields")
	}
	if hasFields {
		if len(fields) == 0 {
			return errors.New("fields map cannot be empty")
		}
		for name := range fields {
			if name == "" {
				return matn.ErrEmptyFieldName
			}
		}
	}
	return nil
}

func validateFieldWeights(weights map[string]float64) error {
	for name, w := range weights {
		if name == "" {
			return errors.New("field_weights cannot contain an empty field name")
		}
		if math.IsNaN(w) || math.IsInf(w, 0) || w < 0 {
			return fmt.Errorf("invalid weight %v for field %q: must be finite and non-negative", w, name)
		}
	}
	return nil
}

func parseFuzzyMode(raw string) (matn.FuzzyMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return matn.FuzzyAuto, nil
	case "off", "none":
		return matn.FuzzyOff, nil
	case "max1", "1":
		return matn.FuzzyMax1, nil
	case "max2", "2":
		return matn.FuzzyMax2, nil
	default:
		return matn.FuzzyAuto, fmt.Errorf("invalid fuzzy mode %q: expected auto, off, max1, or max2", raw)
	}
}

func parseCSVFields(raw string) []string {
	parts := strings.Split(raw, ",")
	fields := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			fields = append(fields, trimmed)
		}
	}
	return fields
}

func writeSearchResponse(w http.ResponseWriter, query string, hits []matn.Hit) {
	items := make([]hitItem, len(hits))
	for i, h := range hits {
		items[i] = hitItem{
			ID:    h.ID,
			Score: h.Score,
		}
	}
	writeJSON(w, http.StatusOK, searchResponse{
		Query: query,
		Total: len(items),
		Hits:  items,
	})
}

func writeIndexError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, matn.ErrEmptyID),
		errors.Is(err, matn.ErrEmptyFieldName),
		errors.Is(err, matn.ErrTooManyFields):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorResponse{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
