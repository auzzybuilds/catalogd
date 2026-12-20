// Package catalog defines the core domain types and validation rules for Catalogd.
package catalog

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Version is the Catalogd release version. It can be overridden at build time:
//
//	go build -ldflags "-X github.com/verkstaddev/catalogd/internal/catalog.Version=1.2.3"
var Version = "0.1.0"

// AssetType identifies the kind of catalog asset.
type AssetType string

const (
	TypeTable     AssetType = "table"
	TypeFile      AssetType = "file"
	TypeDataset   AssetType = "dataset"
	TypeDashboard AssetType = "dashboard"
	TypeModel     AssetType = "model"
	TypeAgent     AssetType = "agent"
	TypeSkill     AssetType = "skill"
)

// AssetTypes lists every supported asset type in display order.
var AssetTypes = []AssetType{TypeTable, TypeFile, TypeDataset, TypeDashboard, TypeModel, TypeAgent, TypeSkill}

// ValidType reports whether t is a supported asset type.
func ValidType(t AssetType) bool {
	for _, v := range AssetTypes {
		if v == t {
			return true
		}
	}
	return false
}

// Roles, visibility modes, health states and check statuses.
const (
	RoleAdmin  = "admin"
	RoleEditor = "editor"
	RoleViewer = "viewer"

	VisibilityPublic     = "public"
	VisibilityRestricted = "restricted"

	HealthHealthy = "healthy"
	HealthFailing = "failing"
	HealthPending = "pending"
	HealthUnknown = "unknown"

	StatusPass  = "pass"
	StatusWarn  = "warn"
	StatusFail  = "fail"
	StatusError = "error"

	PermRead  = "read"
	PermWrite = "write"
	PermAdmin = "admin"

	ScopeAsset     = "asset"
	ScopeNamespace = "namespace"

	SubjectUser = "user"
	SubjectRole = "role"

	EdgeTable     = "table"
	EdgeColumn    = "column"
	EdgeReference = "reference"

	DefaultNamespace = "default"
)

var (
	nsRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	tagRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:/-]{0,39}$`)
	userRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{1,31}$`)
)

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
	Type        AssetType `json:"type"`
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

// FQN returns the fully qualified namespace.name identifier of the asset.
func (a *Asset) FQN() string { return a.Namespace + "." + a.Name }

// AssetInput is the payload for creating or updating an asset.
type AssetInput struct {
	Namespace   string    `json:"namespace"`
	Name        string    `json:"name"`
	Type        AssetType `json:"type"`
	Description string    `json:"description"`
	Owner       string    `json:"owner"`
	Tags        []string  `json:"tags"`
	Visibility  string    `json:"visibility"`
	Definition  string    `json:"definition"`
	Format      string    `json:"format"`
	Columns     []Column  `json:"columns"`
	Message     string    `json:"message"` // version message (update only)
}

// AssetPatch is a partial update. Nil fields are left unchanged.
type AssetPatch struct {
	Type        *AssetType `json:"type,omitempty"`
	Description *string    `json:"description,omitempty"`
	Owner       *string    `json:"owner,omitempty"`
	Tags        *[]string  `json:"tags,omitempty"`
	Visibility  *string    `json:"visibility,omitempty"`
	Definition  *string    `json:"definition,omitempty"`
	Format      *string    `json:"format,omitempty"`
	Columns     *[]Column  `json:"columns,omitempty"`
	Message     string     `json:"message,omitempty"`
}

// AssetVersion is one stored snapshot of an asset.
type AssetVersion struct {
	AssetID   int64           `json:"assetId"`
	Version   int             `json:"version"`
	Snapshot  json.RawMessage `json:"snapshot"`
	Message   string          `json:"message"`
	CreatedBy string          `json:"createdBy"`
	CreatedAt time.Time       `json:"createdAt"`
}

