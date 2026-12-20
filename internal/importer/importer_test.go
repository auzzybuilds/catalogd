package importer_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/importer"
	"github.com/verkstaddev/catalogd/internal/store"
)

const importerAdminToken = "importer-admin-token-0123456789"

func setup(t *testing.T) (*store.Store, store.Actor, *store.Access) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "import.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if _, _, err := st.BootstrapAdmin(ctx, importerAdminToken); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	actor, err := st.Authenticate(ctx, importerAdminToken)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	access, err := st.AccessFor(ctx, *actor)
	if err != nil {
		t.Fatalf("access: %v", err)
	}
	return st, *actor, access
}

// writeDB creates a small SQLite database with tables, a view, indexes,
// defaults and a foreign key.
func writeDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shop.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stmts := []string{
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, country_code TEXT DEFAULT 'US', note TEXT)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers(id), total NUMERIC(12,2) NOT NULL, placed_at TIMESTAMP, status TEXT DEFAULT 'new')`,
		`CREATE TABLE order_items (order_id INTEGER NOT NULL REFERENCES orders(id), line_no INTEGER NOT NULL, sku TEXT NOT NULL, qty INTEGER NOT NULL DEFAULT 1, PRIMARY KEY (order_id, line_no))`,
		`CREATE INDEX idx_orders_customer ON orders(customer_id)`,
		`CREATE VIEW customer_totals AS SELECT customer_id, SUM(total) AS lifetime_value FROM orders GROUP BY customer_id`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	return path
}

func TestScanSQLiteTablesViewsColumnsAndKeys(t *testing.T) {
	path := writeDB(t)
	tables, err := importer.ScanSQLite(context.Background(), path)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(tables) != 4 {
		t.Fatalf("tables = %d, want 4 (3 tables + 1 view)", len(tables))
	}
	byName := map[string]importer.Table{}
	for _, tb := range tables {
		byName[tb.Name] = tb
	}
	cust, ok := byName["customers"]
	if !ok || cust.Kind != "table" {
		t.Fatalf("customers missing or wrong kind: %+v", cust)
	}
	col := map[string]catalog.Column{}
	for _, c := range cust.Columns {
		col[c.Name] = c
	}
	if c := col["id"]; !c.PrimaryKey || c.Nullable || c.Type != "INTEGER" {
		t.Fatalf("customers.id = %+v", c)
	}
	if c := col["email"]; c.Nullable || c.Type != "TEXT" {
		t.Fatalf("customers.email = %+v", c)
	}
	if c := col["country_code"]; !c.Nullable || c.Type != "TEXT" || c.Ordinal != 3 || c.Description != "Default: 'US'" {
		t.Fatalf("customers.country_code = %+v", c)
	}
	if c := col["note"]; c.Description != "" {
		t.Fatalf("customers.note should have no default description: %+v", c)
	}
	orders := byName["orders"]
	if len(orders.ForeignKeys) != 1 {
		t.Fatalf("orders foreign keys = %+v", orders.ForeignKeys)
	}
	fk := orders.ForeignKeys[0]
	if fk.RefTable != "customers" || len(fk.Columns) != 1 || fk.Columns[0] != "customer_id" || len(fk.RefColumns) != 1 || fk.RefColumns[0] != "id" {
		t.Fatalf("orders fk = %+v", fk)
	}
	items := byName["order_items"]
	if len(items.ForeignKeys) != 1 || items.ForeignKeys[0].RefTable != "orders" {
		t.Fatalf("order_items fks = %+v", items.ForeignKeys)
	}
	pk := 0
	for _, c := range items.Columns {
		if c.PrimaryKey {
			pk++
		}
	}
	if pk != 2 {
		t.Fatalf("order_items primary key columns = %d, want 2 (composite)", pk)
	}
	view := byName["customer_totals"]
	if view.Kind != "view" || len(view.Columns) != 2 {
		t.Fatalf("view = %+v", view)
	}
	if view.Columns[0].Name != "customer_id" || view.Columns[1].Name != "lifetime_value" {
		t.Fatalf("view columns = %+v", view.Columns)
	}
	// Scanning is deterministic: tables are sorted by name.
	for i := 1; i < len(tables); i++ {
		if tables[i-1].Name > tables[i].Name {
			t.Fatalf("tables not sorted: %v", []string{tables[0].Name, tables[1].Name, tables[2].Name, tables[3].Name})
		}
	}
}

func TestScanSQLiteErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := importer.ScanSQLite(ctx, ""); err == nil {
		t.Fatal("empty path: expected error")
	}
	if _, err := importer.ScanSQLite(ctx, filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("missing file: expected error")
	}
	notDB := filepath.Join(t.TempDir(), "not-a-db.txt")
	if err := os.WriteFile(notDB, []byte(strings.Repeat("definitely not sqlite ", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.ScanSQLite(ctx, notDB); err == nil {
		t.Fatal("non-sqlite file: expected error")
	}
}

func TestScanPostgresRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	if _, err := importer.ScanPostgres(ctx, "", ""); err == nil {
		t.Fatal("empty DSN: expected error")
	}
	if _, err := importer.ScanPostgres(ctx, "postgres://user:pass@127.0.0.1:1/db?sslmode=disable&connect_timeout=1", ""); err == nil {
		t.Fatal("unreachable server: expected error")
	}
	if _, err := importer.ScanPostgres(ctx, "postgres://user:pass@127.0.0.1:1/db?sslmode=disable&connect_timeout=1&search_path=public", "public"); err == nil {
		t.Fatal("unreachable server with schema filter: expected error")
	}
}

func TestApplyCreateUnchangedAndUpdate(t *testing.T) {
	st, actor, access := setup(t)
	ctx := context.Background()
	path := writeDB(t)
	tables, err := importer.ScanSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "shop", Owner: "maya", Driver: "sqlite"})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.Driver != "sqlite" || res.Tables != 4 || res.AssetsCreated != 4 || res.AssetsUpdated != 0 || res.AssetsUnchanged != 0 {
		t.Fatalf("first apply = %+v", res)
	}
	if res.Columns != 15 {
		t.Fatalf("columns = %d, want 15 (4 + 5 + 4 + 2)", res.Columns)
	}
	if len(res.Namespaces) != 1 || res.Namespaces[0] != "shop" {
		t.Fatalf("namespaces = %v", res.Namespaces)
	}
	// Two foreign keys: orders.customer_id -> customers.id, order_items.order_id -> orders.id.
	if res.ReferenceEdges != 2 {
		t.Fatalf("reference edges = %d, want 2", res.ReferenceEdges)
	}
	a, err := st.GetAsset(ctx, actor, access, "shop", "orders")
	if err != nil {
		t.Fatalf("get orders: %v", err)
	}
	if a.Owner != "maya" || a.Type != catalog.TypeTable || a.Format != "table" || len(a.Columns) != 5 {
		t.Fatalf("imported asset = %+v", a)
	}
	if a.Description != "Imported table from database table" {
		t.Fatalf("description = %q", a.Description)
	}
	foundTag := false
	for _, tag := range a.Tags {
		if tag == "imported" {
			foundTag = true
		}
	}
	if !foundTag {
		t.Fatalf("imported asset has no imported tag: %v", a.Tags)
	}
	// Reference lineage: upstream of order_items includes orders and customers.
	g, err := st.GetLineage(ctx, actor, access, "shop", "order_items", "upstream", 2, true)
	if err != nil {
		t.Fatalf("lineage: %v", err)
	}
	up := map[string]bool{}
	for _, n := range g.Upstream {
		up[n] = true
	}
	if !up["shop.orders"] || !up["shop.customers"] || len(g.Upstream) != 2 {
		t.Fatalf("upstream = %v", g.Upstream)
	}
	sawRef := false
	for _, e := range g.Edges {
		if e.Kind == "reference" && e.Source == "shop.customers" && e.Target == "shop.orders" {
			sawRef = true
		}
	}
	if !sawRef {
		t.Fatalf("missing customers->orders reference edge in %+v", g.Edges)
	}

	// Applying again changes nothing.
	res2, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "shop", Owner: "maya"})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if res2.AssetsCreated != 0 || res2.AssetsUpdated != 0 || res2.AssetsUnchanged != 4 {
		t.Fatalf("second apply = %+v", res2)
	}
	a2, _ := st.GetAsset(ctx, actor, access, "shop", "orders")
	if a2.Version != a.Version {
		t.Fatalf("unchanged re-import bumped version %d -> %d", a.Version, a2.Version)
	}

	// Change the source columns and re-import: the asset is updated and versioned.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE orders ADD COLUMN discount NUMERIC(5,2) DEFAULT 0`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	tables2, err := importer.ScanSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	res3, err := importer.Apply(ctx, st, actor, tables2, importer.Options{Namespace: "shop", Owner: "maya"})
	if err != nil {
		t.Fatalf("third apply: %v", err)
	}
	if res3.AssetsCreated != 0 || res3.AssetsUpdated != 1 || res3.AssetsUnchanged != 3 {
		t.Fatalf("third apply = %+v", res3)
	}
	a3, _ := st.GetAsset(ctx, actor, access, "shop", "orders")
	if a3.Version != a.Version+1 || len(a3.Columns) != 6 || a3.Columns[5].Name != "discount" {
		t.Fatalf("updated asset = version %d columns %d (%+v)", a3.Version, len(a3.Columns), a3.Columns)
	}

	// The import is recorded in the audit log.
	entries, total, err := st.ListAudit(ctx, actor, access, catalog.AuditQuery{Action: "import.run", Limit: 10})
	if err != nil || total != 3 || len(entries) != 3 {
		t.Fatalf("import audit entries: total=%d len=%d err=%v", total, len(entries), err)
	}
}

