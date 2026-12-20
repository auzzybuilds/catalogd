package importer_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/importer"
)

// TestScanPostgresIntegration runs against a real PostgreSQL server. It is
// skipped unless CATALOGD_TEST_PG_DSN points at a database where the test user
// may create and drop schemas. CI runs it with a postgres:16 service container.
func TestScanPostgresIntegration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CATALOGD_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("CATALOGD_TEST_PG_DSN is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to postgres: %v", err)
	}
	defer conn.Close(context.Background())

	schema := fmt.Sprintf("cat_test_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	}()

	stmts := []string{
		`CREATE TABLE ` + schema + `.customers (
			id BIGINT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			country_code CHAR(2) DEFAULT 'US',
			note TEXT)`,
		`CREATE TABLE ` + schema + `.orders (
			id BIGINT PRIMARY KEY,
			customer_id BIGINT NOT NULL REFERENCES ` + schema + `.customers(id),
			total NUMERIC(12,2) NOT NULL,
			placed_at TIMESTAMPTZ)`,
		`CREATE TABLE ` + schema + `.order_items (
			order_id BIGINT NOT NULL REFERENCES ` + schema + `.orders(id),
			line_no INT NOT NULL,
			sku TEXT NOT NULL,
			qty INT NOT NULL DEFAULT 1,
			PRIMARY KEY (order_id, line_no))`,
		`COMMENT ON TABLE ` + schema + `.orders IS 'Customer orders'`,
		`COMMENT ON COLUMN ` + schema + `.orders.total IS 'Order total in USD'`,
		`CREATE VIEW ` + schema + `.customer_totals AS
			SELECT customer_id, SUM(total) AS lifetime_value FROM ` + schema + `.orders GROUP BY customer_id`,
	}
	for _, s := range stmts {
		if _, err := conn.Exec(ctx, s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}

	tables, err := importer.ScanPostgres(ctx, dsn, schema)
	if err != nil {
		t.Fatalf("scan postgres: %v", err)
	}
	if len(tables) != 4 {
		t.Fatalf("scanned %d tables, want 4 (3 tables + 1 view)", len(tables))
	}
	byName := map[string]importer.Table{}
	for _, tb := range tables {
		if tb.Schema != schema {
			t.Errorf("table %s has schema %q, want %q", tb.Name, tb.Schema, schema)
		}
		byName[tb.Name] = tb
	}

	customers := byName["customers"]
	if customers.Kind != "table" || len(customers.Columns) != 4 {
		t.Fatalf("customers = %+v", customers)
	}
	cols := map[string]catalog.Column{}
	for _, c := range customers.Columns {
		cols[c.Name] = c
	}
	if c := cols["id"]; !c.PrimaryKey || c.Nullable || c.Type != "bigint" || c.Ordinal != 1 {
		t.Errorf("customers.id = %+v", c)
	}
	if c := cols["email"]; c.Nullable || !strings.HasPrefix(c.Type, "text") {
		t.Errorf("customers.email = %+v", c)
	}
	if c := cols["country_code"]; !c.Nullable || c.Type != "character(2)" {
		t.Errorf("customers.country_code = %+v", c)
	}

	orders := byName["orders"]
	if orders.Description != "Customer orders" {
		t.Errorf("orders description = %q, want the COMMENT ON TABLE text", orders.Description)
	}
	if len(orders.ForeignKeys) != 1 {
		t.Fatalf("orders foreign keys = %+v", orders.ForeignKeys)
	}
	fk := orders.ForeignKeys[0]
	if fk.RefSchema != schema || fk.RefTable != "customers" || len(fk.Columns) != 1 || fk.Columns[0] != "customer_id" || len(fk.RefColumns) != 1 || fk.RefColumns[0] != "id" {
		t.Errorf("orders fk = %+v", fk)
	}
	for _, c := range orders.Columns {
		if c.Name == "total" && (c.Description != "Order total in USD" || c.Nullable || !strings.HasPrefix(c.Type, "numeric")) {
			t.Errorf("orders.total = %+v", c)
		}
		if c.Name == "placed_at" && (c.Nullable != true || !strings.HasPrefix(c.Type, "timestamp")) {
			t.Errorf("orders.placed_at = %+v", c)
		}
	}

	items := byName["order_items"]
	pkCount := 0
	for _, c := range items.Columns {
		if c.PrimaryKey {
			pkCount++
		}
	}
	if pkCount != 2 || len(items.ForeignKeys) != 1 || items.ForeignKeys[0].RefTable != "orders" {
		t.Errorf("order_items pk=%d fks=%+v", pkCount, items.ForeignKeys)
	}

	view := byName["customer_totals"]
	if view.Kind != "view" || len(view.Columns) != 2 {
		t.Fatalf("view = %+v", view)
	}

	// Apply the scan into a fresh catalog: tables and the view become assets,
	// foreign keys become reference lineage edges.
	st, actor, access := setup(t)
	res, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "pgshop", Owner: "maya", Driver: "postgres"})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.Driver != "postgres" || res.Tables != 4 || res.AssetsCreated != 4 || res.ReferenceEdges != 2 {
		t.Fatalf("apply result = %+v", res)
	}
	ordersAsset, err := st.GetAsset(ctx, actor, access, "pgshop", "orders")
	if err != nil {
		t.Fatalf("get orders: %v", err)
	}
	if ordersAsset.Description != "Customer orders" || ordersAsset.Owner != "maya" || ordersAsset.Format != "table" || len(ordersAsset.Columns) != 4 {
		t.Fatalf("imported orders = %+v", ordersAsset)
	}
	g, err := st.GetLineage(ctx, actor, access, "pgshop", "order_items", "upstream", 2, true)
	if err != nil {
		t.Fatalf("lineage: %v", err)
	}
	up := map[string]bool{}
	for _, n := range g.Upstream {
		up[n] = true
	}
	if !up["pgshop.orders"] || !up["pgshop.customers"] || len(g.Upstream) != 2 {
		t.Fatalf("upstream = %v, want orders and customers", g.Upstream)
	}
	sawRef := false
	for _, e := range g.Edges {
		if e.Kind == "reference" && e.Source == "pgshop.customers" && e.Target == "pgshop.orders" {
			sawRef = true
		}
	}
	if !sawRef {
		t.Fatalf("customers->orders reference edge missing: %+v", g.Edges)
	}

	// Re-importing is idempotent.
	again, err := importer.Apply(ctx, st, actor, tables, importer.Options{Namespace: "pgshop", Owner: "maya", Driver: "postgres"})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if again.AssetsCreated != 0 || again.AssetsUpdated != 0 || again.AssetsUnchanged != 4 {
		t.Fatalf("second apply = %+v", again)
	}

	// Changing a column in PostgreSQL is picked up as an update.
	if _, err := conn.Exec(ctx, `ALTER TABLE `+schema+`.orders ADD COLUMN discount NUMERIC(5,2) DEFAULT 0`); err != nil {
		t.Fatalf("alter table: %v", err)
	}
	changed, err := importer.ScanPostgres(ctx, dsn, schema)
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	third, err := importer.Apply(ctx, st, actor, changed, importer.Options{Namespace: "pgshop", Owner: "maya", Driver: "postgres"})
	if err != nil {
		t.Fatalf("third apply: %v", err)
	}
	if third.AssetsCreated != 0 || third.AssetsUpdated != 1 || third.AssetsUnchanged != 3 {
		t.Fatalf("third apply = %+v", third)
	}
	ordersAsset, _ = st.GetAsset(ctx, actor, access, "pgshop", "orders")
	if len(ordersAsset.Columns) != 5 || ordersAsset.Columns[4].Name != "discount" {
		t.Fatalf("orders columns after alter = %+v", ordersAsset.Columns)
	}
}