// LineageEdge is a directed edge from a source to a target. Column-level and
// reference edges carry column names; table-level edges leave them empty.
type LineageEdge struct {
	ID           int64  `json:"id,omitempty"`
	Source       string `json:"source"`
	SourceColumn string `json:"sourceColumn,omitempty"`
	Target       string `json:"target"`
	TargetColumn string `json:"targetColumn,omitempty"`
	Kind         string `json:"kind"`
	Transform    string `json:"transform,omitempty"`
}

// GraphNode is an asset in a lineage graph response.
type GraphNode struct {
	Asset     string    `json:"asset"`
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	Type      AssetType `json:"type"`
	Health    string    `json:"health"`
	Owner     string    `json:"owner,omitempty"`
	Depth     int       `json:"depth"`
}

// LineageGraph is the upstream/downstream subgraph around a root asset.
type LineageGraph struct {
	Root       string         `json:"root"`
	Direction  string         `json:"direction"`
	Depth      int            `json:"depth"`
	Nodes      []GraphNode    `json:"nodes"`
	Edges      []LineageEdge  `json:"edges"`
	Columns    bool           `json:"columns"`
	Upstream   []string       `json:"upstream,omitempty"`
	Downstream []string       `json:"downstream,omitempty"`
	Generated  time.Time      `json:"generatedAt"`
	Stats      map[string]int `json:"stats,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
}

// Namespace groups assets and can carry its own visibility and description.
type Namespace struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Owner       string    `json:"owner"`
	Visibility  string    `json:"visibility"`
	AssetCount  int       `json:"assetCount"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// QualityCheck is a data quality hook attached to an asset.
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
	CreatedBy      string         `json:"createdBy,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
}

// CheckRun records the outcome of one check execution.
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

// CheckInput is the payload to create a quality check.
type CheckInput struct {
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Description string         `json:"description"`
	Config      map[string]any `json:"config"`
	Enabled     *bool          `json:"enabled,omitempty"`
}

// CheckRunInput is the payload to record a check run.
type CheckRunInput struct {
	Status     string         `json:"status"`
	Message    string         `json:"message"`
	Metrics    map[string]any `json:"metrics"`
	DurationMs int            `json:"durationMs"`
}

// CheckKinds lists the supported quality check kinds.
var CheckKinds = []string{"not_null", "unique", "row_count", "freshness", "accepted_values", "expression", "custom"}

// ValidCheckKind reports whether k is a supported check kind.
func ValidCheckKind(k string) bool {
	for _, v := range CheckKinds {
		if v == k {
			return true
		}
	}
	return false
}

// ValidCheckStatus reports whether s is a valid run status.
func ValidCheckStatus(s string) bool {
	switch s {
	case StatusPass, StatusWarn, StatusFail, StatusError:
		return true
	}
	return false
}

// Grant gives a user or role a permission on an asset or namespace.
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

// Token is an API token. The secret is only returned once, on creation.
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

// AuditEntry is one immutable audit log record.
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

// AuditQuery filters the audit log.
type AuditQuery struct {
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	Since        *time.Time
	Until        *time.Time
	Limit        int
	Offset       int
}

// SearchHit is one ranked search result.
type SearchHit struct {
	Asset          Asset    `json:"asset"`
	Score          float64  `json:"score"`
	Snippet        string   `json:"snippet,omitempty"`
	MatchedColumns []string `json:"matchedColumns,omitempty"`
	MatchedFields  []string `json:"matchedFields,omitempty"`
}

// SearchQuery carries full-text search terms and facet filters.
type SearchQuery struct {
	Q         string
	Types     []AssetType
	Namespace string
	Owner     string
	Tags      []string
	Health    string
	HasChecks *bool
	Limit     int
	Offset    int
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

// Facets are counts used to render search filters.
type Facets struct {
	Types      map[string]int `json:"types"`
	Namespaces map[string]int `json:"namespaces"`
	Owners     map[string]int `json:"owners"`
	Tags       map[string]int `json:"tags"`
	Health     map[string]int `json:"health"`
}

// Stats is the catalog overview shown on the dashboard.
type Stats struct {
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

// FailingCheck is one failing quality check row for the dashboard.
type FailingCheck struct {
	Asset      string     `json:"asset"`
	AssetType  AssetType  `json:"assetType"`
	CheckID    int64      `json:"checkId"`
	Check      string     `json:"check"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	Message    string     `json:"message,omitempty"`
	LastRunAt  *time.Time `json:"lastRunAt,omitempty"`
	AssetOwner string     `json:"assetOwner,omitempty"`
}

