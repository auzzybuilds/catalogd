package seed_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/seed"
	"github.com/verkstaddev/catalogd/internal/store"
)

var seedNow = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "seed.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSeedDefaultSummaryAndData(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	start := time.Now()
	sum, err := seed.Seed(ctx, st, seed.Options{Now: seedNow})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	t.Logf("seed completed in %s: %+v", time.Since(start), sum)

	if sum.Assets != seed.DefaultTarget {
		t.Fatalf("assets = %d, want %d", sum.Assets, seed.DefaultTarget)
	}
	if sum.Columns < 1000 || sum.Namespaces < 10 || sum.LineageEdges < 500 {
		t.Fatalf("seed is too thin: %+v", sum)
	}
	if sum.Checks < 50 || sum.CheckRuns < 100 || sum.Failing == 0 {
		t.Fatalf("quality checks missing: %+v", sum)
	}
	if sum.Grants < 3 || sum.Users != 6 || sum.Versions < 100 {
		t.Fatalf("governance data missing: %+v", sum)
	}
	if len(sum.Tokens) != 6 || sum.Tokens["admin"] != seed.AdminToken {
		t.Fatalf("tokens = %v", sum.Tokens)
	}
	if sum.Failing > sum.Checks {
		t.Fatalf("failing %d > checks %d", sum.Failing, sum.Checks)
	}

	// Every demo token authenticates to the expected account and role.
	wantRoles := map[string]string{
		"admin": "admin", "maya": "editor", "liam": "editor", "priya": "editor", "dana": "viewer", "sam": "viewer",
	}
	for user, tok := range seed.DemoTokens() {
		actor, err := st.Authenticate(ctx, tok)
		if err != nil {
			t.Fatalf("authenticate %s: %v", user, err)
		}
		if actor.Username != user || string(actor.Role) != wantRoles[user] {
			t.Fatalf("token %s resolved to %s/%s", user, actor.Username, actor.Role)
		}
	}

	// Counts in the summary match what the store reports for the admin.
	admin, err := st.Authenticate(ctx, seed.AdminToken)
	if err != nil {
		t.Fatal(err)
	}
	access, err := st.AccessFor(ctx, *admin)
	if err != nil {
		t.Fatal(err)
	}
	stats, err := st.Stats(ctx, access)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Assets != sum.Assets || stats.Columns != sum.Columns || stats.Checks != sum.Checks || stats.FailingChecks != sum.Failing {
		t.Fatalf("stats %+v do not match summary %+v", stats, sum)
	}
	if stats.ByType["table"] == 0 || stats.ByType["dashboard"] == 0 || stats.ByType["model"] == 0 || stats.ByType["dataset"] == 0 || stats.ByType["file"] == 0 || stats.ByType["skill"] == 0 || stats.ByType["agent"] == 0 {
		t.Fatalf("asset type mix is incomplete: %v", stats.ByType)
	}
	if stats.ByHealth["healthy"] == 0 || stats.ByHealth["failing"] == 0 {
		t.Fatalf("health mix = %v", stats.ByHealth)
	}

	// Names are unique and searchable.
	all, total, err := st.ListAssets(ctx, access, store.AssetFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if total != sum.Assets || len(all) != sum.Assets {
		t.Fatalf("list total=%d len=%d, want %d", total, len(all), sum.Assets)
	}
	seen := map[string]bool{}
	for _, a := range all {
		if seen[a.FQN()] {
			t.Fatalf("duplicate asset %s", a.FQN())
		}
		seen[a.FQN()] = true
		if a.Owner == "" || a.Description == "" {
			t.Fatalf("asset %s missing owner or description", a.FQN())
		}
	}
	for _, name := range []string{"raw.orders", "analytics.mart_revenue_monthly", "finance.board_pack_revenue"} {
		if !seen[name] {
			t.Fatalf("expected demo asset %s to exist", name)
		}
	}

	res, err := st.Search(ctx, access, catalog.SearchQuery{Q: "revenue", Limit: 20})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if res.Total == 0 || len(res.Hits) == 0 {
		t.Fatalf("search for revenue returned nothing")
	}

	// The flagship mart has SQL lineage with column mappings.
	mart, err := st.GetAsset(ctx, *admin, access, "analytics", "mart_revenue_monthly")
	if err != nil {
		t.Fatalf("get mart: %v", err)
	}
	if mart.Health != catalog.HealthHealthy {
		t.Fatalf("mart health = %s, want healthy", mart.Health)
	}
	g, err := st.GetLineage(ctx, *admin, access, "analytics", "mart_revenue_monthly", "upstream", 2, true)
	if err != nil {
		t.Fatalf("lineage: %v", err)
	}
	if len(g.Upstream) == 0 || len(g.Edges) == 0 {
		t.Fatalf("mart lineage = %+v", g)
	}
	sawCol := false
	for _, e := range g.Edges {
		if e.Kind == "column" && e.TargetColumn == "net_revenue" {
			sawCol = true
		}
	}
	if !sawCol {
		t.Fatalf("mart lineage has no net_revenue column edge: %+v", g.Edges)
	}

	// A restricted demo asset stays hidden from a viewer without a grant, while
	// dana's demo grant on the finance namespace lets her read it.
	sam, err := st.Authenticate(ctx, seed.SamToken)
	if err != nil {
		t.Fatal(err)
	}
	samAccess, err := st.AccessFor(ctx, *sam)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAsset(ctx, *sam, samAccess, "finance", "board_pack_revenue"); err == nil {
		t.Fatal("viewer sam can read restricted finance.board_pack_revenue without a grant")
	}
	if _, err := st.GetAsset(ctx, *sam, samAccess, "analytics", "exec_salary_bands"); err == nil {
		t.Fatal("viewer sam can read restricted analytics.exec_salary_bands without a grant")
	}
	viewer, err := st.Authenticate(ctx, seed.DanaToken)
	if err != nil {
		t.Fatal(err)
	}
	vaccess, err := st.AccessFor(ctx, *viewer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAsset(ctx, *viewer, vaccess, "finance", "board_pack_revenue"); err != nil {
		t.Fatalf("dana's finance namespace grant should allow reading board_pack_revenue: %v", err)
	}
	if vstats, err := st.Stats(ctx, vaccess); err != nil || vstats.Assets >= stats.Assets {
		t.Fatalf("viewer stats = %+v, err = %v (admin sees %d assets)", vstats, err, stats.Assets)
	}

	// The summary serializes with stable JSON keys.
	b, err := json.Marshal(sum)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"assets"`, `"columns"`, `"namespaces"`, `"lineageEdges"`, `"checks"`, `"checkRuns"`, `"grants"`, `"users"`, `"versions"`, `"failingChecks"`, `"tokens"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("summary JSON missing key %s", key)
		}
	}
}

