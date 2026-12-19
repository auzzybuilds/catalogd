// Package client is the official Go client for the Catalogd HTTP API.
// It has no dependencies outside the standard library.
package client

import "time"

// Column describes one column of a tabular asset.
type Column struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	Nullable    bool   `json:"nullable"`
	PrimaryKey  bool   `json:"primaryKey,omitempty"`
	Ordinal     int    `json:"ordinal"`
}

// Asset is a cataloged data or AI asset.
type Asset struct {
	ID          int64     `json:"id"`
	Namespace   string    `json:"namespace"`
	Name        string    `json:"name"`
	FullName    string    `json:"fullName"`
	Type        string    `json:"type"`
	Description string    `json:"description"`
	Owner       string    `json:"owner"`
	Tags        []string  `json:"tags"`
	Visibility  string    `json:"visibility"`
	Definition  string    `json:"definition,omitempty"`
	Format      string    `json:"format,omitempty"`
	Columns     []Column  `json:"columns"`
	Version     int       `json:"version"`
	Health      string    `json:"health"`
	CreatedBy   string    `json:"createdBy,omitempty"`
	UpdatedBy   string    `json:"updatedBy,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// AssetInput is the payload for creating an asset.
type AssetInput struct {
	Namespace   string   `json:"namespace,omitempty"`
	Name        string   `json:"name"`
	Type        string   `json:"type,omitempty"`
	Description string   `json:"description,omitempty"`
	Owner       string   `json:"owner,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Visibility  string   `json:"visibility,omitempty"`
	Definition  string   `json:"definition,omitempty"`
	Format      string   `json:"format,omitempty"`
	Columns     []Column `json:"columns,omitempty"`
	Message     string   `json:"message,omitempty"`
}

// AssetPatch is a partial asset update.
type AssetPatch struct {
	Type        *string   `json:"type,omitempty"`
	Description *string   `json:"description,omitempty"`
	Owner       *string   `json:"owner,omitempty"`
	Tags        *[]string `json:"tags,omitempty"`
	Visibility  *string   `json:"visibility,omitempty"`
	Definition  *string   `json:"definition,omitempty"`
	Format      *string   `json:"format,omitempty"`
	Columns     *[]Column `json:"columns,omitempty"`
	Message     string    `json:"message,omitempty"`
}

// AssetVersion is one stored version snapshot.
type AssetVersion struct {
	AssetID   int64          `json:"assetId"`
	Version   int            `json:"version"`
	Snapshot  map[string]any `json:"snapshot"`
	Message   string         `json:"message"`
	CreatedBy string         `json:"createdBy"`
	CreatedAt time.Time      `json:"createdAt"`
}

// LineageEdge is a directed lineage edge.
type LineageEdge struct {
	Source       string `json:"source"`
	SourceColumn string `json:"sourceColumn,omitempty"`
	Target       string `json:"target"`
	TargetColumn string `json:"targetColumn,omitempty"`
	Kind         string `json:"kind"`
	Transform    string `json:"transform,omitempty"`
}

// GraphNode is an asset in a lineage graph.
type GraphNode struct {
	Asset     string `json:"asset"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Health    string `json:"health"`
	Owner     string `json:"owner,omitempty"`
	Depth     int    `json:"depth"`
}

// LineageGraph is the lineage subgraph around a root asset.
type LineageGraph struct {
	Root       string         `json:"root"`
	Direction  string         `json:"direction"`
	Depth      int            `json:"depth"`
	Columns    bool           `json:"columns"`
	Nodes      []GraphNode    `json:"nodes"`
	Edges      []LineageEdge  `json:"edges"`
	Upstream   []string       `json:"upstream,omitempty"`
	Downstream []string       `json:"downstream,omitempty"`
	Generated  time.Time      `json:"generatedAt"`
	Stats      map[string]int `json:"stats,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
}

// ColumnMapping is one parsed column-level lineage mapping.
type ColumnMapping struct {
	SourceNamespace string `json:"sourceNamespace"`
	SourceAsset     string `json:"sourceAsset"`
	SourceColumn    string `json:"sourceColumn"`
	TargetColumn    string `json:"targetColumn"`
	Transform       string `json:"transform,omitempty"`
	Direct          bool   `json:"direct"`
}

