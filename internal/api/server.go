// Package api implements the Catalogd HTTP API, authentication middleware and
// static dashboard serving.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/store"
)

const (
	maxJSONBody    = 2 << 20   // 2 MiB for JSON requests
	maxSQLiteBody  = 256 << 20 // 256 MiB for SQLite import uploads
	defaultTimeout = 60 * time.Second
)

type ctxKey int

const (
	ctxActor ctxKey = iota
	ctxAccess
)

// Options configures the API server.
type Options struct {
	StaticFS fs.FS  // dashboard static files (may be nil)
	OpenAPI  []byte // OpenAPI specification served at /openapi.yaml
	Logger   *slog.Logger
	Version  string
}

// Server is the HTTP API server.
type Server struct {
	store   *store.Store
	mux     *http.ServeMux
	opts    Options
	log     *slog.Logger
	started time.Time
	handler http.Handler
}

// New builds a Server and wires all routes.
func New(st *store.Store, opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.Version == "" {
		opts.Version = catalog.Version
	}
	s := &Server{store: st, mux: http.NewServeMux(), opts: opts, log: opts.Logger, started: time.Now()}
	s.routes()
	// jsonErrorHandler sits inside the middleware so status logging and cache
	// headers still apply to the JSON 404/405 bodies it produces.
	s.handler = s.withMiddleware(jsonErrorHandler{mux: s.mux})
	return s
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) routes() {
	m := s.mux
	// Public endpoints
	m.HandleFunc("GET /healthz", s.handleHealth)
	m.HandleFunc("GET /api/v1/meta", s.handleMeta)
	m.HandleFunc("GET /openapi.yaml", s.handleOpenAPI)
	m.HandleFunc("GET /docs", s.handleDocs)
	if s.opts.StaticFS != nil {
		fileServer := http.StripPrefix("/static/", http.FileServer(http.FS(s.opts.StaticFS)))
		m.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Embedded assets carry no validator; always serve the bundled copy.
			w.Header().Set("Cache-Control", "no-store")
			fileServer.ServeHTTP(w, r)
		}))
		m.HandleFunc("GET /{$}", s.handleIndex)
		m.HandleFunc("GET /favicon.svg", s.handleFavicon)
	} else {
		m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"name": "catalogd", "version": s.opts.Version, "docs": "/openapi.yaml"})
		})
	}

	// Authenticated API
	api := func(pattern string, h http.HandlerFunc) {
		m.Handle(pattern, s.requireAuth(h))
	}
	api("GET /api/v1/me", s.handleMe)
	api("GET /api/v1/stats", s.handleStats)
	api("GET /api/v1/checks/failing", s.handleFailingChecks)

	api("GET /api/v1/assets", s.handleListAssets)
	api("POST /api/v1/assets", s.handleCreateAsset)
	api("GET /api/v1/assets/{namespace}/{name}", s.handleGetAsset)
	api("PATCH /api/v1/assets/{namespace}/{name}", s.handleUpdateAsset)
	api("PUT /api/v1/assets/{namespace}/{name}", s.handleUpdateAsset)
	api("DELETE /api/v1/assets/{namespace}/{name}", s.handleDeleteAsset)
	api("GET /api/v1/assets/{namespace}/{name}/versions", s.handleListVersions)
	api("GET /api/v1/assets/{namespace}/{name}/versions/{version}", s.handleGetVersion)
	api("GET /api/v1/assets/{namespace}/{name}/lineage", s.handleAssetLineage)
	api("GET /api/v1/assets/{namespace}/{name}/checks", s.handleListChecks)
	api("POST /api/v1/assets/{namespace}/{name}/checks", s.handleCreateCheck)
	api("PATCH /api/v1/assets/{namespace}/{name}/checks/{id}", s.handleUpdateCheck)
	api("DELETE /api/v1/assets/{namespace}/{name}/checks/{id}", s.handleDeleteCheck)
	api("GET /api/v1/assets/{namespace}/{name}/checks/{id}/runs", s.handleListCheckRuns)
	api("POST /api/v1/assets/{namespace}/{name}/checks/{id}/runs", s.handleRecordCheckRun)

	api("POST /api/v1/lineage/sql", s.handleLineageSQL)
	api("GET /api/v1/search", s.handleSearch)

	api("GET /api/v1/namespaces", s.handleListNamespaces)
	api("POST /api/v1/namespaces", s.handleCreateNamespace)
	api("GET /api/v1/namespaces/{name}", s.handleGetNamespace)
	api("PATCH /api/v1/namespaces/{name}", s.handleUpdateNamespace)
	api("DELETE /api/v1/namespaces/{name}", s.handleDeleteNamespace)

	api("GET /api/v1/grants", s.handleListGrants)
	api("POST /api/v1/grants", s.handleCreateGrant)
	api("DELETE /api/v1/grants/{id}", s.handleDeleteGrant)

	api("GET /api/v1/users", s.handleListUsers)
	api("POST /api/v1/users", s.handleCreateUser)
	api("GET /api/v1/users/{username}", s.handleGetUser)
	api("PATCH /api/v1/users/{username}", s.handleUpdateUser)
	api("DELETE /api/v1/users/{username}", s.handleDeleteUser)

	api("GET /api/v1/tokens", s.handleListTokens)
	api("POST /api/v1/tokens", s.handleCreateToken)
	api("DELETE /api/v1/tokens/{id}", s.handleRevokeToken)

	api("GET /api/v1/audit", s.handleListAudit)
	api("POST /api/v1/import", s.handleImport)
	api("POST /api/v1/import/sqlite", s.handleImportSQLite)
}

