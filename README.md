# Catalogd

**A self-hosted data and AI asset catalog in one Go binary.** Catalog tables,
files, datasets, dashboards, ML models, AI agents and skills; track versions,
column-level SQL lineage, quality checks, access grants and an audit trail.
Everything runs from a single static binary with an embedded dashboard and a
single SQLite file. No external services, no JVM, no frontend build step.

![Catalogd overview dashboard](docs/screenshots/01-overview.png)

## Quick start

```sh
# 1. Build and seed the 540-asset demo catalog, then serve it
go build -o catalogd ./cmd/catalogd
./catalogd seed --db catalogd.db --reset
./catalogd serve --db catalogd.db --addr :8080
```

Open <http://localhost:8080> and sign in with a demo token:

| User | Role | Token | Notes |
|---|---|---|---|
| `admin` | admin | `demo-admin-token-catalogd-2026` | full control |
| `maya` | editor | `demo-editor-token-maya-2026` | owns analytics and ML assets |
| `liam` | editor | `demo-editor-token-liam-2026` | owns agents and some facts |
| `priya` | editor | `demo-editor-token-priya-2026` | owns finance assets |
| `dana` | viewer | `demo-viewer-token-dana-2026` | has a read grant on `finance` |
| `sam` | viewer | `demo-viewer-token-sam-2026` | no grants: restricted assets stay hidden |

The same tokens work with `curl` and the CLI. Or with Docker:

```sh
docker compose up --build     # serves on http://localhost:8080 with a /data volume
```

Without a seeded database, `serve` creates the schema on first start, prints a
generated admin token once, and waits for you to create assets.

## What is in the box

- **Asset catalog** — tables, files, datasets, dashboards, ML models, AI agents
  and skills in namespaces, with owner, description, tags, visibility, format,
  definition text, typed columns (type, nullability, primary key, description)
  and full version history with snapshots and change messages.
- **Automatic SQL lineage** — paste any `CREATE TABLE AS`, `CREATE VIEW AS`,
  `INSERT INTO … SELECT`, `WITH … SELECT` or bare `SELECT`; a built-in parser
  (no external dependencies) extracts table- and column-level lineage, including
  joins, aliases, CTEs, subqueries, `UNION`, expressions and `GROUP BY`. Stored
  as upstream/downstream edges and rendered as an SVG graph in the dashboard.
- **Ranked full-text search** — across names, descriptions, column names,
  column descriptions, tags and owners, with inline operators (`type:model`,
  `owner:maya`, `tag:finance`, `namespace:analytics`, `health:failing`),
  structured filters, facets and highlighted snippets.
- **RBAC and fine-grained grants** — `admin`, `editor` and `viewer` roles plus
  grants on a specific asset or namespace (`read`, `write`, `admin`) for a user
  or a role. `restricted` assets and namespaces are invisible to everyone
  without a grant or ownership. API tokens are stored as SHA-256 hashes and are
  shown once.
- **Audit log** — every create, update, delete, version bump, grant, token,
  user, namespace and import event records actor, type, action, resource, IP,
  time and details.
- **Quality checks** — attach checks (`not_null`, `unique`, `row_count`,
  `freshness`, `custom`, …) to any asset, record runs, and the asset's health
  (`healthy`, `failing`, `pending`, `unknown`) rolls up to the dashboard and
  the failing-checks list.
- **Importer** — scan a PostgreSQL database (via `pgx`) or a SQLite file and
  register every table and view with typed columns, primary keys, defaults and
  foreign keys; foreign keys become column-level `reference` lineage edges.
  Dry runs report exactly what would change without writing.
- **CLI, REST API, OpenAPI 3.1 spec** at `/openapi.yaml` and `/docs`, a **Go
  client** (`client/`) and a zero-dependency **TypeScript client**
  (`clients/typescript/`).

## Screenshots

| Lineage explorer | Asset detail |
|---|---|
| ![Lineage explorer with column flows](docs/screenshots/02-lineage.png) | ![Asset detail for raw.orders](docs/screenshots/03-asset-detail.png) |
| **Ranked search** | **Quality checks** |
| ![Search results with facets](docs/screenshots/04-search.png) | ![Failing quality checks](docs/screenshots/05-quality.png) |
| **Access and grants** | **Audit log** |
| ![Access and grants](docs/screenshots/06-access-grants.png) | ![Audit log](docs/screenshots/07-audit-log.png) |

![Login screen](docs/screenshots/00-login.png)

## Architecture

![Catalogd architecture](docs/architecture.svg)

