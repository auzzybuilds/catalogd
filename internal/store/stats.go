package store

import (
	"context"

	"github.com/verkstaddev/catalogd/internal/catalog"
)

// Stats computes the catalog overview for the dashboard. Only assets the
// access can read are counted.
func (s *Store) Stats(ctx context.Context, access *Access) (*catalog.Stats, error) {
	st := &catalog.Stats{
		ByType:   map[string]int{},
		ByHealth: map[string]int{},
		Version:  catalog.Version,
	}
	infos, byID, _, err := s.loadAssetInfos(ctx)
	if err != nil {
		return nil, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	visible := map[int64]bool{}
	nsSeen := map[string]bool{}
	ownerSeen := map[string]bool{}
	for _, ai := range infos {
		m := nsMetaFor(metas, ai.Namespace)
		if !access.CanReadAsset(ai.Namespace, m.Visibility, ai.Name, ai.Visibility, ai.Owner) {
			continue
		}
		visible[ai.ID] = true
		st.Assets++
		st.ByType[string(ai.Type)]++
		st.ByHealth[ai.Health]++
		nsSeen[ai.Namespace] = true
		if ai.Owner != "" {
			ownerSeen[ai.Owner] = true
		}
	}
	for ns, m := range metas {
		if m.Exists && access.CanReadNamespace(ns, m.Visibility, m.Owner) {
			st.Namespaces++
		}
	}
	st.Owners = len(ownerSeen)
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM asset_columns c JOIN assets a ON a.id = c.asset_id`).Scan(&st.Columns); err != nil {
		return nil, err
	}
	// Lineage edges between visible assets.
	edges, err := s.loadEdges(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range edges {
		if visible[e.SrcID] && visible[e.DstID] && byID[e.SrcID] != nil && byID[e.DstID] != nil {
			st.LineageEdges++
		}
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM quality_checks`).Scan(&st.Checks); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN c.enabled = 1 AND r.status IN ('fail','error') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN c.enabled = 1 AND r.status IS NULL THEN 1 ELSE 0 END), 0)
		FROM quality_checks c
		LEFT JOIN check_runs r ON r.id = (SELECT r2.id FROM check_runs r2 WHERE r2.check_id = c.id ORDER BY r2.ran_at DESC, r2.id DESC LIMIT 1)`).Scan(&st.FailingChecks, &st.PendingChecks); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM grants`).Scan(&st.Grants); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE revoked_at IS NULL`).Scan(&st.Tokens); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&st.Users); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log`).Scan(&st.AuditEntries); err != nil {
		return nil, err
	}
	return st, nil
}