// LineageStatementResult summarizes one parsed statement.
type LineageStatementResult struct {
	Kind           string   `json:"kind"`
	Target         string   `json:"target,omitempty"`
	SourceTables   []string `json:"sourceTables"`
	OutputColumns  []string `json:"outputColumns,omitempty"`
	ColumnMappings int      `json:"columnMappings"`
	TableEdges     int      `json:"tableEdges"`
	ColumnEdges    int      `json:"columnEdges"`
}

// LineageResult is returned by LineageSQL.
type LineageResult struct {
	Preview       bool                     `json:"preview"`
	Statements    []LineageStatementResult `json:"statements"`
	Targets       []string                 `json:"targets"`
	Sources       []string                 `json:"sources"`
	EdgesAdded    int                      `json:"edgesAdded"`
	AssetsCreated []string                 `json:"assetsCreated"`
	Mappings      []ColumnMapping          `json:"columnMappings,omitempty"`
	Tables        []TableRef               `json:"tables,omitempty"`
	Columns       []string                 `json:"outputColumns,omitempty"`
}

// TableRef is a table referenced by parsed SQL lineage.
type TableRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// SearchHit is one ranked search hit.
type SearchHit struct {
	Asset          Asset    `json:"asset"`
	Score          float64  `json:"score"`
	Snippet        string   `json:"snippet,omitempty"`
	MatchedColumns []string `json:"matchedColumns,omitempty"`
	MatchedFields  []string `json:"matchedFields,omitempty"`
}

// Facets holds search facet counts.
type Facets struct {
	Types      map[string]int `json:"types"`
	Namespaces map[string]int `json:"namespaces"`
	Owners     map[string]int `json:"owners"`
	Tags       map[string]int `json:"tags"`
	Health     map[string]int `json:"health"`
}

// SearchResult is a page of ranked search hits.
type SearchResult struct {
	Query   string      `json:"query"`
	Total   int         `json:"total"`
	Limit   int         `json:"limit"`
	Offset  int         `json:"offset"`
	Hits    []SearchHit `json:"hits"`
	Facets  Facets      `json:"facets"`
	Terms   []string    `json:"terms,omitempty"`
	TookMs  float64     `json:"tookMs"`
	Warning string      `json:"warning,omitempty"`
}

// Statistics is the catalog overview.
type Statistics struct {
	Assets        int            `json:"assets"`
	ByType        map[string]int `json:"byType"`
	ByHealth      map[string]int `json:"byHealth"`
	Namespaces    int            `json:"namespaces"`
	Columns       int            `json:"columns"`
	Owners        int            `json:"owners"`
	LineageEdges  int            `json:"lineageEdges"`
	Checks        int            `json:"checks"`
	FailingChecks int            `json:"failingChecks"`
	PendingChecks int            `json:"pendingChecks"`
	Grants        int            `json:"grants"`
	Tokens        int            `json:"tokens"`
	Users         int            `json:"users"`
	AuditEntries  int            `json:"auditEntries"`
	Version       string         `json:"version"`
	UptimeSeconds int64          `json:"uptimeSeconds,omitempty"`
}