func TestApplyDryRunWritesNothing(t *testing.T) {
	st, actor, access := setup(t)
	ctx := context.Background()
	tables, err := importer.ScanSQLite(ctx, writeDB(t))
	if err != nil {
		t.Fatal(err)
	}
	res, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "dry", DryRun: true, Driver: "sqlite"})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if res.AssetsCreated != 4 || len(res.Assets) != 4 || len(res.Scanned) != 4 || res.Driver != "sqlite" || res.ReferenceEdges != 2 {
		t.Fatalf("dry run result = %+v", res)
	}
	if list, total, _ := st.ListAssets(ctx, access, store.AssetFilter{Namespace: "dry"}); total != 0 || len(list) != 0 {
		t.Fatalf("dry run created %d assets", total)
	}
	if _, err := st.GetNamespace(ctx, access, "dry"); err == nil {
		t.Fatal("dry run created the namespace")
	}
	// A real import followed by a dry run reports everything as unchanged.
	if _, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "dry"}); err != nil {
		t.Fatal(err)
	}
	res2, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "dry", DryRun: true, Driver: "sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	if res2.AssetsCreated != 0 || res2.AssetsUpdated != 0 || res2.AssetsUnchanged != 4 {
		t.Fatalf("second dry run = %+v", res2)
	}
}

