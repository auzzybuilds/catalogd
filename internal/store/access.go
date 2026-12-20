package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/verkstaddev/catalogd/internal/catalog"
)

func isAdmin(a Actor) bool { return a.Role == catalog.RoleAdmin }

// Access holds an actor and their resolved grants. All permission checks go
// through this type so API handlers and the store agree on one policy.
type Access struct {
	User   string
	Role   string
	Grants []catalog.Grant
}

// AccessFor loads the grants that apply to actor (user grants plus grants for
// the actor's role).
func (s *Store) AccessFor(ctx context.Context, actor Actor) (*Access, error) {
	a := &Access{User: strings.ToLower(actor.Username), Role: actor.Role}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, subject_type, subject, scope_type, scope, permission, created_by, created_at
		 FROM grants
		 WHERE (subject_type = 'user' AND subject = ?) OR (subject_type = 'role' AND subject = ?)
		 ORDER BY id`, a.User, strings.ToLower(actor.Role))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var g catalog.Grant
		var created string
		if err := rows.Scan(&g.ID, &g.SubjectType, &g.Subject, &g.ScopeType, &g.Scope, &g.Permission, &g.CreatedBy, &created); err != nil {
			return nil, err
		}
		g.CreatedAt = parseTime(created)
		a.Grants = append(a.Grants, g)
	}
	return a, rows.Err()
}

// IsAdmin reports whether the actor has the global admin role.
func (a *Access) IsAdmin() bool { return a != nil && a.Role == catalog.RoleAdmin }

func permRank(p string) int {
	switch p {
	case catalog.PermRead:
		return 1
	case catalog.PermWrite:
		return 2
	case catalog.PermAdmin:
		return 3
	}
	return 0
}

// hasGrant reports whether the actor holds at least need on the given scope.
func (a *Access) hasGrant(need, scopeType, scope string) bool {
	if a == nil {
		return false
	}
	want := permRank(need)
	scope = strings.ToLower(scope)
	for _, g := range a.Grants {
		if g.ScopeType != scopeType || !strings.EqualFold(g.Scope, scope) {
			continue
		}
		if permRank(g.Permission) >= want {
			return true
		}
	}
	return false
}

// IsRestricted reports whether an asset is effectively restricted, taking the
// namespace visibility into account.
func IsRestricted(nsVisibility, assetVisibility string) bool {
	return nsVisibility == catalog.VisibilityRestricted || assetVisibility == catalog.VisibilityRestricted
}

func assetScope(ns, name string) string { return strings.ToLower(ns) + "." + strings.ToLower(name) }

func sameUser(a, b string) bool { return a != "" && strings.EqualFold(a, b) }

// CanReadAsset reports whether the actor may read an asset.
func (a *Access) CanReadAsset(ns, nsVis, name, vis, owner string) bool {
	if a.IsAdmin() {
		return true
	}
	if sameUser(a.User, owner) {
		return true
	}
	if !IsRestricted(nsVis, vis) {
		return true
	}
	return a.hasGrant(catalog.PermRead, catalog.ScopeAsset, assetScope(ns, name)) ||
		a.hasGrant(catalog.PermRead, catalog.ScopeNamespace, ns)
}

// CanWriteAsset reports whether the actor may edit an asset, its checks and run
// lineage into it.
func (a *Access) CanWriteAsset(ns, nsVis, name, vis, owner string) bool {
	if a.IsAdmin() {
		return true
	}
	if sameUser(a.User, owner) {
		return true
	}
	if a.hasGrant(catalog.PermWrite, catalog.ScopeAsset, assetScope(ns, name)) ||
		a.hasGrant(catalog.PermWrite, catalog.ScopeNamespace, ns) {
		return true
	}
	return a.Role == catalog.RoleEditor && !IsRestricted(nsVis, vis)
}

// CanAdminAsset reports whether the actor may delete an asset or manage it.
func (a *Access) CanAdminAsset(ns, nsVis, name, vis, owner string) bool {
	if a.IsAdmin() {
		return true
	}
	if sameUser(a.User, owner) {
		return true
	}
	return a.hasGrant(catalog.PermAdmin, catalog.ScopeAsset, assetScope(ns, name)) ||
		a.hasGrant(catalog.PermAdmin, catalog.ScopeNamespace, ns)
}

// CanReadNamespace reports whether the actor may see a namespace.
func (a *Access) CanReadNamespace(ns, vis, owner string) bool {
	if a.IsAdmin() {
		return true
	}
	if sameUser(a.User, owner) {
		return true
	}
	if vis != catalog.VisibilityRestricted {
		return true
	}
	return a.hasGrant(catalog.PermRead, catalog.ScopeNamespace, ns)
}

// CanWriteNamespace reports whether the actor may edit a namespace or create
// assets inside it.
func (a *Access) CanWriteNamespace(ns, vis, owner string) bool {
	if a.IsAdmin() {
		return true
	}
	if sameUser(a.User, owner) {
		return true
	}
	if a.hasGrant(catalog.PermWrite, catalog.ScopeNamespace, ns) {
		return true
	}
	return a.Role == catalog.RoleEditor && vis != catalog.VisibilityRestricted
}

// CanAdminNamespace reports whether the actor may delete a namespace.
func (a *Access) CanAdminNamespace(ns, vis, owner string) bool {
	if a.IsAdmin() {
		return true
	}
	if sameUser(a.User, owner) {
		return true
	}
	return a.hasGrant(catalog.PermAdmin, catalog.ScopeNamespace, ns)
}

// CanCreateAsset reports whether the actor may create assets at all.
func (a *Access) CanCreateAsset(ns, nsVis, nsOwner string) bool {
	if a.IsAdmin() {
		return true
	}
	if a.Role == catalog.RoleEditor && nsVis != catalog.VisibilityRestricted {
		return true
	}
	return a.CanWriteNamespace(ns, nsVis, nsOwner)
}

// CanReadAudit reports whether the actor may read the audit log.
func (a *Access) CanReadAudit() bool {
	return a != nil && (a.Role == catalog.RoleAdmin || a.Role == catalog.RoleEditor)
}

type nsMeta struct {
	Visibility string
	Owner      string
	Exists     bool
}

func (s *Store) namespaceMetas(ctx context.Context) (map[string]nsMeta, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, visibility, owner FROM namespaces`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]nsMeta{}
	for rows.Next() {
		var name string
		var m nsMeta
		if err := rows.Scan(&name, &m.Visibility, &m.Owner); err != nil {
			return nil, err
		}
		m.Exists = true
		out[strings.ToLower(name)] = m
	}
	return out, rows.Err()
}

