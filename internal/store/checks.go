package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/verkstaddev/catalogd/internal/catalog"
)

const checkSelect = `
SELECT c.id, c.asset_id, c.name, c.kind, c.description, c.config, c.enabled, c.created_by, c.created_at,
       r.status, r.message, r.ran_at, r.duration_ms,
       (SELECT COUNT(*) FROM check_runs r2 WHERE r2.check_id = c.id) AS run_count
FROM quality_checks c
LEFT JOIN check_runs r ON r.id = (
	SELECT r3.id FROM check_runs r3 WHERE r3.check_id = c.id ORDER BY r3.ran_at DESC, r3.id DESC LIMIT 1
)`

func scanCheck(sc rowScanner, assetFQN string) (*catalog.QualityCheck, error) {
	var (
		c          catalog.QualityCheck
		configJSON string
		enabled    int
		created    string
		status     sql.NullString
		message    sql.NullString
		ranAt      sql.NullString
		duration   sql.NullInt64
	)
	if err := sc.Scan(&c.ID, &c.Asset, &c.Name, &c.Kind, &c.Description, &configJSON, &enabled, &c.CreatedBy, &created, &status, &message, &ranAt, &duration, &c.RunCount); err != nil {
		return nil, err
	}
	c.Asset = assetFQN
	c.Config = jsonUnmarshalMap(configJSON)
	c.Enabled = enabled != 0
	c.CreatedAt = parseTime(created)
	if status.Valid {
		c.LastStatus = status.String
		c.LastMessage = message.String
		c.LastRunAt = parseTimePtr(ranAt)
		c.LastDurationMs = int(duration.Int64)
	}
	return &c, nil
}

func validateCheckInput(in *catalog.CheckInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		return invalidf("check name is required and must be at most 80 characters")
	}
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	if !catalog.ValidCheckKind(in.Kind) {
		return invalidf("invalid check kind %q: use one of %s", in.Kind, strings.Join(catalog.CheckKinds, ", "))
	}
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Description) > 500 {
		return invalidf("check description is too long (max 500 chars)")
	}
	if in.Config == nil {
		in.Config = map[string]any{}
	}
	if len(jsonMarshal(in.Config)) > 16384 {
		return invalidf("check config is too large (max 16KB)")
	}
	return nil
}