- `cmd/catalogd` — CLI entry point; `cmd/loadtest` — load generator.
- `internal/catalog` — domain types and validation.
- `internal/lineage` — dependency-free SQL lineage parser and tests.
- `internal/store` — SQLite persistence, access checks, search, lineage
  queries, checks, stats, audit.
- `internal/api` — HTTP router, middleware, handlers, error envelope.
- `internal/importer` — PostgreSQL and SQLite scanners.
- `internal/seed` — deterministic demo catalog.
- `internal/cli` — all commands (`serve`, `seed`, `asset`, `lineage`, `search`,
  `check`, `grant`, `import`, `audit`, `user`, `token`).
- `web/static` — embedded dashboard (plain HTML, CSS and JavaScript; no
  framework, no CDN, all user data rendered through DOM APIs under a strict CSP).
- `docs/openapi.yaml` — OpenAPI 3.1 contract; `client/` and `clients/typescript/`
  are typed clients for it.

## CLI

Global environment: `CATALOGD_URL` (default `http://localhost:8080`),
`CATALOGD_TOKEN`, `CATALOGD_DB` (default `catalogd.db`), `CATALOGD_ADDR`
(default `:8080`), `CATALOGD_ADMIN_TOKEN` (fixed bootstrap admin token, at
least 16 characters). Every client command accepts `--url`, `--token` and
`--json`.

```sh
catalogd serve [--addr :8080] [--db catalogd.db] [--admin-token TOKEN]
catalogd seed [--db catalogd.db] [--assets 540] [--reset]

catalogd asset create --namespace analytics --name fct_orders \
    --description "Order facts" --owner maya --tags core,finance \
    --column "order_id:bigint:Primary key" --column "net_revenue:numeric(14,2):Net revenue"
catalogd asset list --namespace analytics --json
catalogd asset get analytics/fct_orders
catalogd asset update --description "Certified" --message certify analytics/fct_orders
catalogd asset versions analytics/fct_orders
catalogd asset delete analytics/fct_orders

catalogd lineage --direction upstream --depth 3 --columns analytics/mart_revenue_monthly
catalogd lineage sql --sql "CREATE TABLE analytics.mart_x AS SELECT id, total FROM raw.orders"
catalogd search --type table revenue
catalogd check add --asset analytics/fct_orders --name row_count_ok --kind row_count
catalogd check record --asset analytics/fct_orders --check row_count_ok --status pass
catalogd grant add --subject user:dana --scope asset:analytics.fct_orders --permission read
catalogd grant list
catalogd import --driver sqlite --dsn ./legacy.db --namespace legacy --dry-run
catalogd import --driver postgres --dsn "postgres://user:pass@host:5432/db?sslmode=require" --schema public
catalogd audit --action grant.create
catalogd user create --username dana --role viewer
catalogd token create --user dana --name ci
```

Put flags before positional arguments (`catalogd asset get --json analytics/fct_orders`).

## REST API

Full contract: [`docs/openapi.yaml`](docs/openapi.yaml) (served at
`/openapi.yaml`, human summary at `/docs`).

```sh
TOKEN=demo-admin-token-catalogd-2026

curl -H "Authorization: Bearer $TOKEN" http://localhost:8080/api/v1/assets/analytics/mart_revenue_monthly
curl -H "Authorization: Bearer $TOKEN" "http://localhost:8080/api/v1/search?q=revenue&type=table&limit=10"
curl -H "Authorization: Bearer $TOKEN" "http://localhost:8080/api/v1/assets/analytics/mart_revenue_monthly/lineage?direction=both&depth=3&columns=true"
curl -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
    -d '{"sql":"CREATE TABLE analytics.mart_x AS SELECT order_id, total_amount FROM raw.orders","target":"analytics.mart_x"}' \
    http://localhost:8080/api/v1/lineage/sql
curl -H "Authorization: Bearer $TOKEN" --data-binary @legacy.db \
    "http://localhost:8080/api/v1/import/sqlite?namespace=legacy"
```

- Authentication: `Authorization: Bearer <token>` or `X-API-Key: <token>`.
- Errors always use `{"error":{"code":"…","message":"…","details":…}}` with a
  matching HTTP status (`invalid_input`, `unauthorized`, `forbidden`,
  `not_found`, `method_not_allowed`, `conflict`, `unsupported_media_type`,
  `payload_too_large`, `invalid_json`, `import_failed`, `internal`). Unknown
  routes and wrong methods also use this envelope.
- Every API response is `Cache-Control: no-store`. The dashboard is served with
  a strict Content-Security-Policy (`default-src 'self'`, no inline script),
  `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY` and
  `Referrer-Policy: no-referrer`.
- Request bodies are limited to 2 MiB (256 MiB for SQLite uploads) and must be
  `application/json` where a JSON body is expected.