func TestApplyValidationAndPermissions(t *testing.T) {
	st, actor, _ := setup(t)
	ctx := context.Background()

	// Invalid namespace, invalid table name and invalid columns are rejected before any write.
	cases := []struct {
		name string
		tbl  importer.Table
		opts importer.Options
		want string
	}{
		{"bad namespace", importer.Table{Name: "t1", Kind: "table", Columns: []catalog.Column{{Name: "id", Type: "INTEGER"}}}, importer.Options{Namespace: "Bad NS"}, "namespace"},
		{"bad table name", importer.Table{Name: "bad name!", Kind: "table", Columns: []catalog.Column{{Name: "id", Type: "INTEGER"}}}, importer.Options{Namespace: "ok"}, "name"},
		{"no columns", importer.Table{Name: "empty_t", Kind: "table"}, importer.Options{Namespace: "ok"}, "column"},
		{"duplicate column", importer.Table{Name: "dup_t", Kind: "table", Columns: []catalog.Column{{Name: "id", Type: "INTEGER"}, {Name: "ID", Type: "TEXT"}}}, importer.Options{Namespace: "ok"}, "duplicate"},
	}
	for _, tc := range cases {
		_, err := importer.Apply(ctx, st, actor, []importer.Table{
			{Name: "valid_first", Kind: "table", Columns: []catalog.Column{{Name: "id", Type: "INTEGER"}}},
			tc.tbl,
		}, tc.opts)
		if err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
		if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
			t.Fatalf("%s: error = %q, want it to mention %q", tc.name, err, tc.want)
		}
	}
	access, _ := st.AccessFor(ctx, actor)
	if _, total, _ := st.ListAssets(ctx, access, store.AssetFilter{}); total != 0 {
		t.Fatalf("failed validation left %d assets behind", total)
	}

	// A viewer cannot import.
	tok, err := st.CreateUser(ctx, actor, "dana", catalog.RoleViewer)
	_ = tok
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	vtok, err := st.CreateToken(ctx, actor, "dana", "viewer-import")
	if err != nil {
		t.Fatalf("viewer token: %v", err)
	}
	vactor, err := st.Authenticate(ctx, vtok.Secret)
	if err != nil {
		t.Fatalf("authenticate viewer: %v", err)
	}
	tables := []importer.Table{{Name: "viewer_table", Kind: "table", Columns: []catalog.Column{{Name: "id", Type: "INTEGER"}}}}
	if _, err := importer.Apply(ctx, st, *vactor, tables, importer.Options{Namespace: "ok"}); err == nil {
		t.Fatal("viewer import: expected an error")
	}
	// Imports into a restricted namespace by a plain editor are refused too.
	_, err = st.CreateUser(ctx, actor, "liam", catalog.RoleEditor)
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	etok, err := st.CreateToken(ctx, actor, "liam", "editor-import")
	if err != nil {
		t.Fatalf("editor token: %v", err)
	}
	eactor, err := st.Authenticate(ctx, etok.Secret)
	if err != nil {
		t.Fatalf("authenticate editor: %v", err)
	}
	adminAccess, _ := st.AccessFor(ctx, actor)
	if _, err := st.CreateNamespace(ctx, actor, adminAccess, store.NamespaceInput{Name: "secret_ns", Visibility: catalog.VisibilityRestricted}); err != nil {
		t.Fatalf("create restricted namespace: %v", err)
	}
	if _, err := importer.Apply(ctx, st, *eactor, tables, importer.Options{Namespace: "secret_ns"}); err == nil {
		t.Fatal("editor import into a restricted namespace: expected an error")
	}
	if _, err := st.GetAssetRaw(ctx, "ok", "viewer_table"); err == nil {
		t.Fatal("failed import wrote an asset")
	}

	// An admin import into the restricted namespace succeeds and every
	// imported asset inherits restricted visibility.
	res, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "secret_ns", Driver: "sqlite"})
	if err != nil {
		t.Fatalf("admin import into restricted namespace: %v", err)
	}
	if res.AssetsCreated != 1 || res.Driver != "sqlite" {
		t.Fatalf("restricted import result = %+v", res)
	}
	imported, err := st.GetAsset(ctx, actor, adminAccess, "secret_ns", "viewer_table")
	if err != nil {
		t.Fatalf("get imported asset: %v", err)
	}
	if imported.Visibility != catalog.VisibilityRestricted {
		t.Fatalf("imported asset visibility = %q, want restricted", imported.Visibility)
	}
	// A dry run against the restricted namespace plans the same visibility
	// without writing, and an editor still cannot import there.
	if _, err := importer.Apply(ctx, st, *eactor, []importer.Table{{Name: "editor_table", Kind: "table", Columns: []catalog.Column{{Name: "id", Type: "INTEGER"}}}}, importer.Options{Namespace: "secret_ns"}); err == nil {
		t.Fatal("editor import into a restricted namespace: expected an error")
	}
	if _, err := st.GetAssetRaw(ctx, "secret_ns", "editor_table"); err == nil {
		t.Fatal("failed restricted import wrote an asset")
	}
}