// CreateCheck attaches a data quality check to an asset.
func (s *Store) CreateCheck(ctx context.Context, actor Actor, access *Access, ns, name string, in catalog.CheckInput) (*catalog.QualityCheck, error) {
	asset, err := s.GetAssetRaw(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	m := nsMetaFor(metas, asset.Namespace)
	if !access.CanWriteAsset(asset.Namespace, m.Visibility, asset.Name, asset.Visibility, asset.Owner) {
		return nil, forbiddenf("you do not have write access to %s", asset.FQN())
	}
	if err := validateCheckInput(&in); err != nil {
		return nil, err
	}
	enabled := 1
	if in.Enabled != nil && !*in.Enabled {
		enabled = 0
	}
	now := s.now().UTC()
	var id int64
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO quality_checks (asset_id, name, kind, description, config, enabled, created_by, created_at) VALUES (?,?,?,?,?,?,?,?)`,
			asset.ID, in.Name, in.Kind, in.Description, jsonMarshal(in.Config), enabled, actor.Username, now.Format(time.RFC3339Nano))
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return conflictf("check %q already exists on %s", in.Name, asset.FQN())
			}
			return err
		}
		id, _ = res.LastInsertId()
		return s.auditTx(ctx, tx, actor, "check.create", "check", asset.FQN()+":"+in.Name, map[string]any{
			"asset": asset.FQN(), "checkId": id, "kind": in.Kind, "enabled": enabled != 0,
		}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return s.GetCheck(ctx, asset, id)
}

// GetCheck loads one check of an asset.
func (s *Store) GetCheck(ctx context.Context, asset *catalog.Asset, id int64) (*catalog.QualityCheck, error) {
	row := s.db.QueryRowContext(ctx, checkSelect+` WHERE c.id = ? AND c.asset_id = ?`, id, asset.ID)
	c, err := scanCheck(row, asset.FQN())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundf("check %d on %s", id, asset.FQN())
	}
	return c, err
}

// ListChecks lists the quality checks of an asset.
func (s *Store) ListChecks(ctx context.Context, actor Actor, access *Access, ns, name string) ([]catalog.QualityCheck, error) {
	asset, err := s.GetAsset(ctx, actor, access, ns, name)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, checkSelect+` WHERE c.asset_id = ? ORDER BY c.id`, asset.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []catalog.QualityCheck{}
	for rows.Next() {
		c, err := scanCheck(rows, asset.FQN())
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// CheckPatch is a partial update of a quality check.
type CheckPatch struct {
	Name        *string         `json:"name,omitempty"`
	Kind        *string         `json:"kind,omitempty"`
	Description *string         `json:"description,omitempty"`
	Config      *map[string]any `json:"config,omitempty"`
	Enabled     *bool           `json:"enabled,omitempty"`
}

// UpdateCheck updates a check definition.
func (s *Store) UpdateCheck(ctx context.Context, actor Actor, access *Access, ns, name string, id int64, patch CheckPatch) (*catalog.QualityCheck, error) {
	asset, err := s.GetAssetRaw(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	m := nsMetaFor(metas, asset.Namespace)
	if !access.CanWriteAsset(asset.Namespace, m.Visibility, asset.Name, asset.Visibility, asset.Owner) {
		return nil, forbiddenf("you do not have write access to %s", asset.FQN())
	}
	cur, err := s.GetCheck(ctx, asset, id)
	if err != nil {
		return nil, err
	}
	next := catalog.CheckInput{Name: cur.Name, Kind: cur.Kind, Description: cur.Description, Config: cur.Config, Enabled: &cur.Enabled}
	if patch.Name != nil {
		next.Name = *patch.Name
	}
	if patch.Kind != nil {
		next.Kind = *patch.Kind
	}
	if patch.Description != nil {
		next.Description = *patch.Description
	}
	if patch.Config != nil {
		next.Config = *patch.Config
	}
	if patch.Enabled != nil {
		next.Enabled = patch.Enabled
	}
	if err := validateCheckInput(&next); err != nil {
		return nil, err
	}
	enabled := 1
	if next.Enabled != nil && !*next.Enabled {
		enabled = 0
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE quality_checks SET name=?, kind=?, description=?, config=?, enabled=? WHERE id=? AND asset_id=?`,
			next.Name, next.Kind, next.Description, jsonMarshal(next.Config), enabled, id, asset.ID); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return conflictf("check %q already exists on %s", next.Name, asset.FQN())
			}
			return err
		}
		return s.auditTx(ctx, tx, actor, "check.update", "check", asset.FQN()+":"+next.Name, map[string]any{"asset": asset.FQN(), "checkId": id, "kind": next.Kind, "enabled": enabled != 0}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return s.GetCheck(ctx, asset, id)
}

