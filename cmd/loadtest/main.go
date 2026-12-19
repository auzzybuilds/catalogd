// Command loadtest drives concurrent read traffic against a running Catalogd
// server and reports throughput, latency percentiles and error counts.
//
// Example:
//
//	go run ./cmd/loadtest --url http://localhost:8080 --token "$TOKEN" \
//	    --scenario mixed --concurrency 32 --duration 20s
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type endpoint struct {
	Name string
	Path string
}

type result struct {
	URL          string         `json:"url"`
	Scenario     string         `json:"scenario"`
	Concurrency  int            `json:"concurrency"`
	DurationSec  float64        `json:"durationSeconds"`
	Requests     int64          `json:"requests"`
	RPS          float64        `json:"requestsPerSecond"`
	Errors       int64          `json:"errors"`
	ErrorRate    float64        `json:"errorRate"`
	StatusCounts map[string]int `json:"statusCounts"`
	LatencyMs    latencyStats   `json:"latencyMs"`
	ErrorsSample []string       `json:"errorsSample,omitempty"`
}

type latencyStats struct {
	Min  float64 `json:"min"`
	Mean float64 `json:"mean"`
	P50  float64 `json:"p50"`
	P90  float64 `json:"p90"`
	P95  float64 `json:"p95"`
	P99  float64 `json:"p99"`
	Max  float64 `json:"max"`
}

func main() {
	url := flag.String("url", envOr("CATALOGD_URL", "http://localhost:8080"), "server base URL")
	token := flag.String("token", os.Getenv("CATALOGD_TOKEN"), "API token (Bearer)")
	scenario := flag.String("scenario", "mixed", "workload: mixed, search, lineage, list, get, stats")
	concurrency := flag.Int("concurrency", 16, "number of concurrent workers")
	duration := flag.Duration("duration", 10*time.Second, "test duration (for example 20s)")
	timeout := flag.Duration("timeout", 10*time.Second, "per-request timeout")
	asJSON := flag.Bool("json", false, "print the report as JSON")
	flag.Parse()

	if *concurrency < 1 {
		fmt.Fprintln(os.Stderr, "loadtest: --concurrency must be at least 1")
		os.Exit(2)
	}
	if *duration <= 0 {
		fmt.Fprintln(os.Stderr, "loadtest: --duration must be positive")
		os.Exit(2)
	}
	endpoints, err := workload(*scenario)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(2)
	}

	client := &http.Client{
		Timeout: *timeout,
		Transport: &http.Transport{
			MaxIdleConns:        *concurrency * 2,
			MaxIdleConnsPerHost: *concurrency * 2,
			IdleConnTimeout:     30 * time.Second,
		},
	}
	base := strings.TrimRight(*url, "/")

	// Warm up connections and the server cache before the timed run.
	for _, ep := range endpoints {
		req, err := http.NewRequest(http.MethodGet, base+ep.Path, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "loadtest: bad URL:", err)
			os.Exit(2)
		}
		if *token != "" {
			req.Header.Set("Authorization", "Bearer "+*token)
		}
		if res, err := client.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
	}

	var (
		total    atomic.Int64
		errs     atomic.Int64
		statusMu sync.Mutex
		statuses = map[string]int{}
		sampleMu sync.Mutex
		samples  []string
	)
	latencies := make([][]time.Duration, *concurrency)
	start := time.Now()
	deadline := start.Add(*duration)

	var wg sync.WaitGroup
	for w := 0; w < *concurrency; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			local := make([]time.Duration, 0, 1024)
			for i := 0; ; i++ {
				if time.Now().After(deadline) {
					break
				}
				ep := endpoints[(worker+i)%len(endpoints)]
				req, err := http.NewRequest(http.MethodGet, base+ep.Path, nil)
				if err != nil {
					errs.Add(1)
					continue
				}
				if *token != "" {
					req.Header.Set("Authorization", "Bearer "+*token)
				}
				t0 := time.Now()
				res, err := client.Do(req)
				took := time.Since(t0)
				total.Add(1)
				local = append(local, took)
				if err != nil {
					errs.Add(1)
					sampleMu.Lock()
					if len(samples) < 5 {
						samples = append(samples, ep.Name+": "+err.Error())
					}
					sampleMu.Unlock()
					continue
				}
				_, _ = io.Copy(io.Discard, res.Body)
				res.Body.Close()
				statusMu.Lock()
				statuses[fmt.Sprintf("%d", res.StatusCode)]++
				statusMu.Unlock()
				if res.StatusCode >= 400 {
					errs.Add(1)
					sampleMu.Lock()
					if len(samples) < 5 {
						samples = append(samples, fmt.Sprintf("%s: HTTP %d", ep.Name, res.StatusCode))
					}
					sampleMu.Unlock()
				}
			}
			latencies[worker] = local
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)

	var all []time.Duration
	for _, l := range latencies {
		all = append(all, l...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })

	requests := total.Load()
	errorCount := errs.Load()
	rep := result{
		URL:          base,
		Scenario:     *scenario,
		Concurrency:  *concurrency,
		DurationSec:  round3(elapsed.Seconds()),
		Requests:     requests,
		RPS:          round3(float64(requests) / elapsed.Seconds()),
		Errors:       errorCount,
		StatusCounts: statuses,
		ErrorsSample: samples,
	}
	if requests > 0 {
		rep.ErrorRate = round5(float64(errorCount) / float64(requests))
	}
	rep.LatencyMs = summarize(all)

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		fmt.Printf("Catalogd load test\n")
		fmt.Printf("  target       %s\n", rep.URL)
		fmt.Printf("  scenario     %s (%d endpoints)\n", rep.Scenario, len(endpoints))
		fmt.Printf("  concurrency  %d\n", rep.Concurrency)
		fmt.Printf("  duration     %.2fs\n", rep.DurationSec)
		fmt.Printf("  requests     %d\n", rep.Requests)
		fmt.Printf("  throughput   %.1f req/s\n", rep.RPS)
		fmt.Printf("  errors       %d (%.3f%%)\n", rep.Errors, rep.ErrorRate*100)
		fmt.Printf("  status       %v\n", rep.StatusCounts)
		fmt.Printf("  latency ms   min %.2f  mean %.2f  p50 %.2f  p90 %.2f  p95 %.2f  p99 %.2f  max %.2f\n",
			rep.LatencyMs.Min, rep.LatencyMs.Mean, rep.LatencyMs.P50, rep.LatencyMs.P90, rep.LatencyMs.P95, rep.LatencyMs.P99, rep.LatencyMs.Max)
		for _, s := range rep.ErrorsSample {
			fmt.Printf("  error sample %s\n", s)
		}
	}
	if errorCount > 0 && requests > 0 && float64(errorCount)/float64(requests) > 0.01 {
		os.Exit(1)
	}
}

