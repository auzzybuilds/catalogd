# Load test

`cmd/loadtest` is a small, dependency-free load generator for the read paths
the dashboard and API clients use. It warms up connections, then runs a fixed
number of concurrent workers for a fixed duration and reports throughput,
latency percentiles (nearest-rank) and error counts.

```sh
go build -o bin/loadtest ./cmd/loadtest

./bin/catalogd seed --db /tmp/demo.db --reset
./bin/catalogd serve --db /tmp/demo.db --addr 0.0.0.0:3000 &

./bin/loadtest --url http://127.0.0.1:3000 --token "$TOKEN" \
    --scenario mixed --concurrency 32 --duration 20s
```

Scenarios: `mixed` (20 endpoints: search, asset reads, lists, lineage, stats),
`search`, `lineage`, `list`, `get`, `stats`. Use `--json` for machine-readable
output. The tool exits with status 1 when more than 1% of requests fail.

## Results

Environment: same VM as the benchmarks (2 vCPU Intel Xeon E-2386G, Go 1.27.5,
Linux). Server: `catalogd serve` against a freshly seeded **540-asset demo
catalog** in SQLite. Client and server ran on the same machine, so these
numbers include loopback and shared-CPU effects.

### Mixed workload, 32 concurrent workers, 20 seconds

```text
Catalogd load test
  target       http://127.0.0.1:3000
  scenario     mixed (20 endpoints)
  concurrency  32
  duration     20.13s
  requests     7759
  throughput   385.4 req/s
  errors       0 (0.000%)
  status       map[200:7759]
  latency ms   min 0.08  mean 82.31  p50 75.00  p90 146.89  p95 174.70  p99 240.19  max 411.00
```

### Search only, 16 concurrent workers, 10 seconds

```text
Catalogd load test
  target       http://127.0.0.1:3000
  scenario     search (4 endpoints)
  concurrency  16
  duration     10.02s
  requests     3289
  throughput   328.3 req/s
  errors       0 (0.000%)
  status       map[200:3289]
  latency ms   min 5.63  mean 48.16  p50 45.57  p90 72.31  p95 82.20  p99 106.84  max 169.51
```

### Lineage only, 16 concurrent workers, 10 seconds

```text
Catalogd load test
  target       http://127.0.0.1:3000
  scenario     lineage (3 endpoints)
  concurrency  16
  duration     10.07s
  requests     1677
  throughput   166.6 req/s
  errors       0 (0.000%)
  status       map[200:1677]
  latency ms   min 8.99  mean 94.94  p50 89.81  p90 143.17  p95 163.95  p99 204.92  max 323.43
```

## Observations

- Zero errors and zero non-200 responses in all three runs. No request was
  rate limited or timed out.
- Throughput plateaus because every read hits SQLite synchronously on a
  2-vCPU box. Search is the cheapest per-request workload; lineage is the
  most expensive because each graph loads node metadata and column edges.
- Latency rises smoothly with concurrency (p99 ~240 ms at 32 workers mixed)
  rather than spiking, which matches SQLite's serialised writes and shared
  read cache behaviour for this workload.
- These numbers are a baseline for a single-node deployment on modest
  hardware, not a capacity guarantee. Re-run `cmd/loadtest` on your own
  hardware and dataset before sizing.
