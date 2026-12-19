package lineage

import (
	"sort"
	"strings"
	"testing"
)

func mustParse(t *testing.T, sql string) *Statement {
	t.Helper()
	st, err := Parse(sql, "analytics")
	if err != nil {
		t.Fatalf("parse failed: %v\nSQL: %s", err, sql)
	}
	return st
}

func mappingKeys(st *Statement) []string {
	var out []string
	for _, m := range st.Mappings {
		k := m.SourceNamespace + "." + m.SourceAsset + "." + m.SourceColumn + "->" + m.TargetColumn
		if !m.Direct {
			k += " (derived)"
		}
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func tableFQNs(st *Statement) []string {
	var out []string
	for _, t := range st.Tables {
		out = append(out, t.FQN())
	}
	sort.Strings(out)
	return out
}

func hasMapping(st *Statement, srcAsset, srcCol, dstCol string, direct bool) bool {
	for _, m := range st.Mappings {
		if m.SourceAsset == srcAsset && m.SourceColumn == srcCol && m.TargetColumn == dstCol && m.Direct == direct {
			return true
		}
	}
	return false
}

func TestParseSimpleSelect(t *testing.T) {
	st := mustParse(t, "SELECT id, name AS customer_name FROM raw.customers")
	if st.Kind != KindSelect || st.TargetName != "" {
		t.Fatalf("kind=%s target=%s", st.Kind, st.TargetName)
	}
	if got := tableFQNs(st); len(got) != 1 || got[0] != "raw.customers" {
		t.Fatalf("tables=%v", got)
	}
	if !hasMapping(st, "customers", "id", "id", true) || !hasMapping(st, "customers", "name", "customer_name", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	if st.Tables[0].Namespace != "raw" {
		t.Fatalf("namespace=%s", st.Tables[0].Namespace)
	}
}

func TestParseDefaultNamespace(t *testing.T) {
	st := mustParse(t, "SELECT a FROM orders")
	if st.Tables[0].Namespace != "analytics" || st.Tables[0].Name != "orders" {
		t.Fatalf("table=%+v", st.Tables[0])
	}
}

func TestParseCTASWithExpressions(t *testing.T) {
	st := mustParse(t, `CREATE TABLE analytics.daily_revenue AS
		SELECT DATE_TRUNC('day', o.created_at) AS order_day,
		       SUM(oi.quantity * oi.unit_price) AS revenue,
		       COUNT(*) AS order_count
		FROM raw.orders o
		JOIN raw.order_items oi ON oi.order_id = o.id
		GROUP BY 1`)
	if st.Kind != KindCTAS || st.TargetFQN() != "analytics.daily_revenue" {
		t.Fatalf("kind=%s target=%s", st.Kind, st.TargetFQN())
	}
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.order_items,raw.orders" {
		t.Fatalf("tables=%v", got)
	}
	if !hasMapping(st, "orders", "created_at", "order_day", false) {
		t.Fatalf("missing created_at mapping: %v", mappingKeys(st))
	}
	if !hasMapping(st, "order_items", "quantity", "revenue", false) || !hasMapping(st, "order_items", "unit_price", "revenue", false) {
		t.Fatalf("missing revenue mappings: %v", mappingKeys(st))
	}
	if hasMapping(st, "orders", "*", "order_count", false) {
		t.Fatalf("COUNT(*) must not create a column mapping: %v", mappingKeys(st))
	}
	for _, m := range st.Mappings {
		if m.TargetColumn == "revenue" {
			if m.Direct || !strings.Contains(m.Transform, "SUM") {
				t.Fatalf("revenue mapping should be derived with SUM transform: %+v", m)
			}
		}
	}
	if len(st.OutputColumns) != 3 {
		t.Fatalf("output cols=%v", st.OutputColumns)
	}
}

func TestParseJoinAliasesAndStar(t *testing.T) {
	st := mustParse(t, "CREATE TABLE mart AS SELECT c.*, o.total FROM raw.customers c LEFT JOIN raw.orders o ON o.customer_id = c.id")
	var wild, named int
	for _, m := range st.Mappings {
		if m.SourceAsset == "customers" && m.SourceColumn == "*" && m.TargetColumn == "*" {
			wild++
		}
		if m.SourceAsset == "orders" && m.SourceColumn == "total" && m.TargetColumn == "total" && m.Direct {
			named++
		}
	}
	if wild != 1 || named != 1 {
		t.Fatalf("wild=%d named=%d mappings=%v", wild, named, mappingKeys(st))
	}
}

func TestParseCTEChain(t *testing.T) {
	sql := `WITH paid_orders AS (
			SELECT o.id AS order_id, o.customer_id, o.amount
			FROM raw.orders o
			WHERE o.status = 'paid'
		), per_customer AS (
			SELECT customer_id, SUM(amount) AS lifetime_value
			FROM paid_orders
			GROUP BY customer_id
		)
		INSERT INTO analytics.customer_ltv (customer_id, ltv)
		SELECT customer_id, lifetime_value FROM per_customer`
	st := mustParse(t, sql)
	if st.Kind != KindInsert || st.TargetFQN() != "analytics.customer_ltv" {
		t.Fatalf("kind=%s target=%s", st.Kind, st.TargetFQN())
	}
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.orders" {
		t.Fatalf("tables=%v", got)
	}
	if !hasMapping(st, "orders", "customer_id", "customer_id", true) {
		t.Fatalf("expected direct customer_id mapping: %v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "amount", "ltv", false) {
		t.Fatalf("expected amount->ltv derived mapping: %v", mappingKeys(st))
	}
}

func TestParseCTEWithColumns(t *testing.T) {
	st := mustParse(t, `WITH x (a, b) AS (SELECT id, total FROM raw.orders)
		SELECT a, b * 2 AS doubled FROM x`)
	if !hasMapping(st, "orders", "id", "a", true) || !hasMapping(st, "orders", "total", "doubled", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseCreateView(t *testing.T) {
	st := mustParse(t, `CREATE OR REPLACE VIEW analytics.v_active_customers AS
		SELECT id, email FROM raw.customers WHERE active = TRUE`)
	if st.Kind != KindView || st.TargetFQN() != "analytics.v_active_customers" {
		t.Fatalf("kind=%s target=%s", st.Kind, st.TargetFQN())
	}
	if !hasMapping(st, "customers", "id", "id", true) || !hasMapping(st, "customers", "email", "email", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseCreateMaterializedView(t *testing.T) {
	st := mustParse(t, `CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_totals AS SELECT customer_id, SUM(total) AS total FROM raw.orders GROUP BY customer_id`)
	if st.Kind != KindView || st.TargetFQN() != "analytics.mv_totals" {
		t.Fatalf("kind=%s target=%s", st.Kind, st.TargetFQN())
	}
	if !hasMapping(st, "orders", "total", "total", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseInsertWithColumnList(t *testing.T) {
	st := mustParse(t, `INSERT INTO analytics.top_customers (cid, spend) SELECT customer_id, SUM(total) FROM raw.orders GROUP BY customer_id`)
	if !hasMapping(st, "orders", "customer_id", "cid", true) || !hasMapping(st, "orders", "total", "spend", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	if len(st.TargetColumns) != 2 || st.TargetColumns[0] != "cid" {
		t.Fatalf("target columns=%v", st.TargetColumns)
	}
}

func TestParseInsertWithoutColumnList(t *testing.T) {
	st := mustParse(t, `INSERT INTO analytics.customer_copy SELECT id, email FROM raw.customers`)
	if !hasMapping(st, "customers", "id", "id", true) || !hasMapping(st, "customers", "email", "email", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseInsertValuesNoLineage(t *testing.T) {
	st := mustParse(t, `INSERT INTO analytics.lookup (code, label) VALUES ('a', 'Alpha'), ('b', 'Beta')`)
	if len(st.Tables) != 0 || len(st.Mappings) != 0 {
		t.Fatalf("expected no lineage, got tables=%v mappings=%v", st.Tables, st.Mappings)
	}
	if st.TargetFQN() != "analytics.lookup" {
		t.Fatalf("target=%s", st.TargetFQN())
	}
}

func TestParseUnion(t *testing.T) {
	st := mustParse(t, `CREATE TABLE analytics.all_events AS
		SELECT id, 'web' AS source FROM raw.page_views
		UNION ALL
		SELECT event_id AS id, 'app' AS source FROM raw.app_events`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.app_events,raw.page_views" {
		t.Fatalf("tables=%v", got)
	}
	if !hasMapping(st, "page_views", "id", "id", true) || !hasMapping(st, "app_events", "event_id", "id", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	var srcMappings int
	for _, m := range st.Mappings {
		if m.TargetColumn == "source" {
			srcMappings++
		}
	}
	if srcMappings != 0 {
		t.Fatalf("literal column must not have source mappings: %v", mappingKeys(st))
	}
}

func TestParseSubqueryInFrom(t *testing.T) {
	st := mustParse(t, `SELECT s.customer_id, s.spend FROM (SELECT customer_id, SUM(total) AS spend FROM raw.orders GROUP BY customer_id) s WHERE s.spend > 100`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.orders" {
		t.Fatalf("tables=%v", got)
	}
	if !hasMapping(st, "orders", "customer_id", "customer_id", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "total", "spend", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseScalarSubquery(t *testing.T) {
	st := mustParse(t, `SELECT c.id, (SELECT MAX(o.created_at) FROM raw.orders o WHERE o.customer_id = c.id) AS last_order
		FROM raw.customers c`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.customers,raw.orders" {
		t.Fatalf("tables=%v", got)
	}
	if !hasMapping(st, "orders", "created_at", "last_order", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseWhereSubqueryTables(t *testing.T) {
	st := mustParse(t, `CREATE TABLE analytics.high_value AS
		SELECT id, total FROM raw.orders
		WHERE customer_id IN (SELECT id FROM raw.customers WHERE segment = 'enterprise')
		  AND EXISTS (SELECT 1 FROM raw.payments p WHERE p.order_id = orders.id)`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.customers,raw.orders,raw.payments" {
		t.Fatalf("tables=%v", got)
	}
}

func TestParseQuotedIdentifiers(t *testing.T) {
	st := mustParse(t, `SELECT "Customer ID" AS "Customer ID", "Order Total" FROM "Sales"."Raw Orders"`)
	if st.Tables[0].Namespace != "sales" || st.Tables[0].Name != "Raw Orders" {
		t.Fatalf("table=%+v", st.Tables[0])
	}
	if !hasMapping(st, "Raw Orders", "order total", "order total", true) || !hasMapping(st, "Raw Orders", "customer id", "customer id", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseCommentsAndStrings(t *testing.T) {
	st := mustParse(t, `-- leading comment
		SELECT /* inline, with ; and SELECT */ id,
		       'FROM fake.table JOIN other' AS label,
		       'it''s ok' AS quoted
		FROM raw.orders -- trailing
		WHERE note <> 'x -- not a comment'`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.orders" {
		t.Fatalf("tables=%v", got)
	}
	if !hasMapping(st, "orders", "id", "id", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseDollarQuotedString(t *testing.T) {
	st := mustParse(t, `SELECT id, $$select * from secret.table$$ AS body FROM raw.docs`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.docs" {
		t.Fatalf("tables=%v", got)
	}
}

func TestParseBacktickQualifiedName(t *testing.T) {
	st := mustParse(t, "SELECT o.id FROM `my-proj.raw.orders` AS o")
	if len(st.Tables) != 1 || st.Tables[0].Namespace != "raw" || st.Tables[0].Name != "orders" {
		t.Fatalf("tables=%+v", st.Tables)
	}
}

func TestParseBracketIdentifiers(t *testing.T) {
	st := mustParse(t, `SELECT [Order ID] AS order_id FROM [raw].[orders]`)
	if len(st.Tables) != 1 || st.Tables[0].Name != "orders" {
		t.Fatalf("tables=%+v", st.Tables)
	}
	if !hasMapping(st, "orders", "order id", "order_id", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseMultiStatementScript(t *testing.T) {
	sql := `SET search_path = analytics;
		DROP TABLE IF EXISTS staging.x;
		CREATE TABLE staging.stg_orders AS SELECT id, customer_id FROM raw.orders;
		INSERT INTO analytics.fct_orders (order_id, customer_id) SELECT id, customer_id FROM staging.stg_orders;
		CREATE INDEX idx ON analytics.fct_orders(order_id);`
	sc, err := ParseScript(sql, "analytics")
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Statements) != 2 {
		t.Fatalf("want 2 statements, got %d: %+v", len(sc.Statements), sc.Statements)
	}
	if sc.Statements[0].TargetFQN() != "staging.stg_orders" || sc.Statements[1].TargetFQN() != "analytics.fct_orders" {
		t.Fatalf("targets=%s,%s", sc.Statements[0].TargetFQN(), sc.Statements[1].TargetFQN())
	}
	if len(sc.Tables) != 2 {
		t.Fatalf("script tables=%v", sc.Tables)
	}
}

func TestParseErrors(t *testing.T) {
	cases := []string{
		`SELECT id FROM`,
		`SELECT FROM raw.orders`,
		`CREATE VIEW analytics.v AS`,
		`SELECT 'unterminated FROM raw.orders`,
		`INSERT INTO analytics.t`,
		`SELECT a, FROM raw.t`,
	}
	for _, sql := range cases {
		if _, err := ParseScript(sql, "analytics"); err == nil {
			t.Errorf("expected error for %q", sql)
		}
	}
}

func TestParseNoLineageStatement(t *testing.T) {
	if _, err := Parse("DROP TABLE analytics.x", "analytics"); err == nil {
		t.Fatal("expected error for statement without lineage")
	}
	if _, err := Parse("", "analytics"); err == nil {
		t.Fatal("expected error for empty SQL")
	}
}

func TestParseStarThroughCTE(t *testing.T) {
	st := mustParse(t, `WITH base AS (SELECT * FROM raw.events)
		SELECT e.user_id, e.event_type FROM base e`)
	if !hasMapping(st, "events", "user_id", "user_id", true) || !hasMapping(st, "events", "event_type", "event_type", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseStarOverCTEExpands(t *testing.T) {
	st := mustParse(t, `WITH agg AS (SELECT customer_id, SUM(total) AS spend FROM raw.orders GROUP BY customer_id)
		SELECT * FROM agg`)
	if !hasMapping(st, "orders", "customer_id", "customer_id", true) || !hasMapping(st, "orders", "total", "spend", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseUsingJoin(t *testing.T) {
	st := mustParse(t, `SELECT customer_id, o.total, c.name
		FROM raw.orders o JOIN raw.customers c USING (customer_id)`)
	if !hasMapping(st, "orders", "customer_id", "customer_id", false) || !hasMapping(st, "customers", "customer_id", "customer_id", false) {
		t.Fatalf("USING should map both sides: %v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "total", "total", true) || !hasMapping(st, "customers", "name", "name", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseCTEJoin(t *testing.T) {
	st := mustParse(t, `WITH o AS (SELECT * FROM raw.orders), c AS (SELECT * FROM raw.customers)
		SELECT o.id AS order_id, c.email
		FROM o JOIN c ON o.customer_id = c.id`)
	if !hasMapping(st, "orders", "id", "order_id", true) || !hasMapping(st, "customers", "email", "email", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.customers,raw.orders" {
		t.Fatalf("tables=%v", got)
	}
}

func TestParseTypedLiteralsAndCasts(t *testing.T) {
	st := mustParse(t, `SELECT CAST(amount AS DECIMAL(10, 2)) AS amount_dec,
		total::numeric(12,2) AS total_num,
		created_at + INTERVAL '7 days' AS due_at,
		amount / NULLIF(quantity, 0) AS unit_price,
		EXTRACT(YEAR FROM created_at) AS order_year,
		DATE '2024-01-01' AS start_date,
		CASE WHEN status = 'paid' THEN total ELSE 0 END AS paid_total
		FROM raw.orders`)
	if !hasMapping(st, "orders", "amount", "amount_dec", false) {
		t.Fatalf("missing amount_dec: %v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "total", "total_num", false) {
		t.Fatalf("missing total_num: %v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "created_at", "due_at", false) {
		t.Fatalf("missing due_at: %v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "quantity", "unit_price", false) {
		t.Fatalf("missing unit_price: %v", mappingKeys(st))
	}
	for _, bad := range []string{"orders.decimal->", "orders.numeric->", "orders.interval->", "orders.days->", "orders.date->", "orders.year->", "orders.as->"} {
		for _, k := range mappingKeys(st) {
			if strings.Contains(k, bad) {
				t.Fatalf("bogus mapping %q in %v", k, mappingKeys(st))
			}
		}
	}
	if !hasMapping(st, "orders", "created_at", "order_year", false) {
		t.Fatalf("missing order_year: %v", mappingKeys(st))
	}
	if len(st.Tables) != 1 {
		t.Fatalf("typed literal must not create a table: %v", tableFQNs(st))
	}
}

func TestParseWindowFunction(t *testing.T) {
	st := mustParse(t, `SELECT customer_id,
		ROW_NUMBER() OVER (PARTITION BY customer_id ORDER BY created_at DESC) AS rn,
		SUM(total) OVER w AS running_total
		FROM raw.orders
		WINDOW w AS (PARTITION BY customer_id ORDER BY created_at)`)
	if !hasMapping(st, "orders", "created_at", "rn", false) || !hasMapping(st, "orders", "customer_id", "rn", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "total", "running_total", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	for _, k := range mappingKeys(st) {
		if strings.Contains(k, "orders.w->") {
			t.Fatalf("named window must not be treated as a column: %v", mappingKeys(st))
		}
	}
}

func TestParseTableFunction(t *testing.T) {
	st := mustParse(t, `SELECT e.id, u.value FROM raw.events e, UNNEST(e.tags) AS u`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.events" {
		t.Fatalf("tables=%v", got)
	}
	for _, k := range mappingKeys(st) {
		if strings.Contains(k, "events.tags->") || strings.Contains(k, "u.") {
			t.Fatalf("bogus mapping %v", mappingKeys(st))
		}
	}
	if !hasMapping(st, "events", "id", "id", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseCTASWithColumnList(t *testing.T) {
	st := mustParse(t, `CREATE TABLE analytics.summary (customer, revenue) AS SELECT customer_id, SUM(total) FROM raw.orders GROUP BY customer_id`)
	if !hasMapping(st, "orders", "customer_id", "customer", true) || !hasMapping(st, "orders", "total", "revenue", false) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParsePlainCreateTable(t *testing.T) {
	st := mustParse(t, `CREATE TABLE analytics.settings (key TEXT PRIMARY KEY, value TEXT, updated_at TIMESTAMPTZ DEFAULT now())`)
	if st.Kind != KindCTAS || len(st.Tables) != 0 {
		t.Fatalf("unexpected: %+v", st)
	}
	if strings.Join(st.TargetColumns, ",") != "key,value,updated_at" {
		t.Fatalf("cols=%v", st.TargetColumns)
	}
}

func TestParseMultiLineAndSemicolonEnd(t *testing.T) {
	sc, err := ParseScript(`
		-- report
		CREATE TABLE reporting.orders_report AS
		SELECT o.id,
		       c.name AS customer_name
		FROM raw.orders AS o
		INNER JOIN raw.customers AS c ON c.id = o.customer_id;
	`, "analytics")
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Statements) != 1 {
		t.Fatalf("statements=%d", len(sc.Statements))
	}
	st := sc.Statements[0]
	if !strings.HasPrefix(st.SQL, "CREATE TABLE reporting.orders_report") || strings.Contains(st.SQL, ";") {
		t.Fatalf("SQL text=%q", st.SQL)
	}
	if st.Position != 3 {
		t.Fatalf("position=%d", st.Position)
	}
}

func TestParseRecursiveCTE(t *testing.T) {
	st := mustParse(t, `WITH RECURSIVE tree AS (
			SELECT id, parent_id, 1 AS depth FROM raw.categories WHERE parent_id IS NULL
			UNION ALL
			SELECT c.id, c.parent_id, t.depth + 1 FROM raw.categories c JOIN tree t ON c.parent_id = t.id
		)
		SELECT id, parent_id, depth FROM tree`)
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.categories" {
		t.Fatalf("tables=%v", got)
	}
	// The recursive branch references the CTE itself, so only the non-recursive
	// base-case mappings are known: id and parent_id come straight from categories.
	if !hasMapping(st, "categories", "id", "id", true) || !hasMapping(st, "categories", "parent_id", "parent_id", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseNestedSubqueryAliasColumnList(t *testing.T) {
	st := mustParse(t, `SELECT x.a, x.b FROM (SELECT id, total FROM raw.orders) AS x(a, b)`)
	if !hasMapping(st, "orders", "id", "a", true) || !hasMapping(st, "orders", "total", "b", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
	if st.Tables[0].Name != "orders" {
		t.Fatalf("tables=%v", tableFQNs(st))
	}
}

func TestParseAmbiguousUnqualifiedColumnIsSkipped(t *testing.T) {
	st := mustParse(t, `SELECT id, o.total FROM raw.orders o JOIN raw.customers c ON c.id = o.customer_id`)
	// "id" exists in both tables and is not joined with USING: skip it instead of guessing.
	for _, k := range mappingKeys(st) {
		if strings.Contains(k, "->id") {
			t.Fatalf("ambiguous column must be skipped, got %v", mappingKeys(st))
		}
	}
	if !hasMapping(st, "orders", "total", "total", true) {
		t.Fatalf("mappings=%v", mappingKeys(st))
	}
}

func TestParseThreePartSourceName(t *testing.T) {
	st := mustParse(t, `SELECT id FROM prod.analytics.customers`)
	if len(st.Tables) != 1 || st.Tables[0].Namespace != "analytics" || st.Tables[0].Name != "customers" {
		t.Fatalf("tables=%+v", st.Tables)
	}
}

func TestParseDerivedOutputNames(t *testing.T) {
	st := mustParse(t, `SELECT COUNT(*), SUM(total), total + 1, LOWER(name) FROM raw.orders`)
	want := []string{"count", "sum", "col_3", "lower"}
	if strings.Join(st.OutputColumns, ",") != strings.Join(want, ",") {
		t.Fatalf("output cols=%v want %v", st.OutputColumns, want)
	}
}

func TestParseDeduplicatesOutputNames(t *testing.T) {
	st := mustParse(t, `SELECT id, a.id FROM raw.orders, raw.orders a`)
	if strings.Join(st.OutputColumns, ",") != "id,id_2" {
		t.Fatalf("output cols=%v", st.OutputColumns)
	}
}

func TestParseDialectSmoke(t *testing.T) {
	sqls := []string{
		`CREATE OR REPLACE TABLE analytics.t AS SELECT a, b FROM raw.x`,
		`CREATE TEMPORARY TABLE tmp_t AS SELECT a FROM raw.x`,
		`INSERT OVERWRITE analytics.t SELECT a FROM raw.x`,
		"INSERT INTO `proj.analytics.t` (a) SELECT a FROM `proj.raw.x`",
		`SELECT a FROM raw.x QUALIFY ROW_NUMBER() OVER (PARTITION BY a ORDER BY b) = 1`,
		`SELECT a FROM raw.x ORDER BY a DESC NULLS LAST LIMIT 10 OFFSET 5`,
		`SELECT TOP 5 a FROM raw.x`[:0] + `SELECT a FROM raw.x FETCH FIRST 5 ROWS ONLY`,
	}
	for _, sql := range sqls {
		if _, err := Parse(sql, "analytics"); err != nil {
			t.Errorf("parse failed for %q: %v", sql, err)
		}
	}
}

func TestLexErrors(t *testing.T) {
	cases := []string{
		`SELECT 'abc FROM t`,
		`SELECT "abc FROM t`,
		"SELECT `abc FROM t",
		`SELECT /* unterminated FROM t`,
		`SELECT $$unterminated FROM t`,
		`SELECT id FROM t WHERE a = 'x' @#`,
	}
	for _, sql := range cases {
		if _, err := ParseScript(sql, "analytics"); err == nil {
			t.Errorf("expected lex/parse error for %q", sql)
		}
	}
}

func TestParseUnionAllDoesNotReuseLeftTransform(t *testing.T) {
	st := mustParse(t, `CREATE TABLE analytics.revenue_mix AS
		SELECT customer_id, SUM(order_total) AS revenue
		FROM raw.orders
		GROUP BY 1
		UNION ALL
		SELECT customer_id, credit_limit AS revenue
		FROM raw.customers`)
	if st.Kind != KindCTAS || st.TargetFQN() != "analytics.revenue_mix" {
		t.Fatalf("kind=%s target=%s", st.Kind, st.TargetFQN())
	}
	if got := tableFQNs(st); strings.Join(got, ",") != "raw.customers,raw.orders" {
		t.Fatalf("tables=%v", got)
	}
	// Both branches contribute a source column to the output column revenue.
	var sawOrders, sawCustomers bool
	for _, m := range st.Mappings {
		if m.TargetColumn != "revenue" {
			continue
		}
		switch m.SourceAsset {
		case "orders":
			sawOrders = true
			// A combined column has no single expression, so the orders mapping
			// either keeps no transform or, if implemented differently, its own.
			if m.Transform != "" && !strings.Contains(m.Transform, "SUM") {
				t.Errorf("orders mapping has an unexpected transform: %+v", m)
			}
		case "customers":
			sawCustomers = true
			if strings.Contains(m.Transform, "SUM") || strings.Contains(m.Transform, "order_total") {
				t.Errorf("customers mapping inherited the left branch expression: %+v", m)
			}
		}
	}
	if !sawOrders || !sawCustomers {
		t.Fatalf("missing UNION branch mappings: %v", mappingKeys(st))
	}
	// The same query without a UNION keeps the SUM transform on the single mapping.
	plain := mustParse(t, `SELECT customer_id, SUM(order_total) AS revenue FROM raw.orders GROUP BY 1`)
	for _, m := range plain.Mappings {
		if m.TargetColumn == "revenue" && !strings.Contains(m.Transform, "SUM") {
			t.Fatalf("plain aggregate lost its transform: %+v", m)
		}
	}
}

func TestParseUnionDirectColumns(t *testing.T) {
	// Direct columns from both branches stay direct and carry no transform.
	st := mustParse(t, `SELECT id AS key_id, total FROM raw.orders
		UNION
		SELECT customer_id AS key_id, credit_limit FROM raw.customers`)
	if !hasMapping(st, "orders", "id", "key_id", true) || !hasMapping(st, "customers", "customer_id", "key_id", true) {
		t.Fatalf("direct union mappings wrong: %v", mappingKeys(st))
	}
	if !hasMapping(st, "orders", "total", "total", true) || !hasMapping(st, "customers", "credit_limit", "total", true) {
		t.Fatalf("direct union mappings wrong: %v", mappingKeys(st))
	}
	for _, m := range st.Mappings {
		if m.Transform != "" {
			t.Fatalf("direct union mapping has transform %q: %+v", m.Transform, m)
		}
	}
}
