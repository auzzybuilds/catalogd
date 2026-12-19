package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError is returned for non-2xx responses.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("catalogd API error (%d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("catalogd API error (%d %s): %s", e.StatusCode, e.Code, e.Message)
}

// Client talks to a Catalogd server.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// New returns a client for baseURL authenticated with token. An empty token is
// allowed for public endpoints (health, meta).
func New(baseURL, token string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		Token:      token,
		HTTPClient: &http.Client{Timeout: 120 * time.Second},
	}
}

// do sends a request and decodes the JSON response into out (if non-nil).
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	if c.BaseURL == "" {
		return fmt.Errorf("catalogd server URL is empty: pass --url or set CATALOGD_URL")
	}
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rdr io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case []byte:
		rdr = bytes.NewReader(b)
		contentType = "application/octet-stream"
	case io.Reader:
		rdr = b
		contentType = "application/octet-stream"
	default:
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		rdr = bytes.NewReader(buf)
		contentType = "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "catalogd-go-client")
	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("request %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		var eb struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &eb) == nil && eb.Error.Message != "" {
			apiErr.Code = eb.Error.Code
			apiErr.Message = eb.Error.Message
		} else {
			apiErr.Message = strings.TrimSpace(string(raw))
			if apiErr.Message == "" {
				apiErr.Message = http.StatusText(resp.StatusCode)
			}
		}
		return apiErr
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// Health checks the server health endpoint.
func (c *Client) Health(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/healthz", nil, nil, &out)
	return out, err
}

