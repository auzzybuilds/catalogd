package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/auzzybuilds/catalogd/internal/catalog"
)

// NamespaceInput creates or updates a namespace.
type NamespaceInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Owner       string `json:"owner"`
	Visibility  string `json:"visibility"`
}

// NamespacePatch is a partial namespace update.
type NamespacePatch struct {
	Description *string `json:"description,omitempty"`
	Owner       *string `json:"owner,omitempty"`
	Visibility  *string `json:"visibility,omitempty"`
}

// CreateNamespace creates a namespace. Editors and admins may create namespaces.
func (s *Store) CreateNamespace(ctx context.Context, actor Actor, access *Access, in NamespaceInput) (*catalog.Namespace, error) {
	if access == nil || (access.Role != catalog.RoleAdmin && access.Role != catalog.RoleEditor) {
		return nil, forbiddenf("only editors and admins can create namespaces")
	}
	in.Name = strings.ToLower(strings.TrimSpace(in.Name))
	if err := catalog.ValidateNamespace(in.Name); err != nil {
		return nil, invalidf("%s", err.Error())
	}
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Description) > 2000 {
		return nil, invalidf("description is too long (max 2000 chars)")
	}
	in.Owner = strings.TrimSpace(in.Owner)
	if in.Owner == "" {
		in.Owner = actor.Username
	}
	if len(in.Owner) > 64 {
		return nil, invalidf("owner is too long (max 64 chars)")
	}
	if in.Visibility == "" {
		in.Visibility = catalog.VisibilityPublic
	}
	in.Visibility = strings.ToLower(in.Visibility)
	if err := catalog.ValidateVisibility(in.Visibility); err != nil {
		return nil, invalidf("%s", err.Error())
	}
	now := s.now().UTC()
	nowS := now.Format(time.RFC3339Nano)
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM namespaces WHERE name = ?`, in.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return conflictf("namespace %q already exists", in.Name)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO namespaces (name, description, owner, visibility, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
			in.Name, in.Description, in.Owner, in.Visibility, nowS, nowS); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "namespace.create", "namespace", in.Name, map[string]any{"owner": in.Owner, "visibility": in.Visibility}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return &catalog.Namespace{Name: in.Name, Description: in.Description, Owner: in.Owner, Visibility: in.Visibility, CreatedAt: now, UpdatedAt: now}, nil
}

// ListNamespaces lists namespaces the access can read, with accessible asset counts.
func (s *Store) ListNamespaces(ctx context.Context, access *Access) ([]catalog.Namespace, error) {
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name, description, owner, visibility, created_at, updated_at FROM namespaces ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	arows, err := s.db.QueryContext(ctx, `SELECT namespace, name, visibility, owner FROM assets`)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var ns, name, vis, owner string
		if err := arows.Scan(&ns, &name, &vis, &owner); err != nil {
			arows.Close()
			return nil, err
		}
		m := nsMetaFor(metas, ns)
		if access.CanReadAsset(ns, m.Visibility, name, vis, owner) {
			counts[strings.ToLower(ns)]++
		}
	}
	arows.Close()
	out := []catalog.Namespace{}
	for rows.Next() {
		var n catalog.Namespace
		var created, updated string
		if err := rows.Scan(&n.Name, &n.Description, &n.Owner, &n.Visibility, &created, &updated); err != nil {
			return nil, err
		}
		m := metas[strings.ToLower(n.Name)]
		if !access.CanReadNamespace(n.Name, m.Visibility, m.Owner) {
			continue
		}
		n.CreatedAt = parseTime(created)
		n.UpdatedAt = parseTime(updated)
		n.AssetCount = counts[strings.ToLower(n.Name)]
		out = append(out, n)
	}
	return out, rows.Err()
}

// GetNamespace returns one namespace if readable.
func (s *Store) GetNamespace(ctx context.Context, access *Access, name string) (*catalog.Namespace, error) {
	var n catalog.Namespace
	var created, updated string
	err := s.db.QueryRowContext(ctx, `SELECT name, description, owner, visibility, created_at, updated_at FROM namespaces WHERE name = ?`, strings.ToLower(name)).
		Scan(&n.Name, &n.Description, &n.Owner, &n.Visibility, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("namespace %q", name)
	}
	if err != nil {
		return nil, err
	}
	if !access.CanReadNamespace(n.Name, n.Visibility, n.Owner) {
		return nil, forbiddenf("you do not have read access to namespace %q", name)
	}
	n.CreatedAt = parseTime(created)
	n.UpdatedAt = parseTime(updated)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM assets WHERE namespace = ?`, n.Name).Scan(&n.AssetCount)
	return &n, nil
}

// UpdateNamespace updates namespace metadata.
func (s *Store) UpdateNamespace(ctx context.Context, actor Actor, access *Access, name string, patch NamespacePatch) (*catalog.Namespace, error) {
	cur, err := s.GetNamespace(ctx, access, name)
	if err != nil {
		return nil, err
	}
	if !access.CanWriteNamespace(cur.Name, cur.Visibility, cur.Owner) {
		return nil, forbiddenf("you do not have write access to namespace %q", name)
	}
	next := *cur
	if patch.Description != nil {
		d := strings.TrimSpace(*patch.Description)
		if len(d) > 2000 {
			return nil, invalidf("description is too long (max 2000 chars)")
		}
		next.Description = d
	}
	needsAdmin := false
	if patch.Visibility != nil {
		v := strings.ToLower(strings.TrimSpace(*patch.Visibility))
		if err := catalog.ValidateVisibility(v); err != nil {
			return nil, invalidf("%s", err.Error())
		}
		if v != next.Visibility {
			next.Visibility = v
			needsAdmin = true
		}
	}
	if patch.Owner != nil {
		o := strings.TrimSpace(*patch.Owner)
		if len(o) > 64 {
			return nil, invalidf("owner is too long (max 64 chars)")
		}
		if o == "" {
			o = actor.Username
		}
		if o != next.Owner {
			next.Owner = o
			needsAdmin = true
		}
	}
	if needsAdmin && !access.CanAdminNamespace(cur.Name, cur.Visibility, cur.Owner) {
		return nil, forbiddenf("changing namespace visibility or owner requires admin access on namespace %q", name)
	}
	now := s.now().UTC()
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE namespaces SET description=?, owner=?, visibility=?, updated_at=? WHERE name=?`,
			next.Description, next.Owner, next.Visibility, now.Format(time.RFC3339Nano), cur.Name); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "namespace.update", "namespace", cur.Name, map[string]any{"owner": next.Owner, "visibility": next.Visibility}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	next.UpdatedAt = now
	return &next, nil
}

// DeleteNamespace removes an empty namespace.
func (s *Store) DeleteNamespace(ctx context.Context, actor Actor, access *Access, name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == catalog.DefaultNamespace {
		return invalidf("the default namespace cannot be deleted")
	}
	cur, err := s.GetNamespace(ctx, access, name)
	if err != nil {
		return err
	}
	if !access.CanAdminNamespace(cur.Name, cur.Visibility, cur.Owner) {
		return forbiddenf("you do not have admin access to namespace %q", name)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM assets WHERE namespace = ?`, cur.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return conflictf("namespace %q still contains %d assets", cur.Name, n)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM grants WHERE scope_type = 'namespace' AND scope = ?`, cur.Name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM namespaces WHERE name = ?`, cur.Name); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "namespace.delete", "namespace", cur.Name, nil, actor.IP)
	})
}
