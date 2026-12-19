/**
 * Catalogd TypeScript client.
 *
 * Zero runtime dependencies: it uses the global `fetch` (Node 18+, browsers,
 * Bun, Deno, Cloudflare Workers). Copy this file into your project or import
 * it from the repository at clients/typescript/catalogd.ts.
 *
 *   const client = new CatalogdClient({ baseUrl: "http://localhost:8080", token });
 *   const hits = await client.search({ q: "revenue", types: ["table"] });
 */

export type AssetType = "table" | "file" | "dataset" | "dashboard" | "model" | "agent" | "skill";
export type Role = "admin" | "editor" | "viewer";
export type Visibility = "public" | "restricted";
export type Health = "healthy" | "failing" | "pending" | "unknown";
export type CheckKind = "not_null" | "unique" | "row_count" | "freshness" | "accepted_values" | "expression" | "custom";
export type CheckStatus = "pass" | "warn" | "fail" | "error";
export type Permission = "read" | "write" | "admin";
export type LineageDirection = "both" | "upstream" | "downstream";

export interface Column {
  name: string;
  type: string;
  description?: string;
  nullable: boolean;
  primaryKey?: boolean;
  ordinal: number;
}

export interface Asset {
  id: number;
  namespace: string;
  name: string;
  fullName: string;
  type: AssetType;
  description: string;
  owner: string;
  tags: string[];
  visibility: Visibility;
  definition?: string;
  format?: string;
  columns: Column[];
  version: number;
  health: Health;
  createdBy?: string;
  updatedBy?: string;
  createdAt: string;
  updatedAt: string;
}

export interface AssetInput {
  namespace?: string;
  name: string;
  type?: AssetType;
  description?: string;
  owner?: string;
  tags?: string[];
  visibility?: Visibility;
  definition?: string;
  format?: string;
  columns?: Column[];
  message?: string;
}

export interface AssetPatch {
  type?: AssetType;
  description?: string;
  owner?: string;
  tags?: string[];
  visibility?: Visibility;
  definition?: string;
  format?: string;
  columns?: Column[];
  message?: string;
}

export interface AssetFilter {
  namespace?: string;
  type?: AssetType;
  owner?: string;
  tag?: string;
  health?: Health;
  sort?: "updated" | "name" | "created" | "version";
  limit?: number;
  offset?: number;
}

export interface Page<T> {
  items: T[];
  total: number;
  limit: number;
  offset: number;
}

export interface AssetVersion {
  assetId: number;
  version: number;
  snapshot: Record<string, unknown>;
  message: string;
  createdBy: string;
  createdAt: string;
}

export interface LineageEdge {
  id?: number;
  source: string;
  sourceColumn?: string;
  target: string;
  targetColumn?: string;
  kind: "table" | "column" | "reference";
  transform?: string;
}

export interface GraphNode {
  asset: string;
  namespace: string;
  name: string;
  type: AssetType;
  health: Health;
  owner?: string;
  depth: number;
}

export interface LineageGraph {
  root: string;
  direction: LineageDirection;
  depth: number;
  columns: boolean;
  nodes: GraphNode[];
  edges: LineageEdge[];
  upstream?: string[];
  downstream?: string[];
  generatedAt: string;
  stats?: Record<string, number>;
  truncated?: boolean;
}

export interface ColumnMapping {
  sourceNamespace: string;
  sourceAsset: string;
  sourceColumn: string;
  targetColumn: string;
  transform?: string;
  direct: boolean;
}

export interface LineageStatementResult {
  kind: string;
  target?: string;
  sourceTables: string[];
  outputColumns?: string[];
  columnMappings: number;
  tableEdges: number;
  columnEdges: number;
}

export interface LineageResult {
  preview: boolean;
  statements: LineageStatementResult[];
  targets: string[];
  sources: string[];
  edgesAdded: number;
  assetsCreated: string[];
  columnMappings?: ColumnMapping[];
  outputColumns?: string[];
}