// Me returns the authenticated user and permissions.
func (c *Client) Me(ctx context.Context) (*Me, error) {
	var out Me
	if err := c.do(ctx, http.MethodGet, "/api/v1/me", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Stats returns catalog statistics.
func (c *Client) Stats(ctx context.Context) (*Statistics, error) {
	var out Statistics
	if err := c.do(ctx, http.MethodGet, "/api/v1/stats", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AssetListFilter filters ListAssets.
type AssetListFilter struct {
	Namespace string
	Type      string
	Owner     string
	Tag       string
	Health    string
	Sort      string
	Limit     int
	Offset    int
}

func (f AssetListFilter) values() url.Values {
	v := url.Values{}
	if f.Namespace != "" {
		v.Set("namespace", f.Namespace)
	}
	if f.Type != "" {
		v.Set("type", f.Type)
	}
	if f.Owner != "" {
		v.Set("owner", f.Owner)
	}
	if f.Tag != "" {
		v.Set("tag", f.Tag)
	}
	if f.Health != "" {
		v.Set("health", f.Health)
	}
	if f.Sort != "" {
		v.Set("sort", f.Sort)
	}
	if f.Limit > 0 {
		v.Set("limit", strconv.Itoa(f.Limit))
	}
	if f.Offset > 0 {
		v.Set("offset", strconv.Itoa(f.Offset))
	}
	return v
}

// ListAssets lists assets.
func (c *Client) ListAssets(ctx context.Context, f AssetListFilter) (*List[Asset], error) {
	var out List[Asset]
	if err := c.do(ctx, http.MethodGet, "/api/v1/assets", f.values(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateAsset creates an asset.
func (c *Client) CreateAsset(ctx context.Context, in AssetInput) (*Asset, error) {
	var out Asset
	if err := c.do(ctx, http.MethodPost, "/api/v1/assets", nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetAsset returns an asset by namespace and name.
func (c *Client) GetAsset(ctx context.Context, namespace, name string) (*Asset, error) {
	var out Asset
	if err := c.do(ctx, http.MethodGet, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateAsset applies a partial update.
func (c *Client) UpdateAsset(ctx context.Context, namespace, name string, patch AssetPatch) (*Asset, error) {
	var out Asset
	if err := c.do(ctx, http.MethodPatch, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name), nil, patch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAsset deletes an asset.
func (c *Client) DeleteAsset(ctx context.Context, namespace, name string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name), nil, nil, nil)
}

// ListVersions returns the version history of an asset.
func (c *Client) ListVersions(ctx context.Context, namespace, name string) ([]AssetVersion, error) {
	var out ItemsList[AssetVersion]
	if err := c.do(ctx, http.MethodGet, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name)+"/versions", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// GetVersion returns one version snapshot.
func (c *Client) GetVersion(ctx context.Context, namespace, name string, version int) (*AssetVersion, error) {
	var out AssetVersion
	if err := c.do(ctx, http.MethodGet, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name)+"/versions/"+strconv.Itoa(version), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LineageOptions controls GetLineage.
type LineageOptions struct {
	Direction string // both | upstream | downstream
	Depth     int
	Columns   bool
}

// GetLineage returns the lineage graph around an asset.
func (c *Client) GetLineage(ctx context.Context, namespace, name string, opts LineageOptions) (*LineageGraph, error) {
	v := url.Values{}
	if opts.Direction != "" {
		v.Set("direction", opts.Direction)
	}
	if opts.Depth > 0 {
		v.Set("depth", strconv.Itoa(opts.Depth))
	}
	if opts.Columns {
		v.Set("columns", "true")
	}
	var out LineageGraph
	if err := c.do(ctx, http.MethodGet, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name)+"/lineage", v, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LineageSQL parses SQL and stores lineage for its target(s). A bare SELECT
// without target is a preview. When preview is true, use LineagePreview instead
// to receive the column mappings.
func (c *Client) LineageSQL(ctx context.Context, sqlText, target string) (*LineageResult, error) {
	var out LineageResult
	body := map[string]string{"sql": sqlText, "target": target}
	if err := c.do(ctx, http.MethodPost, "/api/v1/lineage/sql", nil, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchOptions filters Search.
type SearchOptions struct {
	Q         string
	Types     []string
	Namespace string
	Owner     string
	Tags      []string
	Health    string
	Limit     int
	Offset    int
}

// Search runs full-text search.
func (c *Client) Search(ctx context.Context, opts SearchOptions) (*SearchResult, error) {
	v := url.Values{}
	if opts.Q != "" {
		v.Set("q", opts.Q)
	}
	for _, t := range opts.Types {
		v.Add("type", t)
	}
	if opts.Namespace != "" {
		v.Set("namespace", opts.Namespace)
	}
	if opts.Owner != "" {
		v.Set("owner", opts.Owner)
	}
	for _, t := range opts.Tags {
		v.Add("tag", t)
	}
	if opts.Health != "" {
		v.Set("health", opts.Health)
	}
	if opts.Limit > 0 {
		v.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Offset > 0 {
		v.Set("offset", strconv.Itoa(opts.Offset))
	}
	var out SearchResult
	if err := c.do(ctx, http.MethodGet, "/api/v1/search", v, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListChecks lists quality checks of an asset.
func (c *Client) ListChecks(ctx context.Context, namespace, name string) ([]QualityCheck, error) {
	var out ItemsList[QualityCheck]
	if err := c.do(ctx, http.MethodGet, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name)+"/checks", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// CreateCheck attaches a quality check to an asset.
func (c *Client) CreateCheck(ctx context.Context, namespace, name string, in CheckInput) (*QualityCheck, error) {
	var out QualityCheck
	if err := c.do(ctx, http.MethodPost, "/api/v1/assets/"+url.PathEscape(namespace)+"/"+url.PathEscape(name)+"/checks", nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RecordCheckRun records a check execution.
func (c *Client) RecordCheckRun(ctx context.Context, namespace, name string, checkID int64, in CheckRunInput) (*CheckRun, error) {
	var out CheckRun
	path := fmt.Sprintf("/api/v1/assets/%s/%s/checks/%d/runs", url.PathEscape(namespace), url.PathEscape(name), checkID)
	if err := c.do(ctx, http.MethodPost, path, nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListFailingChecks returns failing checks visible to the caller.
func (c *Client) ListFailingChecks(ctx context.Context, limit int) ([]FailingCheck, error) {
	v := url.Values{}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	var out ItemsList[FailingCheck]
	if err := c.do(ctx, http.MethodGet, "/api/v1/checks/failing", v, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// ListNamespaces lists namespaces.
func (c *Client) ListNamespaces(ctx context.Context) ([]Namespace, error) {
	var out ItemsList[Namespace]
	if err := c.do(ctx, http.MethodGet, "/api/v1/namespaces", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// CreateNamespace creates a namespace.
func (c *Client) CreateNamespace(ctx context.Context, in map[string]any) (*Namespace, error) {
	var out Namespace
	if err := c.do(ctx, http.MethodPost, "/api/v1/namespaces", nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListGrants lists grants visible to the caller.
func (c *Client) ListGrants(ctx context.Context) ([]Grant, error) {
	var out ItemsList[Grant]
	if err := c.do(ctx, http.MethodGet, "/api/v1/grants", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// CreateGrant adds a grant.
func (c *Client) CreateGrant(ctx context.Context, in GrantInput) (*Grant, error) {
	var out Grant
	if err := c.do(ctx, http.MethodPost, "/api/v1/grants", nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteGrant removes a grant.
func (c *Client) DeleteGrant(ctx context.Context, id int64) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/grants/"+strconv.FormatInt(id, 10), nil, nil, nil)
}

// ListUsers lists users (admin only).
func (c *Client) ListUsers(ctx context.Context) ([]User, error) {
	var out ItemsList[User]
	if err := c.do(ctx, http.MethodGet, "/api/v1/users", nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// CreateUser creates a user.
func (c *Client) CreateUser(ctx context.Context, username, role string) (*User, error) {
	var out User
	if err := c.do(ctx, http.MethodPost, "/api/v1/users", nil, map[string]string{"username": username, "role": role}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteUser deletes a user.
func (c *Client) DeleteUser(ctx context.Context, username string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/users/"+url.PathEscape(username), nil, nil, nil)
}

// ListTokens lists tokens visible to the caller.
func (c *Client) ListTokens(ctx context.Context, user string) ([]Token, error) {
	v := url.Values{}
	if user != "" {
		v.Set("user", user)
	}
	var out ItemsList[Token]
	if err := c.do(ctx, http.MethodGet, "/api/v1/tokens", v, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// CreateToken issues a token. The secret is returned only once.
func (c *Client) CreateToken(ctx context.Context, user, name string) (*Token, error) {
	var out Token
	if err := c.do(ctx, http.MethodPost, "/api/v1/tokens", nil, map[string]string{"user": user, "name": name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeToken revokes a token.
func (c *Client) RevokeToken(ctx context.Context, id int64) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/tokens/"+strconv.FormatInt(id, 10), nil, nil, nil)
}

// AuditOptions filters ListAudit.
type AuditOptions struct {
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	Limit        int
	Offset       int
}

// ListAudit lists audit entries, newest first.
func (c *Client) ListAudit(ctx context.Context, opts AuditOptions) (*List[AuditEntry], error) {
	v := url.Values{}
	if opts.Actor != "" {
		v.Set("actor", opts.Actor)
	}
	if opts.Action != "" {
		v.Set("action", opts.Action)
	}
	if opts.ResourceType != "" {
		v.Set("resourceType", opts.ResourceType)
	}
	if opts.ResourceID != "" {
		v.Set("resourceId", opts.ResourceID)
	}
	if opts.Limit > 0 {
		v.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Offset > 0 {
		v.Set("offset", strconv.Itoa(opts.Offset))
	}
	var out List[AuditEntry]
	if err := c.do(ctx, http.MethodGet, "/api/v1/audit", v, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ImportPostgres asks the server to scan a PostgreSQL database and register its tables.
func (c *Client) ImportPostgres(ctx context.Context, req ImportRequest) (*ImportResult, error) {
	if req.Driver == "" {
		req.Driver = "postgres"
	}
	var out ImportResult
	if err := c.do(ctx, http.MethodPost, "/api/v1/import", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ImportSQLite uploads a SQLite database file and registers its tables.
func (c *Client) ImportSQLite(ctx context.Context, dbFile io.Reader, namespace, owner string, dryRun bool) (*ImportResult, error) {
	v := url.Values{}
	if namespace != "" {
		v.Set("namespace", namespace)
	}
	if owner != "" {
		v.Set("owner", owner)
	}
	if dryRun {
		v.Set("dryRun", "true")
	}
	var out ImportResult
	if err := c.do(ctx, http.MethodPost, "/api/v1/import/sqlite", v, dbFile, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