func nsMetaFor(metas map[string]nsMeta, ns string) nsMeta {
	if m, ok := metas[strings.ToLower(ns)]; ok {
		return m
	}
	return nsMeta{Visibility: catalog.VisibilityPublic, Owner: "", Exists: false}
}

// defaultVisibility returns the visibility a new asset gets. An explicit
// choice by the caller wins; otherwise assets created in a restricted
// namespace inherit restricted visibility so they stay protected even if the
// namespace is later made public.
func defaultVisibility(m nsMeta, requested string, explicit bool) string {
	if !explicit && m.Exists && m.Visibility == catalog.VisibilityRestricted {
		return catalog.VisibilityRestricted
	}
	return requested
}

// authorizeCreate enforces the single creation policy used by CreateAsset,
// SQL lineage auto-registration and the importer: the actor must be allowed to
// create in the namespace, and a restricted asset additionally needs admin
// access or an explicit write grant on that namespace.
func (a *Access) authorizeCreate(ns string, m nsMeta, visibility string) error {
	if !a.CanCreateAsset(ns, m.Visibility, m.Owner) {
		return forbiddenf("you do not have permission to create assets in namespace %q", ns)
	}
	if visibility == catalog.VisibilityRestricted && !a.IsAdmin() &&
		!a.hasGrant(catalog.PermWrite, catalog.ScopeNamespace, ns) {
		return forbiddenf("creating a restricted asset requires admin access or a write grant on namespace %q", ns)
	}
	return nil
}

