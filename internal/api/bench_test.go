package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/verkstaddev/catalogd"
	"github.com/verkstaddev/catalogd/internal/api"
	"github.com/verkstaddev/catalogd/internal/seed"
	"github.com/verkstaddev/catalogd/internal/store"
)

var (
	benchSrvOnce sync.Once
	benchSrv     *httptest.Server
	benchSrvTok  string
	benchSrvErr  error
)

// benchServer starts one API server backed by a seeded 1,200-asset catalog.
func benchServer(b *testing.B) (*httptest.Server, string) {
	b.Helper()
	benchSrvOnce.Do(func() {
		dir, err := os.MkdirTemp("", "catalogd-apibench-*")
		if err != nil {
			benchSrvErr = err
			return
		}
		st, err := store.Open(filepath.Join(dir, "api-bench.db"))
		if err != nil {
			benchSrvErr = err
			return
		}
		if _, err := seed.Seed(context.Background(), st, seed.Options{Target: 1200}); err != nil {
			benchSrvErr = fmt.Errorf("seed: %w", err)
			return
		}
		srv := api.New(st, api.Options{StaticFS: catalogd.WebFS(), OpenAPI: catalogd.OpenAPI, Version: "bench"})
		benchSrv = httptest.NewServer(srv.Handler())
		benchSrvTok = seed.AdminToken
	})
	if benchSrvErr != nil {
		b.Fatalf("bench server: %v", benchSrvErr)
	}
	return benchSrv, benchSrvTok
}

func BenchmarkHTTPGetAsset(b *testing.B) {
	srv, tok := benchServer(b)
	url := srv.URL + "/api/v1/assets/analytics/mart_revenue_monthly"
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	client := &http.Client{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			b.Fatalf("status %d", res.StatusCode)
		}
		res.Body.Close()
	}
}

func BenchmarkHTTPListAssets(b *testing.B) {
	srv, tok := benchServer(b)
	url := srv.URL + "/api/v1/assets?limit=50&offset=100&sort=name"
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	client := &http.Client{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			b.Fatalf("status %d", res.StatusCode)
		}
		res.Body.Close()
	}
}

func BenchmarkHTTPSearch(b *testing.B) {
	srv, tok := benchServer(b)
	queries := []string{"revenue", "churn", "orders", "payment"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		url := srv.URL + "/api/v1/search?q=" + queries[i%len(queries)] + "&limit=20"
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			b.Fatalf("status %d", res.StatusCode)
		}
		res.Body.Close()
	}
}

func BenchmarkHTTPLineage(b *testing.B) {
	srv, tok := benchServer(b)
	url := srv.URL + "/api/v1/assets/analytics/mart_revenue_monthly/lineage?direction=both&depth=3&columns=true"
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	client := &http.Client{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			b.Fatalf("status %d", res.StatusCode)
		}
		res.Body.Close()
	}
}

func BenchmarkHTTPStats(b *testing.B) {
	srv, tok := benchServer(b)
	url := srv.URL + "/api/v1/stats"
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	client := &http.Client{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			b.Fatalf("status %d", res.StatusCode)
		}
		res.Body.Close()
	}
}