// NormalizeTags trims, lowercases and deduplicates tags while preserving order.
func NormalizeTags(tags []string) []string {
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// ValidateNamespace checks a namespace name.
func ValidateNamespace(ns string) error {
	if !nsRe.MatchString(ns) {
		return fmt.Errorf("invalid namespace %q: use lowercase letters, digits and underscores, starting with a letter (max 63 chars)", ns)
	}
	return nil
}

// ValidateName checks an asset name.
func ValidateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("invalid asset name %q: use letters, digits and underscores, starting with a letter or underscore (max 128 chars)", name)
	}
	return nil
}

// ValidateUserName checks a username.
func ValidateUserName(u string) error {
	if !userRe.MatchString(strings.ToLower(u)) {
		return fmt.Errorf("invalid username %q: use lowercase letters, digits, '.', '_' or '-', 2-32 chars", u)
	}
	return nil
}

// ValidateRole checks a role name.
func ValidateRole(role string) error {
	switch role {
	case RoleAdmin, RoleEditor, RoleViewer:
		return nil
	}
	return fmt.Errorf("invalid role %q: must be admin, editor or viewer", role)
}

// ValidateVisibility checks a visibility mode.
func ValidateVisibility(v string) error {
	switch v {
	case VisibilityPublic, VisibilityRestricted:
		return nil
	}
	return fmt.Errorf("invalid visibility %q: must be public or restricted", v)
}

// ValidatePermission checks a grant permission.
func ValidatePermission(p string) error {
	switch p {
	case PermRead, PermWrite, PermAdmin:
		return nil
	}
	return fmt.Errorf("invalid permission %q: must be read, write or admin", p)
}

// ValidateTag checks a tag.
func ValidateTag(t string) error {
	if !tagRe.MatchString(t) {
		return fmt.Errorf("invalid tag %q: use lowercase letters, digits and _ . : / - (max 40 chars)", t)
	}
	return nil
}

// ValidateColumns normalizes and validates a column list.
func ValidateColumns(cols []Column) ([]Column, error) {
	if len(cols) > 2000 {
		return nil, fmt.Errorf("too many columns (%d): limit is 2000", len(cols))
	}
	seen := make(map[string]struct{}, len(cols))
	out := make([]Column, 0, len(cols))
	for i, c := range cols {
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" {
			return nil, fmt.Errorf("column %d: name is required", i+1)
		}
		if len(c.Name) > 128 {
			return nil, fmt.Errorf("column %q: name is too long", c.Name)
		}
		key := strings.ToLower(c.Name)
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("duplicate column %q", c.Name)
		}
		seen[key] = struct{}{}
		c.Type = strings.TrimSpace(c.Type)
		if len(c.Type) > 128 {
			c.Type = c.Type[:128]
		}
		c.Description = strings.TrimSpace(c.Description)
		if len(c.Description) > 2000 {
			return nil, fmt.Errorf("column %q: description is too long (max 2000 chars)", c.Name)
		}
		c.Ordinal = i + 1
		out = append(out, c)
	}
	return out, nil
}