// workload returns the endpoints for a scenario. Query values are fixed so the
// comparison across runs stays fair.
func workload(name string) ([]endpoint, error) {
	search := []endpoint{
		{"search:revenue", "/api/v1/search?q=revenue&limit=20"},
		{"search:customer", "/api/v1/search?q=customer&limit=20"},
		{"search:churn+model", "/api/v1/search?q=churn%20model&limit=20"},
		{"search:orders+finance", "/api/v1/search?q=orders&type=table&namespace=analytics&limit=20"},
	}
	lineage := []endpoint{
		{"lineage:mart_revenue_monthly", "/api/v1/assets/analytics/mart_revenue_monthly/lineage?direction=both&depth=3&columns=true"},
		{"lineage:raw.orders", "/api/v1/assets/raw/orders/lineage?direction=downstream&depth=3&columns=true"},
		{"lineage:mart_pnl_monthly", "/api/v1/assets/finance/mart_pnl_monthly/lineage?direction=upstream&depth=3&columns=true"},
	}
	list := []endpoint{
		{"list:page_1", "/api/v1/assets?limit=50&offset=0&sort=updated"},
		{"list:page_3", "/api/v1/assets?limit=50&offset=100&sort=name"},
		{"list:analytics", "/api/v1/assets?namespace=analytics&limit=50"},
		{"list:models", "/api/v1/assets?type=model&limit=50"},
	}
	get := []endpoint{
		{"get:mart_revenue_monthly", "/api/v1/assets/analytics/mart_revenue_monthly"},
		{"get:churn_model", "/api/v1/assets/ml/model_churn_xgboost"},
		{"get:raw.orders", "/api/v1/assets/raw/orders"},
		{"get:agent", "/api/v1/assets/agents/revenue_analyst_agent"},
	}
	stats := []endpoint{
		{"stats", "/api/v1/stats"},
		{"meta", "/api/v1/meta"},
		{"me", "/api/v1/me"},
	}
	switch name {
	case "mixed":
		// Roughly 40% search, 25% asset reads, 20% lineage, 15% stats/lists.
		var out []endpoint
		for i := 0; i < 8; i++ {
			out = append(out, search[i%len(search)])
		}
		for i := 0; i < 5; i++ {
			if i%2 == 0 {
				out = append(out, get[i%len(get)])
			} else {
				out = append(out, list[i%len(list)])
			}
		}
		for i := 0; i < 4; i++ {
			out = append(out, lineage[i%len(lineage)])
		}
		out = append(out, stats...)
		return out, nil
	case "search":
		return search, nil
	case "lineage":
		return lineage, nil
	case "list":
		return list, nil
	case "get":
		return get, nil
	case "stats":
		return stats, nil
	default:
		return nil, fmt.Errorf("unknown scenario %q: use mixed, search, lineage, list, get or stats", name)
	}
}

func summarize(sorted []time.Duration) latencyStats {
	if len(sorted) == 0 {
		return latencyStats{}
	}
	ms := func(d time.Duration) float64 { return round3(float64(d) / float64(time.Millisecond)) }
	var sum time.Duration
	for _, d := range sorted {
		sum += d
	}
	return latencyStats{
		Min:  ms(sorted[0]),
		Mean: ms(sum / time.Duration(len(sorted))),
		P50:  ms(percentile(sorted, 0.50)),
		P90:  ms(percentile(sorted, 0.90)),
		P95:  ms(percentile(sorted, 0.95)),
		P99:  ms(percentile(sorted, 0.99)),
		Max:  ms(sorted[len(sorted)-1]),
	}
}

// percentile uses the nearest-rank method over a sorted slice.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
func round5(v float64) float64 { return math.Round(v*100000) / 100000 }

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