func TestSeedRefusesNonEmptyDatabaseAndResetRebuilds(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	first, err := seed.Seed(ctx, st, seed.Options{Now: seedNow})
	if err != nil {
		t.Fatalf("first seed: %v", err)
	}
	// A second run without --reset refuses and leaves the catalog untouched.
	_, err = seed.Seed(ctx, st, seed.Options{Now: seedNow})
	if err == nil {
		t.Fatal("second seed without reset: expected an error")
	}
	if !strings.Contains(err.Error(), "--reset") {
		t.Fatalf("error = %q, want a hint to use --reset", err)
	}
	if n, _ := st.CountAssets(ctx); n != first.Assets {
		t.Fatalf("assets after refused seed = %d, want %d", n, first.Assets)
	}
	// With Reset the catalog is rebuilt to exactly the same shape.
	second, err := seed.Seed(ctx, st, seed.Options{Now: seedNow, Reset: true})
	if err != nil {
		t.Fatalf("reset seed: %v", err)
	}
	if second.Assets != first.Assets || second.Columns != first.Columns || second.LineageEdges != first.LineageEdges || second.Checks != first.Checks || second.CheckRuns != first.CheckRuns || second.Grants != first.Grants || second.Versions != first.Versions || second.Failing != first.Failing {
		t.Fatalf("reset seed is not deterministic:\nfirst  %+v\nsecond %+v", first, second)
	}
	admin, _ := st.Authenticate(ctx, seed.AdminToken)
	access, _ := st.AccessFor(ctx, *admin)
	stats, err := st.Stats(ctx, access)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Assets != second.Assets {
		t.Fatalf("stats after reset = %d assets, summary says %d", stats.Assets, second.Assets)
	}
	if g, err := st.GetAsset(ctx, *admin, access, "analytics", "mart_revenue_monthly"); err != nil || len(g.Columns) == 0 {
		t.Fatalf("mart after reset: %v, err=%v", g, err)
	}
}

func TestSeedCustomTarget(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	sum, err := seed.Seed(ctx, st, seed.Options{Target: 80, Now: seedNow})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if sum.Assets < 80 || sum.Assets >= seed.DefaultTarget {
		t.Fatalf("assets = %d, want at least 80 and fewer than the default %d", sum.Assets, seed.DefaultTarget)
	}
	admin, _ := st.Authenticate(ctx, seed.AdminToken)
	access, _ := st.AccessFor(ctx, *admin)
	all, total, err := st.ListAssets(ctx, access, store.AssetFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if total != sum.Assets || len(all) != sum.Assets {
		t.Fatalf("list total=%d len=%d, summary=%d", total, len(all), sum.Assets)
	}
	// The hand-written hero assets are always present regardless of target.
	for _, fqn := range []string{"raw.orders", "analytics.mart_revenue_monthly", "ml.model_churn_xgboost", "agents.support_triage_agent", "finance.board_pack_revenue"} {
		ns, name, _ := strings.Cut(fqn, ".")
		if _, err := st.GetAsset(ctx, *admin, access, ns, name); err != nil {
			t.Errorf("hero asset %s missing at target 80: %v", fqn, err)
		}
	}
	// The demo tokens are still usable.
	for user, tok := range seed.DemoTokens() {
		if _, err := st.Authenticate(ctx, tok); err != nil {
			t.Errorf("demo token %s: %v", user, err)
		}
	}
}
