package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/lineage"
)

const assetSelect = `
SELECT a.id, a.namespace, a.name, a.type, a.description, a.owner, a.tags, a.visibility,
       a.definition, a.format, a.version, a.created_by, a.updated_by, a.created_at, a.updated_at,
       COALESCE(h.enabled_checks, 0), COALESCE(h.failing_checks, 0), COALESCE(h.run_checks, 0)
FROM assets a LEFT JOIN asset_health h ON h.asset_id = a.id`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanAssetRow(sc rowScanner) (*catalog.Asset, error) {
	var (
		a                                    catalog.Asset
		tagsJSON, typ, createdStr, updatedAt string
		enabled, failing, run                int
	)
	if err := sc.Scan(&a.ID, &a.Namespace, &a.Name, &typ, &a.Description, &a.Owner, &tagsJSON, &a.Visibility,
		&a.Definition, &a.Format, &a.Version, &a.CreatedBy, &a.UpdatedBy, &createdStr, &updatedAt,
		&enabled, &failing, &run); err != nil {
		return nil, err
	}
	a.Type = catalog.AssetType(typ)
	a.FullName = a.Namespace + "." + a.Name
	a.Tags = []string{}
	_ = json.Unmarshal([]byte(tagsJSON), &a.Tags)
	if a.Tags == nil {
		a.Tags = []string{}
	}
	a.Columns = []catalog.Column{}
	a.CreatedAt = parseTime(createdStr)
	a.UpdatedAt = parseTime(updatedAt)
	a.Health = catalog.HealthFromChecks(enabled, failing, run)
	return &a, nil
}

// loadColumns attaches columns to assets in one query.
func (s *Store) loadColumns(ctx context.Context, assets []*catalog.Asset) error {
	if len(assets) == 0 {
		return nil
	}
	byID := make(map[int64]*catalog.Asset, len(assets))
	ids := make([]any, 0, len(assets))
	for _, a := range assets {
		byID[a.ID] = a
		ids = append(ids, a.ID)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT asset_id, name, type, description, nullable, primary_key, ordinal FROM asset_columns WHERE asset_id IN (`+placeholders(len(ids))+`) ORDER BY asset_id, ordinal, name`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var assetID int64
		var c catalog.Column
		var nullable, pk int
		if err := rows.Scan(&assetID, &c.Name, &c.Type, &c.Description, &nullable, &pk, &c.Ordinal); err != nil {
			return err
		}
		c.Nullable = nullable != 0
		c.PrimaryKey = pk != 0
		if a, ok := byID[assetID]; ok {
			a.Columns = append(a.Columns, c)
		}
	}
	return rows.Err()
}

func (s *Store) loadColumnsFor(ctx context.Context, a *catalog.Asset) error {
	return s.loadColumns(ctx, []*catalog.Asset{a})
}

// GetAssetRaw fetches an asset by fully qualified name without access checks.
func (s *Store) GetAssetRaw(ctx context.Context, ns, name string) (*catalog.Asset, error) {
	row := s.db.QueryRowContext(ctx, assetSelect+` WHERE a.namespace = ? AND a.name = ?`, ns, name)
	a, err := scanAssetRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("asset %s.%s", ns, name)
	}
	if err != nil {
		return nil, err
	}
	if err := s.loadColumnsFor(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

// GetAsset returns an asset if the actor may read it.
func (s *Store) GetAsset(ctx context.Context, actor Actor, access *Access, ns, name string) (*catalog.Asset, error) {
	a, err := s.GetAssetRaw(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	m := nsMetaFor(metas, a.Namespace)
	if !access.CanReadAsset(a.Namespace, m.Visibility, a.Name, a.Visibility, a.Owner) {
		return nil, forbiddenf("you do not have read access to %s", a.FQN())
	}
	return a, nil
}

func ensureNamespaceTx(ctx context.Context, tx *sql.Tx, ns, owner, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO namespaces (name, description, owner, visibility, created_at, updated_at) VALUES (?, '', ?, 'public', ?, ?)`, strings.ToLower(ns), owner, now, now)
	return err
}

