package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/auzzybuilds/catalogd/internal/catalog"
	"github.com/auzzybuilds/catalogd/internal/lineage"
)

// LineageStatementResult summarizes what one SQL statement contributed.
type LineageStatementResult struct {
	Kind           string   `json:"kind"`
	Target         string   `json:"target,omitempty"`
	SourceTables   []string `json:"sourceTables"`
	OutputColumns  []string `json:"outputColumns,omitempty"`
	ColumnMappings int      `json:"columnMappings"`
	TableEdges     int      `json:"tableEdges"`
	ColumnEdges    int      `json:"columnEdges"`
}

// LineageResult is returned by ApplySQLLineage.
type LineageResult struct {
	Preview       bool                     `json:"preview"`
	Statements    []LineageStatementResult `json:"statements"`
	Targets       []string                 `json:"targets"`
	Sources       []string                 `json:"sources"`
	EdgesAdded    int                      `json:"edgesAdded"`
	AssetsCreated []string                 `json:"assetsCreated"`
	Mappings      []lineage.ColumnMapping  `json:"columnMappings,omitempty"`
	Tables        []lineage.TableRef       `json:"tables,omitempty"`
	Columns       []string                 `json:"outputColumns,omitempty"`
}

func getAssetTx(ctx context.Context, tx *sql.Tx, ns, name string) (*catalog.Asset, error) {
	row := tx.QueryRowContext(ctx, assetSelect+` WHERE a.namespace = ? COLLATE NOCASE AND a.name = ? COLLATE NOCASE`, ns, name)
	a, err := scanAssetRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT name, type, description, nullable, primary_key, ordinal FROM asset_columns WHERE asset_id = ? ORDER BY ordinal, name`, a.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c catalog.Column
		var nullable, pk int
		if err := rows.Scan(&c.Name, &c.Type, &c.Description, &nullable, &pk, &c.Ordinal); err != nil {
			return nil, err
		}
		c.Nullable = nullable != 0
		c.PrimaryKey = pk != 0
		a.Columns = append(a.Columns, c)
	}
	return a, rows.Err()
}

// ApplySQLLineage parses sql and stores table-level and column-level lineage
// for every lineage-producing statement. When targetFQN is set it is used as
// the target of bare SELECT statements. A bare SELECT without targetFQN is a
// preview: nothing is stored.
func (s *Store) ApplySQLLineage(ctx context.Context, actor Actor, access *Access, sqlText, targetFQN string) (*LineageResult, error) {
	if strings.TrimSpace(sqlText) == "" {
		return nil, invalidf("sql is required")
	}
	if len(sqlText) > 500000 {
		return nil, invalidf("sql is too long (max 500000 chars)")
	}
	tNS, tName := "", ""
	preview := false
	if strings.TrimSpace(targetFQN) != "" {
		ns, name, err := catalog.ParseFQN(targetFQN)
		if err != nil {
			return nil, invalidf("%s", err.Error())
		}
		tNS, tName = ns, name
	}
	defaultNS := catalog.DefaultNamespace
	if tNS != "" {
		defaultNS = tNS
	}
	script, err := lineage.ParseScript(sqlText, defaultNS)
	if err != nil {
		return nil, invalidf("SQL parse error: %s", err.Error())
	}
	if len(script.Statements) == 0 {
		return nil, invalidf("no lineage statement found: expected SELECT, CREATE TABLE AS, CREATE VIEW or INSERT ... SELECT")
	}
	res := &LineageResult{Statements: []LineageStatementResult{}, Targets: []string{}, Sources: []string{}, AssetsCreated: []string{}}
	// Resolve targets and decide preview mode before opening the transaction.
	plans := make([]lineagePlan, 0, len(script.Statements))
	for i := range script.Statements {
		st := &script.Statements[i]
		tgt := ""
		if st.TargetFQN() != "" {
			tgt = st.TargetFQN()
			if tNS != "" && !strings.EqualFold(tgt, tNS+"."+tName) {
				return nil, invalidf("statement %d targets %s but target %s was supplied", i+1, tgt, tNS+"."+tName)
			}
			// Normalise to the canonical case used in the SQL.
		} else if tNS != "" {
			tgt = tNS + "." + tName
		} else {
			preview = true
		}
		plans = append(plans, lineagePlan{stmt: st, target: tgt})
	}
	res.Preview = preview
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	// Permission checks before any write.
	if !preview {
		for i := range plans {
			pl := &plans[i]
			ns, _, _ := catalog.ParseFQN(pl.target)
			existing, err := s.GetAssetRaw(ctx, ns, pl.targetName())
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			m := nsMetaFor(metas, ns)
			if existing != nil {
				if !access.CanWriteAsset(existing.Namespace, m.Visibility, existing.Name, existing.Visibility, existing.Owner) {
					return nil, forbiddenf("you do not have write access to target %s", existing.FQN())
				}
			} else {
				vis := defaultVisibility(m, "", false)
				if err := access.authorizeCreate(ns, m, vis); err != nil {
					return nil, err
				}
				plans[i].visibility = vis
			}
		}
	}
	createdSet := map[string]bool{}
	targetSet := map[string]bool{}
	sourceSet := map[string]bool{}
	var previewMappings []lineage.ColumnMapping
	err = s.tx(ctx, func(tx *sql.Tx) error {
		for _, pl := range plans {
			st := pl.stmt
			stmtRes := LineageStatementResult{Kind: st.Kind, Target: pl.target, SourceTables: []string{}, OutputColumns: st.OutputColumns}
			for _, t := range st.Tables {
				stmtRes.SourceTables = append(stmtRes.SourceTables, t.FQN())
			}
			stmtRes.ColumnMappings = len(st.Mappings)
			if preview {
				res.Statements = append(res.Statements, stmtRes)
				previewMappings = append(previewMappings, st.Mappings...)
				continue
			}
			ns, name, _ := catalog.ParseFQN(pl.target)
			target, err := getAssetTx(ctx, tx, ns, name)
			if err != nil {
				return err
			}
			if target == nil {
				// Auto-register the target asset from the statement. Visibility was
				// resolved (and authorised) before the transaction started.
				cols := derivedColumns(st)
				in := catalog.AssetInput{
					Namespace: strings.ToLower(ns), Name: name, Type: catalog.TypeTable,
					Description: "Auto-registered by SQL lineage", Owner: actor.Username,
					Tags: []string{"auto-lineage"}, Visibility: pl.visibility,
					Definition: st.SQL, Columns: cols,
				}
				if err := catalog.ValidateAssetInput(&in); err != nil {
					return invalidf("%s", err.Error())
				}
				target, err = s.createAssetTx(ctx, tx, actor, in, map[string]any{"auto": "lineage"})
				if err != nil {
					return err
				}
				createdSet[target.FQN()] = true
			} else if len(target.Columns) == 0 && len(st.OutputColumns) > 0 {
				// Fill in columns for an existing asset that had none.
				cols, err := uniqueDerivedColumns(st)
				if err != nil {
					return err
				}
				if len(cols) > 0 {
					if _, err := tx.ExecContext(ctx, `DELETE FROM asset_columns WHERE asset_id = ?`, target.ID); err != nil {
						return err
					}
					if err := insertColumnsTx(ctx, tx, target.ID, cols); err != nil {
						return err
					}
					target.Columns = cols
					if err := ftsDeleteTx(ctx, tx, target.ID); err != nil {
						return err
					}
					if err := ftsInsertTx(ctx, tx, target); err != nil {
						return err
					}
					if err := s.auditTx(ctx, tx, actor, "asset.columns.auto", "asset", target.FQN(), map[string]any{"columns": len(cols), "source": "lineage"}, actor.IP); err != nil {
						return err
					}
				}
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM lineage_edges WHERE dst_asset_id = ? AND kind IN ('table','column')`, target.ID); err != nil {
				return err
			}
			// Resolve or register source assets.
			srcByFQN := map[string]*catalog.Asset{}
			for _, t := range st.Tables {
				src, err := getAssetTx(ctx, tx, t.Namespace, t.Name)
				if err != nil {
					return err
				}
				if src != nil {
					// Referencing a source reveals its name and links it in the graph,
					// so the caller must be able to read that source asset.
					srcMeta := nsMetaFor(metas, src.Namespace)
					if !access.CanReadAsset(src.Namespace, srcMeta.Visibility, src.Name, src.Visibility, src.Owner) {
						return forbiddenf("you do not have read access to source %s", src.FQN())
					}
				}
				if src == nil {
					// Auto-registered sources follow the same visibility policy as a
					// direct create: restricted namespaces inherit restricted visibility
					// and callers without create permission there are refused.
					srcMeta := nsMetaFor(metas, t.Namespace)
					srcVis := defaultVisibility(srcMeta, "", false)
					if err := access.authorizeCreate(t.Namespace, srcMeta, srcVis); err != nil {
						return err
					}
					in := catalog.AssetInput{
						Namespace: strings.ToLower(t.Namespace), Name: t.Name, Type: catalog.TypeTable,
						Description: "Referenced by SQL lineage from " + target.FQN(), Owner: actor.Username,
						Tags: []string{"auto-registered"}, Visibility: srcVis,
					}
					if err := catalog.ValidateAssetInput(&in); err != nil {
						return invalidf("%s", err.Error())
					}
					src, err = s.createAssetTx(ctx, tx, actor, in, map[string]any{"auto": "lineage-source", "referencedBy": target.FQN()})
					if err != nil {
						return err
					}
					createdSet[src.FQN()] = true
				}
				srcByFQN[strings.ToLower(t.FQN())] = src
				// Table-level edge (skip self references).
				if src.ID != target.ID {
					r, err := tx.ExecContext(ctx,
						`INSERT OR IGNORE INTO lineage_edges (src_asset_id, dst_asset_id, src_column, dst_column, kind, transform, created_at) VALUES (?,?,?,?,?,?,?)`,
						src.ID, target.ID, "", "", catalog.EdgeTable, "", s.nowStr())
					if err != nil {
						return err
					}
					if n, _ := r.RowsAffected(); n > 0 {
						stmtRes.TableEdges++
					}
				}
				if !sourceSet[src.FQN()] {
					sourceSet[src.FQN()] = true
					res.Sources = append(res.Sources, src.FQN())
				}
			}
			// Column-level edges.
			for _, mp := range st.Mappings {
				src, ok := srcByFQN[strings.ToLower(mp.SourceNamespace+"."+mp.SourceAsset)]
				if !ok || src == nil || src.ID == target.ID {
					continue
				}
				if mp.SourceColumn == "*" || mp.SourceColumn == "" {
					// SELECT * : expand positionally when target columns are known.
					if len(src.Columns) == 0 {
						continue
					}
					names := make([]string, len(src.Columns))
					for i, c := range src.Columns {
						names[i] = strings.ToLower(c.Name)
					}
					if len(st.TargetColumns) == len(src.Columns) {
						for i, c := range src.Columns {
							n, err := insertColumnEdge(ctx, tx, src.ID, target.ID, strings.ToLower(c.Name), strings.ToLower(st.TargetColumns[i]), st.Kind, "", s.nowStr())
							if err != nil {
								return err
							}
							stmtRes.ColumnEdges += n
						}
						continue
					}
					for _, ncol := range names {
						n, err := insertColumnEdge(ctx, tx, src.ID, target.ID, ncol, ncol, st.Kind, "", s.nowStr())
						if err != nil {
							return err
						}
						stmtRes.ColumnEdges += n
					}
					continue
				}
				srcCol := strings.ToLower(mp.SourceColumn)
				if len(src.Columns) > 0 && !columnExists(src.Columns, srcCol) {
					// The SQL references a column that the registered source asset
					// does not have; skip the edge instead of storing a bogus one.
					continue
				}
				dstCol := strings.ToLower(mp.TargetColumn)
				if dstCol == "" || dstCol == "*" {
					dstCol = srcCol
				}
				transform := mp.Transform
				if len(transform) > 500 {
					transform = transform[:500]
				}
				n, err := insertColumnEdge(ctx, tx, src.ID, target.ID, srcCol, dstCol, st.Kind, transform, s.nowStr())
				if err != nil {
					return err
				}
				stmtRes.ColumnEdges += n
			}
			stmtRes.ColumnMappings = stmtRes.ColumnEdges
			res.Statements = append(res.Statements, stmtRes)
			if !targetSet[target.FQN()] {
				targetSet[target.FQN()] = true
				res.Targets = append(res.Targets, target.FQN())
			}
			details := map[string]any{"target": target.FQN(), "sources": stmtRes.SourceTables, "tableEdges": stmtRes.TableEdges, "columnEdges": stmtRes.ColumnEdges, "kind": st.Kind}
			if err := s.auditTx(ctx, tx, actor, "lineage.apply", "asset", target.FQN(), details, actor.IP); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if preview {
		res.Mappings = previewMappings
		res.Tables = script.Tables
		for _, pl := range plans {
			res.Columns = append(res.Columns, pl.stmt.OutputColumns...)
		}
		return res, nil
	}
	for fqn := range createdSet {
		res.AssetsCreated = append(res.AssetsCreated, fqn)
	}
	sort.Strings(res.AssetsCreated)
	sort.Strings(res.Targets)
	sort.Strings(res.Sources)
	for _, st := range res.Statements {
		res.EdgesAdded += st.TableEdges + st.ColumnEdges
	}
	return res, nil
}