// Namespace groups assets.
type Namespace struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Owner       string    `json:"owner"`
	Visibility  string    `json:"visibility"`
	AssetCount  int       `json:"assetCount"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// QualityCheck is a data quality hook on an asset.
type QualityCheck struct {
	ID             int64          `json:"id"`
	Asset          string         `json:"asset"`
	Name           string         `json:"name"`
	Kind           string         `json:"kind"`
	Description    string         `json:"description"`
	Config         map[string]any `json:"config"`
	Enabled        bool           `json:"enabled"`
	LastStatus     string         `json:"lastStatus"`
	LastMessage    string         `json:"lastMessage,omitempty"`
	LastRunAt      *time.Time     `json:"lastRunAt,omitempty"`
	LastDurationMs int            `json:"lastDurationMs,omitempty"`
	RunCount       int            `json:"runCount"`
	CreatedAt      time.Time      `json:"createdAt"`
}

// CheckInput creates a quality check.
type CheckInput struct {
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Description string         `json:"description,omitempty"`
	Config      map[string]any `json:"config,omitempty"`
	Enabled     *bool          `json:"enabled,omitempty"`
}

// CheckRun is one recorded check execution.
type CheckRun struct {
	ID         int64          `json:"id"`
	CheckID    int64          `json:"checkId"`
	CheckName  string         `json:"check,omitempty"`
	Status     string         `json:"status"`
	Message    string         `json:"message,omitempty"`
	Metrics    map[string]any `json:"metrics,omitempty"`
	DurationMs int            `json:"durationMs"`
	RanAt      time.Time      `json:"ranAt"`
	RanBy      string         `json:"ranBy,omitempty"`
}

// CheckRunInput records a check run.
type CheckRunInput struct {
	Status     string         `json:"status"`
	Message    string         `json:"message,omitempty"`
	Metrics    map[string]any `json:"metrics,omitempty"`
	DurationMs int            `json:"durationMs,omitempty"`
}

// FailingCheck is a failing check row for the dashboard.
type FailingCheck struct {
	Asset      string     `json:"asset"`
	AssetType  string     `json:"assetType"`
	CheckID    int64      `json:"checkId"`
	Check      string     `json:"check"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	Message    string     `json:"message,omitempty"`
	LastRunAt  *time.Time `json:"lastRunAt,omitempty"`
	AssetOwner string     `json:"assetOwner,omitempty"`
}

// Grant is a fine-grained permission grant.
type Grant struct {
	ID          int64     `json:"id"`
	SubjectType string    `json:"subjectType"`
	Subject     string    `json:"subject"`
	ScopeType   string    `json:"scopeType"`
	Scope       string    `json:"scope"`
	Permission  string    `json:"permission"`
	CreatedBy   string    `json:"createdBy,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

// GrantInput creates a grant.
type GrantInput struct {
	SubjectType string `json:"subjectType"`
	Subject     string `json:"subject"`
	ScopeType   string `json:"scopeType"`
	Scope       string `json:"scope"`
	Permission  string `json:"permission"`
}

// User is a Catalogd account.
type User struct {
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

// Token is an API token (Secret is only set on creation).
type Token struct {
	ID         int64      `json:"id"`
	User       string     `json:"user"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Secret     string     `json:"secret,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

// AuditEntry is one audit log record.
type AuditEntry struct {
	ID           int64          `json:"id"`
	Time         time.Time      `json:"time"`
	Actor        string         `json:"actor"`
	ActorType    string         `json:"actorType"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resourceType"`
	ResourceID   string         `json:"resourceId"`
	Details      map[string]any `json:"details,omitempty"`
	IP           string         `json:"ip,omitempty"`
}

// Me describes the authenticated user.
type Me struct {
	Username    string          `json:"username"`
	Role        string          `json:"role"`
	AuthType    string          `json:"authType"`
	Grants      []Grant         `json:"grants"`
	Permissions map[string]bool `json:"permissions"`
}

// ImportRequest asks the server to import a PostgreSQL database.
type ImportRequest struct {
	Driver    string `json:"driver"`
	DSN       string `json:"dsn"`
	Schema    string `json:"schema,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Owner     string `json:"owner,omitempty"`
	DryRun    bool   `json:"dryRun,omitempty"`
}

// ImportResult summarizes an import run.
type ImportResult struct {
	Driver          string   `json:"driver"`
	Tables          int      `json:"tables"`
	Columns         int      `json:"columns"`
	AssetsCreated   int      `json:"assetsCreated"`
	AssetsUpdated   int      `json:"assetsUpdated"`
	AssetsUnchanged int      `json:"assetsUnchanged"`
	ReferenceEdges  int      `json:"referenceEdges"`
	Namespaces      []string `json:"namespaces"`
	Assets          []string `json:"assets"`
	Scanned         []struct {
		Schema      string   `json:"schema"`
		Name        string   `json:"name"`
		Kind        string   `json:"kind"`
		Description string   `json:"description"`
		Columns     []Column `json:"columns"`
	} `json:"scanned,omitempty"`
}

// List is the standard paginated list envelope.
type List[T any] struct {
	Items  []T `json:"items"`
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

// ItemsList is used for endpoints that return {"items": [...], "total": n}.
type ItemsList[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}
