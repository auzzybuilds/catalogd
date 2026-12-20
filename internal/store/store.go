// Package store implements SQLite persistence for Catalogd: assets, versions,
// lineage, full-text search, RBAC grants, API tokens, quality checks, audit
// logs and statistics.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/verkstaddev/catalogd/internal/catalog"
)

// Sentinel errors mapped to HTTP status codes by the API layer.
var (
	ErrNotFound     = errors.New("not found")
	ErrForbidden    = errors.New("forbidden")
	ErrUnauthorized = errors.New("unauthorized")
	ErrConflict     = errors.New("conflict")
	ErrInvalid      = errors.New("invalid input")
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func notFoundf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotFound, fmt.Sprintf(format, args...))
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

func forbiddenf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrForbidden, fmt.Sprintf(format, args...))
}

// Actor identifies who performs an operation.
type Actor struct {
	Username    string
	Role        string
	TokenID     int64
	TokenPrefix string
	Type        string // user | system
	IP          string
}

// SystemActor is used for background work such as seeding.
func SystemActor(ip string) Actor {
	return Actor{Username: "system", Role: catalog.RoleAdmin, Type: "system", IP: ip}
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
	username TEXT PRIMARY KEY COLLATE NOCASE,
	role TEXT NOT NULL CHECK(role IN ('admin','editor','viewer')),
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS api_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL COLLATE NOCASE REFERENCES users(username) ON DELETE CASCADE ON UPDATE CASCADE,
	name TEXT NOT NULL DEFAULT '',
	prefix TEXT NOT NULL UNIQUE,
	token_hash TEXT NOT NULL UNIQUE,
	created_at TEXT NOT NULL,
	last_used_at TEXT,
	revoked_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_tokens_user ON api_tokens(user_id);

CREATE TABLE IF NOT EXISTS namespaces (
	name TEXT PRIMARY KEY COLLATE NOCASE,
	description TEXT NOT NULL DEFAULT '',
	owner TEXT NOT NULL DEFAULT '',
	visibility TEXT NOT NULL DEFAULT 'public' CHECK(visibility IN ('public','restricted')),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS assets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	namespace TEXT NOT NULL COLLATE NOCASE,
	name TEXT NOT NULL COLLATE NOCASE,
	type TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	owner TEXT NOT NULL DEFAULT '',
	tags TEXT NOT NULL DEFAULT '[]',
	visibility TEXT NOT NULL DEFAULT 'public' CHECK(visibility IN ('public','restricted')),
	definition TEXT NOT NULL DEFAULT '',
	format TEXT NOT NULL DEFAULT '',
	version INTEGER NOT NULL DEFAULT 1,
	created_by TEXT NOT NULL DEFAULT '',
	updated_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(namespace, name)
);
CREATE INDEX IF NOT EXISTS idx_assets_type ON assets(type);
CREATE INDEX IF NOT EXISTS idx_assets_owner ON assets(owner);
CREATE INDEX IF NOT EXISTS idx_assets_updated ON assets(updated_at);

CREATE TABLE IF NOT EXISTS asset_columns (
	asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	name TEXT NOT NULL COLLATE NOCASE,
	type TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	nullable INTEGER NOT NULL DEFAULT 1,
	primary_key INTEGER NOT NULL DEFAULT 0,
	ordinal INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (asset_id, name)
);

CREATE TABLE IF NOT EXISTS asset_versions (
	asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	version INTEGER NOT NULL,
	snapshot TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	PRIMARY KEY (asset_id, version)
);

CREATE TABLE IF NOT EXISTS lineage_edges (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	src_asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	dst_asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	src_column TEXT NOT NULL DEFAULT '',
	dst_column TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'table' CHECK(kind IN ('table','column','reference')),
	transform TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_edges_src ON lineage_edges(src_asset_id);
CREATE INDEX IF NOT EXISTS idx_edges_dst ON lineage_edges(dst_asset_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_edges_uniq ON lineage_edges(src_asset_id, dst_asset_id, src_column, dst_column, kind);

CREATE TABLE IF NOT EXISTS quality_checks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	asset_id INTEGER NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	name TEXT NOT NULL COLLATE NOCASE,
	kind TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	config TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	UNIQUE(asset_id, name)
);

CREATE TABLE IF NOT EXISTS check_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	check_id INTEGER NOT NULL REFERENCES quality_checks(id) ON DELETE CASCADE,
	status TEXT NOT NULL CHECK(status IN ('pass','warn','fail','error')),
	message TEXT NOT NULL DEFAULT '',
	metrics TEXT NOT NULL DEFAULT '{}',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	ran_at TEXT NOT NULL,
	ran_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_check_runs_check ON check_runs(check_id, ran_at);

CREATE TABLE IF NOT EXISTS grants (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	subject_type TEXT NOT NULL CHECK(subject_type IN ('user','role')),
	subject TEXT NOT NULL COLLATE NOCASE,
	scope_type TEXT NOT NULL CHECK(scope_type IN ('asset','namespace')),
	scope TEXT NOT NULL COLLATE NOCASE,
	permission TEXT NOT NULL CHECK(permission IN ('read','write','admin')),
	created_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	UNIQUE(subject_type, subject, scope_type, scope, permission)
);
CREATE INDEX IF NOT EXISTS idx_grants_scope ON grants(scope_type, scope);

CREATE TABLE IF NOT EXISTS audit_log (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	actor TEXT NOT NULL,
	actor_type TEXT NOT NULL DEFAULT 'user',
	action TEXT NOT NULL,
	resource_type TEXT NOT NULL,
	resource_id TEXT NOT NULL,
	details TEXT NOT NULL DEFAULT '{}',
	ip TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_log(ts);
CREATE INDEX IF NOT EXISTS idx_audit_actor ON audit_log(actor);
CREATE INDEX IF NOT EXISTS idx_audit_action ON audit_log(action);

CREATE VIRTUAL TABLE IF NOT EXISTS assets_fts USING fts5(
	name, namespace, description, tags, owner, columns,
	tokenize='unicode61 remove_diacritics 2'
);

CREATE VIEW IF NOT EXISTS asset_health AS
SELECT a.id AS asset_id,
	COALESCE(SUM(CASE WHEN c.enabled = 1 THEN 1 ELSE 0 END), 0) AS enabled_checks,
	COALESCE(SUM(CASE WHEN c.enabled = 1 AND r.status IN ('fail','error') THEN 1 ELSE 0 END), 0) AS failing_checks,
	COALESCE(SUM(CASE WHEN c.enabled = 1 AND r.status IS NOT NULL THEN 1 ELSE 0 END), 0) AS run_checks
FROM assets a
LEFT JOIN quality_checks c ON c.asset_id = a.id
LEFT JOIN check_runs r ON r.id = (
	SELECT r2.id FROM check_runs r2 WHERE r2.check_id = c.id ORDER BY r2.ran_at DESC, r2.id DESC LIMIT 1
)
GROUP BY a.id;
`

// Store is a SQLite-backed catalog store.
type Store struct {
	db   *sql.DB
	path string
	now  func() time.Time

	wmu        sync.Mutex // serializes writes; SQLite allows a single writer
	lastUseMu  sync.Mutex
	lastUseMap map[int64]time.Time
}

// Open opens (and migrates) the SQLite database at path.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, invalidf("database path is required")
	}
	dsn := path
	memory := strings.HasPrefix(path, ":memory:") || strings.Contains(path, "mode=memory")
	if memory {
		dsn = "file:catalogd_mem?mode=memory&cache=shared&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)"
	} else {
		dsn = "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if memory {
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(4)
	}
	s := &Store{db: db, path: path, now: time.Now, lastUseMap: map[int64]time.Time{}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect database: %w", err)
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the underlying handle for tests and maintenance tasks.
func (s *Store) DB() *sql.DB { return s.db }

// Path returns the database path.
func (s *Store) Path() string { return s.path }

// SetClock overrides the time source (tests).
func (s *Store) SetClock(fn func() time.Time) { s.now = fn }

func (s *Store) nowStr() string { return s.now().UTC().Format(time.RFC3339Nano) }

func (s *Store) migrate(ctx context.Context) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	now := s.nowStr()
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO namespaces (name, description, owner, visibility, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
		catalog.DefaultNamespace, "Default namespace", "system", catalog.VisibilityPublic, now, now); err != nil {
		return fmt.Errorf("create default namespace: %w", err)
	}
	return tx.Commit()
}

// tx runs fn inside a write transaction guarded by the write mutex.
func (s *Store) tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Reset deletes all catalog data (used by seed and tests). It keeps the schema.
func (s *Store) Reset(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"audit_log", "grants", "check_runs", "quality_checks", "lineage_edges", "asset_versions", "asset_columns", "assets", "namespaces", "api_tokens", "users"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM assets_fts"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM sqlite_sequence WHERE name IN ('assets','lineage_edges','quality_checks','check_runs','grants','audit_log','api_tokens')"); err != nil {
			return err
		}
		now := s.nowStr()
		_, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO namespaces (name, description, owner, visibility, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
			catalog.DefaultNamespace, "Default namespace", "system", catalog.VisibilityPublic, now, now)
		return err
	})
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func parseTimePtr(s sql.NullString) *time.Time {
	if !s.Valid || s.String == "" {
		return nil
	}
	t := parseTime(s.String)
	return &t
}

func jsonMarshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func jsonUnmarshalMap(raw string) map[string]any {
	out := map[string]any{}
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

// ---------------------------------------------------------------------------
// Tokens
// ---------------------------------------------------------------------------

const tokenPrefix = "cd_"

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// tokenParts splits a cd_<prefix>_<secret> token.
func tokenParts(tok string) (prefix, secret string, ok bool) {
	if !strings.HasPrefix(tok, tokenPrefix) {
		return "", "", false
	}
	rest := tok[len(tokenPrefix):]
	i := strings.Index(rest, "_")
	if i <= 0 || i >= len(rest)-1 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

// generateToken creates a token secret with a lookup prefix.
func generateToken() (prefix, secret, hash string, err error) {
	p, err := randomHex(6)
	if err != nil {
		return "", "", "", err
	}
	s, err := randomSecret()
	if err != nil {
		return "", "", "", err
	}
	full := tokenPrefix + p + "_" + s
	return p, full, hashToken(full), nil
}

// customToken wraps a caller supplied token (e.g. CATALOGD_ADMIN_TOKEN).
func customToken(fixed string) (prefix, secret, hash string) {
	h := hashToken(fixed)
	return "x" + h[:11], fixed, h
}

// Authenticate validates a bearer token and returns the actor plus access.
func (s *Store) Authenticate(ctx context.Context, raw string) (*Actor, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%w: missing API token", ErrUnauthorized)
	}
	var (
		row *sql.Row
	)
	if prefix, _, ok := tokenParts(raw); ok {
		row = s.db.QueryRowContext(ctx, `SELECT t.id, t.user_id, t.token_hash, t.revoked_at, u.role, u.username
			FROM api_tokens t JOIN users u ON u.username = t.user_id WHERE t.prefix = ?`, prefix)
	} else {
		row = s.db.QueryRowContext(ctx, `SELECT t.id, t.user_id, t.token_hash, t.revoked_at, u.role, u.username
			FROM api_tokens t JOIN users u ON u.username = t.user_id WHERE t.token_hash = ?`, hashToken(raw))
	}
	var (
		id                     int64
		userID, hash, username string
		role                   string
		revoked                sql.NullString
	)
	if err := row.Scan(&id, &userID, &hash, &revoked, &role, &username); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: invalid API token", ErrUnauthorized)
		}
		return nil, err
	}
	if revoked.Valid && revoked.String != "" {
		return nil, fmt.Errorf("%w: API token has been revoked", ErrUnauthorized)
	}
	want := hashToken(raw)
	if subtle.ConstantTimeCompare([]byte(hash), []byte(want)) != 1 {
		return nil, fmt.Errorf("%w: invalid API token", ErrUnauthorized)
	}
	s.touchTokenUsed(ctx, id)
	return &Actor{Username: username, Role: role, TokenID: id, TokenPrefix: prefixOf(raw), Type: "user"}, nil
}

func prefixOf(raw string) string {
	if p, _, ok := tokenParts(raw); ok {
		return p
	}
	h := hashToken(raw)
	return "x" + h[:11]
}

// touchTokenUsed updates api_tokens.last_used_at at most once per minute per token.
func (s *Store) touchTokenUsed(ctx context.Context, id int64) {
	now := s.now()
	s.lastUseMu.Lock()
	last, ok := s.lastUseMap[id]
	if ok && now.Sub(last) < time.Minute {
		s.lastUseMu.Unlock()
		return
	}
	s.lastUseMap[id] = now
	s.lastUseMu.Unlock()
	go func() {
		s.wmu.Lock()
		defer s.wmu.Unlock()
		_, _ = s.db.ExecContext(context.Background(), `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, now.UTC().Format(time.RFC3339Nano), id)
	}()
}