func insertColumnsTx(ctx context.Context, tx *sql.Tx, assetID int64, cols []catalog.Column) error {
	for i, c := range cols {
		nullable, pk := 0, 0
		if c.Nullable {
			nullable = 1
		}
		if c.PrimaryKey {
			pk = 1
		}
		ord := c.Ordinal
		if ord == 0 {
			ord = i + 1
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO asset_columns (asset_id, name, type, description, nullable, primary_key, ordinal) VALUES (?,?,?,?,?,?,?)`,
			assetID, c.Name, c.Type, c.Description, nullable, pk, ord); err != nil {
			return err
		}
	}
	return nil
}

func searchColumnsText(cols []catalog.Column) string {
	var sb strings.Builder
	for _, c := range cols {
		sb.WriteString(c.Name)
		sb.WriteByte(' ')
		sb.WriteString(c.Type)
		sb.WriteByte(' ')
		if c.Description != "" {
			sb.WriteString(c.Description)
			sb.WriteByte(' ')
		}
	}
	return strings.TrimSpace(sb.String())
}

func ftsDeleteTx(ctx context.Context, tx *sql.Tx, assetID int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM assets_fts WHERE rowid = ?`, assetID)
	return err
}

func ftsInsertTx(ctx context.Context, tx *sql.Tx, a *catalog.Asset) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO assets_fts (rowid, name, namespace, description, tags, owner, columns) VALUES (?,?,?,?,?,?,?)`,
		a.ID, a.Name, a.Namespace, a.Description, strings.Join(a.Tags, " "), a.Owner, searchColumnsText(a.Columns))
	return err
}

func snapshotAsset(a *catalog.Asset, version int, at time.Time) string {
	cp := *a
	cp.Version = version
	cp.UpdatedAt = at
	cp.Health = ""
	b, _ := json.Marshal(cp)
	return string(b)
}

// createAssetTx inserts an asset, its columns, first version, search document
// and audit entry inside tx. Access checks must be done by the caller.
func (s *Store) createAssetTx(ctx context.Context, tx *sql.Tx, actor Actor, in catalog.AssetInput, auditDetails map[string]any) (*catalog.Asset, error) {
	now := s.now().UTC()
	nowS := now.Format(time.RFC3339Nano)
	owner := in.Owner
	if owner == "" {
		owner = actor.Username
	}
	if err := ensureNamespaceTx(ctx, tx, in.Namespace, actor.Username, nowS); err != nil {
		return nil, err
	}
	tagsJSON, _ := json.Marshal(in.Tags)
	res, err := tx.ExecContext(ctx,
		`INSERT INTO assets (namespace, name, type, description, owner, tags, visibility, definition, format, version, created_by, updated_by, created_at, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,1,?,?,?,?)`,
		strings.ToLower(in.Namespace), in.Name, string(in.Type), in.Description, owner, string(tagsJSON), in.Visibility, in.Definition, in.Format, actor.Username, actor.Username, nowS, nowS)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, conflictf("asset %s.%s already exists", strings.ToLower(in.Namespace), in.Name)
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	a := &catalog.Asset{
		ID: id, Namespace: strings.ToLower(in.Namespace), Name: in.Name, FullName: strings.ToLower(in.Namespace) + "." + in.Name,
		Type: in.Type, Description: in.Description, Owner: owner, Tags: in.Tags, Visibility: in.Visibility,
		Definition: in.Definition, Format: in.Format, Columns: in.Columns, Version: 1,
		CreatedBy: actor.Username, UpdatedBy: actor.Username, CreatedAt: now, UpdatedAt: now,
	}
	if err := insertColumnsTx(ctx, tx, id, a.Columns); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO asset_versions (asset_id, version, snapshot, message, created_by, created_at) VALUES (?,?,?,?,?,?)`,
		id, 1, snapshotAsset(a, 1, now), in.Message, actor.Username, nowS); err != nil {
		return nil, err
	}
	if err := ftsInsertTx(ctx, tx, a); err != nil {
		return nil, err
	}
	details := map[string]any{"namespace": a.Namespace, "name": a.Name, "type": string(a.Type), "owner": owner, "visibility": a.Visibility, "columns": len(a.Columns), "tags": a.Tags}
	for k, v := range auditDetails {
		details[k] = v
	}
	if err := s.auditTx(ctx, tx, actor, "asset.create", "asset", a.FQN(), details, actor.IP); err != nil {
		return nil, err
	}
	return a, nil
}