export interface SearchFilter {
  q?: string;
  types?: AssetType[];
  tags?: string[];
  namespace?: string;
  owner?: string;
  health?: Health;
  hasChecks?: boolean;
  limit?: number;
  offset?: number;
}

export interface SearchHit {
  asset: Asset;
  score: number;
  snippet?: string;
  matchedColumns?: string[];
  matchedFields?: string[];
}

export interface Facets {
  types: Record<string, number>;
  namespaces: Record<string, number>;
  owners: Record<string, number>;
  tags: Record<string, number>;
  health: Record<string, number>;
}

export interface SearchResult {
  query: string;
  total: number;
  limit: number;
  offset: number;
  hits: SearchHit[];
  facets: Facets;
  terms?: string[];
  tookMs: number;
  warning?: string;
}

export interface Stats {
  assets: number;
  byType: Record<string, number>;
  byHealth: Record<string, number>;
  namespaces: number;
  columns: number;
  owners: number;
  lineageEdges: number;
  checks: number;
  failingChecks: number;
  pendingChecks: number;
  grants: number;
  tokens: number;
  users: number;
  auditEntries: number;
  version: string;
  uptimeSeconds?: number;
}

export interface Me {
  username: string;
  role: Role;
  authType: "user" | "system";
  grants: Grant[];
  permissions: Record<string, boolean>;
}

export interface QualityCheck {
  id: number;
  asset: string;
  name: string;
  kind: CheckKind;
  description: string;
  config: Record<string, unknown>;
  enabled: boolean;
  lastStatus: CheckStatus | "";
  lastMessage?: string;
  lastRunAt?: string;
  lastDurationMs?: number;
  runCount: number;
  createdBy?: string;
  createdAt: string;
}

export interface CheckInput {
  name: string;
  kind: CheckKind;
  description?: string;
  config?: Record<string, unknown>;
  enabled?: boolean;
}

export interface CheckPatch {
  name?: string;
  kind?: CheckKind;
  description?: string;
  config?: Record<string, unknown>;
  enabled?: boolean;
}

export interface CheckRun {
  id: number;
  checkId: number;
  check?: string;
  status: CheckStatus;
  message?: string;
  metrics?: Record<string, unknown>;
  durationMs: number;
  ranAt: string;
  ranBy?: string;
}

export interface CheckRunInput {
  status: CheckStatus;
  message?: string;
  metrics?: Record<string, unknown>;
  durationMs?: number;
}

export interface FailingCheck {
  asset: string;
  assetType: AssetType;
  checkId: number;
  check: string;
  kind: string;
  status: CheckStatus;
  message?: string;
  lastRunAt?: string;
  assetOwner?: string;
}

export interface Namespace {
  name: string;
  description: string;
  owner: string;
  visibility: Visibility;
  assetCount: number;
  createdAt: string;
  updatedAt: string;
}

export interface Grant {
  id: number;
  subjectType: "user" | "role";
  subject: string;
  scopeType: "asset" | "namespace";
  scope: string;
  permission: Permission;
  createdBy?: string;
  createdAt: string;
}

export interface GrantInput {
  subjectType: "user" | "role";
  subject: string;
  scopeType: "asset" | "namespace";
  scope: string;
  permission: Permission;
}

export interface User {
  username: string;
  role: Role;
  createdAt: string;
}

export interface Token {
  id: number;
  user: string;
  name: string;
  prefix: string;
  /** Only returned once, in the create response. */
  secret?: string;
  createdAt: string;
  lastUsedAt?: string;
  revokedAt?: string;
}

export interface AuditEntry {
  id: number;
  time: string;
  actor: string;
  actorType: string;
  action: string;
  resourceType: string;
  resourceId: string;
  details?: Record<string, unknown>;
  ip?: string;
}

export interface AuditFilter {
  actor?: string;
  action?: string;
  resourceType?: string;
  resourceId?: string;
  since?: string;
  until?: string;
  limit?: number;
  offset?: number;
}

