package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultMaxHTTPBodyBytes int64 = 2 << 20 // 2 MiB response body cap

// HTTPStoreConfig configures the read-only HTTP/JSON incident connector.
type HTTPStoreConfig struct {
	BaseURL      string
	Client       *http.Client // Injected HTTP client (defaults to 5s timeout).
	Headers      http.Header  // Optional static request headers (e.g. Authorization).
	MaxBodyBytes int64        // Optional response size cap (defaults to 2 MiB).
}

// HTTPStore is a zero-dependency read-only Repository backed by an upstream
// HTTP/JSON API through an injected *http.Client.
type HTTPStore struct {
	baseURL      string
	client       *http.Client
	headers      http.Header
	maxBodyBytes int64
}

// NewHTTPStore validates cfg and constructs a read-only HTTP/JSON connector.
func NewHTTPStore(cfg HTTPStoreConfig) (*HTTPStore, error) {
	raw := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("http store: invalid BaseURL %q", cfg.BaseURL)
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	maxBytes := cfg.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxHTTPBodyBytes
	}
	hdrs := make(http.Header, len(cfg.Headers))
	for k, vals := range cfg.Headers {
		hdrs[k] = append([]string(nil), vals...)
	}
	return &HTTPStore{
		baseURL:      raw,
		client:       client,
		headers:      hdrs,
		maxBodyBytes: maxBytes,
	}, nil
}

// Init is a no-op so startup and `pulse inspect` never trigger upstream HTTP calls.
func (s *HTTPStore) Init(context.Context) error { return nil }

// Close is a no-op because the caller owns the injected *http.Client.
func (s *HTTPStore) Close() error { return nil }

// List fetches a filtered, bounded page of incidents from GET /incidents.
func (s *HTTPStore) List(ctx context.Context, filter ListFilter) (IncidentPage, error) {
	if err := ctx.Err(); err != nil {
		return IncidentPage{}, err
	}
	f := filter.Normalize()

	q := url.Values{
		"severity":  {f.Severity},
		"page":      {strconv.Itoa(f.Page)},
		"page_size": {strconv.Itoa(f.PageSize)},
	}
	endpoint := s.baseURL + "/incidents?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return IncidentPage{}, fmt.Errorf("http store: build request: %w", err)
	}
	s.applyHeaders(req)

	// #nosec G704 -- BaseURL is validated at construction time as an explicit configured upstream API.
	resp, err := s.client.Do(req)
	if err != nil {
		return IncidentPage{}, fmt.Errorf("http store: GET /incidents: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return IncidentPage{}, fmt.Errorf("http store: GET /incidents returned HTTP %d", resp.StatusCode)
	}

	var page IncidentPage
	if err := json.NewDecoder(io.LimitReader(resp.Body, s.maxBodyBytes)).Decode(&page); err != nil {
		return IncidentPage{}, fmt.Errorf("http store: decode /incidents: %w", err)
	}

	total := page.Total
	if total < len(page.Items) {
		total = len(page.Items)
	}
	pageNum := page.Page
	if pageNum < 1 {
		pageNum = f.Page
	}
	pageSize := page.PageSize
	if pageSize <= 0 || pageSize > MaxPageSize {
		pageSize = f.PageSize
	}
	return buildPage(page.Items, total, pageNum, pageSize), nil
}

// ListAudit fetches recent audit entries from GET /audit?limit=<n>.
func (s *HTTPStore) ListAudit(ctx context.Context, limit int) ([]AuditRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit = clampAuditLimit(limit)
	endpoint := s.baseURL + "/audit?limit=" + strconv.Itoa(limit)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("http store: build audit request: %w", err)
	}
	s.applyHeaders(req)

	// #nosec G704 -- BaseURL is validated at construction time as an explicit configured upstream API.
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http store: GET /audit: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http store: GET /audit returned HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, s.maxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("http store: read /audit: %w", err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var items []AuditRecord
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, fmt.Errorf("http store: decode /audit array: %w", err)
		}
		if len(items) > limit {
			items = items[:limit]
		}
		return items, nil
	}
	var env struct {
		Items []AuditRecord `json:"items"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("http store: decode /audit envelope: %w", err)
	}
	if len(env.Items) > limit {
		env.Items = env.Items[:limit]
	}
	return env.Items, nil
}

// UpdateStatusWithAudit returns ErrReadOnly because HTTPStore is read-only.
func (s *HTTPStore) UpdateStatusWithAudit(context.Context, string, string, string, string, string) (Incident, AuditRecord, error) {
	return Incident{}, AuditRecord{}, ErrReadOnly
}

func (s *HTTPStore) applyHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json")
	for k, vals := range s.headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
}

// NewIncidentAPIHandler exposes any Repository as a JSON HTTP endpoint
// (GET /incidents and GET /audit) for testing and read-only connector demos.
func NewIncidentAPIHandler(repo Repository) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /incidents", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page, _ := strconv.Atoi(q.Get("page"))
		pageSize, _ := strconv.Atoi(q.Get("page_size"))
		res, err := repo.List(r.Context(), ListFilter{
			Severity: q.Get("severity"),
			Page:     page,
			PageSize: pageSize,
		})
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, context.Canceled) {
				status = http.StatusRequestTimeout
			}
			http.Error(w, err.Error(), status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
	mux.HandleFunc("GET /audit", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, err := repo.ListAudit(r.Context(), limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	return mux
}
