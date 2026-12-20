# Benchmarks

All numbers below are real measurements taken in the development VM on
**2026-12-19** with Go 1.27.5, `linux/amd64`, on an **Intel Xeon E-2386G @
3.50 GHz** with `GOMAXPROCS=2` (the VM had 2 CPUs). The database was a fresh
deterministic seed with **1,200 assets** (`seed.Options{Target: 1200}`), stored
in a single SQLite file (WAL mode, `synchronous=NORMAL`).

Reproduce with:

```sh
# Store-level benchmarks (seeds its own 1,200-asset catalog once)
go test -run '^$' -bench . -benchmem -benchtime=1s ./internal/store/

# HTTP benchmarks through the real router, middleware and handlers
go test -run '^$' -bench . -benchmem -benchtime=1s ./internal/api/
```

## Store layer

| Benchmark | What it measures | ns/op | ms/op | B/op | allocs/op |
|---|---|---:|---:|---:|---:|
| `BenchmarkGetAsset` | `GetAsset("analytics","mart_revenue_monthly")` with columns and health | 1,185,994 | 1.19 | 11,465 | 227 |
| `BenchmarkListAssetsPage` | `ListAssets` page of 50, sorted by name, offset 100, with access filtering | 9,384,545 | 9.38 | 2,868,760 | 46,969 |
| `BenchmarkSearchRevenue` | Ranked full-text search, rotating 3 queries, limit 20, facets | 3,649,013 | 3.65 | 788,215 | 8,950 |
| `BenchmarkSearchWithFilters` | Search `revenue` + type/namespace/tag filters | 6,653,741 | 6.65 | 1,887,468 | 21,940 |
| `BenchmarkLineageQuery` | `GetLineage("analytics","mart_revenue_monthly")` both directions, depth 3, column-level | 6,852,063 | 6.85 | 3,287,161 | 24,562 |
| `BenchmarkLineageQueryTableOnly` | `GetLineage("raw","orders")` downstream, depth 3, table edges only | 6,159,629 | 6.16 | 3,038,965 | 24,573 |
| `BenchmarkStats` | Dashboard stats: counts by type/health, edge count, facets | 6,692,253 | 6.69 | 1,686,103 | 21,610 |
| `BenchmarkAuditList` | Audit log page of 50 | 262,985 | 0.26 | 80,492 | 1,599 |
| `BenchmarkCreateAsset` | Create + validate + version + audit + lineage hook | 2,283,211 | 2.28 | 24,284 | 471 |

## HTTP layer

Measured with `httptest.NewServer` in the same process (no network hop), so
these numbers isolate router + middleware + JSON encoding overhead.

| Benchmark | Endpoint | ns/op | ms/op | B/op | allocs/op |
|---|---|---:|---:|---:|---:|
| `BenchmarkHTTPGetAsset` | `GET /api/v1/assets/analytics/mart_revenue_monthly` | 1,365,859 | 1.37 | 25,015 | 458 |
| `BenchmarkHTTPListAssets` | `GET /api/v1/assets?limit=50&offset=100&sort=name` | 10,373,528 | 10.37 | 3,029,853 | 47,284 |
| `BenchmarkHTTPSearch` | `GET /api/v1/search?q=…&limit=20` (4 queries) | 5,437,249 | 5.44 | 695,550 | 7,813 |
| `BenchmarkHTTPLineage` | `GET /api/v1/assets/analytics/mart_revenue_monthly/lineage?direction=both&depth=3&columns=true` | 7,704,488 | 7.70 | 4,121,310 | 24,903 |
| `BenchmarkHTTPStats` | `GET /api/v1/stats` | 5,369,875 | 5.37 | 1,711,248 | 21,941 |

## Reading the numbers

- A single `GetAsset` costs **~1.2 ms** dominated by SQLite queries for
  columns, tags, versions and check health. It is not cached; the dashboard
  and API always see consistent data.
- Search over 1,200 assets with 2,000+ columns runs in **~3.7 ms** in-process.
  The cost is spread across tokenisation, scoring, facet aggregation and one
  visibility pass per candidate. Filters add a second pass, which is why the
  filtered benchmark is ~6.7 ms.
- Lineage queries are SQLite recursive walks capped at 200 nodes. At depth 3
  around `analytics.mart_revenue_monthly` the graph is well under the cap and
  takes **~6.9 ms**, including column-level edge resolution for every node.
- `ListAssets` is the heaviest read because every asset on the page gets its
  full column, tag and health payload in one call. Bulk endpoints are limited
  to 1,000 rows.
- Allocation counts are intentionally reported so regressions are visible in
  CI; they are not micro-optimised yet.

## Raw output

```text
goos: linux
goarch: amd64
pkg: github.com/verkstaddev/catalogd/internal/store
cpu: Intel(R) Xeon(R) E-2386G CPU @ 3.50GHz
BenchmarkGetAsset-2                1035    1185994 ns/op    11465 B/op     227 allocs/op
BenchmarkListAssetsPage-2           127    9384545 ns/op  2868760 B/op   46969 allocs/op
BenchmarkSearchRevenue-2            314    3649013 ns/op   788215 B/op    8950 allocs/op
BenchmarkSearchWithFilters-2        188    6653741 ns/op  1887468 B/op   21940 allocs/op
BenchmarkLineageQuery-2             180    6852063 ns/op  3287161 B/op   24562 allocs/op
BenchmarkLineageQueryTableOnly-2    188    6159629 ns/op  3038965 B/op   24573 allocs/op
BenchmarkStats-2                    229    6692253 ns/op  1686103 B/op   21610 allocs/op
BenchmarkAuditList-2               4809     262985 ns/op    80492 B/op    1599 allocs/op
BenchmarkCreateAsset-2              565    2283211 ns/op    24284 B/op     471 allocs/op

pkg: github.com/verkstaddev/catalogd/internal/api
cpu: Intel(R) Xeon(R) E-2386G CPU @ 3.50GHz
BenchmarkHTTPGetAsset-2             897    1365859 ns/op    25015 B/op     458 allocs/op
BenchmarkHTTPListAssets-2           100   10373528 ns/op  3029853 B/op   47284 allocs/op
BenchmarkHTTPSearch-2               213    5437249 ns/op   695550 B/op    7813 allocs/op
BenchmarkHTTPLineage-2              148    7704488 ns/op  4121310 B/op   24903 allocs/op
BenchmarkHTTPStats-2                229    5369875 ns/op  1711248 B/op   21941 allocs/op
```

Note: benchmarks ran with the race detector off. The race detector makes
seeded benchmarks roughly 20-40x slower, so CI runs only a short benchmark
smoke (`-benchtime=200ms`) in a separate job.
