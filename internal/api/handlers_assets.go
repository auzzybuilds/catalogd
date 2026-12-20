package api

import (
	"net/http"
	"strings"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/store"
)

func (s *Server) handleListAssets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(r, "limit", 50)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	f := store.AssetFilter{
		Namespace: strings.ToLower(strings.TrimSpace(q.Get("namespace"))),
		Type:      strings.ToLower(strings.TrimSpace(q.Get("type"))),
		Owner:     strings.TrimSpace(q.Get("owner")),
		Tag:       strings.ToLower(strings.TrimSpace(q.Get("tag"))),
		Health:    strings.ToLower(strings.TrimSpace(q.Get("health"))),
		Sort:      strings.ToLower(strings.TrimSpace(q.Get("sort"))),
		Limit:     limit,
		Offset:    offset,
	}
	if f.Type != "" && !catalog.ValidType(catalog.AssetType(f.Type)) {
		writeError(w, http.StatusBadRequest, "invalid_input", "invalid type filter: "+f.Type)
		return
	}
	switch f.Health {
	case "", catalog.HealthHealthy, catalog.HealthFailing, catalog.HealthPending, catalog.HealthUnknown:
	default:
		writeError(w, http.StatusBadRequest, "invalid_input", "invalid health filter: use healthy, failing, pending or unknown")
		return
	}
	items, total, err := s.store.ListAssets(r.Context(), accessFrom(r), f)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	if items == nil {
		items = []catalog.Asset{}
	}
	writeJSON(w, http.StatusOK, ListResponse[catalog.Asset]{Items: items, Total: total, Limit: clampLimit(limit, 50, 1000), Offset: maxInt(offset, 0)})
}

func clampLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (s *Server) handleCreateAsset(w http.ResponseWriter, r *http.Request) {
	var in catalog.AssetInput
	if !s.decodeJSON(w, r, &in) {
		return
	}
	a, err := s.store.CreateAsset(r.Context(), actorFrom(r), accessFrom(r), in)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *Server) handleGetAsset(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetAsset(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) handleUpdateAsset(w http.ResponseWriter, r *http.Request) {
	var patch catalog.AssetPatch
	if !s.decodeJSON(w, r, &patch) {
		return
	}
	a, err := s.store.UpdateAsset(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), patch)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) handleDeleteAsset(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteAsset(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name")); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListVersions(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListVersions(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleGetVersion(w http.ResponseWriter, r *http.Request) {
	v, ok := pathInt(r, "version")
	if !ok || v <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_input", "version must be a positive integer")
		return
	}
	ver, err := s.store.GetVersion(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), int(v))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ver)
}

func (s *Server) handleAssetLineage(w http.ResponseWriter, r *http.Request) {
	depth, err := queryInt(r, "depth", 3)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	if depth < 1 || depth > 10 {
		writeError(w, http.StatusBadRequest, "invalid_input", "depth must be between 1 and 10")
		return
	}
	columns, err := queryBool(r, "columns")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	g, err := s.store.GetLineage(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), r.URL.Query().Get("direction"), depth, columns != nil && *columns)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

type lineageSQLRequest struct {
	SQL    string `json:"sql"`
	Target string `json:"target"`
}

func (s *Server) handleLineageSQL(w http.ResponseWriter, r *http.Request) {
	var req lineageSQLRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	res, err := s.store.ApplySQLLineage(r.Context(), actorFrom(r), accessFrom(r), req.SQL, req.Target)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	status := http.StatusCreated
	if res.Preview {
		status = http.StatusOK
	}
	writeJSON(w, status, res)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(r, "limit", 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	sq := catalog.SearchQuery{
		Q:         q.Get("q"),
		Namespace: strings.ToLower(strings.TrimSpace(q.Get("namespace"))),
		Owner:     strings.TrimSpace(q.Get("owner")),
		Health:    strings.ToLower(strings.TrimSpace(q.Get("health"))),
		Limit:     limit,
		Offset:    offset,
	}
	for _, raw := range q["type"] {
		for _, part := range strings.Split(raw, ",") {
			part = strings.ToLower(strings.TrimSpace(part))
			if part == "" {
				continue
			}
			if !catalog.ValidType(catalog.AssetType(part)) {
				writeError(w, http.StatusBadRequest, "invalid_input", "invalid type filter: "+part)
				return
			}
			sq.Types = append(sq.Types, catalog.AssetType(part))
		}
	}
	for _, raw := range q["tag"] {
		for _, part := range strings.Split(raw, ",") {
			part = strings.ToLower(strings.TrimSpace(part))
			if part != "" {
				sq.Tags = append(sq.Tags, part)
			}
		}
	}
	hasChecks, err := queryBool(r, "hasChecks")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	sq.HasChecks = hasChecks
	res, err := s.store.Search(r.Context(), accessFrom(r), sq)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---------------------------------------------------------------------------
// Quality checks
// ---------------------------------------------------------------------------

func (s *Server) handleListChecks(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListChecks(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleCreateCheck(w http.ResponseWriter, r *http.Request) {
	var in catalog.CheckInput
	if !s.decodeJSON(w, r, &in) {
		return
	}
	c, err := s.store.CreateCheck(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), in)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_input", "check id must be a positive integer")
		return
	}
	var patch store.CheckPatch
	if !s.decodeJSON(w, r, &patch) {
		return
	}
	c, err := s.store.UpdateCheck(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), id, patch)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleDeleteCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_input", "check id must be a positive integer")
		return
	}
	if err := s.store.DeleteCheck(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), id); err != nil {
		s.respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListCheckRuns(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_input", "check id must be a positive integer")
		return
	}
	limit, err := queryInt(r, "limit", 50)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	items, err := s.store.ListCheckRuns(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), id, limit)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleRecordCheckRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_input", "check id must be a positive integer")
		return
	}
	var in catalog.CheckRunInput
	if !s.decodeJSON(w, r, &in) {
		return
	}
	run, err := s.store.RecordCheckRun(r.Context(), actorFrom(r), accessFrom(r), r.PathValue("namespace"), r.PathValue("name"), id, in)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}