// BootstrapAdmin creates the first admin user and token when the database has
// no users. fixedToken, when non-empty, is used as the token secret so
// deployments can supply CATALOGD_ADMIN_TOKEN. If users already exist and
// fixedToken is non-empty, it makes sure that token authenticates as an admin.
func (s *Store) BootstrapAdmin(ctx context.Context, fixedToken string) (token string, created bool, err error) {
	fixedToken = strings.TrimSpace(fixedToken)
	if fixedToken != "" && len(fixedToken) < 16 {
		return "", false, invalidf("admin token must be at least 16 characters")
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
			return err
		}
		now := s.nowStr()
		if n > 0 {
			if fixedToken == "" {
				return nil
			}
			// An explicit admin token must work on an existing database too,
			// for example after seeding or a restart with the same flag.
			prefix, secret, hash := customToken(fixedToken)
			var owner, role string
			var revoked sql.NullString
			err := tx.QueryRowContext(ctx, `SELECT t.user_id, t.revoked_at, u.role FROM api_tokens t JOIN users u ON u.username = t.user_id WHERE t.token_hash = ?`, hash).Scan(&owner, &revoked, &role)
			if err == nil {
				if role == "admin" && (!revoked.Valid || revoked.String == "") {
					return nil
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM api_tokens WHERE token_hash = ?`, hash); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			var adminUser string
			err = tx.QueryRowContext(ctx, `SELECT username FROM users WHERE role = 'admin' ORDER BY CASE WHEN username = 'admin' THEN 0 ELSE 1 END, username LIMIT 1`).Scan(&adminUser)
			if errors.Is(err, sql.ErrNoRows) {
				adminUser = "admin"
				if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, role, created_at) VALUES ('admin', 'admin', ?)`, now); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO api_tokens (user_id, name, prefix, token_hash, created_at) VALUES (?, 'bootstrap', ?, ?, ?)`, adminUser, prefix, hash, now); err != nil {
				return err
			}
			if err := s.auditTx(ctx, tx, Actor{Username: "system", Type: "system"}, "user.bootstrap", "user", adminUser, map[string]any{"role": "admin", "fixedToken": true}, ""); err != nil {
				return err
			}
			token = secret
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, role, created_at) VALUES ('admin', 'admin', ?)`, now); err != nil {
			return err
		}
		var prefix, secret, hash string
		if fixedToken != "" {
			prefix, secret, hash = customToken(fixedToken)
		} else {
			prefix, secret, hash, err = generateToken()
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO api_tokens (user_id, name, prefix, token_hash, created_at) VALUES ('admin', 'bootstrap', ?, ?, ?)`, prefix, hash, now); err != nil {
			return err
		}
		if err := s.auditTx(ctx, tx, Actor{Username: "system", Type: "system"}, "user.bootstrap", "user", "admin", map[string]any{"role": "admin"}, ""); err != nil {
			return err
		}
		token = secret
		created = true
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return token, created, nil
}

// CreateUser creates a user account.
func (s *Store) CreateUser(ctx context.Context, actor Actor, username, role string) (*catalog.User, error) {
	if !isAdmin(actor) {
		return nil, forbiddenf("only admins can create users")
	}
	username = strings.ToLower(strings.TrimSpace(username))
	role = strings.ToLower(strings.TrimSpace(role))
	if err := catalog.ValidateUserName(username); err != nil {
		return nil, invalidf("%s", err.Error())
	}
	if err := catalog.ValidateRole(role); err != nil {
		return nil, invalidf("%s", err.Error())
	}
	now := s.now()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE username = ?`, username).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			return conflictf("user %q already exists", username)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, role, created_at) VALUES (?, ?, ?)`, username, role, now.UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "user.create", "user", username, map[string]any{"role": role}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return &catalog.User{Username: username, Role: role, CreatedAt: now.UTC()}, nil
}

// ListUsers returns all users.
func (s *Store) ListUsers(ctx context.Context) ([]catalog.User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT username, role, created_at FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []catalog.User{}
	for rows.Next() {
		var u catalog.User
		var created string
		if err := rows.Scan(&u.Username, &u.Role, &created); err != nil {
			return nil, err
		}
		u.CreatedAt = parseTime(created)
		out = append(out, u)
	}
	return out, rows.Err()
}

// GetUser returns one user.
func (s *Store) GetUser(ctx context.Context, username string) (*catalog.User, error) {
	var u catalog.User
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT username, role, created_at FROM users WHERE username = ?`, strings.ToLower(username)).Scan(&u.Username, &u.Role, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("user %q", username)
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = parseTime(created)
	return &u, nil
}