// ---------------------------------------------------------------------------
// Middleware
// ---------------------------------------------------------------------------

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		h := rec.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		defer func() {
			if p := recover(); p != nil {
				s.log.Error("panic in handler", "panic", fmt.Sprint(p), "path", r.URL.Path)
				if rec.status == 0 {
					writeError(rec, http.StatusInternalServerError, "internal_error", "internal server error")
				}
			}
			s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "bytes", rec.bytes, "duration_ms", float64(time.Since(start).Microseconds())/1000.0, "ip", clientIP(r))
		}()
		if apiPath(r.URL.Path) {
			rec.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(rec, r)
	})
}

func apiPath(p string) bool {
	return strings.HasPrefix(p, "/api/") || p == "/healthz"
}

// jsonErrorHandler converts the plain-text 404 and 405 responses generated by
// http.ServeMux into the API's JSON error envelope. Responses written by
// handlers themselves (including JSON 404/405 bodies) pass through unchanged.
type jsonErrorHandler struct{ mux *http.ServeMux }

func (h jsonErrorHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	jw := &jsonErrorWriter{ResponseWriter: w}
	h.mux.ServeHTTP(jw, r)
	jw.finish(w)
}

// jsonErrorWriter buffers only 404/405 responses whose body is not already a
// JSON object, so it never delays streaming or successful responses.
type jsonErrorWriter struct {
	http.ResponseWriter
	status  int
	buf     []byte
	swallow bool
	hdrDone bool
}