export interface ImportResult {
  driver: "postgres" | "sqlite";
  tables: number;
  columns: number;
  assetsCreated: number;
  assetsUpdated: number;
  assetsUnchanged: number;
  referenceEdges: number;
  namespaces: string[];
  assets: string[];
  scanned?: Array<Record<string, unknown>>;
}

export interface ClientOptions {
  /** Base URL of the Catalogd server, e.g. http://localhost:8080 */
  baseUrl?: string;
  /** API token (cd_... or a bootstrap/demo token). */
  token: string;
  /** Optional custom fetch implementation. */
  fetch?: typeof fetch;
}

export class CatalogdError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "CatalogdError";
    this.status = status;
    this.code = code;
  }
}

type QueryValue = string | number | boolean | undefined | null | string[];
type Query = Record<string, QueryValue>;

export class CatalogdClient {
  private readonly baseUrl: string;
  private readonly token: string;
  private readonly fetchImpl: typeof fetch;

  constructor(options: ClientOptions) {
    if (!options || !options.token) throw new Error("CatalogdClient: token is required");
    this.baseUrl = (options.baseUrl ?? "http://localhost:8080").replace(/\/+$/, "");
    this.token = options.token;
    this.fetchImpl = options.fetch ?? globalThis.fetch;
    if (typeof this.fetchImpl !== "function") {
      throw new Error("CatalogdClient: global fetch is not available; pass options.fetch");
    }
  }

  // -------------------------------------------------------------------------
  // Low-level request helpers
  // -------------------------------------------------------------------------

  private buildUrl(path: string, query?: Query): string {
    const url = new URL(this.baseUrl + path);
    if (query) {
      for (const [key, value] of Object.entries(query)) {
        if (value === undefined || value === null || value === "") continue;
        if (Array.isArray(value)) {
          for (const v of value) if (v !== "") url.searchParams.append(key, v);
        } else {
          url.searchParams.set(key, String(value));
        }
      }
    }
    return url.toString();
  }

