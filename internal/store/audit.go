package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/auzzybuilds/catalogd/internal/catalog"
)

// auditTx appends an audit log entry inside tx. Every mutating store method
// calls this so the audit log and the change commit atomically.
func (s *Store) auditTx(ctx context.Context, tx *sql.Tx, actor Actor, action, resourceType, resourceID string, details map[string]any, ip string) error {
	if details == nil {
		details = map[string]any{}
	}
	actorType := actor.Type
	if actorType == "" {
		actorType = "user"
	}
	if ip == "" {
		ip = actor.IP
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO audit_log (ts, actor, actor_type, action, resource_type, resource_id, details, ip) VALUES (?,?,?,?,?,?,?,?)`,
		s.nowStr(), actor.Username, actorType, action, resourceType, resourceID, jsonMarshal(details), ip)
	return err
}

// RecordAudit writes an audit entry outside of another transaction (for
// example, a denied login attempt or a system event).
func (s *Store) RecordAudit(ctx context.Context, actor Actor, action, resourceType, resourceID string, details map[string]any) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		return s.auditTx(ctx, tx, actor, action, resourceType, resourceID, details, actor.IP)
	})
}

// AuditQuery is an alias for catalog.AuditQuery for callers that only import store.
type AuditQuery = catalog.AuditQuery

// ListAudit returns audit entries matching q, newest first, plus the total count.
func (s *Store) ListAudit(ctx context.Context, actor Actor, access *Access, q catalog.AuditQuery) ([]catalog.AuditEntry, int, error) {
	if !access.CanReadAudit() {
		return nil, 0, forbiddenf("audit log requires the admin or editor role")
	}
	where := []string{"1=1"}
	var args []any
	if q.Actor != "" {
		where = append(where, "actor = ? COLLATE NOCASE")
		args = append(args, q.Actor)
	}
	if q.Action != "" {
		if strings.HasSuffix(q.Action, "*") {
			where = append(where, "action LIKE ?")
			args = append(args, strings.TrimSuffix(q.Action, "*")+"%")
		} else {
			where = append(where, "action = ?")
			args = append(args, q.Action)
		}
	}
	if q.ResourceType != "" {
		where = append(where, "resource_type = ?")
		args = append(args, q.ResourceType)
	}
	if q.ResourceID != "" {
		where = append(where, "resource_id = ? COLLATE NOCASE")
		args = append(args, q.ResourceID)
	}
	if q.Since != nil {
		where = append(where, "ts >= ?")
		args = append(args, q.Since.UTC().Format(time.RFC3339Nano))
	}
	if q.Until != nil {
		where = append(where, "ts <= ?")
		args = append(args, q.Until.UTC().Format(time.RFC3339Nano))
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, ts, actor, actor_type, action, resource_type, resource_id, details, ip FROM audit_log WHERE `+cond+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []catalog.AuditEntry{}
	for rows.Next() {
		var e catalog.AuditEntry
		var ts, details string
		if err := rows.Scan(&e.ID, &ts, &e.Actor, &e.ActorType, &e.Action, &e.ResourceType, &e.ResourceID, &details, &e.IP); err != nil {
			return nil, 0, err
		}
		e.Time = parseTime(ts)
		e.Details = jsonUnmarshalMap(details)
		out = append(out, e)
	}
	return out, total, rows.Err()
}