// ValidateAssetInput checks and normalizes an asset create payload.
func ValidateAssetInput(in *AssetInput) error {
	in.Namespace = strings.ToLower(strings.TrimSpace(in.Namespace))
	if in.Namespace == "" {
		in.Namespace = DefaultNamespace
	}
	if err := ValidateNamespace(in.Namespace); err != nil {
		return err
	}
	in.Name = strings.TrimSpace(in.Name)
	if err := ValidateName(in.Name); err != nil {
		return err
	}
	if in.Type == "" {
		in.Type = TypeTable
	}
	in.Type = AssetType(strings.ToLower(string(in.Type)))
	if !ValidType(in.Type) {
		return fmt.Errorf("invalid asset type %q: must be one of %s", in.Type, joinTypes())
	}
	if in.Visibility == "" {
		in.Visibility = VisibilityPublic
	}
	in.Visibility = strings.ToLower(in.Visibility)
	if err := ValidateVisibility(in.Visibility); err != nil {
		return err
	}
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Description) > 10000 {
		return fmt.Errorf("description is too long (max 10000 chars)")
	}
	if len(in.Definition) > 200000 {
		return fmt.Errorf("definition is too long (max 200000 chars)")
	}
	if len(in.Format) > 64 {
		return fmt.Errorf("format is too long (max 64 chars)")
	}
	in.Owner = strings.TrimSpace(in.Owner)
	if len(in.Owner) > 64 {
		return fmt.Errorf("owner is too long (max 64 chars)")
	}
	in.Message = strings.TrimSpace(in.Message)
	if len(in.Message) > 500 {
		return fmt.Errorf("message is too long (max 500 chars)")
	}
	if len(in.Tags) > 32 {
		return fmt.Errorf("too many tags (%d): limit is 32", len(in.Tags))
	}
	in.Tags = NormalizeTags(in.Tags)
	for _, t := range in.Tags {
		if err := ValidateTag(t); err != nil {
			return err
		}
	}
	cols, err := ValidateColumns(in.Columns)
	if err != nil {
		return err
	}
	in.Columns = cols
	return nil
}

func joinTypes() string {
	parts := make([]string, len(AssetTypes))
	for i, t := range AssetTypes {
		parts[i] = string(t)
	}
	return strings.Join(parts, ", ")
}

// ParseFQN splits a namespace.name reference. It returns an error for malformed input.
func ParseFQN(fqn string) (namespace, name string, err error) {
	parts := strings.Split(strings.TrimSpace(fqn), ".")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid asset reference %q: expected namespace.name", fqn)
	}
	ns := strings.ToLower(parts[0])
	if err := ValidateNamespace(ns); err != nil {
		return "", "", err
	}
	if err := ValidateName(parts[1]); err != nil {
		return "", "", err
	}
	return ns, parts[1], nil
}

// ValidateGrantInput checks a grant payload.
func ValidateGrantInput(in *GrantInput) error {
	in.SubjectType = strings.ToLower(strings.TrimSpace(in.SubjectType))
	in.Subject = strings.ToLower(strings.TrimSpace(in.Subject))
	in.ScopeType = strings.ToLower(strings.TrimSpace(in.ScopeType))
	in.Scope = strings.TrimSpace(in.Scope)
	in.Permission = strings.ToLower(strings.TrimSpace(in.Permission))
	if in.SubjectType != SubjectUser && in.SubjectType != SubjectRole {
		return fmt.Errorf("invalid subjectType %q: must be user or role", in.SubjectType)
	}
	if in.Subject == "" {
		return fmt.Errorf("subject is required")
	}
	if in.SubjectType == SubjectRole {
		if err := ValidateRole(in.Subject); err != nil {
			return err
		}
	}
	if in.ScopeType != ScopeAsset && in.ScopeType != ScopeNamespace {
		return fmt.Errorf("invalid scopeType %q: must be asset or namespace", in.ScopeType)
	}
	if in.ScopeType == ScopeAsset {
		ns, name, err := ParseFQN(in.Scope)
		if err != nil {
			return err
		}
		in.Scope = ns + "." + strings.ToLower(name)
	} else {
		ns := strings.ToLower(in.Scope)
		if err := ValidateNamespace(ns); err != nil {
			return err
		}
		in.Scope = ns
	}
	return ValidatePermission(in.Permission)
}

// HealthFromChecks derives an asset health state from check summaries.
func HealthFromChecks(total, failing, run int) string {
	if total == 0 {
		return HealthUnknown
	}
	if failing > 0 {
		return HealthFailing
	}
	if run == 0 {
		return HealthPending
	}
	return HealthHealthy
}
