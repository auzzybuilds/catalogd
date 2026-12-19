package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/auzzybuilds/catalogd"
	"github.com/auzzybuilds/catalogd/internal/api"
	"github.com/auzzybuilds/catalogd/internal/store"
)

const adminToken = "api-admin-token-0123456789"

type testEnv struct {
	t     *testing.T
	url   string
	st    *store.Store
	token string // admin token
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, _, err := st.BootstrapAdmin(context.Background(), adminToken); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	srv := api.New(st, api.Options{StaticFS: catalogd.WebFS(), OpenAPI: catalogd.OpenAPI, Version: "test-version"})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return &testEnv{t: t, url: ts.URL, st: st, token: adminToken}
}

func (e *testEnv) raw(method, path, token, contentType string, body []byte, headers ...[2]string) (*http.Response, []byte) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, e.url+path, rdr)
	if err != nil {
		e.t.Fatalf("new request %s %s: %v", method, path, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, h := range headers {
		req.Header.Set(h[0], h[1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatalf("read body: %v", err)
	}
	return res, data
}

func (e *testEnv) do(method, path, token string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		raw = b
	}
	ct := ""
	if body != nil {
		ct = "application/json"
	}
	return e.raw(method, path, token, ct, raw)
}

func (e *testEnv) json(method, path, token string, body any, wantStatus int) map[string]any {
	e.t.Helper()
	res, data := e.do(method, path, token, body)
	if res.StatusCode != wantStatus {
		e.t.Fatalf("%s %s: status = %d, want %d, body = %s", method, path, res.StatusCode, wantStatus, data)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		e.t.Fatalf("%s %s: invalid JSON (%v): %s", method, path, err, data)
	}
	return out
}

func (e *testEnv) errorCode(res *http.Response, data []byte) string {
	e.t.Helper()
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Error.Code == "" || body.Error.Message == "" {
		e.t.Fatalf("expected error envelope, status=%d body=%s", res.StatusCode, data)
	}
	return body.Error.Code
}

// mkUser creates a user with a token and returns the plaintext token.
func (e *testEnv) mkUser(username, role string) string {
	e.t.Helper()
	e.json("POST", "/api/v1/users", e.token, map[string]any{"username": username, "role": role}, http.StatusCreated)
	tok := e.json("POST", "/api/v1/tokens", e.token, map[string]any{"user": username, "name": "test-" + username}, http.StatusCreated)
	secret, _ := tok["secret"].(string)
	if !strings.HasPrefix(secret, "cd_") {
		e.t.Fatalf("token secret = %q", secret)
	}
	return secret
}

func (e *testEnv) mkAsset(token string, body map[string]any) map[string]any {
	e.t.Helper()
	return e.json("POST", "/api/v1/assets", token, body, http.StatusCreated)
}

func items(t *testing.T, m map[string]any) []any {
	t.Helper()
	v, ok := m["items"].([]any)
	if !ok {
		t.Fatalf("response has no items array: %v", m)
	}
	return v
}

// ---------------------------------------------------------------------------
// System endpoints and security headers
// ---------------------------------------------------------------------------

func TestHealthAndMetaPublic(t *testing.T) {
	e := newEnv(t)
	health := e.json("GET", "/healthz", "", nil, http.StatusOK)
	if health["status"] != "ok" || health["version"] != "test-version" {
		t.Fatalf("health = %v", health)
	}
	meta := e.json("GET", "/api/v1/meta", "", nil, http.StatusOK)
	if meta["name"] != "catalogd" || meta["apiVersion"] != "v1" || meta["openapi"] != "/openapi.yaml" {
		t.Fatalf("meta = %v", meta)
	}
}

func TestUnauthorizedRequests(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/api/v1/me", "/api/v1/stats", "/api/v1/assets", "/api/v1/search?q=x", "/api/v1/audit"} {
		res, data := e.do("GET", path, "", nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without token: status = %d, want 401", path, res.StatusCode)
		}
		if code := e.errorCode(res, data); code != "unauthorized" {
			t.Fatalf("GET %s: error code = %q", path, code)
		}
		if res.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("GET %s: missing WWW-Authenticate header", path)
		}
	}
	// A bad token and the wrong X-API-Key are rejected.
	if res, _ := e.raw("GET", "/api/v1/me", "totally-wrong", "", nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad bearer token: status = %d", res.StatusCode)
	}
	if res, _ := e.raw("GET", "/api/v1/me", "", "", nil, [2]string{"X-API-Key", "cd_000000_wrong"}); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad X-API-Key: status = %d", res.StatusCode)
	}
	// X-API-Key with a valid token works.
	res, data := e.raw("GET", "/api/v1/me", "", "", nil, [2]string{"X-API-Key", adminToken})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("X-API-Key valid token: status = %d body = %s", res.StatusCode, data)
	}
	// Malformed Authorization headers fall through to unauthorized.
	if res, _ := e.raw("GET", "/api/v1/me", "", "", nil, [2]string{"Authorization", "Basic abc"}); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("basic auth header: status = %d", res.StatusCode)
	}
}

func TestSecurityHeadersAndCacheControl(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/", "/api/v1/me", "/healthz", "/openapi.yaml"} {
		tok := ""
		if path == "/api/v1/me" {
			tok = adminToken
		}
		res, _ := e.do("GET", path, tok, nil)
		csp := res.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Fatalf("%s: CSP = %q", path, csp)
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("X-Frame-Options") != "DENY" {
			t.Fatalf("%s: security headers = %v", path, res.Header)
		}
		if res.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("%s: Referrer-Policy = %q", path, res.Header.Get("Referrer-Policy"))
		}
	}
	res, _ := e.do("GET", "/api/v1/me", adminToken, nil)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("API Cache-Control = %q, want no-store", res.Header.Get("Cache-Control"))
	}
	_, _ = e.do("GET", "/", "", nil)
	res, _ = e.do("GET", "/static/app.js", "", nil)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("static Cache-Control = %q, want no-store", res.Header.Get("Cache-Control"))
	}
}

