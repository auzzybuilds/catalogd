package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/importer"
	"github.com/verkstaddev/catalogd/internal/store"
)

// ---------------------------------------------------------------------------
// Namespaces
// ---------------------------------------------------------------------------

func (s *Server) handleListNamespaces(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListNamespaces(r.Context(), accessFrom(r))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleCreateNamespace(w http.ResponseWriter, r *http.Request) {
	var in store.NamespaceInput
	if !s.decodeJSON(w, r, &in) {
		return
	}
	ns, err := s.store.CreateNamespace(r.Context(), actorFrom(r), accessFrom(r), in)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ns)
}

func (s *Server) handleGetNamespace(w http.ResponseWriter, r *http.Request) {
	ns, err := s.store.GetNamespace(r.Context(), accessFrom(r), r.PathValue("name"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ns)
}

func (s *Server) handleUpdateNamespace(w http.ResponseWriter, r *http.Request) {
	var patch store.NamespacePatch
	if !s.decodeJSON(w, r, &patch) {
		return
	}
	ns, err := s.store.UpdateNamespace(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("name"), patch)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ns)
}

func (s *Server) handleDeleteNamespace(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteNamespace(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("name")); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Grants
// ---------------------------------------------------------------------------

func (s *Server) handleListGrants(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListGrants(r.Context(), actorFrom(r), accessFrom(r))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleCreateGrant(w http.ResponseWriter, r *http.Request) {
	var in catalog.GrantInput
	if !s.decodeJSON(w, r, &in) {
		return
	}
	g, err := s.store.CreateGrant(r.Context(), actorFrom(r), in)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

func (s *Server) handleDeleteGrant(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_input", "grant id must be a positive integer")
		return
	}
	if err := s.store.DeleteGrant(r.Context(), actorFrom(r), id); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

type createUserRequest struct {
	Username string `json:"username"`
	Role     string `json:"role"`
	Message  string `json:"message"`
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if !accessFrom(r).IsAdmin() {
		writeError(w, http.StatusForbidden, "forbidden", "only admins can list users")
		return
	}
	items, err := s.store.ListUsers(r.Context())
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	u, err := s.store.CreateUser(r.Context(), actorFrom(r), req.Username, req.Role)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) handleGetUser(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	if !accessFrom(r).IsAdmin() && !strings.EqualFold(username, actorFrom(r).Username) {
		writeError(w, http.StatusForbidden, "forbidden", "you can only view your own user")
		return
	}
	u, err := s.store.GetUser(r.Context(), username)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

type updateUserRequest struct {
	Role string `json:"role"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	var req updateUserRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	u, err := s.store.UpdateUserRole(r.Context(), actorFrom(r), r.PathValue("username"), req.Role)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteUser(r.Context(), actorFrom(r), r.PathValue("username")); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Tokens
// ---------------------------------------------------------------------------

type createTokenRequest struct {
	User string `json:"user"`
	Name string `json:"name"`
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListTokens(r.Context(), actorFrom(r), r.URL.Query().Get("user"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var req createTokenRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	t, err := s.store.CreateToken(r.Context(), actorFrom(r), req.User, req.Name)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_input", "token id must be a positive integer")
		return
	}
	if err := s.store.RevokeToken(r.Context(), actorFrom(r), id); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Audit
// ---------------------------------------------------------------------------

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(r, "limit", 100)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	aq := catalog.AuditQuery{
		Actor:        strings.TrimSpace(q.Get("actor")),
		Action:       strings.TrimSpace(q.Get("action")),
		ResourceType: strings.TrimSpace(q.Get("resourceType")),
		ResourceID:   strings.TrimSpace(q.Get("resourceId")),
		Limit:        limit,
		Offset:       offset,
	}
	parseTS := func(key string) (*time.Time, error) {
		v := strings.TrimSpace(q.Get(key))
		if v == "" {
			return nil, nil
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			t, err = time.Parse("2006-01-02", v)
			if err != nil {
				return nil, errors.New("invalid timestamp for " + key + ": use RFC3339 or YYYY-MM-DD")
			}
		}
		return &t, nil
	}
	if aq.Since, err = parseTS("since"); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	if aq.Until, err = parseTS("until"); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	items, total, err := s.store.ListAudit(r.Context(), actorFrom(r), accessFrom(r), aq)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ListResponse[catalog.AuditEntry]{Items: items, Total: total, Limit: clampLimit(limit, 100, 1000), Offset: maxInt(offset, 0)})
}

// ---------------------------------------------------------------------------
// Import
// ---------------------------------------------------------------------------

type importRequest struct {
	Driver    string `json:"driver"`
	DSN       string `json:"dsn"`
	Schema    string `json:"schema"`
	Namespace string `json:"namespace"`
	Owner     string `json:"owner"`
	DryRun    bool   `json:"dryRun"`
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	if !accessFrom(r).IsAdmin() {
		writeError(w, http.StatusForbidden, "forbidden", "only admins can import databases")
		return
	}
	var req importRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	driver := strings.ToLower(strings.TrimSpace(req.Driver))
	if driver == "" {
		driver = "postgres"
	}
	opts := importer.Options{Namespace: strings.ToLower(strings.TrimSpace(req.Namespace)), Owner: strings.TrimSpace(req.Owner), DryRun: req.DryRun, Driver: driver}
	ctx := r.Context()
	var (
		tables []importer.Table
		err    error
	)
	switch driver {
	case "postgres", "postgresql", "pg":
		tables, err = importer.ScanPostgres(ctx, req.DSN, strings.TrimSpace(req.Schema))
		driver = "postgres"
	case "sqlite", "sqlite3":
		tables, err = importer.ScanSQLite(ctx, strings.TrimSpace(req.DSN))
		driver = "sqlite"
	default:
		writeError(w, http.StatusBadRequest, "invalid_input", "unsupported driver: use postgres or sqlite")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "import_failed", err.Error())
		return
	}
	res, err := importer.Apply(ctx, s.store, actorFrom(r), tables, opts)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	res.Driver = driver
	writeJSON(w, http.StatusOK, res)
}

const maxScanTables = 2000

func (s *Server) handleImportSQLite(w http.ResponseWriter, r *http.Request) {
	if !accessFrom(r).IsAdmin() {
		writeError(w, http.StatusForbidden, "forbidden", "only admins can import databases")
		return
	}
	q := r.URL.Query()
	dryRun, err := queryBool(r, "dryRun")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	opts := importer.Options{
		Namespace: strings.ToLower(strings.TrimSpace(q.Get("namespace"))),
		Owner:     strings.TrimSpace(q.Get("owner")),
		DryRun:    dryRun != nil && *dryRun,
		Driver:    "sqlite",
	}
	// Stream the uploaded SQLite file to a private temp file.
	r.Body = http.MaxBytesReader(w, r.Body, maxSQLiteBody)
	tmp, err := os.CreateTemp("", "catalogd-import-*.db")
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	n, copyErr := io.Copy(tmp, r.Body)
	closeErr := tmp.Close()
	if copyErr != nil {
		var mbe *http.MaxBytesError
		if errors.As(copyErr, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "SQLite upload exceeds 256 MiB")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_input", "could not read upload: "+copyErr.Error())
		return
	}
	if closeErr != nil {
		s.internalError(w, r, closeErr)
		return
	}
	if n == 0 {
		writeError(w, http.StatusBadRequest, "invalid_input", "request body is empty: send the SQLite database file as the raw body")
		return
	}
	// SQLite files start with "SQLite format 3\x00".
	head := make([]byte, 16)
	f, err := os.Open(tmpName)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	_, _ = io.ReadFull(f, head)
	f.Close()
	if string(head) != "SQLite format 3\x00" {
		writeError(w, http.StatusBadRequest, "import_failed", "uploaded file is not a SQLite database")
		return
	}
	tables, err := importer.ScanSQLite(r.Context(), tmpName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "import_failed", err.Error())
		return
	}
	if len(tables) > maxScanTables {
		writeError(w, http.StatusBadRequest, "invalid_input", "database has too many tables (limit 2000)")
		return
	}
	res, err := importer.Apply(r.Context(), s.store, actorFrom(r), tables, opts)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	res.Driver = "sqlite"
	writeJSON(w, http.StatusOK, res)
}