// DeleteCheck removes a check and its run history.
func (s *Store) DeleteCheck(ctx context.Context, actor Actor, access *Access, ns, name string, id int64) error {
	asset, err := s.GetAssetRaw(ctx, ns, name)
	if err != nil {
		return err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return err
	}
	m := nsMetaFor(metas, asset.Namespace)
	if !access.CanWriteAsset(asset.Namespace, m.Visibility, asset.Name, asset.Visibility, asset.Owner) {
		return forbiddenf("you do not have write access to %s", asset.FQN())
	}
	cur, err := s.GetCheck(ctx, asset, id)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM quality_checks WHERE id = ? AND asset_id = ?`, id, asset.ID); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, actor, "check.delete", "check", asset.FQN()+":"+cur.Name, map[string]any{"asset": asset.FQN(), "checkId": id, "kind": cur.Kind}, actor.IP)
	})
}

// RecordCheckRun stores the result of a check execution and returns it.
func (s *Store) RecordCheckRun(ctx context.Context, actor Actor, access *Access, ns, name string, checkID int64, in catalog.CheckRunInput) (*catalog.CheckRun, error) {
	asset, err := s.GetAssetRaw(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	m := nsMetaFor(metas, asset.Namespace)
	if !access.CanWriteAsset(asset.Namespace, m.Visibility, asset.Name, asset.Visibility, asset.Owner) {
		return nil, forbiddenf("you do not have write access to %s", asset.FQN())
	}
	cur, err := s.GetCheck(ctx, asset, checkID)
	if err != nil {
		return nil, err
	}
	in.Status = strings.ToLower(strings.TrimSpace(in.Status))
	if !catalog.ValidCheckStatus(in.Status) {
		return nil, invalidf("invalid status %q: use pass, warn, fail or error", in.Status)
	}
	in.Message = strings.TrimSpace(in.Message)
	if len(in.Message) > 2000 {
		return nil, invalidf("message is too long (max 2000 chars)")
	}
	if in.DurationMs < 0 || in.DurationMs > 86400000 {
		return nil, invalidf("durationMs must be between 0 and 86400000")
	}
	if in.Metrics == nil {
		in.Metrics = map[string]any{}
	}
	if len(jsonMarshal(in.Metrics)) > 16384 {
		return nil, invalidf("metrics payload is too large (max 16KB)")
	}
	now := s.now().UTC()
	var id int64
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO check_runs (check_id, status, message, metrics, duration_ms, ran_at, ran_by) VALUES (?,?,?,?,?,?,?)`,
			checkID, in.Status, in.Message, jsonMarshal(in.Metrics), in.DurationMs, now.Format(time.RFC3339Nano), actor.Username)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return s.auditTx(ctx, tx, actor, "check.run", "check", asset.FQN()+":"+cur.Name, map[string]any{
			"asset": asset.FQN(), "checkId": checkID, "status": in.Status, "durationMs": in.DurationMs,
		}, actor.IP)
	})
	if err != nil {
		return nil, err
	}
	return &catalog.CheckRun{ID: id, CheckID: checkID, CheckName: cur.Name, Status: in.Status, Message: in.Message, Metrics: in.Metrics, DurationMs: in.DurationMs, RanAt: now, RanBy: actor.Username}, nil
}

// ListCheckRuns returns recent runs of a check, newest first.
func (s *Store) ListCheckRuns(ctx context.Context, actor Actor, access *Access, ns, name string, checkID int64, limit int) ([]catalog.CheckRun, error) {
	asset, err := s.GetAsset(ctx, actor, access, ns, name)
	if err != nil {
		return nil, err
	}
	cur, err := s.GetCheck(ctx, asset, checkID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, check_id, status, message, metrics, duration_ms, ran_at, ran_by FROM check_runs WHERE check_id = ? ORDER BY ran_at DESC, id DESC LIMIT ?`, checkID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []catalog.CheckRun{}
	for rows.Next() {
		var r catalog.CheckRun
		var metrics, ranAt string
		if err := rows.Scan(&r.ID, &r.CheckID, &r.Status, &r.Message, &metrics, &r.DurationMs, &ranAt, &r.RanBy); err != nil {
			return nil, err
		}
		r.CheckName = cur.Name
		r.Metrics = jsonUnmarshalMap(metrics)
		r.RanAt = parseTime(ranAt)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListFailingChecks returns enabled checks whose latest run failed, limited to
// assets the access can read.
func (s *Store) ListFailingChecks(ctx context.Context, access *Access, limit int) ([]catalog.FailingCheck, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.namespace, a.name, a.type, a.owner, a.visibility, c.id, c.name, c.kind, r.status, r.message, r.ran_at
		FROM quality_checks c
		JOIN assets a ON a.id = c.asset_id
		JOIN check_runs r ON r.id = (
			SELECT r2.id FROM check_runs r2 WHERE r2.check_id = c.id ORDER BY r2.ran_at DESC, r2.id DESC LIMIT 1
		)
		WHERE c.enabled = 1 AND r.status IN ('fail','error')
		ORDER BY r.ran_at DESC, c.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	out := []catalog.FailingCheck{}
	for rows.Next() {
		var (
			ns, name, typ, owner, vis string
			fc                        catalog.FailingCheck
			ranAt                     string
		)
		if err := rows.Scan(&ns, &name, &typ, &owner, &vis, &fc.CheckID, &fc.Check, &fc.Kind, &fc.Status, &fc.Message, &ranAt); err != nil {
			return nil, err
		}
		m := nsMetaFor(metas, ns)
		if !access.CanReadAsset(ns, m.Visibility, name, vis, owner) {
			continue
		}
		fc.Asset = ns + "." + name
		fc.AssetType = catalog.AssetType(typ)
		fc.AssetOwner = owner
		t := parseTime(ranAt)
		fc.LastRunAt = &t
		out = append(out, fc)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}