type lineagePlan struct {
	stmt       *lineage.Statement
	target     string
	visibility string // effective visibility when the target must be auto-registered
}

// targetName extracts the asset name part from a FQN target.
func (pl lineagePlan) targetName() string {
	parts := strings.SplitN(pl.target, ".", 2)
	if len(parts) == 2 {
		return parts[1]
	}
	return pl.target
}

func insertColumnEdge(ctx context.Context, tx *sql.Tx, srcID, dstID int64, srcCol, dstCol, stmtKind, transform, now string) (int, error) {
	if transform != "" {
		transform = strings.TrimSpace(transform)
	}
	r, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO lineage_edges (src_asset_id, dst_asset_id, src_column, dst_column, kind, transform, created_at) VALUES (?,?,?,?,?,?,?)`,
		srcID, dstID, srcCol, dstCol, catalog.EdgeColumn, transform, now)
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	return int(n), nil
}

func columnExists(cols []catalog.Column, name string) bool {
	for _, c := range cols {
		if strings.EqualFold(c.Name, name) {
			return true
		}
	}
	return false
}

func uniqueDerivedColumns(st *lineage.Statement) ([]catalog.Column, error) {
	names := st.TargetColumns
	if len(names) == 0 {
		names = st.OutputColumns
	}
	seen := map[string]bool{}
	cols := []catalog.Column{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || n == "*" {
			continue
		}
		key := strings.ToLower(n)
		if seen[key] {
			continue
		}
		seen[key] = true
		cols = append(cols, catalog.Column{Name: n, Nullable: true, Ordinal: len(cols) + 1})
		if len(cols) >= 500 {
			break
		}
	}
	return cols, nil
}

func derivedColumns(st *lineage.Statement) []catalog.Column {
	cols, _ := uniqueDerivedColumns(st)
	return cols
}

func (s *Store) clearSQLLineage(ctx context.Context, actor Actor, assetID int64, fqn string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM lineage_edges WHERE dst_asset_id = ? AND kind IN ('table','column')`, assetID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return nil
		}
		return s.auditTx(ctx, tx, actor, "lineage.clear", "asset", fqn, map[string]any{"edgesRemoved": n}, actor.IP)
	})
}