// UpdateUserRole changes a user's role.
func (s *Store) UpdateUserRole(ctx context.Context, actor Actor, username, role string) (*catalog.User, error) {
	if !isAdmin(actor) {
		return nil, forbiddenf("only admins can change user roles")
	}
	username = strings.ToLower(strings.TrimSpace(username))
	role = strings.ToLower(strings.TrimSpace(role))
	if err := catalog.ValidateRole(role); err != nil {
		return nil, invalidf("%s", err.Error())
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		u, err := userTx(ctx, tx, username)
		if err != nil {
			return err
		}
		if u.Username == actor.Username && role != catalog.RoleAdmin {
			return invalidf("you cannot remove your own admin role")
		}
		if u.Role == catalog.RoleAdmin && role != catalog.RoleAdmin {
			if err := ensureAnotherAdmin(ctx, tx, u.Username); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET role = ? WHERE username = ?`, role, username); err != nil {
			return err
		}
		u.Role = role
		return s.auditTx(ctx, tx, actor, "user.update", "user", username, map[string]any{"role": role}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return s.GetUser(ctx, username)
}

// DeleteUser removes a user and revokes their tokens.
func (s *Store) DeleteUser(ctx context.Context, actor Actor, username string) error {
	if !isAdmin(actor) {
		return forbiddenf("only admins can delete users")
	}
	username = strings.ToLower(strings.TrimSpace(username))
	return s.tx(ctx, func(tx *sql.Tx) error {
		u, err := userTx(ctx, tx, username)
		if err != nil {
			return err
		}
		if u.Username == actor.Username {
			return invalidf("you cannot delete your own account")
		}
		if u.Role == catalog.RoleAdmin {
			if err := ensureAnotherAdmin(ctx, tx, u.Username); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE username = ?`, username); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM grants WHERE subject_type = 'user' AND subject = ?`, username); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "user.delete", "user", username, nil, actor.IP)
	})
}

func userTx(ctx context.Context, tx *sql.Tx, username string) (*catalog.User, error) {
	var u catalog.User
	var created string
	err := tx.QueryRowContext(ctx, `SELECT username, role, created_at FROM users WHERE username = ?`, username).Scan(&u.Username, &u.Role, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("user %q", username)
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = parseTime(created)
	return &u, nil
}

func ensureAnotherAdmin(ctx context.Context, tx *sql.Tx, except string) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND username <> ?`, except).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return invalidf("cannot remove the last admin user")
	}
	return nil
}

