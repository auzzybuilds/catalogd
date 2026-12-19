// Package importer scans SQLite and PostgreSQL databases and registers their
// tables, columns, primary keys, descriptions and foreign keys as catalog
// assets with foreign-key lineage.
package importer

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/auzzybuilds/catalogd/internal/catalog"
	"github.com/auzzybuilds/catalogd/internal/store"
)

// ForeignKey is one foreign key constraint (single or composite column group).
type ForeignKey struct {
	Name       string   `json:"name,omitempty"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"refSchema"`
	RefTable   string   `json:"refTable"`
	RefColumns []string `json:"refColumns"`
}

// Table is an introspected database table or view.
type Table struct {
	Schema      string            `json:"schema"`
	Name        string            `json:"name"`
	Kind        string            `json:"kind"` // table | view
	Description string            `json:"description"`
	Columns     []catalog.Column  `json:"columns"`
	ForeignKeys []ForeignKey      `json:"foreignKeys,omitempty"`
	Properties  map[string]string `json:"properties,omitempty"`
}

// Options controls how scanned tables are registered.
type Options struct {
	Namespace string // when set, every table is registered in this namespace
	Owner     string // asset owner; defaults to the acting user
	DryRun    bool   // scan only, do not write to the catalog
	Driver    string // source driver label (sqlite, postgres); echoed in the result
}

// Result summarizes an import run.
type Result struct {
	Driver          string   `json:"driver"`
	Tables          int      `json:"tables"`
	Columns         int      `json:"columns"`
	AssetsCreated   int      `json:"assetsCreated"`
	AssetsUpdated   int      `json:"assetsUpdated"`
	AssetsUnchanged int      `json:"assetsUnchanged"`
	ReferenceEdges  int      `json:"referenceEdges"`
	Namespaces      []string `json:"namespaces"`
	Assets          []string `json:"assets"`
	Scanned         []Table  `json:"scanned,omitempty"`
}

// ScanSQLite introspects a SQLite database file.
func ScanSQLite(ctx context.Context, path string) ([]Table, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("sqlite path is required")
	}
	dsn := "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}
	return scanSQLiteDB(ctx, db)
}