// authorizeVisibilityChange enforces the visibility policy for an existing
// asset. No change is always allowed. A change requires admin access on the
// asset (or ownership). Making a restricted asset public again requires the
// global admin role, and is refused while the namespace itself is restricted.
func (a *Access) authorizeVisibilityChange(ns string, m nsMeta, name, currentVis, owner, nextVis string) error {
	if nextVis == currentVis {
		return nil
	}
	if m.Exists && m.Visibility == catalog.VisibilityRestricted && nextVis == catalog.VisibilityPublic {
		return invalidf("cannot make %s.%s public while namespace %q is restricted", ns, name, ns)
	}
	if !a.CanAdminAsset(ns, m.Visibility, name, currentVis, owner) {
		return forbiddenf("changing the visibility of %s.%s requires admin access on the asset", ns, name)
	}
	if currentVis == catalog.VisibilityRestricted && !a.IsAdmin() {
		return forbiddenf("only an admin can make a restricted asset public")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Grants API
// ---------------------------------------------------------------------------

// CreateGrant adds a fine-grained grant. Only admins may manage grants.
func (s *Store) CreateGrant(ctx context.Context, actor Actor, in catalog.GrantInput) (*catalog.Grant, error) {
	if !isAdmin(actor) {
		return nil, forbiddenf("only admins can manage grants")
	}
	if err := catalog.ValidateGrantInput(&in); err != nil {
		return nil, invalidf("%s", err.Error())
	}
	now := s.now()
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if in.SubjectType == catalog.SubjectUser {
			if _, err := userTx(ctx, tx, in.Subject); err != nil {
				return err
			}
		}
		var n int
		if in.ScopeType == catalog.ScopeAsset {
			ns, name, _ := catalog.ParseFQN(in.Scope)
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM assets WHERE namespace = ? AND name = ?`, ns, name).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return notFoundf("asset %q", in.Scope)
			}
			var canonical string
			if err := tx.QueryRowContext(ctx, `SELECT namespace || '.' || name FROM assets WHERE namespace = ? AND name = ?`, ns, name).Scan(&canonical); err == nil {
				in.Scope = strings.ToLower(canonical)
			}
		} else {
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM namespaces WHERE name = ?`, in.Scope).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return notFoundf("namespace %q", in.Scope)
			}
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO grants (subject_type, subject, scope_type, scope, permission, created_by, created_at) VALUES (?,?,?,?,?,?,?)`,
			in.SubjectType, in.Subject, in.ScopeType, in.Scope, in.Permission, actor.Username, now.UTC().Format(time.RFC3339Nano))
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return conflictf("grant already exists")
			}
			return err
		}
		id, _ = res.LastInsertId()
		return s.auditTx(ctx, tx, actor, "grant.create", "grant", in.SubjectType+":"+in.Subject, map[string]any{
			"subjectType": in.SubjectType, "subject": in.Subject, "scopeType": in.ScopeType, "scope": in.Scope, "permission": in.Permission, "grantId": id,
		}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return &catalog.Grant{ID: id, SubjectType: in.SubjectType, Subject: in.Subject, ScopeType: in.ScopeType, Scope: in.Scope, Permission: in.Permission, CreatedBy: actor.Username, CreatedAt: now.UTC()}, nil
}

// ListGrants lists grants. Admins see everything; other users see grants that
// target them, their role or the assets they own.
// ListGrants returns every grant. Only admins may see the full grant table;
// other users see their own grants through /api/v1/me instead.
func (s *Store) ListGrants(ctx context.Context, actor Actor, access *Access) ([]catalog.Grant, error) {
	if !access.IsAdmin() {
		return nil, forbiddenf("listing all grants requires the admin role")
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, subject_type, subject, scope_type, scope, permission, created_by, created_at FROM grants ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []catalog.Grant{}
	for rows.Next() {
		var g catalog.Grant
		var created string
		if err := rows.Scan(&g.ID, &g.SubjectType, &g.Subject, &g.ScopeType, &g.Scope, &g.Permission, &g.CreatedBy, &created); err != nil {
			return nil, err
		}
		g.CreatedAt = parseTime(created)
		out = append(out, g)
	}
	return out, rows.Err()
}

// DeleteGrant removes a grant by id.
func (s *Store) DeleteGrant(ctx context.Context, actor Actor, id int64) error {
	if !isAdmin(actor) {
		return forbiddenf("only admins can manage grants")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var g catalog.Grant
		err := tx.QueryRowContext(ctx, `SELECT id, subject_type, subject, scope_type, scope, permission FROM grants WHERE id = ?`, id).
			Scan(&g.ID, &g.SubjectType, &g.Subject, &g.ScopeType, &g.Scope, &g.Permission)
		if errors.Is(err, sql.ErrNoRows) {
			return notFoundf("grant %d", id)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM grants WHERE id = ?`, id); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "grant.delete", "grant", g.SubjectType+":"+g.Subject, map[string]any{
			"grantId": id, "subjectType": g.SubjectType, "subject": g.Subject, "scopeType": g.ScopeType, "scope": g.Scope, "permission": g.Permission,
		}, actor.IP)
	})
}