func (w *jsonErrorWriter) WriteHeader(code int) {
	if w.hdrDone {
		return
	}
	w.hdrDone = true
	w.status = code
	if code == http.StatusNotFound || code == http.StatusMethodNotAllowed {
		w.swallow = true
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *jsonErrorWriter) Write(p []byte) (int, error) {
	if !w.hdrDone {
		w.WriteHeader(http.StatusOK)
	}
	if w.swallow {
		w.buf = append(w.buf, p...)
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

func (w *jsonErrorWriter) finish(dst http.ResponseWriter) {
	if !w.swallow {
		return
	}
	if trimmed := bytes.TrimSpace(w.buf); len(trimmed) > 0 && trimmed[0] == '{' {
		dst.Header().Set("Content-Type", "application/json; charset=utf-8")
		dst.WriteHeader(w.status)
		_, _ = dst.Write(w.buf)
		return
	}
	code, msg := "not_found", "no API route matches this path"
	if w.status == http.StatusMethodNotAllowed {
		code, msg = "method_not_allowed", "this method is not allowed for this path"
	}
	writeError(dst, w.status, code, msg)
}

func (s *Server) requireAuth(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := bearerToken(r)
		actor, err := s.store.Authenticate(r.Context(), raw)
		if err != nil {
			if errors.Is(err, store.ErrUnauthorized) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="catalogd"`)
				writeError(w, http.StatusUnauthorized, "unauthorized", store.FormatError(err))
				return
			}
			s.internalError(w, r, err)
			return
		}
		actor.IP = clientIP(r)
		access, err := s.store.AccessFor(r.Context(), *actor)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		ctx := context.WithValue(r.Context(), ctxActor, *actor)
		ctx = context.WithValue(ctx, ctxAccess, access)
		h(w, r.WithContext(ctx))
	})
}

func bearerToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		parts := strings.SplitN(h, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
	}
	return strings.TrimSpace(r.Header.Get("X-API-Key"))
}

func actorFrom(r *http.Request) store.Actor {
	a, _ := r.Context().Value(ctxActor).(store.Actor)
	return a
}

func accessFrom(r *http.Request) *store.Access {
	a, _ := r.Context().Value(ctxAccess).(*store.Access)
	if a == nil {
		return &store.Access{}
	}
	return a
}

// ---------------------------------------------------------------------------
// Response helpers
// ---------------------------------------------------------------------------

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("internal error", "path", r.URL.Path, "error", err.Error())
	writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
}

// respondError maps store sentinel errors to HTTP status codes.
func (s *Server) respondError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_input", store.FormatError(err))
	case errors.Is(err, store.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized", store.FormatError(err))
	case errors.Is(err, store.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", store.FormatError(err))
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", store.FormatError(err))
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", store.FormatError(err))
	default:
		s.internalError(w, r, err)
	}
}

// decodeJSON reads a bounded JSON request body into dst.
func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		if mt := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0])); mt != "application/json" && !strings.HasSuffix(mt, "+json") {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
			return false
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body is too large")
			return false
		}
		if errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", "request body is required")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON body: "+err.Error())
		return false
	}
	// Reject trailing non-whitespace data.
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must contain a single JSON object")
		return false
	}
	return true
}

func queryInt(r *http.Request, key string, def int) (int, error) {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("query parameter %q must be an integer", key)
	}
	return n, nil
}

func queryBool(r *http.Request, key string) (*bool, error) {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return nil, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return nil, fmt.Errorf("query parameter %q must be true or false", key)
	}
	return &b, nil
}

func pathInt(r *http.Request, key string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// ---------------------------------------------------------------------------
// Generic handlers
// ---------------------------------------------------------------------------

// ListResponse is the standard paginated list envelope.
type ListResponse[T any] struct {
	Items  []T `json:"items"`
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DB().PingContext(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "unhealthy", "database is not reachable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": s.opts.Version, "uptimeSeconds": int64(time.Since(s.started).Seconds())})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"name": "catalogd", "version": s.opts.Version, "apiVersion": "v1",
		"auth": "bearer token via Authorization header or X-API-Key", "openapi": "/openapi.yaml",
	})
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	if len(s.opts.OpenAPI) == 0 {
		writeError(w, http.StatusNotFound, "not_found", "OpenAPI specification is not bundled")
		return
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.opts.OpenAPI)
}

func (s *Server) handleDocs(w http.ResponseWriter, r *http.Request) {
	html := `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Catalogd API</title>
<style>body{font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;max-width:760px;margin:48px auto;padding:0 20px;color:#1c2430;line-height:1.55}h1{font-size:28px}code,pre{background:#f1f4f8;border-radius:6px}code{padding:2px 6px}pre{padding:14px;overflow:auto}a{color:#2563eb}</style></head>
<body><h1>Catalogd API</h1><p>The full OpenAPI 3.1 specification is available at <a href="/openapi.yaml"><code>/openapi.yaml</code></a>. Import it into Postman, Insomnia, Swagger Editor or any OpenAPI viewer.</p>
<p>All endpoints except <code>/healthz</code>, <code>/api/v1/meta</code> and <code>/openapi.yaml</code> need an API token:</p>
<pre>curl -H "Authorization: Bearer $CATALOGD_TOKEN" http://localhost:8080/api/v1/assets</pre>
<p>The dashboard is served at <a href="/">/</a>.</p></body></html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(html))
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if s.opts.StaticFS == nil {
		writeError(w, http.StatusNotFound, "not_found", "dashboard is not bundled in this build")
		return
	}
	data, err := fs.ReadFile(s.opts.StaticFS, "index.html")
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "dashboard is not bundled in this build")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	if s.opts.StaticFS != nil {
		if data, err := fs.ReadFile(s.opts.StaticFS, "favicon.svg"); err == nil {
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write(data)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	actor := actorFrom(r)
	access := accessFrom(r)
	grants := access.Grants
	if grants == nil {
		grants = []catalog.Grant{}
	}
	// createAsset mirrors the create policy: admins and editors can always
	// create, and other roles can create where they hold a namespace write or
	// admin grant. A plain read grant does not allow creating assets.
	canCreate := access.IsAdmin() || actor.Role == catalog.RoleEditor
	for _, g := range grants {
		if g.ScopeType == catalog.ScopeNamespace && (g.Permission == catalog.PermWrite || g.Permission == catalog.PermAdmin) {
			canCreate = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username": actor.Username, "role": actor.Role, "authType": actor.Type,
		"grants": grants, "permissions": map[string]bool{
			"createAsset":  canCreate,
			"manageGrants": access.IsAdmin(), "readAudit": access.CanReadAudit(),
			"manageUsers": access.IsAdmin(), "import": access.IsAdmin(),
		},
	})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.Stats(r.Context(), accessFrom(r))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	st.UptimeSeconds = int64(time.Since(s.started).Seconds())
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleFailingChecks(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	items, err := s.store.ListFailingChecks(r.Context(), accessFrom(r), limit)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}