func scanSQLiteDB(ctx context.Context, db *sql.DB) ([]Table, error) {
	rows, err := db.QueryContext(ctx, `SELECT name, type, sql FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list sqlite tables: %w", err)
	}
	type rawTable struct {
		name, typ, ddl string
	}
	var raw []rawTable
	for rows.Next() {
		var r rawTable
		var ddl sql.NullString
		if err := rows.Scan(&r.name, &r.typ, &ddl); err != nil {
			rows.Close()
			return nil, err
		}
		r.ddl = ddl.String
		raw = append(raw, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Table
	for _, r := range raw {
		up := strings.ToUpper(strings.TrimSpace(r.ddl))
		if strings.HasPrefix(up, "CREATE VIRTUAL TABLE") {
			continue // FTS shadow tables and other virtual tables
		}
		t := Table{Name: r.name, Kind: r.typ, Properties: map[string]string{}}
		if t.Kind == "view" {
			t.Properties["sql"] = strings.TrimSpace(r.ddl)
		}
		ci, err := db.QueryContext(ctx, `PRAGMA table_info(`+quoteSQLiteIdent(r.name)+`)`)
		if err != nil {
			return nil, fmt.Errorf("table_info %s: %w", r.name, err)
		}
		for ci.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt sql.NullString
			if err := ci.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				ci.Close()
				return nil, err
			}
			c := catalog.Column{Name: name, Type: strings.TrimSpace(ctype), Nullable: notnull == 0, PrimaryKey: pk > 0, Ordinal: cid + 1}
			// The column description preserves the SQL default so catalog users
			// can see it next to the type.
			if dflt.Valid && strings.TrimSpace(dflt.String) != "" {
				c.Description = "Default: " + dflt.String
			}
			if c.Type == "" {
				c.Type = "any"
			}
			if pk > 0 {
				c.Nullable = false
			}
			t.Columns = append(t.Columns, c)
		}
		ci.Close()
		if err := ci.Err(); err != nil {
			return nil, err
		}
		fks, err := sqliteForeignKeys(ctx, db, r.name)
		if err != nil {
			return nil, err
		}
		t.ForeignKeys = fks
		out = append(out, t)
	}
	return out, nil
}

func quoteSQLiteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func sqliteForeignKeys(ctx context.Context, db *sql.DB, table string) ([]ForeignKey, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_list(`+quoteSQLiteIdent(table)+`)`)
	if err != nil {
		return nil, fmt.Errorf("foreign_key_list %s: %w", table, err)
	}
	defer rows.Close()
	type fkRow struct {
		id, seq  int
		refTable string
		from, to sql.NullString
	}
	var order []int
	byID := map[int]*ForeignKey{}
	// PRAGMA foreign_key_list columns: id, seq, table, from, to, on_update, on_delete, match
	for rows.Next() {
		var r fkRow
		var onUpdate, onDelete, match string
		if err := rows.Scan(&r.id, &r.seq, &r.refTable, &r.from, &r.to, &onUpdate, &onDelete, &match); err != nil {
			return nil, err
		}
		fk, ok := byID[r.id]
		if !ok {
			fk = &ForeignKey{RefTable: r.refTable}
			byID[r.id] = fk
			order = append(order, r.id)
		}
		fk.Columns = append(fk.Columns, r.from.String)
		refCol := r.to.String
		if refCol == "" {
			refCol = r.from.String // SQLite allows omitting the parent column (references PK)
		}
		fk.RefColumns = append(fk.RefColumns, refCol)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Ints(order)
	var out []ForeignKey
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

// ScanPostgres introspects a PostgreSQL database. schemaFilter, when non-empty,
// limits the scan to one schema.
func ScanPostgres(ctx context.Context, dsn, schemaFilter string) ([]Table, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("postgres DSN is required")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return nil, fmt.Errorf("connect postgres database: %w", err)
	}
	return scanPostgresDB(ctx, db, schemaFilter)
}

func scanPostgresDB(ctx context.Context, db *sql.DB, schemaFilter string) ([]Table, error) {
	q := `SELECT n.nspname, c.relname,
		CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'view' ELSE 'table' END AS kind,
		COALESCE(obj_description(c.oid, 'pg_class'), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r','p','v','m','f')
		  AND n.nspname NOT IN ('pg_catalog','information_schema')
		  AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'`
	var args []any
	if schemaFilter != "" {
		q += ` AND n.nspname = $1`
		args = append(args, schemaFilter)
	}
	q += ` ORDER BY n.nspname, c.relname`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list postgres tables: %w", err)
	}
	var out []Table
	for rows.Next() {
		var t Table
		if err := rows.Scan(&t.Schema, &t.Name, &t.Kind, &t.Description); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	colQuery := `SELECT a.attname, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
		COALESCE(col_description(c.oid, a.attnum), ''), a.attnum,
		EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = c.oid AND i.indisprimary AND a.attnum = ANY(i.indkey))
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`
	fkQuery := `SELECT con.conname, a.attname, fn.nspname, fc.relname, af.attname, k.ord
		FROM pg_constraint con
		JOIN pg_class c ON c.oid = con.conrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_class fc ON fc.oid = con.confrelid
		JOIN pg_namespace fn ON fn.oid = fc.relnamespace
		JOIN LATERAL unnest(con.conkey, con.confkey) WITH ORDINALITY AS k(col1, col2, ord) ON true
		JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.col1
		JOIN pg_attribute af ON af.attrelid = con.confrelid AND af.attnum = k.col2
		WHERE con.contype = 'f' AND n.nspname = $1 AND c.relname = $2
		ORDER BY con.conname, k.ord`
	for i := range out {
		t := &out[i]
		cr, err := db.QueryContext(ctx, colQuery, t.Schema, t.Name)
		if err != nil {
			return nil, fmt.Errorf("columns for %s.%s: %w", t.Schema, t.Name, err)
		}
		ord := 0
		for cr.Next() {
			var c catalog.Column
			var attnum int
			var pk bool
			if err := cr.Scan(&c.Name, &c.Type, &c.Nullable, &c.Description, &attnum, &pk); err != nil {
				cr.Close()
				return nil, err
			}
			ord++
			c.Ordinal = ord
			c.PrimaryKey = pk
			if pk {
				c.Nullable = false
			}
			t.Columns = append(t.Columns, c)
		}
		cr.Close()
		if err := cr.Err(); err != nil {
			return nil, err
		}
		fr, err := db.QueryContext(ctx, fkQuery, t.Schema, t.Name)
		if err != nil {
			return nil, fmt.Errorf("foreign keys for %s.%s: %w", t.Schema, t.Name, err)
		}
		var order []string
		byName := map[string]*ForeignKey{}
		for fr.Next() {
			var conName, col, refSchema, refTable, refCol string
			var ord2 int
			if err := fr.Scan(&conName, &col, &refSchema, &refTable, &refCol, &ord2); err != nil {
				fr.Close()
				return nil, err
			}
			fk, ok := byName[conName]
			if !ok {
				fk = &ForeignKey{Name: conName, RefSchema: refSchema, RefTable: refTable}
				byName[conName] = fk
				order = append(order, conName)
			}
			fk.Columns = append(fk.Columns, col)
			fk.RefColumns = append(fk.RefColumns, refCol)
		}
		fr.Close()
		if err := fr.Err(); err != nil {
			return nil, err
		}
		for _, n := range order {
			t.ForeignKeys = append(t.ForeignKeys, *byName[n])
		}
	}
	return out, nil
}

// Apply registers scanned tables in the catalog. Existing assets are updated
// only when their columns or description changed.
func Apply(ctx context.Context, st *store.Store, actor store.Actor, tables []Table, opts Options) (*Result, error) {
	res := &Result{Driver: opts.Driver, Tables: len(tables), Assets: []string{}, Namespaces: []string{}}
	access, err := st.AccessFor(ctx, actor)
	if err != nil {
		return nil, err
	}
	nsSet := map[string]bool{}
	owner := strings.TrimSpace(opts.Owner)
	if owner == "" {
		owner = actor.Username
	}
	// Prepare asset inputs first so dry runs and validation errors don't leave partial state.
	type prepared struct {
		table Table
		ns    string
		name  string
		asset *catalog.Asset
	}
	var prepped []prepared
	for _, t := range tables {
		ns := opts.Namespace
		if ns == "" {
			if t.Schema != "" {
				ns = t.Schema
			} else {
				ns = catalog.DefaultNamespace
			}
		}
		ns = strings.ToLower(ns)
		name := t.Name
		if err := catalog.ValidateNamespace(ns); err != nil {
			res.Scanned = append(res.Scanned, t)
			return nil, fmt.Errorf("table %s.%s: %w", t.Schema, t.Name, err)
		}
		if err := catalog.ValidateName(name); err != nil {
			return nil, fmt.Errorf("table %s.%s: %w", t.Schema, t.Name, err)
		}
		cols, err := catalog.ValidateColumns(t.Columns)
		if err != nil {
			return nil, fmt.Errorf("table %s.%s: %w", t.Schema, t.Name, err)
		}
		if len(cols) == 0 {
			return nil, fmt.Errorf("table %s.%s: no columns found", t.Schema, t.Name)
		}
		t.Columns = cols
		res.Columns += len(cols)
		if opts.DryRun {
			res.Scanned = append(res.Scanned, t)
		}
		prepped = append(prepped, prepared{table: t, ns: ns, name: name})
		if !nsSet[ns] {
			nsSet[ns] = true
			res.Namespaces = append(res.Namespaces, ns)
		}
	}
	if opts.DryRun {
		// Dry runs compare against the catalog without writing anything so the
		// caller sees exactly which assets and reference edges an import would
		// create, change or leave alone.
		imported := map[string]bool{}
		for _, p := range prepped {
			imported[p.ns+"."+strings.ToLower(p.name)] = true
		}
		for _, p := range prepped {
			existing, err := st.GetAssetRaw(ctx, p.ns, p.name)
			if err != nil && !isNotFound(err) {
				return nil, err
			}
			switch {
			case existing == nil:
				res.AssetsCreated++
			case existing.Description == importDescription(p.table) && columnsEqual(existing.Columns, p.table.Columns):
				res.AssetsUnchanged++
			default:
				res.AssetsUpdated++
			}
			res.Assets = append(res.Assets, p.ns+"."+p.name)
			for _, fk := range p.table.ForeignKeys {
				refNS := refNamespace(opts, fk)
				if !imported[refNS+"."+strings.ToLower(fk.RefTable)] {
					if _, err := st.GetAssetRaw(ctx, refNS, fk.RefTable); err != nil && isNotFound(err) {
						continue
					}
				}
				for i := range fk.Columns {
					if i < len(fk.RefColumns) {
						res.ReferenceEdges++
					}
				}
			}
		}
		sort.Strings(res.Namespaces)
		sort.Strings(res.Assets)
		return res, nil
	}
	// Foreign-key lineage is applied after every asset exists so a table can
	// reference a parent that sorts after it alphabetically.
	type pendingRef struct {
		ns, name string
		refs     []store.RefEdge
	}
	var pending []pendingRef
	for i := range prepped {
		p := &prepped[i]
		existing, err := st.GetAssetRaw(ctx, p.ns, p.name)
		if err != nil && !isNotFound(err) {
			return nil, err
		}
		desc := importDescription(p.table)
		if existing == nil {
			// Visibility is left to the store: assets created in a restricted
			// namespace inherit restricted visibility, everything else is public.
			in := catalog.AssetInput{
				Namespace: p.ns, Name: p.name, Type: catalog.TypeTable, Description: desc, Owner: owner,
				Tags: []string{"imported"}, Columns: p.table.Columns, Format: p.table.Kind,
			}
			if _, err := st.CreateAsset(ctx, actor, access, in); err != nil {
				return nil, fmt.Errorf("register %s.%s: %w", p.ns, p.name, err)
			}
			res.AssetsCreated++
		} else {
			same := existing.Description == desc && columnsEqual(existing.Columns, p.table.Columns)
			if !same {
				patch := catalog.AssetPatch{Columns: &p.table.Columns, Message: "Re-imported from database"}
				if existing.Description != desc {
					patch.Description = &desc
				}
				if _, err := st.UpdateAsset(ctx, actor, access, p.ns, p.name, patch); err != nil {
					return nil, fmt.Errorf("update %s.%s: %w", p.ns, p.name, err)
				}
				res.AssetsUpdated++
			} else {
				res.AssetsUnchanged++
			}
		}
		fqn := p.ns + "." + p.name
		res.Assets = append(res.Assets, fqn)
		if refs := collectRefs(opts, p.table); len(refs) > 0 {
			pending = append(pending, pendingRef{ns: p.ns, name: p.name, refs: refs})
		}
	}
	for _, pr := range pending {
		n, err := st.ReplaceReferenceEdges(ctx, actor, pr.ns, pr.name, pr.refs)
		if err != nil {
			return nil, fmt.Errorf("foreign keys for %s.%s: %w", pr.ns, pr.name, err)
		}
		res.ReferenceEdges += n
	}
	sort.Strings(res.Namespaces)
	sort.Strings(res.Assets)
	_ = st.RecordAudit(ctx, actor, "import.run", "import", strings.Join(res.Namespaces, ","), map[string]any{
		"tables": res.Tables, "columns": res.Columns, "created": res.AssetsCreated, "updated": res.AssetsUpdated, "unchanged": res.AssetsUnchanged, "referenceEdges": res.ReferenceEdges,
	})
	return res, nil
}

// refNamespace resolves the namespace a foreign-key target lives in.
func refNamespace(opts Options, fk ForeignKey) string {
	refNS := opts.Namespace
	if refNS == "" {
		if fk.RefSchema != "" {
			refNS = fk.RefSchema
		} else {
			refNS = catalog.DefaultNamespace
		}
	}
	return strings.ToLower(refNS)
}

// collectRefs turns a table's foreign keys into reference edges
// (parent column -> child column).
func collectRefs(opts Options, t Table) []store.RefEdge {
	var refs []store.RefEdge
	for _, fk := range t.ForeignKeys {
		refNS := refNamespace(opts, fk)
		for i := range fk.Columns {
			if i >= len(fk.RefColumns) {
				break
			}
			refs = append(refs, store.RefEdge{SrcNamespace: refNS, SrcName: fk.RefTable, SrcColumn: fk.RefColumns[i], DstColumn: fk.Columns[i]})
		}
	}
	return refs
}

// importDescription returns the description an imported asset gets when the
// source table carries none.
func importDescription(t Table) string {
	desc := strings.TrimSpace(t.Description)
	if desc == "" {
		desc = fmt.Sprintf("Imported %s from %s", t.Kind, driverLabel(t))
	}
	return desc
}

func driverLabel(t Table) string {
	if t.Kind == "view" {
		return "view"
	}
	return "database table"
}

func isNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not found")
}

func columnsEqual(a, b []catalog.Column) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Type != b[i].Type || a[i].Description != b[i].Description || a[i].Nullable != b[i].Nullable || a[i].PrimaryKey != b[i].PrimaryKey {
			return false
		}
	}
	return true
}