// CreateToken issues a new API token. Admins may issue tokens for any user;
// other users may only issue tokens for themselves.
func (s *Store) CreateToken(ctx context.Context, actor Actor, user, name string) (*catalog.Token, error) {
	user = strings.ToLower(strings.TrimSpace(user))
	if user == "" {
		user = actor.Username
	}
	if user != actor.Username && !isAdmin(actor) {
		return nil, forbiddenf("only admins can create tokens for other users")
	}
	name = strings.TrimSpace(name)
	if len(name) > 80 {
		return nil, invalidf("token name is too long (max 80 chars)")
	}
	if name == "" {
		name = "token"
	}
	prefix, secret, hash, err := generateToken()
	if err != nil {
		return nil, err
	}
	now := s.now()
	var id int64
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := userTx(ctx, tx, user); err != nil {
			return err
		}
		if name == "bootstrap" {
			return invalidf("token name 'bootstrap' is reserved")
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO api_tokens (user_id, name, prefix, token_hash, created_at) VALUES (?, ?, ?, ?, ?)`, user, name, prefix, hash, now.UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return s.auditTx(ctx, tx, actor, "token.create", "token", prefix, map[string]any{"user": user, "name": name}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return &catalog.Token{ID: id, User: user, Name: name, Prefix: prefix, Secret: secret, CreatedAt: now.UTC()}, nil
}

// CreateTokenWithSecret is used by seed to create deterministic demo tokens.
func (s *Store) CreateTokenWithSecret(ctx context.Context, actor Actor, user, name, secret string) (*catalog.Token, error) {
	user = strings.ToLower(strings.TrimSpace(user))
	secret = strings.TrimSpace(secret)
	if len(secret) < 16 {
		return nil, invalidf("token secret must be at least 16 characters")
	}
	prefix, _, hash := customToken(secret)
	now := s.now()
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := userTx(ctx, tx, user); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO api_tokens (user_id, name, prefix, token_hash, created_at) VALUES (?, ?, ?, ?, ?)`, user, name, prefix, hash, now.UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return s.auditTx(ctx, tx, actor, "token.create", "token", prefix, map[string]any{"user": user, "name": name}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return &catalog.Token{ID: id, User: user, Name: name, Prefix: prefix, Secret: secret, CreatedAt: now.UTC()}, nil
}

// ListTokens lists API tokens without secrets. Admins see all tokens; other
// users see only their own.
func (s *Store) ListTokens(ctx context.Context, actor Actor, user string) ([]catalog.Token, error) {
	user = strings.ToLower(strings.TrimSpace(user))
	if !isAdmin(actor) {
		user = actor.Username
	}
	q := `SELECT id, user_id, name, prefix, created_at, last_used_at, revoked_at FROM api_tokens`
	var args []any
	if user != "" {
		q += ` WHERE user_id = ?`
		args = append(args, user)
	}
	q += ` ORDER BY id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []catalog.Token{}
	for rows.Next() {
		var t catalog.Token
		var created string
		var lastUsed, revoked sql.NullString
		if err := rows.Scan(&t.ID, &t.User, &t.Name, &t.Prefix, &created, &lastUsed, &revoked); err != nil {
			return nil, err
		}
		t.CreatedAt = parseTime(created)
		t.LastUsedAt = parseTimePtr(lastUsed)
		t.RevokedAt = parseTimePtr(revoked)
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes a token. Non-admins may only revoke their own tokens.
func (s *Store) RevokeToken(ctx context.Context, actor Actor, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var owner, prefix string
		var revoked sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT user_id, prefix, revoked_at FROM api_tokens WHERE id = ?`, id).Scan(&owner, &prefix, &revoked)
		if errors.Is(err, sql.ErrNoRows) {
			return notFoundf("token %d", id)
		}
		if err != nil {
			return err
		}
		if !isAdmin(actor) && !strings.EqualFold(owner, actor.Username) {
			return forbiddenf("you can only revoke your own tokens")
		}
		if revoked.Valid && revoked.String != "" {
			return nil
		}
		if actor.TokenID == id {
			return invalidf("you cannot revoke the token you are currently using")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ? WHERE id = ?`, s.nowStr(), id); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "token.revoke", "token", prefix, map[string]any{"user": owner}, actor.IP)
	})
}