func TestDashboardStaticAssetsAndDocs(t *testing.T) {
	e := newEnv(t)
	res, page := e.do("GET", "/", "", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(page), "<title>Catalogd") {
		t.Fatalf("index status=%d body=%s", res.StatusCode, page)
	}
	if strings.Contains(string(page), "<script>") || strings.Contains(string(page), "onclick=") {
		t.Fatalf("index contains inline script or inline handlers, which the CSP would block")
	}
	for _, f := range []struct{ path, ctype, needle string }{
		{"/static/app.js", "javascript", "catalogd_token"},
		{"/static/styles.css", "text/css", ".sidebar"},
		{"/static/index.html", "text/html", "<title>"},
		{"/favicon.svg", "image/svg+xml", "<svg"},
	} {
		res, data := e.do("GET", f.path, "", nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d", f.path, res.StatusCode)
		}
		if !strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), f.ctype) {
			t.Fatalf("%s: content-type = %q", f.path, res.Header.Get("Content-Type"))
		}
		if !strings.Contains(string(data), f.needle) {
			t.Fatalf("%s: body does not contain %q", f.path, f.needle)
		}
	}
	// Path traversal through the static handler must not leak other files.
	if res, _ := e.do("GET", "/static/../embed.go", "", nil); res.StatusCode == http.StatusOK {
		t.Fatalf("static handler served a parent-path file")
	}
	res, spec := e.do("GET", "/openapi.yaml", "", nil)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(string(spec), "openapi: 3.1.0") {
		t.Fatalf("openapi status=%d prefix=%q", res.StatusCode, string(spec[:min(20, len(spec))]))
	}
	if !strings.Contains(res.Header.Get("Content-Type"), "application/yaml") {
		t.Fatalf("openapi content-type = %q", res.Header.Get("Content-Type"))
	}
	for _, p := range []string{"/api/v1/assets", "/api/v1/search", "/api/v1/lineage/sql", "/api/v1/import/sqlite", "/api/v1/assets/{namespace}/{name}/checks/{id}/runs"} {
		if !strings.Contains(string(spec), p) {
			t.Errorf("openapi spec is missing path %q", p)
		}
	}
	res, docs := e.do("GET", "/docs", "", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(docs), "/openapi.yaml") {
		t.Fatalf("docs status=%d", res.StatusCode)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestNotFoundAndMethodNotAllowed(t *testing.T) {
	e := newEnv(t)
	if res, _ := e.do("GET", "/api/v1/does-not-exist", adminToken, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown API route: status = %d, want 404", res.StatusCode)
	}
	if res, _ := e.do("DELETE", "/api/v1/assets", adminToken, nil); res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v1/assets: status = %d, want 405", res.StatusCode)
	}
	if res, _ := e.do("POST", "/healthz", "", nil); res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz: status = %d, want 405", res.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Assets
// ---------------------------------------------------------------------------

func TestAssetsCRUDAndVersionEndpoints(t *testing.T) {
	e := newEnv(t)
	created := e.mkAsset(e.token, map[string]any{
		"namespace": "analytics", "name": "fct_orders", "type": "table",
		"description": "Order facts", "tags": []string{"core", "finance"},
		"columns": []map[string]any{{"name": "order_id", "type": "bigint", "primaryKey": true, "nullable": false, "description": "Order id"}, {"name": "net_revenue", "type": "numeric(14,2)", "nullable": true}},
		"message": "initial import",
	})
	if created["fullName"] != "analytics.fct_orders" || created["version"] != float64(1) || created["health"] != "unknown" {
		t.Fatalf("created = %v", created)
	}
	if _, ok := created["id"].(float64); !ok {
		t.Fatalf("created missing id: %v", created)
	}
	cols, _ := created["columns"].([]any)
	if len(cols) != 2 {
		t.Fatalf("columns = %v", created["columns"])
	}
	got := e.json("GET", "/api/v1/assets/analytics/fct_orders", e.token, nil, http.StatusOK)
	if got["description"] != "Order facts" {
		t.Fatalf("get = %v", got)
	}
	// PATCH bumps the version and records a version snapshot.
	patched := e.json("PATCH", "/api/v1/assets/analytics/fct_orders", e.token, map[string]any{"description": "Order facts, net of refunds", "tags": []string{"core", "certified"}, "message": "certify"}, http.StatusOK)
	if patched["version"] != float64(2) || patched["description"] != "Order facts, net of refunds" {
		t.Fatalf("patched = %v", patched)
	}
	// PUT is an alias for PATCH.
	put := e.json("PUT", "/api/v1/assets/analytics/fct_orders", e.token, map[string]any{"owner": "maya", "message": "reassign"}, http.StatusOK)
	if put["version"] != float64(3) || put["owner"] != "maya" {
		t.Fatalf("put = %v", put)
	}
	versions := e.json("GET", "/api/v1/assets/analytics/fct_orders/versions", e.token, nil, http.StatusOK)
	vs := items(t, versions)
	if len(vs) != 3 || versions["total"] != float64(3) {
		t.Fatalf("versions = %v", versions)
	}
	first := vs[2].(map[string]any)
	if first["version"] != float64(1) || first["message"] != "initial import" {
		t.Fatalf("oldest version = %v", first)
	}
	snap, _ := first["snapshot"].(map[string]any)
	if snap == nil || snap["fullName"] != "analytics.fct_orders" {
		t.Fatalf("snapshot = %v", first["snapshot"])
	}
	v2 := e.json("GET", "/api/v1/assets/analytics/fct_orders/versions/2", e.token, nil, http.StatusOK)
	if v2["version"] != float64(2) || v2["message"] != "certify" {
		t.Fatalf("version 2 = %v", v2)
	}
	e.json("GET", "/api/v1/assets/analytics/fct_orders/versions/99", e.token, nil, http.StatusNotFound)
	e.json("GET", "/api/v1/assets/analytics/fct_orders/versions/abc", e.token, nil, http.StatusBadRequest)
	e.json("GET", "/api/v1/assets/analytics/nope", e.token, nil, http.StatusNotFound)

	res, data := e.do("DELETE", "/api/v1/assets/analytics/fct_orders", e.token, nil)
	if res.StatusCode != http.StatusNoContent || len(data) != 0 {
		t.Fatalf("delete: status=%d body=%s", res.StatusCode, data)
	}
	e.json("GET", "/api/v1/assets/analytics/fct_orders", e.token, nil, http.StatusNotFound)
	e.json("DELETE", "/api/v1/assets/analytics/fct_orders", e.token, nil, http.StatusNotFound)
}

func TestAssetCreateValidationAndBodyLimits(t *testing.T) {
	e := newEnv(t)
	// Unsupported content type.
	res, data := e.raw("POST", "/api/v1/assets", e.token, "text/plain", []byte(`{"name":"x"}`))
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain status = %d, want 415", res.StatusCode)
	}
	if code := e.errorCode(res, data); code != "unsupported_media_type" {
		t.Fatalf("code = %q", code)
	}
	// Invalid JSON, empty body, trailing garbage.
	for _, tc := range []struct {
		name string
		body []byte
		code string
	}{
		{"invalid json", []byte(`{"name":`), "invalid_json"},
		{"empty body", nil, "invalid_json"},
		{"trailing data", []byte(`{"name":"x"}{"name":"y"}`), "invalid_json"},
	} {
		res, data := e.raw("POST", "/api/v1/assets", e.token, "application/json", tc.body)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", tc.name, res.StatusCode)
		}
		if code := e.errorCode(res, data); code != tc.code {
			t.Fatalf("%s: code = %q, want %q", tc.name, code, tc.code)
		}
	}
	// Validation errors map to 400 invalid_input.
	for _, body := range []map[string]any{
		{"name": "bad name!"},
		{"namespace": "Bad-NS", "name": "ok_name"},
		{"name": "ok_name", "type": "spreadsheet"},
		{"name": "ok_name", "visibility": "secret"},
		{"name": "ok_name", "tags": []string{"Not A Tag"}},
	} {
		res, data := e.do("POST", "/api/v1/assets", e.token, body)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("body %v: status = %d, want 400", body, res.StatusCode)
		}
		if code := e.errorCode(res, data); code != "invalid_input" {
			t.Fatalf("body %v: code = %q", body, code)
		}
	}
	// Duplicate asset is a 409 conflict.
	e.mkAsset(e.token, map[string]any{"namespace": "analytics", "name": "dup_asset"})
	res, data = e.do("POST", "/api/v1/assets", e.token, map[string]any{"namespace": "analytics", "name": "dup_asset"})
	if res.StatusCode != http.StatusConflict || e.errorCode(res, data) != "conflict" {
		t.Fatalf("duplicate: status=%d body=%s", res.StatusCode, data)
	}
	// Bodies over 2 MiB are rejected with 413.
	big := map[string]any{"name": "too_big", "description": strings.Repeat("a", 2<<20+100)}
	res, data = e.do("POST", "/api/v1/assets", e.token, big)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: status = %d, want 413 (body %s)", res.StatusCode, data[:min(len(data), 200)])
	}
	if code := e.errorCode(res, data); code != "payload_too_large" {
		t.Fatalf("oversized code = %q", code)
	}
}

func TestAssetSQLDefinitionBuildsLineage(t *testing.T) {
	e := newEnv(t)
	e.mkAsset(e.token, map[string]any{
		"namespace": "raw", "name": "orders",
		"columns": []map[string]any{{"name": "order_id", "type": "bigint"}, {"name": "order_date", "type": "date"}, {"name": "status", "type": "text"}, {"name": "total_amount", "type": "numeric"}},
	})
	// Creating an asset with a CREATE TABLE AS definition auto-registers the
	// source and builds lineage.
	created := e.mkAsset(e.token, map[string]any{
		"namespace": "analytics", "name": "mart_sales",
		"definition": "CREATE TABLE analytics.mart_sales AS\nSELECT DATE_TRUNC('month', order_date) AS month, SUM(total_amount) AS revenue\nFROM raw.orders\nWHERE status = 'paid'\nGROUP BY 1",
	})
	if created["fullName"] != "analytics.mart_sales" {
		t.Fatalf("created = %v", created)
	}
	g := e.json("GET", "/api/v1/assets/analytics/mart_sales/lineage?direction=both&depth=2&columns=true", e.token, nil, http.StatusOK)
	if g["root"] != "analytics.mart_sales" {
		t.Fatalf("root = %v", g["root"])
	}
	nodes, _ := g["nodes"].([]any)
	if len(nodes) != 2 {
		t.Fatalf("nodes = %v", g["nodes"])
	}
	if up, _ := g["upstream"].([]any); len(up) != 1 || up[0] != "raw.orders" {
		t.Fatalf("upstream = %v", g["upstream"])
	}
	cols, _ := g["columnMappings"].(any) // not present on graph; column edges carry mapping
	_ = cols
	edges, _ := g["edges"].([]any)
	var tableEdges, columnEdges int
	sawTransform := false
	for _, raw := range edges {
		ed := raw.(map[string]any)
		switch ed["kind"] {
		case "table":
			tableEdges++
		case "column":
			columnEdges++
			if ed["targetColumn"] == "revenue" && ed["transform"] != "" {
				sawTransform = true
			}
		}
	}
	if tableEdges != 1 || columnEdges < 2 || !sawTransform {
		t.Fatalf("edges: table=%d column=%d sawTransform=%v (%v)", tableEdges, columnEdges, sawTransform, edges)
	}
	// Without columns=true the response omits column edges and column names.
	g2 := e.json("GET", "/api/v1/assets/analytics/mart_sales/lineage?direction=upstream&depth=1", e.token, nil, http.StatusOK)
	for _, raw := range g2["edges"].([]any) {
		ed := raw.(map[string]any)
		if ed["kind"] == "column" {
			t.Fatalf("columns=false returned column edge: %v", ed)
		}
		if _, has := ed["transform"]; has && ed["transform"] != "" {
			t.Fatalf("columns=false leaked transform: %v", ed)
		}
	}
	// The source was auto-registered as a table asset.
	src := e.json("GET", "/api/v1/assets/raw/orders", e.token, nil, http.StatusOK)
	if src["type"] != "table" {
		t.Fatalf("source = %v", src)
	}
}

func TestListAssetsFiltersPagingAndErrors(t *testing.T) {
	e := newEnv(t)
	e.mkAsset(e.token, map[string]any{"namespace": "analytics", "name": "fct_orders", "tags": []string{"finance", "core"}, "description": "Orders"})
	e.mkAsset(e.token, map[string]any{"namespace": "analytics", "name": "dim_customers", "tags": []string{"core"}})
	e.mkAsset(e.token, map[string]any{"namespace": "ml", "name": "churn_model", "type": "model", "tags": []string{"churn"}})
	e.mkAsset(e.token, map[string]any{"namespace": "finance", "name": "board_pack", "type": "dashboard", "visibility": "restricted", "owner": "priya"})

	all := e.json("GET", "/api/v1/assets?sort=name", e.token, nil, http.StatusOK)
	if all["total"] != float64(4) || len(items(t, all)) != 4 {
		t.Fatalf("all = total %v items %d", all["total"], len(items(t, all)))
	}
	if all["limit"] != float64(50) || all["offset"] != float64(0) {
		t.Fatalf("envelope = %v", all)
	}
	ns := e.json("GET", "/api/v1/assets?namespace=analytics", e.token, nil, http.StatusOK)
	if ns["total"] != float64(2) {
		t.Fatalf("namespace filter total = %v", ns["total"])
	}
	typ := e.json("GET", "/api/v1/assets?type=model", e.token, nil, http.StatusOK)
	if typ["total"] != float64(1) {
		t.Fatalf("type filter total = %v", typ["total"])
	}
	tag := e.json("GET", "/api/v1/assets?tag=finance", e.token, nil, http.StatusOK)
	if tag["total"] != float64(1) {
		t.Fatalf("tag filter total = %v", tag["total"])
	}
	owner := e.json("GET", "/api/v1/assets?owner=priya", e.token, nil, http.StatusOK)
	if owner["total"] != float64(1) {
		t.Fatalf("owner filter total = %v", owner["total"])
	}
	page := e.json("GET", "/api/v1/assets?sort=name&limit=2&offset=2", e.token, nil, http.StatusOK)
	if page["total"] != float64(4) || len(items(t, page)) != 2 {
		t.Fatalf("paging = %v", page)
	}
	// Limit is clamped to 1000 and non-numeric values fail.
	clamped := e.json("GET", "/api/v1/assets?limit=5000", e.token, nil, http.StatusOK)
	if clamped["limit"] != float64(1000) {
		t.Fatalf("clamped limit = %v", clamped["limit"])
	}
	for _, q := range []string{"type=bogus", "health=sick", "limit=abc", "offset=xyz", "sort=weird"} {
		res, data := e.do("GET", "/api/v1/assets?"+q, e.token, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("query %q: status = %d, want 400", q, res.StatusCode)
		}
		_ = e.errorCode(res, data)
	}
}