// CreateAsset creates a new asset. If the definition contains SQL, lineage is
// extracted automatically.
func (s *Store) CreateAsset(ctx context.Context, actor Actor, access *Access, in catalog.AssetInput) (*catalog.Asset, error) {
	// Remember whether the caller chose a visibility before validation applies defaults.
	explicitVisibility := strings.TrimSpace(in.Visibility) != ""
	if err := catalog.ValidateAssetInput(&in); err != nil {
		return nil, invalidf("%s", err.Error())
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	m := nsMetaFor(metas, in.Namespace)
	in.Visibility = defaultVisibility(m, in.Visibility, explicitVisibility)
	if err := access.authorizeCreate(in.Namespace, m, in.Visibility); err != nil {
		return nil, err
	}
	var created *catalog.Asset
	err = s.tx(ctx, func(tx *sql.Tx) error {
		a, err := s.createAssetTx(ctx, tx, actor, in, nil)
		if err != nil {
			return err
		}
		created = a
		return nil
	})
	if err != nil {
		return nil, err
	}
	if lineage.LooksLikeSQL(in.Definition) {
		_, _ = s.ApplySQLLineage(ctx, actor, access, in.Definition, created.FQN())
	}
	return s.GetAsset(ctx, actor, access, created.Namespace, created.Name)
}

// UpdateAsset applies a partial update, bumps the version and returns the new asset.
func (s *Store) UpdateAsset(ctx context.Context, actor Actor, access *Access, ns, name string, patch catalog.AssetPatch) (*catalog.Asset, error) {
	existing, err := s.GetAssetRaw(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	m := nsMetaFor(metas, existing.Namespace)
	if !access.CanWriteAsset(existing.Namespace, m.Visibility, existing.Name, existing.Visibility, existing.Owner) {
		return nil, forbiddenf("you do not have write access to %s", existing.FQN())
	}
	updated := *existing
	updated.Tags = append([]string(nil), existing.Tags...)
	updated.Columns = append([]catalog.Column(nil), existing.Columns...)
	changed := []string{}
	if patch.Type != nil {
		t := catalog.AssetType(strings.ToLower(string(*patch.Type)))
		if !catalog.ValidType(t) {
			return nil, invalidf("invalid asset type %q", *patch.Type)
		}
		if t != updated.Type {
			updated.Type = t
			changed = append(changed, "type")
		}
	}
	if patch.Description != nil {
		d := strings.TrimSpace(*patch.Description)
		if len(d) > 10000 {
			return nil, invalidf("description is too long (max 10000 chars)")
		}
		if d != updated.Description {
			updated.Description = d
			changed = append(changed, "description")
		}
	}
	if patch.Owner != nil {
		o := strings.TrimSpace(*patch.Owner)
		if len(o) > 64 {
			return nil, invalidf("owner is too long (max 64 chars)")
		}
		if o != updated.Owner {
			updated.Owner = o
			changed = append(changed, "owner")
		}
	}
	if patch.Tags != nil {
		if len(*patch.Tags) > 32 {
			return nil, invalidf("too many tags (limit 32)")
		}
		tags := catalog.NormalizeTags(*patch.Tags)
		for _, t := range tags {
			if err := catalog.ValidateTag(t); err != nil {
				return nil, invalidf("%s", err.Error())
			}
		}
		updated.Tags = tags
		changed = append(changed, "tags")
	}
	if patch.Visibility != nil {
		v := strings.ToLower(strings.TrimSpace(*patch.Visibility))
		if err := catalog.ValidateVisibility(v); err != nil {
			return nil, invalidf("%s", err.Error())
		}
		if v != updated.Visibility {
			if err := access.authorizeVisibilityChange(existing.Namespace, m, existing.Name, existing.Visibility, existing.Owner, v); err != nil {
				return nil, err
			}
			updated.Visibility = v
			changed = append(changed, "visibility")
		}
	}
	if patch.Definition != nil {
		if len(*patch.Definition) > 200000 {
			return nil, invalidf("definition is too long (max 200000 chars)")
		}
		if *patch.Definition != updated.Definition {
			updated.Definition = *patch.Definition
			changed = append(changed, "definition")
		}
	}
	if patch.Format != nil {
		if len(*patch.Format) > 64 {
			return nil, invalidf("format is too long (max 64 chars)")
		}
		if *patch.Format != updated.Format {
			updated.Format = *patch.Format
			changed = append(changed, "format")
		}
	}
	if patch.Columns != nil {
		cols, err := catalog.ValidateColumns(*patch.Columns)
		if err != nil {
			return nil, invalidf("%s", err.Error())
		}
		updated.Columns = cols
		changed = append(changed, "columns")
	}
	msg := strings.TrimSpace(patch.Message)
	if len(msg) > 500 {
		return nil, invalidf("message is too long (max 500 chars)")
	}
	if updated.Owner == "" {
		updated.Owner = actor.Username
	}
	now := s.now().UTC()
	nowS := now.Format(time.RFC3339Nano)
	var result *catalog.Asset
	err = s.tx(ctx, func(tx *sql.Tx) error {
		tagsJSON, _ := json.Marshal(updated.Tags)
		// The version is bumped inside the transaction. Concurrent updates are
		// serialised by the store's write lock, so each one gets the next
		// version instead of racing on a value read before the lock.
		if _, err := tx.ExecContext(ctx,
			`UPDATE assets SET type=?, description=?, owner=?, tags=?, visibility=?, definition=?, format=?, version=version+1, updated_by=?, updated_at=? WHERE id=?`,
			string(updated.Type), updated.Description, updated.Owner, string(tagsJSON), updated.Visibility, updated.Definition, updated.Format, actor.Username, nowS, existing.ID); err != nil {
			return err
		}
		var newVersion int
		if err := tx.QueryRowContext(ctx, `SELECT version FROM assets WHERE id = ?`, existing.ID).Scan(&newVersion); err != nil {
			return err
		}
		if patch.Columns != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM asset_columns WHERE asset_id = ?`, existing.ID); err != nil {
				return err
			}
			if err := insertColumnsTx(ctx, tx, existing.ID, updated.Columns); err != nil {
				return err
			}
		}
		updated.Version = newVersion
		updated.UpdatedBy = actor.Username
		updated.UpdatedAt = now
		if _, err := tx.ExecContext(ctx, `INSERT INTO asset_versions (asset_id, version, snapshot, message, created_by, created_at) VALUES (?,?,?,?,?,?)`,
			existing.ID, newVersion, snapshotAsset(&updated, newVersion, now), msg, actor.Username, nowS); err != nil {
			return err
		}
		if err := ftsDeleteTx(ctx, tx, existing.ID); err != nil {
			return err
		}
		if err := ftsInsertTx(ctx, tx, &updated); err != nil {
			return err
		}
		details := map[string]any{"version": newVersion, "changed": changed}
		if msg != "" {
			details["message"] = msg
		}
		if err := s.auditTx(ctx, tx, actor, "asset.update", "asset", updated.FQN(), details, actor.IP); err != nil {
			return err
		}
		result = &updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	if patch.Definition != nil && result.Definition != existing.Definition {
		if lineage.LooksLikeSQL(result.Definition) {
			_, _ = s.ApplySQLLineage(ctx, actor, access, result.Definition, result.FQN())
		} else {
			_ = s.clearSQLLineage(ctx, actor, result.ID, result.FQN())
		}
	}
	return s.GetAsset(ctx, actor, access, result.Namespace, result.Name)
}

// DeleteAsset removes an asset, its lineage edges, grants and search document.
func (s *Store) DeleteAsset(ctx context.Context, actor Actor, access *Access, ns, name string) error {
	existing, err := s.GetAssetRaw(ctx, ns, name)
	if err != nil {
		return err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return err
	}
	m := nsMetaFor(metas, existing.Namespace)
	if !access.CanAdminAsset(existing.Namespace, m.Visibility, existing.Name, existing.Visibility, existing.Owner) {
		return forbiddenf("you do not have admin access to %s", existing.FQN())
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM assets WHERE id = ?`, existing.ID); err != nil {
			return err
		}
		if err := ftsDeleteTx(ctx, tx, existing.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM grants WHERE scope_type = 'asset' AND scope = ?`, strings.ToLower(existing.FQN())); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "asset.delete", "asset", existing.FQN(), map[string]any{"id": existing.ID, "type": string(existing.Type)}, actor.IP)
	})
}

// AssetFilter filters ListAssets.
type AssetFilter struct {
	Namespace string
	Type      string
	Owner     string
	Tag       string
	Health    string
	Sort      string // updated | name | created | version
	Limit     int
	Offset    int
}

// ListAssets returns accessible assets matching f, plus the total match count.
func (s *Store) ListAssets(ctx context.Context, access *Access, f AssetFilter) ([]catalog.Asset, int, error) {
	if f.Type != "" && !catalog.ValidType(catalog.AssetType(f.Type)) {
		return nil, 0, invalidf("invalid type filter %q", f.Type)
	}
	switch f.Health {
	case "", catalog.HealthHealthy, catalog.HealthFailing, catalog.HealthPending, catalog.HealthUnknown:
	default:
		return nil, 0, invalidf("invalid health filter %q: use healthy, failing, pending or unknown", f.Health)
	}
	where := []string{"1=1"}
	var args []any
	if f.Namespace != "" {
		where = append(where, "a.namespace = ? COLLATE NOCASE")
		args = append(args, f.Namespace)
	}
	if f.Type != "" {
		where = append(where, "a.type = ?")
		args = append(args, f.Type)
	}
	if f.Owner != "" {
		where = append(where, "a.owner = ? COLLATE NOCASE")
		args = append(args, f.Owner)
	}
	order := "a.updated_at DESC, a.id DESC"
	switch f.Sort {
	case "name":
		order = "a.namespace, a.name"
	case "created":
		order = "a.created_at DESC, a.id DESC"
	case "version":
		order = "a.version DESC, a.updated_at DESC"
	case "", "updated":
	default:
		return nil, 0, invalidf("invalid sort %q: use updated, name, created or version", f.Sort)
	}
	rows, err := s.db.QueryContext(ctx, assetSelect+` WHERE `+strings.Join(where, " AND ")+` ORDER BY `+order, args...)
	if err != nil {
		return nil, 0, err
	}
	var all []*catalog.Asset
	for rows.Next() {
		a, err := scanAssetRow(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		all = append(all, a)
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	if err := s.loadColumns(ctx, all); err != nil {
		return nil, 0, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, 0, err
	}
	filtered := make([]catalog.Asset, 0, len(all))
	for _, a := range all {
		m := nsMetaFor(metas, a.Namespace)
		if !access.CanReadAsset(a.Namespace, m.Visibility, a.Name, a.Visibility, a.Owner) {
			continue
		}
		if f.Tag != "" && !hasTag(a.Tags, f.Tag) {
			continue
		}
		if f.Health != "" && a.Health != f.Health {
			continue
		}
		filtered = append(filtered, *a)
	}
	total := len(filtered)
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset >= total {
		return []catalog.Asset{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return filtered[offset:end], total, nil
}

func hasTag(tags []string, tag string) bool {
	for _, t := range tags {
		if strings.EqualFold(t, tag) {
			return true
		}
	}
	return false
}

// ListVersions returns the version history of an asset, newest first.
func (s *Store) ListVersions(ctx context.Context, actor Actor, access *Access, ns, name string) ([]catalog.AssetVersion, error) {
	a, err := s.GetAsset(ctx, actor, access, ns, name)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT asset_id, version, snapshot, message, created_by, created_at FROM asset_versions WHERE asset_id = ? ORDER BY version DESC`, a.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []catalog.AssetVersion{}
	for rows.Next() {
		var v catalog.AssetVersion
		var snap, created string
		if err := rows.Scan(&v.AssetID, &v.Version, &snap, &v.Message, &v.CreatedBy, &created); err != nil {
			return nil, err
		}
		v.Snapshot = json.RawMessage(snap)
		v.CreatedAt = parseTime(created)
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetVersion returns one stored version snapshot of an asset.
func (s *Store) GetVersion(ctx context.Context, actor Actor, access *Access, ns, name string, version int) (*catalog.AssetVersion, error) {
	a, err := s.GetAsset(ctx, actor, access, ns, name)
	if err != nil {
		return nil, err
	}
	var v catalog.AssetVersion
	var snap, created string
	err = s.db.QueryRowContext(ctx, `SELECT asset_id, version, snapshot, message, created_by, created_at FROM asset_versions WHERE asset_id = ? AND version = ?`, a.ID, version).
		Scan(&v.AssetID, &v.Version, &snap, &v.Message, &v.CreatedBy, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("version %d of %s", version, a.FQN())
	}
	if err != nil {
		return nil, err
	}
	v.Snapshot = json.RawMessage(snap)
	v.CreatedAt = parseTime(created)
	return &v, nil
}

// CountAssets returns the number of assets (all namespaces).
func (s *Store) CountAssets(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM assets`).Scan(&n)
	return n, err
}

// RebuildSearchIndex rebuilds the FTS index from the assets table.
func (s *Store) RebuildSearchIndex(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM assets_fts`); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, namespace, name, description, tags, owner, definition FROM assets`)
		if err != nil {
			return err
		}
		type row struct {
			id                          int64
			ns, name, desc, tags, owner string
		}
		var list []row
		for rows.Next() {
			var r row
			var definition string
			if err := rows.Scan(&r.id, &r.ns, &r.name, &r.desc, &r.tags, &r.owner, &definition); err != nil {
				rows.Close()
				return err
			}
			list = append(list, r)
		}
		rows.Close()
		for _, r := range list {
			cols, err := tx.QueryContext(ctx, `SELECT name, type, description FROM asset_columns WHERE asset_id = ? ORDER BY ordinal, name`, r.id)
			if err != nil {
				return err
			}
			var sb strings.Builder
			for cols.Next() {
				var cname, ctype, cdesc string
				if err := cols.Scan(&cname, &ctype, &cdesc); err != nil {
					cols.Close()
					return err
				}
				sb.WriteString(cname + " " + ctype + " " + cdesc + " ")
			}
			cols.Close()
			var tags []string
			_ = json.Unmarshal([]byte(r.tags), &tags)
			if _, err := tx.ExecContext(ctx, `INSERT INTO assets_fts (rowid, name, namespace, description, tags, owner, columns) VALUES (?,?,?,?,?,?,?)`,
				r.id, r.name, r.ns, r.desc, strings.Join(tags, " "), r.owner, strings.TrimSpace(sb.String())); err != nil {
				return err
			}
		}
		return nil
	})
}

// FormatError converts a store error to a user facing string (without the sentinel prefix).
func FormatError(err error) string {
	if err == nil {
		return ""
	}
	for _, sentinel := range []error{ErrInvalid, ErrNotFound, ErrForbidden, ErrUnauthorized, ErrConflict} {
		if errors.Is(err, sentinel) {
			msg := strings.TrimPrefix(err.Error(), sentinel.Error()+": ")
			return msg
		}
	}
	return fmt.Sprintf("internal error: %v", err)
}