type assetInfo struct {
	ID         int64
	Namespace  string
	Name       string
	FQN        string
	Type       catalog.AssetType
	Owner      string
	Visibility string
	Health     string
}

func (s *Store) loadAssetInfos(ctx context.Context) ([]*assetInfo, map[int64]*assetInfo, map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, a.namespace, a.name, a.type, a.owner, a.visibility,
		       CASE WHEN COALESCE(h.enabled_checks,0) = 0 THEN 'unknown'
		            WHEN COALESCE(h.failing_checks,0) > 0 THEN 'failing'
		            WHEN COALESCE(h.run_checks,0) = 0 THEN 'pending'
		            ELSE 'healthy' END
		FROM assets a LEFT JOIN asset_health h ON h.asset_id = a.id`)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	var list []*assetInfo
	byID := map[int64]*assetInfo{}
	byFQN := map[string]int64{}
	for rows.Next() {
		ai := &assetInfo{}
		var typ string
		if err := rows.Scan(&ai.ID, &ai.Namespace, &ai.Name, &typ, &ai.Owner, &ai.Visibility, &ai.Health); err != nil {
			return nil, nil, nil, err
		}
		ai.Type = catalog.AssetType(typ)
		ai.FQN = ai.Namespace + "." + ai.Name
		list = append(list, ai)
		byID[ai.ID] = ai
		byFQN[strings.ToLower(ai.FQN)] = ai.ID
	}
	return list, byID, byFQN, rows.Err()
}

type edgeRow struct {
	ID                   int64
	SrcID, DstID         int64
	SrcColumn, DstColumn string
	Kind, Transform      string
}

func (s *Store) loadEdges(ctx context.Context) ([]edgeRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, src_asset_id, dst_asset_id, src_column, dst_column, kind, transform FROM lineage_edges ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []edgeRow
	for rows.Next() {
		var e edgeRow
		if err := rows.Scan(&e.ID, &e.SrcID, &e.DstID, &e.SrcColumn, &e.DstColumn, &e.Kind, &e.Transform); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetLineage returns the upstream and/or downstream lineage graph around an asset.
func (s *Store) GetLineage(ctx context.Context, actor Actor, access *Access, ns, name, direction string, depth int, columns bool) (*catalog.LineageGraph, error) {
	root, err := s.GetAsset(ctx, actor, access, ns, name)
	if err != nil {
		return nil, err
	}
	direction = strings.ToLower(strings.TrimSpace(direction))
	if direction == "" {
		direction = "both"
	}
	switch direction {
	case "both", "upstream", "downstream":
	default:
		return nil, invalidf("invalid direction %q: use both, upstream or downstream", direction)
	}
	if depth == 0 {
		depth = 3
	}
	if depth < 1 || depth > 10 {
		return nil, invalidf("depth must be between 1 and 10")
	}
	_, byID, byFQN, err := s.loadAssetInfos(ctx)
	if err != nil {
		return nil, err
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	canRead := func(ai *assetInfo) bool {
		m := nsMetaFor(metas, ai.Namespace)
		return access.CanReadAsset(ai.Namespace, m.Visibility, ai.Name, ai.Visibility, ai.Owner)
	}
	rootID, ok := byFQN[strings.ToLower(root.FQN())]
	if !ok {
		return nil, notFoundf("asset %s", root.FQN())
	}
	edges, err := s.loadEdges(ctx)
	if err != nil {
		return nil, err
	}
	up := map[int64][]edgeRow{}   // dst -> incoming edges
	down := map[int64][]edgeRow{} // src -> outgoing edges
	for _, e := range edges {
		up[e.DstID] = append(up[e.DstID], e)
		down[e.SrcID] = append(down[e.SrcID], e)
	}
	depthOf := map[int64]int{rootID: 0}
	const maxGraphNodes = 200
	truncated := false
	type queueItem struct {
		id int64
		d  int
	}
	queue := []queueItem{{rootID, 0}}
	upstreamSet := map[int64]bool{}
	downstreamSet := map[int64]bool{}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.d >= depth {
			continue
		}
		if direction == "both" || direction == "upstream" {
			for _, e := range up[cur.id] {
				src := byID[e.SrcID]
				if src == nil || !canRead(src) {
					continue
				}
				if _, seen := depthOf[e.SrcID]; !seen {
					if len(depthOf) >= maxGraphNodes {
						truncated = true
						continue
					}
					if e.SrcID != rootID {
						upstreamSet[e.SrcID] = true
					}
					depthOf[e.SrcID] = cur.d + 1
					queue = append(queue, queueItem{e.SrcID, cur.d + 1})
				}
			}
		}
		if direction == "both" || direction == "downstream" {
			for _, e := range down[cur.id] {
				dst := byID[e.DstID]
				if dst == nil || !canRead(dst) {
					continue
				}
				if _, seen := depthOf[e.DstID]; !seen {
					if len(depthOf) >= maxGraphNodes {
						truncated = true
						continue
					}
					if e.DstID != rootID {
						downstreamSet[e.DstID] = true
					}
					depthOf[e.DstID] = cur.d + 1
					queue = append(queue, queueItem{e.DstID, cur.d + 1})
				}
			}
		}
	}
	// Mark the root as reachable in both directions when it has such edges.
	graph := &catalog.LineageGraph{Root: root.FQN(), Direction: direction, Depth: depth, Columns: columns, Generated: time.Now().UTC(), Truncated: truncated}
	graph.Nodes = []catalog.GraphNode{}
	graph.Edges = []catalog.LineageEdge{}
	// Nodes
	for id, d := range depthOf {
		ai := byID[id]
		if ai == nil {
			continue
		}
		// Upstream nodes get negative depth so the UI can place them left of the root.
		if _, isUp := upstreamSet[id]; isUp && !downstreamSet[id] {
			d = -d
		}
		graph.Nodes = append(graph.Nodes, catalog.GraphNode{Asset: ai.FQN, Namespace: ai.Namespace, Name: ai.Name, Type: ai.Type, Health: ai.Health, Owner: ai.Owner, Depth: d})
	}
	sort.Slice(graph.Nodes, func(i, j int) bool {
		di, dj := abs(graph.Nodes[i].Depth), abs(graph.Nodes[j].Depth)
		if di != dj {
			return di < dj
		}
		return graph.Nodes[i].Asset < graph.Nodes[j].Asset
	})
	// Edges between visited nodes.
	for _, e := range edges {
		if _, ok := depthOf[e.SrcID]; !ok {
			continue
		}
		if _, ok := depthOf[e.DstID]; !ok {
			continue
		}
		if e.Kind == catalog.EdgeColumn && !columns {
			continue
		}
		src, dst := byID[e.SrcID], byID[e.DstID]
		le := catalog.LineageEdge{ID: e.ID, Source: src.FQN, Target: dst.FQN, Kind: e.Kind, Transform: e.Transform}
		if e.Kind != catalog.EdgeTable {
			if columns {
				le.SourceColumn = e.SrcColumn
				le.TargetColumn = e.DstColumn
			}
		}
		if e.Kind == catalog.EdgeTable {
			// Collapse duplicate table edges implied by multiple column edges is not needed:
			// table edges are stored separately and unique.
		}
		graph.Edges = append(graph.Edges, le)
	}
	sort.Slice(graph.Edges, func(i, j int) bool {
		if graph.Edges[i].Source != graph.Edges[j].Source {
			return graph.Edges[i].Source < graph.Edges[j].Source
		}
		if graph.Edges[i].Target != graph.Edges[j].Target {
			return graph.Edges[i].Target < graph.Edges[j].Target
		}
		if graph.Edges[i].Kind != graph.Edges[j].Kind {
			return graph.Edges[i].Kind < graph.Edges[j].Kind
		}
		if graph.Edges[i].SourceColumn != graph.Edges[j].SourceColumn {
			return graph.Edges[i].SourceColumn < graph.Edges[j].SourceColumn
		}
		return graph.Edges[i].TargetColumn < graph.Edges[j].TargetColumn
	})
	for id := range upstreamSet {
		if ai := byID[id]; ai != nil {
			graph.Upstream = append(graph.Upstream, ai.FQN)
		}
	}
	for id := range downstreamSet {
		if ai := byID[id]; ai != nil {
			graph.Downstream = append(graph.Downstream, ai.FQN)
		}
	}
	sort.Strings(graph.Upstream)
	sort.Strings(graph.Downstream)
	graph.Stats = map[string]int{"nodes": len(graph.Nodes), "edges": len(graph.Edges)}
	return graph, nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// LineageEdgeCount returns the number of stored lineage edges.
func (s *Store) LineageEdgeCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM lineage_edges`).Scan(&n)
	return n, err
}