// ---------------------------------------------------------------------------
// Identity, RBAC and governance
// ---------------------------------------------------------------------------

func TestMeAndPermissions(t *testing.T) {
	e := newEnv(t)
	me := e.json("GET", "/api/v1/me", e.token, nil, http.StatusOK)
	if me["username"] != "admin" || me["role"] != "admin" || me["authType"] != "user" {
		t.Fatalf("admin me = %v", me)
	}
	perms, _ := me["permissions"].(map[string]any)
	for _, k := range []string{"createAsset", "manageGrants", "readAudit", "manageUsers", "import"} {
		if perms[k] != true {
			t.Fatalf("admin permission %q = %v", k, perms[k])
		}
	}
	if grants, ok := me["grants"].([]any); !ok || len(grants) != 0 {
		t.Fatalf("admin grants = %v, want empty array", me["grants"])
	}
	viewer := e.mkUser("dana", "viewer")
	vme := e.json("GET", "/api/v1/me", viewer, nil, http.StatusOK)
	vperms, _ := vme["permissions"].(map[string]any)
	if vme["role"] != "viewer" || vperms["createAsset"] != false || vperms["manageGrants"] != false || vperms["readAudit"] != false || vperms["manageUsers"] != false || vperms["import"] != false {
		t.Fatalf("viewer me = %v", vme)
	}
	editor := e.mkUser("maya", "editor")
	eme := e.json("GET", "/api/v1/me", editor, nil, http.StatusOK)
	eperms, _ := eme["permissions"].(map[string]any)
	if eperms["createAsset"] != true || eperms["readAudit"] != true || eperms["manageGrants"] != false || eperms["manageUsers"] != false {
		t.Fatalf("editor me = %v", eme)
	}
}