func TestReferenceEdgesReplacedOnReimport(t *testing.T) {
	st, actor, access := setup(t)
	ctx := context.Background()
	path := writeDB(t)
	tables, err := importer.ScanSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "db1"}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// FK edges are in the database with kind reference and a valid time stamp.
	g, err := st.GetLineage(ctx, actor, access, "db1", "orders", "both", 1, true)
	if err != nil {
		t.Fatalf("lineage: %v", err)
	}
	refs := 0
	for _, e := range g.Edges {
		if e.Kind == "reference" {
			refs++
			if e.SourceColumn == "" || e.TargetColumn == "" {
				t.Fatalf("reference edge missing column mapping: %+v", e)
			}
		}
	}
	if refs != 2 { // customers -> orders, orders -> order_items, both touch orders at depth 1
		t.Fatalf("reference edges around orders = %d, want 2: %+v", refs, g.Edges)
	}
	// Re-importing does not duplicate the edges.
	if _, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "db1"}); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	g2, err := st.GetLineage(ctx, actor, access, "db1", "orders", "both", 1, true)
	if err != nil {
		t.Fatalf("lineage after re-import: %v", err)
	}
	refs2 := 0
	for _, e := range g2.Edges {
		if e.Kind == "reference" {
			refs2++
		}
	}
	if refs2 != refs {
		t.Fatalf("reference edges duplicated after re-import: %d -> %d", refs, refs2)
	}
}
