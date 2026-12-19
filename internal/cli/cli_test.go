package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/auzzybuilds/catalogd"
	"github.com/auzzybuilds/catalogd/internal/api"
	"github.com/auzzybuilds/catalogd/internal/cli"
	"github.com/auzzybuilds/catalogd/internal/store"
)

const cliAdminToken = "cli-admin-token-0123456789"

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := cli.Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// newServer starts a fresh API server and points the CLI at it via env vars.
func newServer(t *testing.T) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "cli.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, _, err := st.BootstrapAdmin(context.Background(), cliAdminToken); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	srv := api.New(st, api.Options{StaticFS: catalogd.WebFS(), OpenAPI: catalogd.OpenAPI, Version: "cli-test"})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	t.Setenv("CATALOGD_URL", ts.URL)
	t.Setenv("CATALOGD_TOKEN", cliAdminToken)
}

func mustOK(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := run(t, args...)
	if code != 0 {
		t.Fatalf("catalogd %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, out, errOut)
	}
	return out
}

func mustFail(t *testing.T, wantCode int, args ...string) string {
	t.Helper()
	code, out, errOut := run(t, args...)
	if code != wantCode {
		t.Fatalf("catalogd %s: exit %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, wantCode, out, errOut)
	}
	return out + errOut
}

func TestCLIUsageAndVersion(t *testing.T) {
	code, out, errOut := run(t)
	if code != 2 || out != "" || !strings.Contains(errOut, "Usage:") {
		t.Fatalf("no args: code=%d out=%q err=%q", code, out, errOut)
	}
	out = mustOK(t, "help")
	for _, want := range []string{"catalogd serve", "catalogd asset create", "catalogd lineage", "catalogd search", "catalogd grant", "catalogd audit", "catalogd import", "CATALOGD_TOKEN"} {
		if !strings.Contains(out, want) {
			t.Errorf("help text is missing %q", want)
		}
	}
	ver := mustOK(t, "version")
	if !strings.HasPrefix(ver, "catalogd ") || !strings.Contains(ver, "0.1.0") {
		t.Fatalf("version = %q", ver)
	}
	if msg := mustFail(t, 2, "bogus"); !strings.Contains(msg, "unknown command") {
		t.Fatalf("unknown command message = %q", msg)
	}
}

func TestCLISeedCommand(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "seed.db")
	out := mustOK(t, "seed", "--db", dbPath, "--assets", "40")
	for _, want := range []string{"Seeded demo catalog", "assets", "demo-admin-token-catalogd-2026", "Demo API tokens"} {
		if !strings.Contains(out, want) {
			t.Errorf("seed output does not contain %q:\n%s", want, out)
		}
	}
	if fi, err := os.Stat(dbPath); err != nil || fi.Size() == 0 {
		t.Fatalf("seed database missing: %v", err)
	}
	// Re-seeding a non-empty database without --reset is refused.
	msg := mustFail(t, 1, "seed", "--db", dbPath, "--assets", "40")
	if !strings.Contains(msg, "--reset") {
		t.Fatalf("re-seed error = %q, want a --reset hint", msg)
	}
	// With --reset it is rebuilt.
	mustOK(t, "seed", "--db", dbPath, "--assets", "40", "--reset")
}

func TestCLIAssetLifecycle(t *testing.T) {
	newServer(t)
	out := mustOK(t, "asset", "create", "--namespace", "analytics", "--name", "fct_orders",
		"--description", "Order facts", "--owner", "maya", "--tags", "core,finance",
		"--column", "order_id:bigint:Primary key", "--column", "net_revenue:numeric(14,2):Net revenue in USD")
	if !strings.Contains(out, "analytics.fct_orders") {
		t.Fatalf("create output = %q", out)
	}
	// --json prints the raw asset object.
	js := mustOK(t, "asset", "get", "--json", "analytics/fct_orders")
	var asset map[string]any
	if err := json.Unmarshal([]byte(js), &asset); err != nil {
		t.Fatalf("get --json is not JSON: %v\n%s", err, js)
	}
	if asset["fullName"] != "analytics.fct_orders" || asset["owner"] != "maya" || asset["version"] != float64(1) {
		t.Fatalf("asset json = %v", asset)
	}
	cols, _ := asset["columns"].([]any)
	if len(cols) != 2 {
		t.Fatalf("columns = %v", asset["columns"])
	}

	mustOK(t, "asset", "create", "--namespace", "analytics", "--name", "dim_customers", "--type", "table")
	listOut := mustOK(t, "asset", "list", "--namespace", "analytics")
	if !strings.Contains(listOut, "fct_orders") || !strings.Contains(listOut, "dim_customers") {
		t.Fatalf("list output = %q", listOut)
	}
	listJSON := mustOK(t, "asset", "list", "--namespace", "analytics", "--json")
	var list map[string]any
	if err := json.Unmarshal([]byte(listJSON), &list); err != nil || list["total"] != float64(2) {
		t.Fatalf("list --json = %v (err %v)", list, err)
	}

	mustOK(t, "asset", "update", "--description", "Certified order facts", "--message", "certify", "analytics/fct_orders")
	getOut := mustOK(t, "asset", "get", "analytics/fct_orders")
	if !strings.Contains(getOut, "Certified order facts") {
		t.Fatalf("get output = %q", getOut)
	}
	vers := mustOK(t, "asset", "versions", "analytics/fct_orders")
	if !strings.Contains(vers, "certify") || !strings.Contains(vers, "1") || !strings.Contains(vers, "2") {
		t.Fatalf("versions output = %q", vers)
	}

	mustOK(t, "asset", "delete", "analytics/dim_customers")
	msg := mustFail(t, 1, "asset", "get", "analytics/dim_customers")
	if !strings.Contains(msg, "not found") && !strings.Contains(msg, "not_found") {
		t.Fatalf("missing asset error = %q", msg)
	}
	// Missing required flags and bad input exit non-zero with a message.
	if m := mustFail(t, 1, "asset", "create", "--namespace", "analytics", "--name", "Bad Name!"); !strings.Contains(strings.ToLower(m), "invalid") && !strings.Contains(strings.ToLower(m), "name") {
		t.Fatalf("invalid name error = %q", m)
	}
	mustFail(t, 1, "asset", "create", "--namespace", "analytics")
}

func TestCLISearchAndLineage(t *testing.T) {
	newServer(t)
	// Create a source table and a mart from SQL; lineage is extracted automatically.
	mustOK(t, "asset", "create", "--namespace", "raw", "--name", "orders",
		"--column", "order_id:bigint:Order id", "--column", "customer_id:bigint:Customer id", "--column", "total_amount:numeric:Order total", "--column", "status:text:Order status")
	sqlPath := filepath.Join(t.TempDir(), "mart.sql")
	sqlText := "CREATE TABLE analytics.mart_sales AS\nSELECT o.customer_id, SUM(o.total_amount) AS revenue\nFROM raw.orders o\nWHERE o.status = 'paid'\nGROUP BY 1"
	if err := os.WriteFile(sqlPath, []byte(sqlText), 0o600); err != nil {
		t.Fatal(err)
	}
	createOut := mustOK(t, "asset", "create", "--namespace", "analytics", "--name", "mart_sales", "--sql-file", sqlPath, "--description", "Paid order revenue per customer", "--owner", "maya")
	if !strings.Contains(createOut, "analytics.mart_sales") {
		t.Fatalf("create from sql output = %q", createOut)
	}

	searchOut := mustOK(t, "search", "revenue")
	if !strings.Contains(searchOut, "mart_sales") {
		t.Fatalf("search output = %q", searchOut)
	}
	searchJSON := mustOK(t, "search", "--type", "table", "--json", "revenue")
	var sr map[string]any
	if err := json.Unmarshal([]byte(searchJSON), &sr); err != nil || sr["total"].(float64) < 1 {
		t.Fatalf("search --json = %v (err %v)", sr, err)
	}

	lin := mustOK(t, "lineage", "--direction", "upstream", "--depth", "2", "--columns", "analytics/mart_sales")
	if !strings.Contains(lin, "raw.orders") || !strings.Contains(lin, "revenue") {
		t.Fatalf("lineage output = %q", lin)
	}
	linJSON := mustOK(t, "lineage", "--direction", "upstream", "--columns", "--json", "analytics/mart_sales")
	var g map[string]any
	if err := json.Unmarshal([]byte(linJSON), &g); err != nil || g["root"] != "analytics.mart_sales" {
		t.Fatalf("lineage --json = %v (err %v)", g, err)
	}
	up, _ := g["upstream"].([]any)
	if len(up) != 1 || up[0] != "raw.orders" {
		t.Fatalf("upstream = %v", g["upstream"])
	}

	// Preview SQL lineage without a target.
	previewOut := mustOK(t, "lineage", "sql", "--sql", "SELECT order_id, total_amount FROM raw.orders")
	if !strings.Contains(previewOut, "raw.orders") {
		t.Fatalf("lineage sql preview = %q", previewOut)
	}
	// Apply lineage for a new target through the SQL command.
	applyOut := mustOK(t, "lineage", "sql", "--sql", "CREATE TABLE analytics.mart_big_orders AS SELECT order_id, total_amount FROM raw.orders WHERE total_amount > 100", "--target", "analytics.mart_big_orders")
	if !strings.Contains(applyOut, "mart_big_orders") {
		t.Fatalf("lineage sql apply = %q", applyOut)
	}
	// Broken SQL and missing assets fail cleanly.
	mustFail(t, 1, "lineage", "sql", "--sql", "SELECT FROM WHERE")
	mustFail(t, 1, "lineage", "analytics/nope")
}

func TestCLIGrantsAuditUsersAndTokens(t *testing.T) {
	newServer(t)
	mustOK(t, "asset", "create", "--namespace", "analytics", "--name", "fct_orders")

	userOut := mustOK(t, "user", "create", "--username", "dana", "--role", "viewer")
	if !strings.Contains(userOut, "dana") {
		t.Fatalf("user create output = %q", userOut)
	}
	mustOK(t, "user", "create", "--username", "maya", "--role", "editor")
	usersOut := mustOK(t, "user", "list")
	if !strings.Contains(usersOut, "dana") || !strings.Contains(usersOut, "maya") || !strings.Contains(usersOut, "admin") {
		t.Fatalf("user list output = %q", usersOut)
	}

	grantOut := mustOK(t, "grant", "add", "--subject", "user:dana", "--scope", "asset:analytics.fct_orders", "--permission", "read")
	if !strings.Contains(grantOut, "dana") || !strings.Contains(grantOut, "analytics.fct_orders") {
		t.Fatalf("grant add output = %q", grantOut)
	}
	grantJSON := mustOK(t, "grant", "list", "--json")
	var grants []map[string]any
	if err := json.Unmarshal([]byte(grantJSON), &grants); err != nil || len(grants) != 1 {
		t.Fatalf("grant list --json = %v (err %v)", grants, err)
	}
	id := int(grants[0]["id"].(float64))
	gl := mustOK(t, "grant", "list")
	if !strings.Contains(gl, "dana") || !strings.Contains(gl, "read") {
		t.Fatalf("grant list output = %q", gl)
	}

	auditOut := mustOK(t, "audit", "--action", "grant.create")
	if !strings.Contains(auditOut, "grant.create") || !strings.Contains(auditOut, "admin") {
		t.Fatalf("audit output = %q", auditOut)
	}
	auditJSON := mustOK(t, "audit", "--limit", "5", "--json")
	var audit map[string]any
	if err := json.Unmarshal([]byte(auditJSON), &audit); err != nil || len(audit["items"].([]any)) == 0 {
		t.Fatalf("audit --json = %v (err %v)", audit, err)
	}

	tokOut := mustOK(t, "token", "create", "--user", "dana", "--name", "cli-test")
	if !strings.Contains(tokOut, "cd_") {
		t.Fatalf("token create output = %q", tokOut)
	}
	extractSecret := func(s string) string {
		for _, f := range strings.Fields(s) {
			if strings.HasPrefix(f, "cd_") {
				return f
			}
		}
		return ""
	}
	secret := extractSecret(tokOut)
	if secret == "" {
		t.Fatalf("no token secret in output: %q", tokOut)
	}
	tokenList := mustOK(t, "token", "list", "--user", "dana")
	if !strings.Contains(tokenList, "cli-test") {
		t.Fatalf("token list output = %q", tokenList)
	}
	// The new viewer token can read the catalog but cannot create assets.
	code, out, errOut := run(t, "asset", "list", "--token", secret)
	if code != 0 || !strings.Contains(out, "analytics.fct_orders") {
		t.Fatalf("viewer list: code=%d out=%q err=%q", code, out, errOut)
	}
	msg := mustFail(t, 1, "asset", "create", "--name", "viewer_asset", "--namespace", "analytics", "--token", secret)
	if !strings.Contains(strings.ToLower(msg), "permission") && !strings.Contains(strings.ToLower(msg), "forbidden") {
		t.Fatalf("viewer create error = %q", msg)
	}

	mustOK(t, "grant", "remove", "1")
	mustFail(t, 1, "grant", "remove", "1")
	_ = id
}

func TestCLIImportSQLite(t *testing.T) {
	newServer(t)
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE accounts (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, plan TEXT)`,
		`CREATE TABLE invoices (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL REFERENCES accounts(id), amount NUMERIC(10,2) NOT NULL)`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	_ = db.Close()

	dryOut := mustOK(t, "import", "--driver", "sqlite", "--dsn", dbPath, "--namespace", "legacy", "--dry-run")
	if !strings.Contains(dryOut, "Nothing was written") || !strings.Contains(dryOut, "2") {
		t.Fatalf("dry-run output = %q", dryOut)
	}
	if msg := mustFail(t, 1, "asset", "get", "legacy.accounts"); !strings.Contains(msg, "not_found") && !strings.Contains(msg, "not found") {
		t.Fatalf("dry run wrote data: %q", msg)
	}
	impOut := mustOK(t, "import", "--driver", "sqlite", "--dsn", dbPath, "--namespace", "legacy", "--owner", "maya")
	if !strings.Contains(impOut, "Import complete") || !strings.Contains(impOut, "sqlite") || !strings.Contains(impOut, "assets created") {
		t.Fatalf("import output = %q", impOut)
	}
	acct := mustOK(t, "asset", "get", "legacy/accounts")
	if !strings.Contains(acct, "email") || !strings.Contains(acct, "maya") {
		t.Fatalf("imported asset output = %q", acct)
	}
	lin := mustOK(t, "lineage", "--direction", "upstream", "legacy/invoices")
	if !strings.Contains(lin, "legacy.accounts") {
		t.Fatalf("imported lineage output = %q", lin)
	}
	mustFail(t, 1, "import", "--driver", "mysql", "--dsn", "x")
	mustFail(t, 1, "import", "--driver", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db"))
}

func TestCLIChecks(t *testing.T) {
	newServer(t)
	mustOK(t, "asset", "create", "--namespace", "analytics", "--name", "fct_orders")
	mustOK(t, "check", "add", "--asset", "analytics/fct_orders", "--name", "row_count_ok", "--kind", "row_count", "--description", "Rows between 100 and a million", "--config", `{"min_rows":100,"max_rows":1000000}`)
	listOut := mustOK(t, "check", "list", "--asset", "analytics/fct_orders")
	if !strings.Contains(listOut, "row_count_ok") {
		t.Fatalf("check list output = %q", listOut)
	}
	recOut := mustOK(t, "check", "record", "--asset", "analytics/fct_orders", "--check", "row_count_ok", "--status", "fail", "--message", "Only 12 rows found", "--duration-ms", "17")
	if !strings.Contains(recOut, "fail") {
		t.Fatalf("check record output = %q", recOut)
	}
	assetOut := mustOK(t, "asset", "get", "analytics/fct_orders")
	if !strings.Contains(assetOut, "failing") {
		t.Fatalf("asset health after failing run = %q", assetOut)
	}
	mustFail(t, 1, "check", "record", "--asset", "analytics/fct_orders", "--check", "row_count_ok", "--status", "amazing")
	mustFail(t, 1, "check", "add", "--asset", "analytics/missing", "--name", "x", "--kind", "custom")
}