// RefEdge is a foreign-key lineage reference from a parent column to a child column.
type RefEdge struct {
	SrcNamespace string
	SrcName      string
	SrcColumn    string
	DstColumn    string
}

// ReplaceReferenceEdges replaces the foreign-key reference edges pointing into
// dstNS.dstName. Parent assets that are not registered are skipped.
func (s *Store) ReplaceReferenceEdges(ctx context.Context, actor Actor, dstNS, dstName string, refs []RefEdge) (int, error) {
	added := 0
	err := s.tx(ctx, func(tx *sql.Tx) error {
		dst, err := getAssetTx(ctx, tx, dstNS, dstName)
		if err != nil {
			return err
		}
		if dst == nil {
			return notFoundf("asset %s.%s", dstNS, dstName)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM lineage_edges WHERE dst_asset_id = ? AND kind = ?`, dst.ID, catalog.EdgeReference); err != nil {
			return err
		}
		now := s.nowStr()
		for _, r := range refs {
			if strings.TrimSpace(r.SrcColumn) == "" || strings.TrimSpace(r.DstColumn) == "" {
				continue
			}
			src, err := getAssetTx(ctx, tx, r.SrcNamespace, r.SrcName)
			if err != nil {
				return err
			}
			if src == nil || src.ID == dst.ID {
				continue
			}
			res, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO lineage_edges (src_asset_id, dst_asset_id, src_column, dst_column, kind, transform, created_at) VALUES (?,?,?,?,?,?,?)`,
				src.ID, dst.ID, strings.ToLower(r.SrcColumn), strings.ToLower(r.DstColumn), catalog.EdgeReference, "", now)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				added += int(n)
			}
		}
		if added == 0 {
			return nil
		}
		return s.auditTx(ctx, tx, actor, "lineage.references", "asset", dst.FQN(), map[string]any{"referenceEdges": added}, actor.IP)
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}