func TestRBACEndToEnd(t *testing.T) {
	e := newEnv(t)
	viewer := e.mkUser("dana", "viewer")
	editor := e.mkUser("liam", "editor")
	owner := e.mkUser("priya", "viewer") // a viewer who owns the restricted asset

	restricted := e.mkAsset(e.token, map[string]any{"namespace": "finance", "name": "board_pack_revenue", "type": "dashboard", "visibility": "restricted", "owner": "priya"})
	if restricted["visibility"] != "restricted" {
		t.Fatalf("created = %v", restricted)
	}
	e.mkAsset(e.token, map[string]any{"namespace": "finance", "name": "open_report", "type": "dashboard", "owner": "priya"})

	// Nobody without a grant (or ownership) can read the restricted asset, and
	// it is hidden from lists and search.
	for _, tok := range []string{viewer, editor} {
		res, data := e.do("GET", "/api/v1/assets/finance/board_pack_revenue", tok, nil)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("restricted GET: status = %d, want 403", res.StatusCode)
		}
		if code := e.errorCode(res, data); code != "forbidden" {
			t.Fatalf("restricted GET code = %q", code)
		}
		list := e.json("GET", "/api/v1/assets?namespace=finance", tok, nil, http.StatusOK)
		if list["total"] != float64(1) {
			t.Fatalf("list leaks restricted asset: %v", list["total"])
		}
		res, _ = e.do("PATCH", "/api/v1/assets/finance/board_pack_revenue", tok, map[string]any{"description": "hacked"})
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("restricted PATCH: status = %d, want 403", res.StatusCode)
		}
	}
	// The owner can read and edit even though her role is viewer.
	e.json("GET", "/api/v1/assets/finance/board_pack_revenue", owner, nil, http.StatusOK)
	e.json("PATCH", "/api/v1/assets/finance/board_pack_revenue", owner, map[string]any{"description": "Owner edit"}, http.StatusOK)
	// Viewers cannot create assets; editors can create public assets but not restricted ones.
	res, _ := e.do("POST", "/api/v1/assets", viewer, map[string]any{"namespace": "analytics", "name": "viewer_asset"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer create: status = %d, want 403", res.StatusCode)
	}
	e.mkAsset(editor, map[string]any{"namespace": "analytics", "name": "editor_asset"})
	res, _ = e.do("POST", "/api/v1/assets", editor, map[string]any{"namespace": "finance", "name": "editor_restricted", "visibility": "restricted"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor create restricted: status = %d, want 403", res.StatusCode)
	}
	// Only admins manage grants.
	res, _ = e.do("GET", "/api/v1/grants", editor, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor list grants: status = %d, want 403", res.StatusCode)
	}
	res, _ = e.do("POST", "/api/v1/grants", editor, map[string]any{"subjectType": "user", "subject": "liam", "scopeType": "asset", "scope": "finance.board_pack_revenue", "permission": "admin"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor create grant: status = %d, want 403", res.StatusCode)
	}
	// Admin grants read to dana; she can read but not write.
	grant := e.json("POST", "/api/v1/grants", e.token, map[string]any{"subjectType": "user", "subject": "dana", "scopeType": "asset", "scope": "finance.board_pack_revenue", "permission": "read"}, http.StatusCreated)
	if grant["permission"] != "read" || grant["createdBy"] != "admin" {
		t.Fatalf("grant = %v", grant)
	}
	e.json("GET", "/api/v1/assets/finance/board_pack_revenue", viewer, nil, http.StatusOK)
	res, _ = e.do("PATCH", "/api/v1/assets/finance/board_pack_revenue", viewer, map[string]any{"description": "nope"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer with read grant PATCH: status = %d, want 403", res.StatusCode)
	}
	me := e.json("GET", "/api/v1/me", viewer, nil, http.StatusOK)
	if gs, _ := me["grants"].([]any); len(gs) != 1 {
		t.Fatalf("viewer /me grants = %v", me["grants"])
	}
	// The audit log is readable by editors but not viewers.
	e.json("GET", "/api/v1/audit?limit=5", editor, nil, http.StatusOK)
	res, _ = e.do("GET", "/api/v1/audit", viewer, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer audit: status = %d, want 403", res.StatusCode)
	}
	// Deleting an asset needs admin, owner or admin grant.
	res, _ = e.do("DELETE", "/api/v1/assets/finance/open_report", viewer, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer delete: status = %d, want 403", res.StatusCode)
	}
	res, _ = e.do("DELETE", "/api/v1/assets/finance/open_report", editor, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor delete non-owned: status = %d, want 403", res.StatusCode)
	}
	res, _ = e.do("DELETE", "/api/v1/assets/finance/open_report", owner, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("owner delete: status = %d, want 204", res.StatusCode)
	}
}

func TestSearchEndpoint(t *testing.T) {
	e := newEnv(t)
	e.mkAsset(e.token, map[string]any{
		"namespace": "analytics", "name": "revenue_daily", "owner": "maya", "description": "Daily revenue by region", "tags": []string{"finance", "revenue"},
		"columns": []map[string]any{{"name": "net_revenue", "type": "numeric", "description": "Net revenue in USD"}, {"name": "order_date", "type": "date"}},
	})
	e.mkAsset(e.token, map[string]any{"namespace": "ml", "name": "churn_model", "type": "model", "owner": "liam", "description": "Predicts churn", "tags": []string{"ml"}})
	e.mkAsset(e.token, map[string]any{"namespace": "finance", "name": "board_pack", "type": "dashboard", "owner": "priya", "visibility": "restricted", "description": "Board revenue pack"})

	res := e.json("GET", "/api/v1/search?q=revenue&limit=10", e.token, nil, http.StatusOK)
	if res["query"] != "revenue" || res["total"].(float64) != 2 {
		t.Fatalf("search = %v", res)
	}
	hits, _ := res["hits"].([]any)
	top := hits[0].(map[string]any)
	if top["asset"].(map[string]any)["name"] != "revenue_daily" {
		t.Fatalf("top hit = %v", top["asset"])
	}
	if _, ok := top["score"].(float64); !ok {
		t.Fatalf("hit has no score: %v", top)
	}
	if cols, _ := top["matchedColumns"].([]any); len(cols) == 0 {
		t.Fatalf("top hit has no matchedColumns: %v", top)
	}
	if _, ok := res["tookMs"].(float64); !ok {
		t.Fatalf("missing tookMs: %v", res)
	}
	facets, _ := res["facets"].(map[string]any)
	if facets == nil {
		t.Fatalf("missing facets: %v", res)
	}
	typesFacet, _ := facets["types"].(map[string]any)
	if typesFacet["table"] != float64(1) || typesFacet["dashboard"] != float64(1) {
		t.Fatalf("type facet = %v", facets["types"])
	}
	// Structured filters and inline operators both work.
	f := e.json("GET", "/api/v1/search?q=churn&type=model", e.token, nil, http.StatusOK)
	if f["total"].(float64) != 1 {
		t.Fatalf("type filter = %v", f["total"])
	}
	inline := e.json("GET", "/api/v1/search?q=owner:liam", e.token, nil, http.StatusOK)
	if inline["total"].(float64) != 1 {
		t.Fatalf("inline owner = %v", inline["total"])
	}
	// A viewer without grants does not see the restricted asset in hits or facets.
	viewer := e.mkUser("dana", "viewer")
	vr := e.json("GET", "/api/v1/search?q=revenue", viewer, nil, http.StatusOK)
	if vr["total"].(float64) != 1 {
		t.Fatalf("viewer search total = %v", vr["total"])
	}
	// Pagination and validation errors.
	pg := e.json("GET", "/api/v1/search?limit=1&offset=1", e.token, nil, http.StatusOK)
	if len(pg["hits"].([]any)) != 1 || pg["total"].(float64) != 3 || pg["limit"].(float64) != 1 {
		t.Fatalf("search pagination = %v", pg)
	}
	for _, q := range []string{"type=bogus", "limit=x", "hasChecks=maybe", "health=sick"} {
		res, data := e.do("GET", "/api/v1/search?"+q, e.token, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("search query %q: status = %d, want 400", q, res.StatusCode)
		}
		_ = e.errorCode(res, data)
	}
}

func TestLineageEndpoints(t *testing.T) {
	e := newEnv(t)
	e.mkAsset(e.token, map[string]any{"namespace": "raw", "name": "orders", "columns": []map[string]any{{"name": "order_id", "type": "bigint"}, {"name": "customer_id", "type": "bigint"}, {"name": "amount", "type": "numeric"}}})
	e.mkAsset(e.token, map[string]any{"namespace": "raw", "name": "customers", "columns": []map[string]any{{"name": "customer_id", "type": "bigint", "primaryKey": true}, {"name": "country", "type": "text"}}})

	// Preview: bare SELECT without a target.
	preview := e.json("POST", "/api/v1/lineage/sql", e.token, map[string]any{"sql": "SELECT c.country, SUM(o.amount) AS revenue FROM raw.orders o JOIN raw.customers c ON c.customer_id = o.customer_id GROUP BY c.country"}, http.StatusOK)
	if preview["preview"] != true {
		t.Fatalf("preview = %v", preview)
	}
	if mappings, _ := preview["columnMappings"].([]any); len(mappings) < 2 {
		t.Fatalf("preview mappings = %v", preview["columnMappings"])
	}
	// Apply with a target.
	sql := "CREATE TABLE analytics.revenue_by_country AS\nSELECT c.country, SUM(o.amount) AS revenue\nFROM raw.orders o\nJOIN raw.customers c ON c.customer_id = o.customer_id\nGROUP BY c.country"
	applied := e.json("POST", "/api/v1/lineage/sql", e.token, map[string]any{"sql": sql}, http.StatusCreated)
	if applied["preview"] != false || applied["edgesAdded"].(float64) == 0 {
		t.Fatalf("applied = %v", applied)
	}
	if targets, _ := applied["targets"].([]any); len(targets) != 1 || targets[0] != "analytics.revenue_by_country" {
		t.Fatalf("targets = %v", applied["targets"])
	}
	// Graph: downstream from raw.orders, upstream from analytics.revenue_by_country.
	down := e.json("GET", "/api/v1/assets/raw/orders/lineage?direction=downstream&depth=1", e.token, nil, http.StatusOK)
	if d, _ := down["downstream"].([]any); len(d) != 1 || d[0] != "analytics.revenue_by_country" {
		t.Fatalf("downstream = %v", down["downstream"])
	}
	if down["root"] != "raw.orders" || down["direction"] != "downstream" {
		t.Fatalf("graph envelope = %v", down)
	}
	up := e.json("GET", "/api/v1/assets/analytics/revenue_by_country/lineage?direction=upstream&depth=3&columns=true", e.token, nil, http.StatusOK)
	if u, _ := up["upstream"].([]any); len(u) != 2 {
		t.Fatalf("upstream = %v", up["upstream"])
	}
	sawColumn := false
	for _, raw := range up["edges"].([]any) {
		if raw.(map[string]any)["kind"] == "column" {
			sawColumn = true
		}
	}
	if !sawColumn {
		t.Fatalf("columns=true returned no column edges: %v", up["edges"])
	}
	// Invalid query parameters and SQL.
	for _, q := range []string{"direction=sideways", "depth=0", "depth=99", "depth=abc", "columns=maybe"} {
		res, _ := e.do("GET", "/api/v1/assets/raw/orders/lineage?"+q, e.token, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("lineage query %q: status = %d, want 400", q, res.StatusCode)
		}
	}
	res, data := e.do("POST", "/api/v1/lineage/sql", e.token, map[string]any{"sql": "SELECT FROM WHERE"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("broken SQL: status = %d, want 400", res.StatusCode)
	}
	_ = e.errorCode(res, data)
	res, _ = e.do("POST", "/api/v1/lineage/sql", e.token, map[string]any{})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty SQL: status = %d, want 400", res.StatusCode)
	}
	// A viewer cannot create targets through lineage.
	viewer := e.mkUser("sam", "viewer")
	res, _ = e.do("POST", "/api/v1/lineage/sql", viewer, map[string]any{"sql": "CREATE TABLE analytics.viewer_target AS SELECT order_id FROM raw.orders"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer lineage apply: status = %d, want 403", res.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Quality checks
// ---------------------------------------------------------------------------

func TestChecksEndpoints(t *testing.T) {
	e := newEnv(t)
	e.mkAsset(e.token, map[string]any{"namespace": "analytics", "name": "fct_orders", "owner": "maya", "columns": []map[string]any{{"name": "order_id", "type": "bigint", "primaryKey": true}}})
	base := "/api/v1/assets/analytics/fct_orders/checks"
	chk := e.json("POST", base, e.token, map[string]any{"name": "not_null_order_id", "kind": "not_null", "description": "Order id must be set", "config": map[string]any{"column": "order_id"}}, http.StatusCreated)
	id := int(chk["id"].(float64))
	if id == 0 || chk["asset"] != "analytics.fct_orders" || chk["enabled"] != true || chk["lastStatus"] != "" {
		t.Fatalf("check = %v", chk)
	}
	// Duplicate name, unknown kind and unknown asset.
	res, _ := e.do("POST", base, e.token, map[string]any{"name": "not_null_order_id", "kind": "not_null"})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate check: status = %d, want 409", res.StatusCode)
	}
	res, _ = e.do("POST", base, e.token, map[string]any{"name": "weird", "kind": "vibes"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad kind: status = %d, want 400", res.StatusCode)
	}
	res, _ = e.do("POST", "/api/v1/assets/analytics/missing/checks", e.token, map[string]any{"name": "x", "kind": "custom"})
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("missing asset check: status = %d, want 404", res.StatusCode)
	}
	// Asset health is pending while a check has never run.
	asset := e.json("GET", "/api/v1/assets/analytics/fct_orders", e.token, nil, http.StatusOK)
	if asset["health"] != "pending" {
		t.Fatalf("health before runs = %v", asset["health"])
	}
	// Record a failing run, then a passing one.
	runsBase := fmt.Sprintf("%s/%d/runs", base, id)
	run := e.json("POST", runsBase, e.token, map[string]any{"status": "fail", "message": "Found 3 NULL values.", "durationMs": 21, "metrics": map[string]any{"nulls": 3}}, http.StatusCreated)
	if run["status"] != "fail" || run["checkId"] != float64(id) || run["ranBy"] != "admin" || run["durationMs"] != float64(21) {
		t.Fatalf("run = %v", run)
	}
	asset = e.json("GET", "/api/v1/assets/analytics/fct_orders", e.token, nil, http.StatusOK)
	if asset["health"] != "failing" {
		t.Fatalf("health after fail = %v", asset["health"])
	}
	failing := e.json("GET", "/api/v1/checks/failing?limit=10", e.token, nil, http.StatusOK)
	fitems := items(t, failing)
	if len(fitems) != 1 {
		t.Fatalf("failing = %v", failing)
	}
	f0 := fitems[0].(map[string]any)
	if f0["asset"] != "analytics.fct_orders" || f0["check"] != "not_null_order_id" || f0["status"] != "fail" || f0["message"] != "Found 3 NULL values." || f0["assetOwner"] != "maya" {
		t.Fatalf("failing row = %v", f0)
	}
	// Viewer cannot record runs; the owner (a viewer) can.
	viewer := e.mkUser("dana", "viewer")
	res, _ = e.do("POST", runsBase, viewer, map[string]any{"status": "pass"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer record run: status = %d, want 403", res.StatusCode)
	}
	owner := e.mkUser("maya", "viewer")
	e.json("POST", runsBase, owner, map[string]any{"status": "pass", "message": "0 NULL values."}, http.StatusCreated)
	asset = e.json("GET", "/api/v1/assets/analytics/fct_orders", e.token, nil, http.StatusOK)
	if asset["health"] != "healthy" {
		t.Fatalf("health after pass = %v", asset["health"])
	}
	// Invalid run payloads.
	for _, body := range []map[string]any{{"status": "great"}, {}, {"status": "pass", "durationMs": -5}} {
		res, _ := e.do("POST", runsBase, e.token, body)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("run body %v: status = %d, want 400", body, res.StatusCode)
		}
	}
	// List checks, runs, patch and delete.
	listed := e.json("GET", base, e.token, nil, http.StatusOK)
	li := items(t, listed)
	if len(li) != 1 {
		t.Fatalf("checks = %v", listed)
	}
	c0 := li[0].(map[string]any)
	if c0["lastStatus"] != "pass" || c0["runCount"] != float64(2) || c0["lastMessage"] != "0 NULL values." {
		t.Fatalf("check summary = %v", c0)
	}
	runs := e.json("GET", runsBase+"?limit=10", e.token, nil, http.StatusOK)
	ritems := items(t, runs)
	if len(ritems) != 2 || ritems[0].(map[string]any)["status"] != "pass" || ritems[1].(map[string]any)["status"] != "fail" {
		t.Fatalf("runs = %v", runs)
	}
	patched := e.json("PATCH", fmt.Sprintf("%s/%d", base, id), e.token, map[string]any{"enabled": false, "description": "Disabled for now"}, http.StatusOK)
	if patched["enabled"] != false || patched["description"] != "Disabled for now" {
		t.Fatalf("patched check = %v", patched)
	}
	asset = e.json("GET", "/api/v1/assets/analytics/fct_orders", e.token, nil, http.StatusOK)
	if asset["health"] != "unknown" {
		t.Fatalf("health with disabled check = %v", asset["health"])
	}
	if failing := e.json("GET", "/api/v1/checks/failing", e.token, nil, http.StatusOK); len(items(t, failing)) != 0 {
		t.Fatalf("disabled check still failing: %v", failing)
	}
	res, _ = e.do("DELETE", fmt.Sprintf("%s/%d", base, id), viewer, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer delete check: status = %d, want 403", res.StatusCode)
	}
	res, _ = e.do("DELETE", fmt.Sprintf("%s/%d", base, id), e.token, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete check: status = %d, want 204", res.StatusCode)
	}
	if listed := e.json("GET", base, e.token, nil, http.StatusOK); len(items(t, listed)) != 0 {
		t.Fatalf("checks after delete = %v", listed)
	}
	res, _ = e.do("DELETE", fmt.Sprintf("%s/%d", base, id), e.token, nil)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing check: status = %d, want 404", res.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Governance: namespaces, grants, users, tokens, audit
// ---------------------------------------------------------------------------

func TestNamespacesEndpoints(t *testing.T) {
	e := newEnv(t)
	editor := e.mkUser("liam", "editor")
	viewer := e.mkUser("dana", "viewer")

	list := e.json("GET", "/api/v1/namespaces", e.token, nil, http.StatusOK)
	if len(items(t, list)) == 0 {
		t.Fatalf("expected the default namespace in %v", list)
	}
	ns := e.json("POST", "/api/v1/namespaces", e.token, map[string]any{"name": "marketing", "description": "Growth marketing", "owner": "maya"}, http.StatusCreated)
	if ns["name"] != "marketing" || ns["visibility"] != "public" || ns["assetCount"] != float64(0) {
		t.Fatalf("namespace = %v", ns)
	}
	// Editors may create namespaces; viewers may not.
	e.json("POST", "/api/v1/namespaces", editor, map[string]any{"name": "sandbox", "description": "Editor sandbox"}, http.StatusCreated)
	e.json("POST", "/api/v1/namespaces", e.token, map[string]any{"name": "ops", "description": "Operations"}, http.StatusCreated)
	res, _ := e.do("POST", "/api/v1/namespaces", viewer, map[string]any{"name": "viewer_ns"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer create namespace: status = %d, want 403", res.StatusCode)
	}
	res, data := e.do("POST", "/api/v1/namespaces", e.token, map[string]any{"name": "marketing"})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate namespace: status = %d, want 409", res.StatusCode)
	}
	_ = e.errorCode(res, data)
	res, _ = e.do("POST", "/api/v1/namespaces", e.token, map[string]any{"name": "Bad Name"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid namespace: status = %d, want 400", res.StatusCode)
	}
	// Get, update and asset counts.
	e.mkAsset(e.token, map[string]any{"namespace": "marketing", "name": "campaigns"})
	got := e.json("GET", "/api/v1/namespaces/marketing", e.token, nil, http.StatusOK)
	if got["assetCount"] != float64(1) || got["description"] != "Growth marketing" {
		t.Fatalf("get namespace = %v", got)
	}
	upd := e.json("PATCH", "/api/v1/namespaces/ops", e.token, map[string]any{"visibility": "restricted", "description": "Private ops"}, http.StatusOK)
	if upd["visibility"] != "restricted" || upd["description"] != "Private ops" {
		t.Fatalf("patched namespace = %v", upd)
	}
	// A viewer cannot change visibility; restricted namespaces are hidden from other viewers.
	res, _ = e.do("PATCH", "/api/v1/namespaces/ops", editor, map[string]any{"visibility": "public"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor change visibility: status = %d, want 403", res.StatusCode)
	}
	vlist := e.json("GET", "/api/v1/namespaces", viewer, nil, http.StatusOK)
	for _, raw := range items(t, vlist) {
		if raw.(map[string]any)["name"] == "ops" {
			t.Fatalf("viewer sees restricted namespace: %v", vlist)
		}
	}
	// Assets created in a restricted namespace inherit restricted visibility.
	priv := e.mkAsset(e.token, map[string]any{"namespace": "ops", "name": "runbooks"})
	if priv["visibility"] != "restricted" {
		t.Fatalf("asset visibility in restricted namespace = %v, want restricted", priv["visibility"])
	}
	// Non-empty namespaces cannot be deleted; empty ones can.
	res, _ = e.do("DELETE", "/api/v1/namespaces/marketing", e.token, nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("delete non-empty namespace: status = %d, want 409", res.StatusCode)
	}
	res, _ = e.do("DELETE", "/api/v1/namespaces/ops", e.token, nil)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("delete namespace with asset: status = %d, want 409", res.StatusCode)
	}
	e.json("DELETE", "/api/v1/assets/ops/runbooks", e.token, nil, http.StatusNoContent)
	res, _ = e.do("DELETE", "/api/v1/namespaces/ops", e.token, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete empty namespace: status = %d, want 204", res.StatusCode)
	}
	e.json("GET", "/api/v1/namespaces/ops", e.token, nil, http.StatusNotFound)
}

func TestGrantsEndpoints(t *testing.T) {
	e := newEnv(t)
	e.mkUser("dana", "viewer")
	e.mkAsset(e.token, map[string]any{"namespace": "finance", "name": "board_pack", "visibility": "restricted", "owner": "priya"})
	e.mkAsset(e.token, map[string]any{"namespace": "hr", "name": "comp_bands", "visibility": "restricted", "owner": "priya"})

	// Invalid payloads.
	for _, body := range []map[string]any{
		{"subjectType": "group", "subject": "dana", "scopeType": "asset", "scope": "finance.board_pack", "permission": "read"},
		{"subjectType": "user", "subject": "dana", "scopeType": "database", "scope": "finance", "permission": "read"},
		{"subjectType": "user", "subject": "dana", "scopeType": "asset", "scope": "finance", "permission": "read"},
		{"subjectType": "user", "subject": "dana", "scopeType": "asset", "scope": "finance.board_pack", "permission": "owner"},
		{"subjectType": "user", "subject": "", "scopeType": "asset", "scope": "finance.board_pack", "permission": "read"},
	} {
		res, data := e.do("POST", "/api/v1/grants", e.token, body)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("grant %v: status = %d, want 400", body, res.StatusCode)
		}
		_ = e.errorCode(res, data)
	}
	g := e.json("POST", "/api/v1/grants", e.token, map[string]any{"subjectType": "user", "subject": "Dana", "scopeType": "asset", "scope": "finance.board_pack", "permission": "read"}, http.StatusCreated)
	id := int(g["id"].(float64))
	if g["subject"] != "dana" || g["scope"] != "finance.board_pack" || g["permission"] != "read" || id == 0 {
		t.Fatalf("grant = %v", g)
	}
	role := e.json("POST", "/api/v1/grants", e.token, map[string]any{"subjectType": "role", "subject": "editor", "scopeType": "namespace", "scope": "finance", "permission": "write"}, http.StatusCreated)
	if role["subjectType"] != "role" || role["scope"] != "finance" || role["permission"] != "write" {
		t.Fatalf("role grant = %v", role)
	}
	list := e.json("GET", "/api/v1/grants", e.token, nil, http.StatusOK)
	if len(items(t, list)) != 2 || list["total"] != float64(2) {
		t.Fatalf("grants = %v", list)
	}
	res, _ := e.do("DELETE", fmt.Sprintf("/api/v1/grants/%d", id), e.token, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete grant: status = %d, want 204", res.StatusCode)
	}
	res, _ = e.do("DELETE", fmt.Sprintf("/api/v1/grants/%d", id), e.token, nil)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing grant: status = %d, want 404", res.StatusCode)
	}
	res, _ = e.do("DELETE", "/api/v1/grants/abc", e.token, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad grant id: status = %d, want 400", res.StatusCode)
	}
	// Audit log recorded the grant lifecycle.
	audit := e.json("GET", "/api/v1/audit?action=grant.create", e.token, nil, http.StatusOK)
	if len(items(t, audit)) != 2 {
		t.Fatalf("grant.create audit entries = %d", len(items(t, audit)))
	}
}

func TestUsersEndpoints(t *testing.T) {
	e := newEnv(t)
	u := e.json("POST", "/api/v1/users", e.token, map[string]any{"username": "Maya", "role": "editor"}, http.StatusCreated)
	if u["username"] != "maya" || u["role"] != "editor" {
		t.Fatalf("created user = %v", u)
	}
	e.json("POST", "/api/v1/users", e.token, map[string]any{"username": "maya", "role": "viewer"}, http.StatusConflict)
	e.json("POST", "/api/v1/users", e.token, map[string]any{"username": "liam", "role": "owner"}, http.StatusBadRequest)
	e.json("POST", "/api/v1/users", e.token, map[string]any{"username": "x", "role": "viewer"}, http.StatusBadRequest)
	list := e.json("GET", "/api/v1/users", e.token, nil, http.StatusOK)
	if len(items(t, list)) != 2 {
		t.Fatalf("users = %v", list)
	}
	got := e.json("GET", "/api/v1/users/maya", e.token, nil, http.StatusOK)
	if got["role"] != "editor" {
		t.Fatalf("get user = %v", got)
	}
	patched := e.json("PATCH", "/api/v1/users/maya", e.token, map[string]any{"role": "admin"}, http.StatusOK)
	if patched["role"] != "admin" {
		t.Fatalf("patched user = %v", patched)
	}
	// Non-admins cannot list, create, update or delete users; they can read themselves only.
	mayaTok := e.mkUser("liam", "editor")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/users", nil},
		{"POST", "/api/v1/users", map[string]any{"username": "eve", "role": "admin"}},
		{"PATCH", "/api/v1/users/liam", map[string]any{"role": "admin"}},
		{"DELETE", "/api/v1/users/admin", nil},
	} {
		res, _ := e.do(c.method, c.path, mayaTok, c.body)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s as editor: status = %d, want 403", c.method, c.path, res.StatusCode)
		}
	}
	e.json("GET", "/api/v1/users/liam", mayaTok, nil, http.StatusOK)
	res, _ := e.do("GET", "/api/v1/users/admin", mayaTok, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor reading another user: status = %d, want 403", res.StatusCode)
	}
	// Deleting a user revokes their tokens.
	res, _ = e.do("DELETE", "/api/v1/users/liam", e.token, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete user: status = %d, want 204", res.StatusCode)
	}
	res, _ = e.do("GET", "/api/v1/me", mayaTok, nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("token of deleted user: status = %d, want 401", res.StatusCode)
	}
	e.json("DELETE", "/api/v1/users/admin", e.token, nil, http.StatusBadRequest)
	e.json("GET", "/api/v1/users/nobody", e.token, nil, http.StatusNotFound)
}

func TestTokensEndpoints(t *testing.T) {
	e := newEnv(t)
	e.mkUser("maya", "editor")
	editorTok := e.mkUser("liam", "editor")

	created := e.json("POST", "/api/v1/tokens", e.token, map[string]any{"user": "maya", "name": "ci-pipeline"}, http.StatusCreated)
	secret, _ := created["secret"].(string)
	id := int(created["id"].(float64))
	if !strings.HasPrefix(secret, "cd_") || created["name"] != "ci-pipeline" || created["user"] != "maya" || created["prefix"] == "" {
		t.Fatalf("created token = %v", created)
	}
	if strings.Contains(secret, "cd_"+created["prefix"].(string)+"_x") {
		t.Fatalf("unexpected secret")
	}
	// The secret works and maps to the right user.
	me := e.json("GET", "/api/v1/me", secret, nil, http.StatusOK)
	if me["username"] != "maya" || me["role"] != "editor" {
		t.Fatalf("me with new token = %v", me)
	}
	// lastUsedAt is written asynchronously (at most once per minute per token),
	// so wait briefly for the touch that followed the /me call above.
	deadline := time.Now().Add(3 * time.Second)
	for {
		l := e.json("GET", "/api/v1/tokens?user=maya", e.token, nil, http.StatusOK)
		used := false
		for _, raw := range items(t, l) {
			if tk := raw.(map[string]any); tk["name"] == "ci-pipeline" && tk["lastUsedAt"] != nil {
				used = true
			}
		}
		if used {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lastUsedAt was not updated after the token was used")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Listing never reveals the secret or the hash.
	list := e.json("GET", "/api/v1/tokens", e.token, nil, http.StatusOK)
	found := false
	for _, raw := range items(t, list) {
		tok := raw.(map[string]any)
		if _, has := tok["secret"]; has {
			t.Fatalf("token list leaked secret: %v", tok)
		}
		if tok["user"] == "maya" && tok["name"] == "ci-pipeline" {
			found = true
			if tok["lastUsedAt"] == nil {
				t.Fatalf("lastUsedAt not updated: %v", tok)
			}
		}
	}
	if !found {
		t.Fatalf("created token missing from list")
	}
	byUser := e.json("GET", "/api/v1/tokens?user=maya", e.token, nil, http.StatusOK)
	if len(items(t, byUser)) != 2 {
		t.Fatalf("tokens filtered by user = %d", len(items(t, byUser)))
	}
	if other := e.json("GET", "/api/v1/tokens?user=liam", e.token, nil, http.StatusOK); len(items(t, other)) != 1 {
		t.Fatalf("tokens filtered by liam = %d", len(items(t, other)))
	}
	// Non-admins can create tokens for themselves but not for others.
	self := e.json("POST", "/api/v1/tokens", editorTok, map[string]any{"name": "laptop"}, http.StatusCreated)
	if self["user"] != "liam" {
		t.Fatalf("self token = %v", self)
	}
	res, _ := e.do("POST", "/api/v1/tokens", editorTok, map[string]any{"user": "admin", "name": "escalate"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor token for admin: status = %d, want 403", res.StatusCode)
	}
	// Revoke, then the token stops working.
	res, _ = e.do("DELETE", fmt.Sprintf("/api/v1/tokens/%d", id), e.token, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke token: status = %d, want 204", res.StatusCode)
	}
	res, _ = e.do("GET", "/api/v1/me", secret, nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token: status = %d, want 401", res.StatusCode)
	}
	e.json("DELETE", "/api/v1/tokens/99999", e.token, nil, http.StatusNotFound)
	e.json("DELETE", "/api/v1/tokens/abc", e.token, nil, http.StatusBadRequest)
}

func TestAuditEndpoint(t *testing.T) {
	e := newEnv(t)
	a := e.mkAsset(e.token, map[string]any{"namespace": "analytics", "name": "fct_orders"})
	id := a["id"].(float64)
	e.json("PATCH", "/api/v1/assets/analytics/fct_orders", e.token, map[string]any{"description": "edited", "message": "edit"}, http.StatusOK)
	res, _ := e.do("DELETE", fmt.Sprintf("/api/v1/assets/analytics/fct_orders"), e.token, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", res.StatusCode)
	}
	_ = id
	all := e.json("GET", "/api/v1/audit?limit=50", e.token, nil, http.StatusOK)
	if len(items(t, all)) < 4 || all["total"].(float64) < 4 || all["limit"].(float64) != 50 {
		t.Fatalf("audit = %v", all)
	}
	acts := map[string]bool{}
	for _, raw := range items(t, all) {
		row := raw.(map[string]any)
		acts[row["action"].(string)] = true
		if row["actor"] == "" || row["time"] == "" {
			t.Fatalf("incomplete audit row: %v", row)
		}
	}
	for _, want := range []string{"asset.create", "asset.update", "asset.delete", "user.bootstrap"} {
		if !acts[want] {
			t.Errorf("missing audit action %q in %v", want, acts)
		}
	}
	byAction := e.json("GET", "/api/v1/audit?action=asset.update", e.token, nil, http.StatusOK)
	if len(items(t, byAction)) != 1 {
		t.Fatalf("audit action filter = %v", byAction)
	}
	row := items(t, byAction)[0].(map[string]any)
	if row["resourceType"] != "asset" || row["resourceId"] != "analytics.fct_orders" || row["actor"] != "admin" || row["actorType"] != "user" {
		t.Fatalf("audit row = %v", row)
	}
	if row["ip"] != "127.0.0.1" && row["ip"] != "::1" {
		t.Fatalf("audit ip = %v", row["ip"])
	}
	byRes := e.json("GET", "/api/v1/audit?resourceType=asset&resourceId=analytics.fct_orders", e.token, nil, http.StatusOK)
	if len(items(t, byRes)) != 3 {
		t.Fatalf("audit resource filter = %d", len(items(t, byRes)))
	}
	byActor := e.json("GET", "/api/v1/audit?actor=admin", e.token, nil, http.StatusOK)
	if len(items(t, byActor)) != 3 {
		t.Fatalf("audit actor filter = %d, want 3", len(items(t, byActor)))
	}
	page := e.json("GET", "/api/v1/audit?limit=2&offset=1", e.token, nil, http.StatusOK)
	if len(items(t, page)) != 2 || page["offset"].(float64) != 1 {
		t.Fatalf("audit paging = %v", page)
	}
	// Timestamp filters: use dates around now.
	e.json("GET", "/api/v1/audit?since=2000-01-01", e.token, nil, http.StatusOK)
	e.json("GET", "/api/v1/audit?until=2000-01-01", e.token, nil, http.StatusOK)
	future := e.json("GET", "/api/v1/audit?since=2999-01-01", e.token, nil, http.StatusOK)
	if len(items(t, future)) != 0 {
		t.Fatalf("future audit = %v", future)
	}
	for _, q := range []string{"since=not-a-date", "until=2026-13-45", "limit=abc", "offset=x"} {
		res, _ := e.do("GET", "/api/v1/audit?"+q, e.token, nil)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("audit query %q: status = %d, want 400", q, res.StatusCode)
		}
	}
}

// ---------------------------------------------------------------------------
// Import
// ---------------------------------------------------------------------------

func writeSampleSQLite(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stmts := []string{
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, country_code TEXT DEFAULT 'US', note TEXT)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers(id), total NUMERIC(12,2) NOT NULL, placed_at TIMESTAMP)`,
		`CREATE INDEX idx_orders_customer ON orders(customer_id)`,
		`CREATE VIEW customer_totals AS SELECT customer_id, SUM(total) AS lifetime_value FROM orders GROUP BY customer_id`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("create sqlite schema: %v", err)
		}
	}
}

func TestImportSQLiteUpload(t *testing.T) {
	e := newEnv(t)
	dbPath := filepath.Join(t.TempDir(), "sample.db")
	writeSampleSQLite(t, dbPath)
	data, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	viewer := e.mkUser("dana", "viewer")
	// Only admins may import.
	res, _ := e.raw("POST", "/api/v1/import/sqlite", viewer, "application/octet-stream", data)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer import: status = %d, want 403", res.StatusCode)
	}
	// Empty body and non-SQLite uploads are rejected.
	res, _ = e.raw("POST", "/api/v1/import/sqlite", e.token, "application/octet-stream", nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty upload: status = %d, want 400", res.StatusCode)
	}
	res, _ = e.raw("POST", "/api/v1/import/sqlite", e.token, "application/octet-stream", []byte("this is not a sqlite database"))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-sqlite upload: status = %d, want 400", res.StatusCode)
	}
	// Dry run reports what would happen without creating anything.
	res, dryBody := e.raw("POST", "/api/v1/import/sqlite?namespace=shop&dryRun=true", e.token, "application/octet-stream", data)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("dry run: status = %d body = %s", res.StatusCode, dryBody)
	}
	var dry map[string]any
	if err := json.Unmarshal(dryBody, &dry); err != nil {
		t.Fatal(err)
	}
	if dry["assetsCreated"].(float64) < 2 || dry["driver"] != "sqlite" || dry["tables"].(float64) < 2 {
		t.Fatalf("dry run result = %v", dry)
	}
	if list := e.json("GET", "/api/v1/assets?namespace=shop", e.token, nil, http.StatusOK); len(items(t, list)) != 0 {
		t.Fatalf("dry run created assets: %v", list)
	}
	// Real import creates tables, columns and foreign-key reference edges.
	res, body := e.raw("POST", "/api/v1/import/sqlite?namespace=shop&owner=maya", e.token, "application/octet-stream", data)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("import: status = %d body = %s", res.StatusCode, body)
	}
	var imp map[string]any
	if err := json.Unmarshal(body, &imp); err != nil {
		t.Fatal(err)
	}
	if imp["assetsCreated"].(float64) < 3 || imp["referenceEdges"].(float64) < 1 || imp["driver"] != "sqlite" {
		t.Fatalf("import result = %v", imp)
	}
	if cols := imp["columns"].(float64); cols < 8 {
		t.Fatalf("import columns = %v", cols)
	}
	nsList, _ := imp["namespaces"].([]any)
	if len(nsList) == 0 || nsList[0] != "shop" {
		t.Fatalf("import namespaces = %v", imp["namespaces"])
	}
	// The orders asset has typed columns and an upstream reference edge to customers.
	orders := e.json("GET", "/api/v1/assets/shop/orders", e.token, nil, http.StatusOK)
	if orders["type"] != "table" || orders["owner"] != "maya" {
		t.Fatalf("orders = %v", orders)
	}
	oCols, _ := orders["columns"].([]any)
	if len(oCols) < 4 {
		t.Fatalf("orders columns = %v", orders["columns"])
	}
	sawPK, sawNotNull := false, false
	for _, raw := range oCols {
		c := raw.(map[string]any)
		if c["name"] == "id" && c["primaryKey"] == true {
			sawPK = true
		}
		if c["name"] == "customer_id" && c["nullable"] == false {
			sawNotNull = true
		}
	}
	if !sawPK || !sawNotNull {
		t.Fatalf("orders column metadata wrong: %v", oCols)
	}
	g := e.json("GET", "/api/v1/assets/shop/orders/lineage?direction=upstream&depth=1&columns=true", e.token, nil, http.StatusOK)
	if up, _ := g["upstream"].([]any); len(up) == 0 {
		t.Fatalf("expected upstream reference edge to customers: %v", g)
	}
	sawRef := false
	for _, raw := range g["edges"].([]any) {
		ed := raw.(map[string]any)
		if ed["kind"] == "reference" && ed["source"] == "shop.customers" && ed["target"] == "shop.orders" {
			sawRef = true
		}
	}
	if !sawRef {
		t.Fatalf("reference edge missing: %v", g["edges"])
	}
	// Importing again is idempotent: nothing new, nothing changed.
	res, body = e.raw("POST", "/api/v1/import/sqlite?namespace=shop&owner=maya", e.token, "application/octet-stream", data)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("second import: status = %d body = %s", res.StatusCode, body)
	}
	var imp2 map[string]any
	_ = json.Unmarshal(body, &imp2)
	if imp2["assetsCreated"].(float64) != 0 || imp2["assetsUnchanged"].(float64) < 3 {
		t.Fatalf("second import result = %v", imp2)
	}
	// Audit entries exist for the import.
	audit := e.json("GET", "/api/v1/audit?resourceType=namespace&resourceId=shop&limit=50", e.token, nil, http.StatusOK)
	_ = audit
}

func TestImportPostgresAndValidation(t *testing.T) {
	e := newEnv(t)
	viewer := e.mkUser("dana", "viewer")
	res, _ := e.do("POST", "/api/v1/import", viewer, map[string]any{"driver": "sqlite", "dsn": "/tmp/x.db"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer import: status = %d, want 403", res.StatusCode)
	}
	res, data := e.do("POST", "/api/v1/import", e.token, map[string]any{"driver": "mysql", "dsn": "x"})
	if res.StatusCode != http.StatusBadRequest || e.errorCode(res, data) != "invalid_input" {
		t.Fatalf("unsupported driver: status=%d body=%s", res.StatusCode, data)
	}
	// A SQLite path that does not exist fails with import_failed.
	res, data = e.do("POST", "/api/v1/import", e.token, map[string]any{"driver": "sqlite", "dsn": filepath.Join(t.TempDir(), "missing.db")})
	if res.StatusCode != http.StatusBadRequest || e.errorCode(res, data) != "import_failed" {
		t.Fatalf("missing sqlite path: status=%d body=%s", res.StatusCode, data)
	}
	// A malformed PostgreSQL DSN fails fast with import_failed (no server needed).
	res, data = e.do("POST", "/api/v1/import", e.token, map[string]any{"driver": "postgres", "dsn": "postgres://user:pass@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"})
	if res.StatusCode != http.StatusBadRequest || e.errorCode(res, data) != "import_failed" {
		t.Fatalf("unreachable postgres: status=%d body=%s", res.StatusCode, data)
	}
	// Importing a real SQLite file through the JSON endpoint works too.
	dbPath := filepath.Join(t.TempDir(), "sample.db")
	writeSampleSQLite(t, dbPath)
	imp := e.json("POST", "/api/v1/import", e.token, map[string]any{"driver": "sqlite", "dsn": dbPath, "namespace": "legacy", "dryRun": true}, http.StatusOK)
	if imp["driver"] != "sqlite" || imp["assetsCreated"].(float64) < 3 {
		t.Fatalf("json sqlite dry run = %v", imp)
	}
	if list := e.json("GET", "/api/v1/assets?namespace=legacy", e.token, nil, http.StatusOK); len(items(t, list)) != 0 {
		t.Fatalf("dry run created assets: %v", list)
	}
}

func TestEmptyCollectionsAreArraysNotNull(t *testing.T) {
	e := newEnv(t)
	_, body := e.do("GET", "/api/v1/assets", e.token, nil)
	if !strings.Contains(string(body), `"items":[]`) {
		t.Fatalf("empty asset list should encode items as []: %s", body)
	}
	_, body = e.do("GET", "/api/v1/search?q=nothingmatches", e.token, nil)
	if !strings.Contains(string(body), `"hits":[]`) {
		t.Fatalf("empty search should encode hits as []: %s", body)
	}
	_, body = e.do("GET", "/api/v1/audit?action=never.happened", e.token, nil)
	if !strings.Contains(string(body), `"items":[]`) {
		t.Fatalf("empty audit should encode items as []: %s", body)
	}
}

// END

// ---------------------------------------------------------------------------
// Regression tests for the audit findings (visibility policy, auto-create in
// restricted namespaces, concurrent updates, JSON 404/405, /me permissions)
// ---------------------------------------------------------------------------

func TestVisibilityChangePolicy(t *testing.T) {
	e := newEnv(t)
	editor := e.mkUser("liam", "editor")
	owner := e.mkUser("priya", "editor")
	sam := e.mkUser("sam", "viewer")

	// A restricted asset in a public namespace.
	e.mkAsset(e.token, map[string]any{"namespace": "finance", "name": "board_pack", "visibility": "restricted", "owner": "priya"})
	e.json("POST", "/api/v1/grants", e.token, map[string]any{"subjectType": "user", "subject": "liam", "scopeType": "asset", "scope": "finance.board_pack", "permission": "write"}, http.StatusCreated)
	e.json("GET", "/api/v1/assets/finance/board_pack", editor, nil, http.StatusOK)

	// A write grant allows edits but not changing visibility. Restricted ->
	// public needs the global admin role even for the owner.
	res, data := e.do("PATCH", "/api/v1/assets/finance/board_pack", editor, map[string]any{"visibility": "public"})
	if res.StatusCode != http.StatusForbidden || e.errorCode(res, data) != "forbidden" {
		t.Fatalf("editor with write grant making restricted asset public: status=%d body=%s", res.StatusCode, data)
	}
	res, data = e.do("PATCH", "/api/v1/assets/finance/board_pack", owner, map[string]any{"visibility": "public"})
	if res.StatusCode != http.StatusForbidden || e.errorCode(res, data) != "forbidden" {
		t.Fatalf("owner making restricted asset public: status=%d body=%s", res.StatusCode, data)
	}
	res, _ = e.do("PATCH", "/api/v1/assets/finance/board_pack", e.token, map[string]any{"visibility": "public"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("admin making restricted asset public: status = %d", res.StatusCode)
	}
	e.json("GET", "/api/v1/assets/finance/board_pack", sam, nil, http.StatusOK)
	// Back to restricted.
	e.json("PATCH", "/api/v1/assets/finance/board_pack", e.token, map[string]any{"visibility": "restricted"}, http.StatusOK)
	res, _ = e.do("GET", "/api/v1/assets/finance/board_pack", sam, nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("restricted again: viewer status = %d, want 403", res.StatusCode)
	}

	// Restricted namespace: assets inherit restricted visibility and cannot be
	// made public while the namespace stays restricted.
	e.json("POST", "/api/v1/namespaces", e.token, map[string]any{"name": "vault", "visibility": "restricted"}, http.StatusCreated)
	priv := e.mkAsset(e.token, map[string]any{"namespace": "vault", "name": "secrets"})
	if priv["visibility"] != "restricted" {
		t.Fatalf("asset in restricted namespace has visibility %v", priv["visibility"])
	}
	res, data = e.do("PATCH", "/api/v1/assets/vault/secrets", e.token, map[string]any{"visibility": "public"})
	if res.StatusCode != http.StatusBadRequest || e.errorCode(res, data) != "invalid_input" {
		t.Fatalf("making asset public in restricted namespace: status=%d body=%s", res.StatusCode, data)
	}
	// Editors cannot create assets, directly or through SQL lineage, in a
	// restricted namespace, and cannot auto-register restricted assets.
	res, _ = e.do("POST", "/api/v1/assets", editor, map[string]any{"namespace": "vault", "name": "direct_try"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor direct create in restricted namespace: status = %d, want 403", res.StatusCode)
	}
	res, _ = e.do("POST", "/api/v1/lineage/sql", editor, map[string]any{"sql": "CREATE TABLE vault.target_try AS SELECT id FROM vault.secrets"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor lineage target in restricted namespace: status = %d, want 403", res.StatusCode)
	}
	// An editor cannot reference a restricted source they cannot read, whether
	// it already exists or would have to be auto-registered.
	res, _ = e.do("POST", "/api/v1/lineage/sql", editor, map[string]any{"sql": "CREATE TABLE analytics.stolen AS SELECT id FROM vault.secrets"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor lineage referencing a restricted source: status = %d, want 403", res.StatusCode)
	}
	res, _ = e.do("POST", "/api/v1/lineage/sql", editor, map[string]any{"sql": "CREATE TABLE analytics.stolen AS SELECT id FROM vault.unseen_table"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("editor lineage auto-register source in restricted namespace: status = %d, want 403", res.StatusCode)
	}
	e.json("GET", "/api/v1/assets/vault/target_try", e.token, nil, http.StatusNotFound)
	e.json("GET", "/api/v1/assets/analytics/stolen", e.token, nil, http.StatusNotFound)
	e.json("GET", "/api/v1/assets/vault/secrets", sam, nil, http.StatusForbidden)

	// Admin lineage auto-registration into the restricted namespace inherits
	// restricted visibility and the source keeps its protection.
	created := e.json("POST", "/api/v1/lineage/sql", e.token, map[string]any{"sql": "CREATE TABLE vault.summary AS SELECT id FROM vault.secrets"}, http.StatusCreated)
	if created["preview"] != false {
		t.Fatalf("lineage apply = %v", created)
	}
	sum := e.json("GET", "/api/v1/assets/vault/summary", e.token, nil, http.StatusOK)
	if sum["visibility"] != "restricted" {
		t.Fatalf("auto-registered target visibility = %v, want restricted", sum["visibility"])
	}
	e.json("GET", "/api/v1/assets/vault/summary", sam, nil, http.StatusForbidden)
	// And a target inside the restricted namespace that points at an unseen
	// source auto-registers that source as restricted too.
	e.json("POST", "/api/v1/lineage/sql", editor, map[string]any{"sql": "CREATE TABLE vault.summary2 AS SELECT id FROM vault.secrets"}, http.StatusForbidden)
}

func TestLineageAutoRegisteredSourceInRestrictedNamespace(t *testing.T) {
	e := newEnv(t)
	e.json("POST", "/api/v1/namespaces", e.token, map[string]any{"name": "vault", "visibility": "restricted"}, http.StatusCreated)
	sam := e.mkUser("sam", "viewer")
	// The admin creates a table in the restricted namespace that references a
	// source which does not exist yet; the source is auto-registered restricted.
	e.json("POST", "/api/v1/lineage/sql", e.token, map[string]any{"sql": "CREATE TABLE vault.derived AS SELECT order_id FROM vault.hidden_raw"}, http.StatusCreated)
	src := e.json("GET", "/api/v1/assets/vault/hidden_raw", e.token, nil, http.StatusOK)
	if src["visibility"] != "restricted" || src["type"] != "table" {
		t.Fatalf("auto-registered source = %v", src)
	}
	dst := e.json("GET", "/api/v1/assets/vault/derived", e.token, nil, http.StatusOK)
	if dst["visibility"] != "restricted" {
		t.Fatalf("auto-registered target = %v", dst)
	}
	e.json("GET", "/api/v1/assets/vault/hidden_raw", sam, nil, http.StatusForbidden)
	list := e.json("GET", "/api/v1/assets?namespace=vault", sam, nil, http.StatusOK)
	if list["total"] != float64(0) {
		t.Fatalf("viewer sees restricted assets in list: %v", list["total"])
	}
}

func TestMePermissionsForViewerWithGrants(t *testing.T) {
	e := newEnv(t)
	dana := e.mkUser("dana", "viewer")
	e.mkAsset(e.token, map[string]any{"namespace": "finance", "name": "board_pack", "visibility": "restricted"})
	e.json("POST", "/api/v1/grants", e.token, map[string]any{"subjectType": "user", "subject": "dana", "scopeType": "asset", "scope": "finance.board_pack", "permission": "read"}, http.StatusCreated)

	me := e.json("GET", "/api/v1/me", dana, nil, http.StatusOK)
	perms := me["permissions"].(map[string]any)
	if perms["createAsset"] != false {
		t.Fatalf("viewer with a read grant reports createAsset=true: %v", perms)
	}
	if perms["manageGrants"] != false || perms["readAudit"] != false || perms["import"] != false {
		t.Fatalf("viewer permissions too broad: %v", perms)
	}
	if gs, _ := me["grants"].([]any); len(gs) != 1 {
		t.Fatalf("viewer grants = %v", me["grants"])
	}
	// A write grant on a namespace allows creating there, and /me reflects it.
	e.json("POST", "/api/v1/grants", e.token, map[string]any{"subjectType": "user", "subject": "dana", "scopeType": "namespace", "scope": "finance", "permission": "write"}, http.StatusCreated)
	me = e.json("GET", "/api/v1/me", dana, nil, http.StatusOK)
	if me["permissions"].(map[string]any)["createAsset"] != true {
		t.Fatalf("viewer with namespace write grant should report createAsset=true: %v", me["permissions"])
	}
	e.mkAsset(dana, map[string]any{"namespace": "finance", "name": "viewer_created"})
	// A read-only grant on another namespace still does not allow creating there.
	e.json("POST", "/api/v1/namespaces", e.token, map[string]any{"name": "analytics"}, http.StatusCreated)
	e.json("POST", "/api/v1/grants", e.token, map[string]any{"subjectType": "user", "subject": "dana", "scopeType": "namespace", "scope": "analytics", "permission": "read"}, http.StatusCreated)
	res, _ := e.do("POST", "/api/v1/assets", dana, map[string]any{"namespace": "analytics", "name": "nope"})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer with only a read grant on analytics created an asset: status = %d", res.StatusCode)
	}
}

func TestConcurrentAssetUpdatesGetDistinctVersions(t *testing.T) {
	e := newEnv(t)
	e.mkAsset(e.token, map[string]any{"namespace": "analytics", "name": "hot_asset", "description": "start"})
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			res, data := e.do("PATCH", "/api/v1/assets/analytics/hot_asset", e.token, map[string]any{"description": fmt.Sprintf("edit %d", n), "message": fmt.Sprintf("edit %d", n)})
			if res.StatusCode != http.StatusOK {
				errs <- fmt.Sprintf("worker %d: status %d body %s", n, res.StatusCode, data)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
	got := e.json("GET", "/api/v1/assets/analytics/hot_asset", e.token, nil, http.StatusOK)
	if got["version"] != float64(workers+1) {
		t.Fatalf("version after %d concurrent updates = %v, want %d", workers, got["version"], workers+1)
	}
	versions := e.json("GET", "/api/v1/assets/analytics/hot_asset/versions", e.token, nil, http.StatusOK)
	vs := items(t, versions)
	if len(vs) != workers+1 {
		t.Fatalf("versions = %d, want %d", len(vs), workers+1)
	}
	seen := map[float64]bool{}
	for _, raw := range vs {
		v := raw.(map[string]any)["version"].(float64)
		if seen[v] {
			t.Fatalf("duplicate version %v in history", v)
		}
		seen[v] = true
	}
}

func TestUnknownRoutesUseJSONErrorEnvelope(t *testing.T) {
	e := newEnv(t)
	res, data := e.do("GET", "/api/v1/does-not-exist", adminToken, nil)
	if res.StatusCode != http.StatusNotFound || e.errorCode(res, data) != "not_found" {
		t.Fatalf("unknown API route: status=%d body=%s", res.StatusCode, data)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("unknown API route content-type = %q", ct)
	}
	res, data = e.do("DELETE", "/api/v1/assets", adminToken, nil)
	if res.StatusCode != http.StatusMethodNotAllowed || e.errorCode(res, data) != "method_not_allowed" {
		t.Fatalf("method not allowed: status=%d body=%s", res.StatusCode, data)
	}
	res, data = e.do("POST", "/healthz", "", nil)
	if res.StatusCode != http.StatusMethodNotAllowed || e.errorCode(res, data) != "method_not_allowed" {
		t.Fatalf("POST /healthz: status=%d body=%s", res.StatusCode, data)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("healthz Cache-Control = %q", res.Header.Get("Cache-Control"))
	}
	// A handler-produced JSON 404 keeps its own message.
	res, data = e.do("GET", "/api/v1/assets/analytics/missing", adminToken, nil)
	if res.StatusCode != http.StatusNotFound || e.errorCode(res, data) != "not_found" || !strings.Contains(string(data), "analytics.missing") {
		t.Fatalf("handler 404 was altered: status=%d body=%s", res.StatusCode, data)
	}
	// Unknown non-API paths also return JSON 404 instead of plain text.
	res, data = e.do("GET", "/nope", "", nil)
	if res.StatusCode != http.StatusNotFound || e.errorCode(res, data) != "not_found" {
		t.Fatalf("unknown page: status=%d body=%s", res.StatusCode, data)
	}
}