## Clients

**Go** (`client/`):

```go
c := client.New("http://localhost:8080", "demo-admin-token-catalogd-2026")
g, err := c.GetLineage(ctx, "analytics", "mart_revenue_monthly", client.LineageOptions{
    Direction: "both", Depth: 3, Columns: true,
})
```

**TypeScript** (`clients/typescript/`, zero runtime dependencies, uses `fetch`):

```ts
import { CatalogdClient } from "./catalogd.ts";

const c = new CatalogdClient({ baseUrl: "http://localhost:8080", token: "demo-admin-token-catalogd-2026" });
const results = await c.search({ q: "revenue", limit: 10 });
const graph = await c.getLineage("analytics", "mart_revenue_monthly", { direction: "both", depth: 3, columns: true });
```

```sh
cd clients/typescript && npm install && npm run typecheck
```

## Quality, tests and performance

- **120 test functions** across `internal/lineage`, `internal/store`,
  `internal/api`, `internal/importer`, `internal/seed`, `internal/cli` and
  `client/`; all pass with `go test -race ./... -count=1` (Linux, Go 1.27.5).
  The PostgreSQL importer test runs in CI against a `postgres:16` service.
- **Benchmarks** on a 1,200-asset catalog: ranked search ~3.6 ms, lineage
  graph (depth 3, column-level) ~6.9 ms, asset read ~1.2 ms in-process; see
  [docs/BENCHMARKS.md](docs/BENCHMARKS.md).
- **Load test** (`cmd/loadtest`, 32 workers, 20 s mixed workload against the
  540-asset catalog): **385 req/s**, 0 errors, p50 75 ms, p95 175 ms,
  p99 240 ms; see [docs/LOADTEST.md](docs/LOADTEST.md).
- **CI** (`.github/workflows/ci.yml`): gofmt, `go vet`, build, race tests,
  binary smoke test, TypeScript type-check, PostgreSQL import test, Docker
  build + container health check, and a short benchmark smoke run.
- **Audit rounds**: 20 review-and-repair passes over code, security, lineage
  edge cases, search, UI, docs and tests are recorded in
  [docs/AUDIT.md](docs/AUDIT.md).

```sh
make build        # bin/catalogd and bin/loadtest
make seed         # rebuild the 540-asset demo catalog
make test-race    # go test -race ./... -count=1
make bench        # store + HTTP benchmarks on 1,200 assets
make loadtest     # mixed load test against a running server
make typecheck    # TypeScript client type-check
```

## Configuration

| Variable | Default | Used by | Meaning |
|---|---|---|---|
| `CATALOGD_DB` | `catalogd.db` | `serve`, `seed` | SQLite database path |
| `CATALOGD_ADDR` | `:8080` | `serve` | Listen address |
| `CATALOGD_ADMIN_TOKEN` | generated | `serve` | Fixed bootstrap admin token (16+ characters) |
| `CATALOGD_URL` | `http://localhost:8080` | CLI, load test | Server URL |
| `CATALOGD_TOKEN` | — | CLI, load test | API token |

On first start `serve` bootstraps a single `admin` user. Without
`CATALOGD_ADMIN_TOKEN` it generates a random token and prints it once to the
log. Database state lives in the SQLite file only (WAL mode); back it up by
copying the file while the server is stopped, or use `sqlite3 catalogd.db
".backup backup.db"`.

## Security notes

- Tokens are 256-bit random secrets shown once and stored as SHA-256 hashes;
  lookups are constant-time on the hash. Revoking a token takes effect
  immediately. A token cannot revoke itself.
- Access checks run in the store layer, not only in handlers: list, search,
  stats, lineage, failing checks and audit all filter by the caller's
  visibility rules.
- Restricted assets are hidden from list, search, stats, checks and lineage
  for users without a grant; assets created in a restricted namespace inherit
  `restricted` visibility. Changing visibility needs admin access on the asset
  (or ownership); making a restricted asset public again needs the global
  admin role and is refused while its namespace is restricted. SQL lineage
  auto-registration follows the same creation policy and needs read access to
  every source it links.
- The dashboard keeps the token in `localStorage` and sends it as a Bearer
  header. It renders all catalogue data via DOM text nodes, never `innerHTML`.
- `GET /healthz` and `GET /api/v1/meta` are the only unauthenticated API
  routes; the dashboard shell, static files, `/docs` and `/openapi.yaml` are
  public, every data route needs a token.

To report a security issue, email **auzzybuilds@gmail.com** instead of opening
a public issue.

## License

[MIT](LICENSE) © 2026 Auzzy
