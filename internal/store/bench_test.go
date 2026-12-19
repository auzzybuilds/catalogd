package store_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/auzzybuilds/catalogd/internal/catalog"
	"github.com/auzzybuilds/catalogd/internal/seed"
	"github.com/auzzybuilds/catalogd/internal/store"
)

const benchAssets = 1200

var (
	benchOnce   sync.Once
	benchSt     *store.Store
	benchActor  store.Actor
	benchAccess *store.Access
	benchErr    error
	benchDir    string
)

// benchSetup builds one shared 1,200-asset catalog for every benchmark in
// this package. The seeds are deterministic.
func benchSetup(b *testing.B) (*store.Store, store.Actor, *store.Access) {
	b.Helper()
	benchOnce.Do(func() {
		dir, err := os.MkdirTemp("", "catalogd-bench-*")
		if err != nil {
			benchErr = err
			return
		}
		benchDir = dir
		st, err := store.Open(filepath.Join(dir, "bench.db"))
		if err != nil {
			benchErr = err
			return
		}
		ctx := context.Background()
		sum, err := seed.Seed(ctx, st, seed.Options{Target: benchAssets})
		if err != nil {
			benchErr = fmt.Errorf("seed: %w", err)
			return
		}
		if sum.Assets < benchAssets {
			benchErr = fmt.Errorf("seed produced %d assets, want at least %d", sum.Assets, benchAssets)
			return
		}
		actor, err := st.Authenticate(ctx, seed.AdminToken)
		if err != nil {
			benchErr = err
			return
		}
		access, err := st.AccessFor(ctx, *actor)
		if err != nil {
			benchErr = err
			return
		}
		benchSt, benchActor, benchAccess = st, *actor, access
	})
	if benchErr != nil {
		b.Fatalf("benchmark setup: %v", benchErr)
	}
	return benchSt, benchActor, benchAccess
}

func BenchmarkGetAsset(b *testing.B) {
	st, actor, access := benchSetup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.GetAsset(ctx, actor, access, "analytics", "mart_revenue_monthly"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkListAssetsPage(b *testing.B) {
	st, _, access := benchSetup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		items, total, err := st.ListAssets(ctx, access, store.AssetFilter{Limit: 50, Offset: 100, Sort: "name"})
		if err != nil || total == 0 || len(items) == 0 {
			b.Fatalf("list: total=%d len=%d err=%v", total, len(items), err)
		}
	}
}

func BenchmarkSearchRevenue(b *testing.B) {
	st, _, access := benchSetup(b)
	ctx := context.Background()
	queries := []string{"revenue", "customer churn model", "orders"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := st.Search(ctx, access, catalog.SearchQuery{Q: queries[i%len(queries)], Limit: 20})
		if err != nil || res.Total == 0 {
			b.Fatalf("search: total=%d err=%v", res.Total, err)
		}
	}
}

func BenchmarkSearchWithFilters(b *testing.B) {
	st, _, access := benchSetup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := st.Search(ctx, access, catalog.SearchQuery{Q: "revenue", Types: []catalog.AssetType{catalog.TypeTable}, Namespace: "analytics", Tags: []string{"finance"}, Limit: 20})
		if err != nil {
			b.Fatal(err)
		}
		_ = res.Total
	}
}

func BenchmarkLineageQuery(b *testing.B) {
	st, actor, access := benchSetup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g, err := st.GetLineage(ctx, actor, access, "analytics", "mart_revenue_monthly", "both", 3, true)
		if err != nil || len(g.Nodes) == 0 || len(g.Edges) == 0 {
			b.Fatalf("lineage: nodes=%d edges=%d err=%v", len(g.Nodes), len(g.Edges), err)
		}
	}
}

func BenchmarkLineageQueryTableOnly(b *testing.B) {
	st, actor, access := benchSetup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.GetLineage(ctx, actor, access, "raw", "orders", "downstream", 3, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStats(b *testing.B) {
	st, _, access := benchSetup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := st.Stats(ctx, access)
		if err != nil || s.Assets == 0 {
			b.Fatalf("stats: %+v err=%v", s, err)
		}
	}
}

func BenchmarkAuditList(b *testing.B) {
	st, actor, access := benchSetup(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := st.ListAudit(ctx, actor, access, catalog.AuditQuery{Limit: 50}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCreateAsset(b *testing.B) {
	st, actor, access := benchSetup(b)
	ctx := context.Background()
	// Unique names keep repeated benchmark runs (b.N calibration) conflict free.
	prefix := fmt.Sprintf("bench_asset_%d", time.Now().UnixNano())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		in := catalog.AssetInput{
			Namespace: "bench", Name: fmt.Sprintf("%s_%d", prefix, i),
			Type: catalog.TypeTable, Description: "Benchmark asset", Tags: []string{"bench"},
			Columns: []catalog.Column{{Name: "id", Type: "bigint", PrimaryKey: true}, {Name: "value", Type: "numeric"}},
		}
		if _, err := st.CreateAsset(ctx, actor, access, in); err != nil {
			b.Fatal(err)
		}
	}
}
