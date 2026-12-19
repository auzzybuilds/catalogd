package client_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/auzzybuilds/catalogd"
	"github.com/auzzybuilds/catalogd/client"
	"github.com/auzzybuilds/catalogd/internal/api"
	"github.com/auzzybuilds/catalogd/internal/store"
)

const clientAdminToken = "client-admin-token-0123456789"

func newTestServer(t *testing.T) (*client.Client, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "client.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, _, err := st.BootstrapAdmin(context.Background(), clientAdminToken); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	srv := api.New(st, api.Options{StaticFS: catalogd.WebFS(), OpenAPI: catalogd.OpenAPI, Version: "client-test"})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return client.New(ts.URL, clientAdminToken), st
}

func strp(s string) *string { return &s }

func assertAPIError(t *testing.T, err error, status int, code string) *client.APIError {
	t.Helper()
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v (%T), want *client.APIError", err, err)
	}
	if apiErr.StatusCode != status || apiErr.Code != code {
		t.Fatalf("APIError = %+v, want status %d code %q", apiErr, status, code)
	}
	if apiErr.Message == "" {
		t.Fatalf("APIError has no message: %+v", apiErr)
	}
	return apiErr
}

func TestClientAssetsAndErrors(t *testing.T) {
	c, _ := newTestServer(t)
	ctx := context.Background()

	health, err := c.Health(ctx)
	if err != nil || health["status"] != "ok" {
		t.Fatalf("health = %v, err = %v", health, err)
	}
	me, err := c.Me(ctx)
	if err != nil || me.Username != "admin" || me.Role != "admin" {
		t.Fatalf("me = %+v, err = %v", me, err)
	}
	stats, err := c.Stats(ctx)
	if err != nil || stats.Assets != 0 || stats.Users != 1 {
		t.Fatalf("stats = %+v, err = %v", stats, err)
	}

	created, err := c.CreateAsset(ctx, client.AssetInput{
		Namespace: "analytics", Name: "fct_orders", Description: "Order facts", Tags: []string{"core", "finance"},
		Columns: []client.Column{{Name: "order_id", Type: "bigint", PrimaryKey: true}, {Name: "net_revenue", Type: "numeric(14,2)", Nullable: true}},
		Message: "first version",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID == 0 || created.FullName != "analytics.fct_orders" || created.Version != 1 || created.Health != "unknown" || len(created.Columns) != 2 {
		t.Fatalf("created = %+v", created)
	}

	got, err := c.GetAsset(ctx, "analytics", "fct_orders")
	if err != nil || got.Description != "Order facts" || got.Owner != "admin" || got.Visibility != "public" {
		t.Fatalf("get = %+v, err = %v", got, err)
	}

	updated, err := c.UpdateAsset(ctx, "analytics", "fct_orders", client.AssetPatch{
		Description: strp("Certified order facts"), Tags: &[]string{"certified"}, Owner: strp("maya"), Message: "certify",
	})
	if err != nil || updated.Version != 2 || updated.Description != "Certified order facts" || updated.Owner != "maya" {
		t.Fatalf("update = %+v, err = %v", updated, err)
	}

	versions, err := c.ListVersions(ctx, "analytics", "fct_orders")
	if err != nil || len(versions) != 2 || versions[0].Version != 2 || versions[1].Message != "first version" {
		t.Fatalf("versions = %+v, err = %v", versions, err)
	}
	v1, err := c.GetVersion(ctx, "analytics", "fct_orders", 1)
	if err != nil || v1.Version != 1 || v1.CreatedBy != "admin" {
		t.Fatalf("version 1 = %+v, err = %v", v1, err)
	}

	if _, err := c.CreateAsset(ctx, client.AssetInput{Namespace: "analytics", Name: "dim_customers"}); err != nil {
		t.Fatalf("create second: %v", err)
	}
	list, err := c.ListAssets(ctx, client.AssetListFilter{Namespace: "analytics", Sort: "name", Limit: 10})
	if err != nil || list.Total != 2 || len(list.Items) != 2 || list.Items[0].Name != "dim_customers" {
		t.Fatalf("list = %+v, err = %v", list, err)
	}
	tagged, err := c.ListAssets(ctx, client.AssetListFilter{Tag: "certified"})
	if err != nil || tagged.Total != 1 || tagged.Items[0].Name != "fct_orders" {
		t.Fatalf("tag filter = %+v, err = %v", tagged, err)
	}

	// Errors are typed and carry the server code.
	_, err = c.GetAsset(ctx, "analytics", "nope")
	assertAPIError(t, err, 404, "not_found")
	_, err = c.CreateAsset(ctx, client.AssetInput{Namespace: "analytics", Name: "fct_orders"})
	assertAPIError(t, err, 409, "conflict")
	res, err := c.CreateAsset(ctx, client.AssetInput{Name: "Bad Name!"})
	assertAPIError(t, err, 400, "invalid_input")
	if res != nil {
		t.Fatalf("expected nil asset on error, got %+v", res)
	}

	if err := c.DeleteAsset(ctx, "analytics", "dim_customers"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	err = c.DeleteAsset(ctx, "analytics", "dim_customers")
	assertAPIError(t, err, 404, "not_found")

	// A bad token yields a 401 APIError.
	bad := client.New(strings.TrimRight(c.BaseURL, "/"), "wrong-token")
	_, err = bad.Me(ctx)
	assertAPIError(t, err, 401, "unauthorized")
}

func TestClientLineageSearchAndChecks(t *testing.T) {
	c, _ := newTestServer(t)
	ctx := context.Background()

	if _, err := c.CreateAsset(ctx, client.AssetInput{
		Namespace: "raw", Name: "orders",
		Columns: []client.Column{{Name: "order_id", Type: "bigint"}, {Name: "customer_id", Type: "bigint"}, {Name: "total_amount", Type: "numeric"}, {Name: "status", Type: "text"}},
	}); err != nil {
		t.Fatalf("create raw: %v", err)
	}
	if _, err := c.CreateAsset(ctx, client.AssetInput{
		Namespace: "analytics", Name: "mart_sales",
		Definition: "CREATE TABLE analytics.mart_sales AS\nSELECT o.customer_id, SUM(o.total_amount) AS revenue\nFROM raw.orders o\nWHERE o.status = 'paid'\nGROUP BY 1",
		Owner:      "maya",
	}); err != nil {
		t.Fatalf("create mart: %v", err)
	}

	g, err := c.GetLineage(ctx, "analytics", "mart_sales", client.LineageOptions{Direction: "upstream", Depth: 2, Columns: true})
	if err != nil {
		t.Fatalf("lineage: %v", err)
	}
	if g.Root != "analytics.mart_sales" || len(g.Upstream) != 1 || g.Upstream[0] != "raw.orders" || len(g.Nodes) != 2 {
		t.Fatalf("lineage graph = %+v", g)
	}
	sawColumn := false
	for _, e := range g.Edges {
		if e.Kind == "column" && e.TargetColumn == "revenue" {
			sawColumn = true
		}
	}
	if !sawColumn {
		t.Fatalf("no revenue column edge in %+v", g.Edges)
	}

	preview, err := c.LineageSQL(ctx, "SELECT order_id, amount AS total FROM raw.orders", "")
	if err != nil || !preview.Preview || len(preview.Mappings) == 0 {
		t.Fatalf("preview = %+v, err = %v", preview, err)
	}
	_, err = c.LineageSQL(ctx, "SELECT FROM WHERE", "")
	assertAPIError(t, err, 400, "invalid_input")

	sr, err := c.Search(ctx, client.SearchOptions{Q: "revenue", Limit: 10})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if sr.Total != 1 || len(sr.Hits) != 1 || sr.Hits[0].Asset.Name != "mart_sales" || sr.TookMs < 0 {
		t.Fatalf("search result = %+v", sr)
	}
	none, err := c.Search(ctx, client.SearchOptions{Q: "zzzznotfound"})
	if err != nil || none.Total != 0 || len(none.Hits) != 0 {
		t.Fatalf("empty search = %+v, err = %v", none, err)
	}

	chk, err := c.CreateCheck(ctx, "analytics", "mart_sales", client.CheckInput{Name: "revenue_not_null", Kind: "not_null", Description: "Revenue must be populated", Config: map[string]any{"column": "revenue"}})
	if err != nil || chk.ID == 0 || !chk.Enabled || chk.Asset != "analytics.mart_sales" {
		t.Fatalf("create check = %+v, err = %v", chk, err)
	}
	run, err := c.RecordCheckRun(ctx, "analytics", "mart_sales", chk.ID, client.CheckRunInput{Status: "fail", Message: "2 rows are NULL", Metrics: map[string]any{"nulls": 2}, DurationMs: 12})
	if err != nil || run.Status != "fail" || run.CheckID != chk.ID || run.RanBy != "admin" || run.DurationMs != 12 {
		t.Fatalf("record run = %+v, err = %v", run, err)
	}
	checks, err := c.ListChecks(ctx, "analytics", "mart_sales")
	if err != nil || len(checks) != 1 || checks[0].LastStatus != "fail" || checks[0].RunCount != 1 {
		t.Fatalf("checks = %+v, err = %v", checks, err)
	}
	failing, err := c.ListFailingChecks(ctx, 10)
	if err != nil || len(failing) != 1 || failing[0].Asset != "analytics.mart_sales" || failing[0].CheckID != chk.ID {
		t.Fatalf("failing = %+v, err = %v", failing, err)
	}
	asset, err := c.GetAsset(ctx, "analytics", "mart_sales")
	if err != nil || asset.Health != "failing" {
		t.Fatalf("asset health = %+v, err = %v", asset, err)
	}
	_, err = c.RecordCheckRun(ctx, "analytics", "mart_sales", chk.ID, client.CheckRunInput{Status: "amazing"})
	assertAPIError(t, err, 400, "invalid_input")
	_, err = c.CreateCheck(ctx, "analytics", "missing", client.CheckInput{Name: "x", Kind: "custom"})
	assertAPIError(t, err, 404, "not_found")
}

func TestClientGovernance(t *testing.T) {
	c, _ := newTestServer(t)
	ctx := context.Background()

	if _, err := c.CreateAsset(ctx, client.AssetInput{Namespace: "finance", Name: "board_pack", Visibility: "restricted", Owner: "priya"}); err != nil {
		t.Fatalf("create restricted: %v", err)
	}
	nss, err := c.ListNamespaces(ctx)
	if err != nil || len(nss) == 0 {
		t.Fatalf("namespaces = %+v, err = %v", nss, err)
	}
	ns, err := c.CreateNamespace(ctx, map[string]any{"name": "marketing", "description": "Growth", "owner": "maya"})
	if err != nil || ns.Name != "marketing" || ns.Visibility != "public" {
		t.Fatalf("create namespace = %+v, err = %v", ns, err)
	}

	if _, err := c.CreateUser(ctx, "dana", "viewer"); err != nil {
		t.Fatalf("create user: %v", err)
	}
	users, err := c.ListUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("users = %+v, err = %v", users, err)
	}
	_, err = c.CreateUser(ctx, "dana", "viewer")
	assertAPIError(t, err, 409, "conflict")

	grant, err := c.CreateGrant(ctx, client.GrantInput{SubjectType: "user", Subject: "dana", ScopeType: "asset", Scope: "finance.board_pack", Permission: "read"})
	if err != nil || grant.ID == 0 || grant.Permission != "read" || grant.CreatedBy != "admin" {
		t.Fatalf("create grant = %+v, err = %v", grant, err)
	}
	grants, err := c.ListGrants(ctx)
	if err != nil || len(grants) != 1 {
		t.Fatalf("grants = %+v, err = %v", grants, err)
	}

	tok, err := c.CreateToken(ctx, "dana", "laptop")
	if err != nil || !strings.HasPrefix(tok.Secret, "cd_") || tok.User != "dana" {
		t.Fatalf("create token = %+v, err = %v", tok, err)
	}
	// Dana's token sees the granted asset and cannot manage users.
	dana := client.New(c.BaseURL, tok.Secret)
	got, err := dana.GetAsset(ctx, "finance", "board_pack")
	if err != nil || got.FullName != "finance.board_pack" {
		t.Fatalf("dana get restricted = %+v, err = %v", got, err)
	}
	_, err = dana.ListUsers(ctx)
	assertAPIError(t, err, 403, "forbidden")

	tokens, err := c.ListTokens(ctx, "dana")
	if err != nil || len(tokens) != 1 || tokens[0].User != "dana" {
		t.Fatalf("tokens = %+v, err = %v", tokens, err)
	}
	if err := c.RevokeToken(ctx, tok.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	_, err = dana.Me(ctx)
	assertAPIError(t, err, 401, "unauthorized")
	if err := c.RevokeToken(ctx, 99999); err == nil {
		t.Fatal("revoke missing token: expected error")
	} else {
		assertAPIError(t, err, 404, "not_found")
	}

	audit, err := c.ListAudit(ctx, client.AuditOptions{Limit: 50})
	if err != nil || len(audit.Items) == 0 || audit.Total < 5 {
		t.Fatalf("audit = %+v, err = %v", audit, err)
	}
	filtered, err := c.ListAudit(ctx, client.AuditOptions{Action: "grant.create", Limit: 10})
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].ResourceType != "grant" || filtered.Items[0].Actor != "admin" {
		t.Fatalf("audit filtered = %+v, err = %v", filtered, err)
	}
	if err := c.DeleteGrant(ctx, grant.ID); err != nil {
		t.Fatalf("delete grant: %v", err)
	}
	if err := c.DeleteUser(ctx, "dana"); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	_, err = c.CreateAsset(ctx, client.AssetInput{Name: "x"})
	if err != nil {
		t.Fatalf("sanity create: %v", err)
	}
}

func TestClientImport(t *testing.T) {
	c, _ := newTestServer(t)
	ctx := context.Background()

	path := filepath.Join(t.TempDir(), "mini.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE teams (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE members (id INTEGER PRIMARY KEY, team_id INTEGER NOT NULL REFERENCES teams(id), email TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	_ = db.Close()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	dry, err := c.ImportSQLite(ctx, bytes.NewReader(raw), "org", "maya", true)
	if err != nil {
		t.Fatalf("dry-run upload: %v", err)
	}
	if dry.Driver != "sqlite" || dry.Tables != 2 || dry.AssetsCreated != 2 || dry.ReferenceEdges != 1 {
		t.Fatalf("dry run = %+v", dry)
	}
	// Dry run wrote nothing.
	if list, err := c.ListAssets(ctx, client.AssetListFilter{Namespace: "org"}); err != nil || list.Total != 0 {
		t.Fatalf("assets after dry run = %+v, err = %v", list, err)
	}

	res, err := c.ImportSQLite(ctx, bytes.NewReader(raw), "org", "maya", false)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if res.Driver != "sqlite" || res.Tables != 2 || res.AssetsCreated != 2 || res.AssetsUpdated != 0 || res.ReferenceEdges != 1 || res.Columns != 5 {
		t.Fatalf("import = %+v", res)
	}
	if len(res.Assets) != 2 || res.Assets[0] != "org.members" || res.Assets[1] != "org.teams" {
		t.Fatalf("import assets = %v", res.Assets)
	}
	members, err := c.GetAsset(ctx, "org", "members")
	if err != nil || len(members.Columns) != 3 || members.Owner != "maya" {
		t.Fatalf("members = %+v, err = %v", members, err)
	}
	g, err := c.GetLineage(ctx, "org", "members", client.LineageOptions{Direction: "upstream", Depth: 1, Columns: true})
	if err != nil || len(g.Upstream) != 1 || g.Upstream[0] != "org.teams" {
		t.Fatalf("members lineage = %+v, err = %v", g, err)
	}

	// Re-importing the same file updates nothing.
	again, err := c.ImportSQLite(ctx, bytes.NewReader(raw), "org", "maya", false)
	if err != nil || again.AssetsCreated != 0 || again.AssetsUnchanged != 2 {
		t.Fatalf("second import = %+v, err = %v", again, err)
	}

	// Uploading garbage is a 400 import_failed.
	_, err = c.ImportSQLite(ctx, strings.NewReader("not a database at all"), "org", "", false)
	assertAPIError(t, err, 400, "import_failed")

	// The JSON import endpoint: a dry run via file path works, a bad DSN fails.
	imp, err := c.ImportPostgres(ctx, client.ImportRequest{Driver: "sqlite", DSN: path, Namespace: "legacy", DryRun: true})
	if err != nil || imp.Driver != "sqlite" || imp.AssetsCreated != 2 {
		t.Fatalf("json sqlite import = %+v, err = %v", imp, err)
	}
	_, err = c.ImportPostgres(ctx, client.ImportRequest{Driver: "mysql", DSN: "x"})
	assertAPIError(t, err, 400, "invalid_input")
	_, err = c.ImportPostgres(ctx, client.ImportRequest{DSN: "postgres://user:pass@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"})
	assertAPIError(t, err, 400, "import_failed")
}

func TestClientContextCancellation(t *testing.T) {
	c, _ := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Stats(ctx); err == nil {
		t.Fatal("canceled context: expected an error")
	}
	// A client pointing at an unreachable host also fails cleanly.
	dead := client.New("http://127.0.0.1:1", "token")
	if _, err := dead.Health(context.Background()); err == nil {
		t.Fatal("unreachable host: expected an error")
	}
}