  private async send<T>(method: string, path: string, opts: { query?: Query; body?: unknown; headers?: Record<string, string>; allowEmpty?: boolean } = {}): Promise<T> {
    const headers: Record<string, string> = {
      Accept: "application/json",
      Authorization: `Bearer ${this.token}`,
      ...(opts.headers ?? {}),
    };
    let body: BodyInit | undefined;
    if (opts.body !== undefined) {
      headers["Content-Type"] = "application/json";
      body = JSON.stringify(opts.body);
    }
    let res: Response;
    try {
      res = await this.fetchImpl(this.buildUrl(path, opts.query), { method, headers, body });
    } catch (cause) {
      throw new CatalogdError(0, "network_error", `Cannot reach Catalogd at ${this.baseUrl}`);
    }
    if (res.status === 204 && opts.allowEmpty) return undefined as T;
    const text = await res.text();
    let data: unknown = undefined;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = undefined;
      }
    }
    if (!res.ok) {
      const err = (data as { error?: { code?: string; message?: string } } | undefined)?.error;
      throw new CatalogdError(res.status, err?.code ?? "http_error", err?.message ?? `HTTP ${res.status}`);
    }
    return data as T;
  }

  // -------------------------------------------------------------------------
  // System & identity
  // -------------------------------------------------------------------------

  health(): Promise<{ status: string; version: string; uptimeSeconds: number }> {
    return this.send("GET", "/healthz");
  }

  meta(): Promise<Record<string, string>> {
    return this.send("GET", "/api/v1/meta");
  }

  me(): Promise<Me> {
    return this.send("GET", "/api/v1/me");
  }

  stats(): Promise<Stats> {
    return this.send("GET", "/api/v1/stats");
  }

  /** Raw OpenAPI 3.1 YAML document. */
  async openapi(): Promise<string> {
    const res = await this.fetchImpl(this.buildUrl("/openapi.yaml"), { headers: { Accept: "application/yaml" } });
    if (!res.ok) throw new CatalogdError(res.status, "http_error", `HTTP ${res.status}`);
    return res.text();
  }

  // -------------------------------------------------------------------------
  // Assets
  // -------------------------------------------------------------------------

  listAssets(filter: AssetFilter = {}): Promise<Page<Asset>> {
    return this.send("GET", "/api/v1/assets", { query: { ...filter } });
  }

  getAsset(namespace: string, name: string): Promise<Asset> {
    return this.send("GET", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`);
  }

  createAsset(input: AssetInput): Promise<Asset> {
    return this.send("POST", "/api/v1/assets", { body: input });
  }

  updateAsset(namespace: string, name: string, patch: AssetPatch): Promise<Asset> {
    return this.send("PATCH", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`, { body: patch });
  }

  async deleteAsset(namespace: string, name: string): Promise<void> {
    await this.send("DELETE", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`, { allowEmpty: true });
  }

  listVersions(namespace: string, name: string): Promise<{ items: AssetVersion[]; total: number }> {
    return this.send("GET", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/versions`);
  }

  getVersion(namespace: string, name: string, version: number): Promise<AssetVersion> {
    return this.send("GET", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/versions/${version}`);
  }

  // -------------------------------------------------------------------------
  // Lineage
  // -------------------------------------------------------------------------

  getLineage(namespace: string, name: string, opts: { direction?: LineageDirection; depth?: number; columns?: boolean } = {}): Promise<LineageGraph> {
    return this.send("GET", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/lineage`, { query: { ...opts } });
  }

  /** Apply SQL lineage. A bare SELECT without target is a preview. */
  applySQLLineage(sql: string, target?: string): Promise<LineageResult> {
    return this.send("POST", "/api/v1/lineage/sql", { body: target ? { sql, target } : { sql } });
  }

  // -------------------------------------------------------------------------
  // Search
  // -------------------------------------------------------------------------

  search(filter: SearchFilter = {}): Promise<SearchResult> {
    return this.send("GET", "/api/v1/search", {
      query: {
        q: filter.q,
        type: filter.types,
        tag: filter.tags,
        namespace: filter.namespace,
        owner: filter.owner,
        health: filter.health,
        hasChecks: filter.hasChecks,
        limit: filter.limit,
        offset: filter.offset,
      },
    });
  }

  // -------------------------------------------------------------------------
  // Quality checks
  // -------------------------------------------------------------------------

  listChecks(namespace: string, name: string): Promise<{ items: QualityCheck[]; total: number }> {
    return this.send("GET", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/checks`);
  }

  createCheck(namespace: string, name: string, input: CheckInput): Promise<QualityCheck> {
    return this.send("POST", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/checks`, { body: input });
  }

  updateCheck(namespace: string, name: string, id: number, patch: CheckPatch): Promise<QualityCheck> {
    return this.send("PATCH", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/checks/${id}`, { body: patch });
  }

  async deleteCheck(namespace: string, name: string, id: number): Promise<void> {
    await this.send("DELETE", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/checks/${id}`, { allowEmpty: true });
  }

  listCheckRuns(namespace: string, name: string, id: number, limit = 50): Promise<{ items: CheckRun[]; total: number }> {
    return this.send("GET", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/checks/${id}/runs`, { query: { limit } });
  }

  recordCheckRun(namespace: string, name: string, id: number, input: CheckRunInput): Promise<CheckRun> {
    return this.send("POST", `/api/v1/assets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/checks/${id}/runs`, { body: input });
  }

  failingChecks(limit = 20): Promise<{ items: FailingCheck[]; total: number }> {
    return this.send("GET", "/api/v1/checks/failing", { query: { limit } });
  }

  // -------------------------------------------------------------------------
  // Namespaces & grants
  // -------------------------------------------------------------------------

  listNamespaces(): Promise<{ items: Namespace[]; total: number }> {
    return this.send("GET", "/api/v1/namespaces");
  }

  getNamespace(name: string): Promise<Namespace> {
    return this.send("GET", `/api/v1/namespaces/${encodeURIComponent(name)}`);
  }

  createNamespace(input: { name: string; description?: string; owner?: string; visibility?: Visibility }): Promise<Namespace> {
    return this.send("POST", "/api/v1/namespaces", { body: input });
  }

  updateNamespace(name: string, patch: { description?: string; owner?: string; visibility?: Visibility }): Promise<Namespace> {
    return this.send("PATCH", `/api/v1/namespaces/${encodeURIComponent(name)}`, { body: patch });
  }

  async deleteNamespace(name: string): Promise<void> {
    await this.send("DELETE", `/api/v1/namespaces/${encodeURIComponent(name)}`, { allowEmpty: true });
  }

  listGrants(): Promise<{ items: Grant[]; total: number }> {
    return this.send("GET", "/api/v1/grants");
  }

  createGrant(input: GrantInput): Promise<Grant> {
    return this.send("POST", "/api/v1/grants", { body: input });
  }

  async deleteGrant(id: number): Promise<void> {
    await this.send("DELETE", `/api/v1/grants/${id}`, { allowEmpty: true });
  }

  // -------------------------------------------------------------------------
  // Users, tokens & audit
  // -------------------------------------------------------------------------

  listUsers(): Promise<{ items: User[]; total: number }> {
    return this.send("GET", "/api/v1/users");
  }

  getUser(username: string): Promise<User> {
    return this.send("GET", `/api/v1/users/${encodeURIComponent(username)}`);
  }

  createUser(username: string, role: Role): Promise<User> {
    return this.send("POST", "/api/v1/users", { body: { username, role } });
  }

  updateUserRole(username: string, role: Role): Promise<User> {
    return this.send("PATCH", `/api/v1/users/${encodeURIComponent(username)}`, { body: { role } });
  }

  async deleteUser(username: string): Promise<void> {
    await this.send("DELETE", `/api/v1/users/${encodeURIComponent(username)}`, { allowEmpty: true });
  }

  listTokens(user?: string): Promise<{ items: Token[]; total: number }> {
    return this.send("GET", "/api/v1/tokens", { query: { user } });
  }

  createToken(name: string, user?: string): Promise<Token> {
    return this.send("POST", "/api/v1/tokens", { body: user ? { name, user } : { name } });
  }

  async revokeToken(id: number): Promise<void> {
    await this.send("DELETE", `/api/v1/tokens/${id}`, { allowEmpty: true });
  }

  listAudit(filter: AuditFilter = {}): Promise<Page<AuditEntry>> {
    return this.send("GET", "/api/v1/audit", { query: { ...filter } });
  }

  // -------------------------------------------------------------------------
  // Import
  // -------------------------------------------------------------------------

  importDatabase(input: { driver?: "postgres" | "sqlite"; dsn: string; schema?: string; namespace?: string; owner?: string; dryRun?: boolean }): Promise<ImportResult> {
    return this.send("POST", "/api/v1/import", { body: input });
  }

  /** Upload raw SQLite database bytes for import. */
  async importSQLite(data: Uint8Array | ArrayBuffer | Blob, opts: { namespace?: string; owner?: string; dryRun?: boolean } = {}): Promise<ImportResult> {
    const headers: Record<string, string> = {
      Accept: "application/json",
      Authorization: `Bearer ${this.token}`,
      "Content-Type": "application/octet-stream",
    };
    const res = await this.fetchImpl(this.buildUrl("/api/v1/import/sqlite", { ...opts }), { method: "POST", headers, body: data as BodyInit });
    const text = await res.text();
    let parsed: unknown = undefined;
    try {
      parsed = text ? JSON.parse(text) : undefined;
    } catch {
      parsed = undefined;
    }
    if (!res.ok) {
      const err = (parsed as { error?: { code?: string; message?: string } } | undefined)?.error;
      throw new CatalogdError(res.status, err?.code ?? "http_error", err?.message ?? `HTTP ${res.status}`);
    }
    return parsed as ImportResult;
  }
}

export default CatalogdClient;
