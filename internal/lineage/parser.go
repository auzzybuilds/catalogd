package lineage

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var errSkipStatement = errors.New("statement does not produce lineage")

// keywords is the set of reserved words that cannot be bare column references.
// Non-reserved words that are common column names (date, type, status, name,
// value, user, ...) are deliberately not listed.
var keywords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true, "GROUP": true, "BY": true, "HAVING": true,
	"ORDER": true, "LIMIT": true, "OFFSET": true, "FETCH": true, "JOIN": true, "INNER": true,
	"LEFT": true, "RIGHT": true, "FULL": true, "OUTER": true, "CROSS": true, "NATURAL": true,
	"ON": true, "USING": true, "AS": true, "AND": true, "OR": true, "NOT": true, "NULL": true,
	"IS": true, "IN": true, "LIKE": true, "ILIKE": true, "SIMILAR": true, "BETWEEN": true,
	"CASE": true, "WHEN": true, "THEN": true, "ELSE": true, "END": true, "DISTINCT": true,
	"UNION": true, "INTERSECT": true, "EXCEPT": true, "WITH": true, "OVER": true,
	"PARTITION": true, "ASC": true, "DESC": true, "NULLS": true, "FIRST": true, "LAST": true,
	"TRUE": true, "FALSE": true, "EXISTS": true, "CAST": true, "INTERVAL": true,
	"CURRENT_DATE": true, "CURRENT_TIMESTAMP": true, "CURRENT_TIME": true, "CURRENT_USER": true,
	"LATERAL": true, "WINDOW": true, "FILTER": true, "WITHIN": true, "ROWS": true, "RANGE": true,
	"GROUPS": true, "UNBOUNDED": true, "PRECEDING": true, "FOLLOWING": true, "CURRENT": true,
	"ROW": true, "ESCAPE": true, "COLLATE": true, "AT": true, "ZONE": true, "EXTRACT": true,
	"TRIM": true, "BOTH": true, "LEADING": true, "TRAILING": true, "POSITION": true,
	"SUBSTRING": true, "FOR": true, "NEXT": true, "ONLY": true, "TIES": true, "RECURSIVE": true,
	"MATERIALIZED": true, "VALUES": true, "SET": true, "RETURNING": true, "CONFLICT": true,
	"DO": true, "NOTHING": true, "UPDATE": true, "DELETE": true, "INSERT": true, "INTO": true,
	"CREATE": true, "TABLE": true, "VIEW": true, "IF": true, "REPLACE": true, "TEMP": true,
	"TEMPORARY": true, "UNIQUE": true, "PRIMARY": true, "FOREIGN": true, "REFERENCES": true,
	"CHECK": true, "DEFAULT": true, "CONSTRAINT": true, "OVERWRITE": true, "QUALIFY": true,
	"REAL": true, "DOUBLE": true, "PRECISION": true, "VARYING": true, "CHARACTER": true,
	"SIMILAR_ESCAPE": true, "UNKNOWN": true, "ISNULL": true, "NOTNULL": true, "OVERLAPS": true,
}

// typeContinuation are words that can continue a type name after "::".
var typeContinuation = map[string]bool{
	"PRECISION": true, "VARYING": true, "ZONE": true, "UNSIGNED": true, "SIGNED": true,
	"WITHOUT": true,
}

// typedLiteralPrefixes are words that turn the following string into a literal.
var typedLiteralPrefixes = map[string]bool{
	"DATE": true, "TIMESTAMP": true, "TIME": true, "DATETIME": true, "JSON": true, "JSONB": true,
	"BYTES": true, "BIGNUMERIC": true, "DECIMAL": true, "NUMERIC": true, "UUID": true,
}

// timeUnitWords are skipped after INTERVAL '...'.
var timeUnitWords = map[string]bool{
	"YEAR": true, "YEARS": true, "MONTH": true, "MONTHS": true, "WEEK": true, "WEEKS": true,
	"DAY": true, "DAYS": true, "HOUR": true, "HOURS": true, "MINUTE": true, "MINUTES": true,
	"SECOND": true, "SECONDS": true, "MILLISECOND": true, "MILLISECONDS": true,
	"MICROSECOND": true, "MICROSECONDS": true, "QUARTER": true, "QUARTERS": true,
	"DECADE": true, "DECADES": true, "CENTURY": true, "CENTURIES": true,
}

// clauseStop are keywords that end a SELECT list or FROM item at depth 0.
var clauseStop = map[string]bool{
	"FROM": true, "WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true,
	"OFFSET": true, "FETCH": true, "UNION": true, "INTERSECT": true, "EXCEPT": true,
	"WINDOW": true, "QUALIFY": true, "INTO": true, "FOR": true, "RETURNING": true,
}

// nonAlias are keywords that cannot be an implicit alias.
var nonAlias = map[string]bool{
	"FROM": true, "WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true,
	"OFFSET": true, "FETCH": true, "UNION": true, "INTERSECT": true, "EXCEPT": true,
	"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "FULL": true, "CROSS": true,
	"NATURAL": true, "OUTER": true, "ON": true, "USING": true, "WINDOW": true, "QUALIFY": true,
	"SET": true, "VALUES": true, "RETURNING": true, "FOR": true, "INTO": true, "LATERAL": true,
	"AS": true, "WITH": true, "WHEN": true, "THEN": true, "ELSE": true, "END": true, "AND": true,
	"OR": true, "NOT": true, "SELECT": true, "CREATE": true, "INSERT": true, "UPDATE": true,
	"DELETE": true, "DEFAULT": true, "SELECT.": true,
}

type colRef struct {
	NS     string
	Name   string
	Column string
}

func (c colRef) key() string { return c.NS + "\x00" + c.Name + "\x00" + c.Column }

type selectItem struct {
	Name      string
	Refs      []colRef
	Wildcards []colRef // entries with Column == "*" (or "*" for unknown)
	Expr      string
	Direct    bool
	Star      bool // SELECT * / alias.* over relations with unknown columns
}

type derived struct {
	items   []selectItem
	unknown bool // opaque relation (table function): columns exist but lineage is unknown
}

func (d *derived) clone() *derived {
	if d == nil {
		return nil
	}
	c := &derived{unknown: d.unknown, items: make([]selectItem, len(d.items))}
	copy(c.items, d.items)
	return c
}

// lookup resolves a column of a derived relation. It reports whether the
// column is known and whether it passes through a source column unchanged.
func (d *derived) lookup(col string) (refs []colRef, direct bool, expr string, found bool) {
	if d == nil || d.unknown {
		return nil, false, "", false
	}
	for _, it := range d.items {
		if !it.Star && strings.EqualFold(it.Name, col) {
			return append([]colRef(nil), it.Refs...), it.Direct, it.Expr, true
		}
	}
	// Column not listed explicitly: it may pass through a star item.
	lc := strings.ToLower(col)
	for _, it := range d.items {
		if !it.Star {
			continue
		}
		for _, w := range it.Wildcards {
			if w.Column == "*" || w.Column == "" {
				refs = append(refs, colRef{NS: w.NS, Name: w.Name, Column: lc})
			} else if strings.EqualFold(w.Column, col) {
				refs = append(refs, colRef{NS: w.NS, Name: w.Name, Column: w.Column})
			}
		}
	}
	if len(refs) > 0 {
		return refs, true, col, true
	}
	return nil, false, "", false
}

func (d *derived) allRefs() []colRef {
	if d == nil {
		return nil
	}
	var out []colRef
	for _, it := range d.items {
		out = append(out, it.Refs...)
	}
	return dedupeRefs(out)
}

func (d *derived) hasNamedItems() bool {
	if d == nil {
		return false
	}
	for _, it := range d.items {
		if !it.Star {
			return true
		}
	}
	return false
}

func dedupeRefs(in []colRef) []colRef {
	seen := make(map[string]bool, len(in))
	out := make([]colRef, 0, len(in))
	for _, r := range in {
		k := r.key()
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, r)
	}
	return out
}

type relation struct {
	alias string
	base  *TableRef
	sub   *derived
}

func (r *relation) colRef(col string) (refs []colRef, direct bool, expr string) {
	lc := strings.ToLower(col)
	if r.base != nil {
		return []colRef{{NS: r.base.Namespace, Name: r.base.Name, Column: lc}}, true, col
	}
	if r.sub != nil {
		rs, d, ex, ok := r.sub.lookup(col)
		if !ok {
			return nil, false, ""
		}
		if len(rs) == 1 {
			return rs, d, ex
		}
		return rs, false, ex
	}
	return nil, false, ""
}

type queryScope struct {
	ctes      map[string]*derived
	defaultNS string
	tables    []TableRef
	seen      map[string]bool
}

func newScope(defaultNS string) *queryScope {
	return &queryScope{ctes: map[string]*derived{}, defaultNS: defaultNS, seen: map[string]bool{}}
}

func (s *queryScope) addTable(ns, name string) TableRef {
	t := TableRef{Namespace: ns, Name: name}
	if !s.seen[t.FQN()] {
		s.seen[t.FQN()] = true
		s.tables = append(s.tables, t)
	}
	return t
}

type selectContext struct {
	scope     *queryScope
	relations []*relation
	using     map[string][]*relation
}

type rawItem struct {
	star     bool
	starQual string // qualifier for alias.* ("" for bare *)
	exprToks []token
	alias    string
	hasAlias bool
	text     string
	start    int
	end      int
	pos      token
}

type parser struct {
	toks []token
	pos  int
	src  string
}

func (p *parser) cur() token {
	if p.pos >= len(p.toks) {
		return token{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *parser) peek(n int) token {
	i := p.pos + n
	if i >= len(p.toks) || i < 0 {
		return token{kind: tokEOF}
	}
	return p.toks[i]
}

func (p *parser) next() token {
	t := p.cur()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *parser) isKw(kw string) bool { return p.cur().isKeyword(kw) }

func (p *parser) acceptKw(kw string) bool {
	if p.isKw(kw) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectKw(kw string) error {
	if !p.acceptKw(kw) {
		return p.errAt(p.cur(), "expected %s", kw)
	}
	return nil
}

func (p *parser) isSym(s string) bool { return p.cur().isSymbol(s) }

func (p *parser) isSymbol(s string) bool { return p.cur().isSymbol(s) }

func (p *parser) acceptSym(s string) bool {
	if p.isSym(s) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectSym(s string) error {
	if !p.acceptSym(s) {
		return p.errAt(p.cur(), "expected %q", s)
	}
	return nil
}

func posLine(pos int) int { return pos / 100000 }
func posCol(pos int) int  { return pos % 100000 }

func (p *parser) errAt(t token, format string, args ...any) error {
	if t.kind == tokEOF {
		return fmt.Errorf("line %d, column %d: %s: unexpected end of input", posLine(t.pos), posCol(t.pos), fmt.Sprintf(format, args...))
	}
	return fmt.Errorf("line %d, column %d: %s (near %q)", posLine(t.pos), posCol(t.pos), fmt.Sprintf(format, args...), t.val)
}

// ---------------------------------------------------------------------------
// Script and statement level
// ---------------------------------------------------------------------------

func (p *parser) parseScript(defaultNS string) ([]Statement, error) {
	var out []Statement
	for {
		for p.acceptSym(";") {
		}
		if p.cur().kind == tokEOF {
			break
		}
		startTok := p.cur()
		scope := newScope(defaultNS)
		stmt, err := p.parseStatement(scope)
		if errors.Is(err, errSkipStatement) {
			p.skipToSemicolon()
			continue
		}
		if err != nil {
			return nil, err
		}
		// Statement must end with ';' or EOF.
		if !p.isSym(";") && p.cur().kind != tokEOF {
			return nil, p.errAt(p.cur(), "unexpected token after statement")
		}
		endTok := p.toks[p.pos-1]
		if endTok.kind == tokEOF || endTok.isSymbol(";") {
			endTok = p.toks[p.pos-2]
		}
		stmt.SQL = strings.TrimSpace(p.src[startTok.start:endTok.end])
		stmt.Position = posLine(startTok.pos)
		stmt.Tables = scope.tables
		if stmt.Tables == nil {
			stmt.Tables = []TableRef{}
		}
		out = append(out, *stmt)
		p.acceptSym(";")
	}
	return out, nil
}

func (p *parser) skipToSemicolon() {
	depth := 0
	for p.cur().kind != tokEOF {
		t := p.next()
		if t.isSymbol("(") {
			depth++
		} else if t.isSymbol(")") {
			if depth > 0 {
				depth--
			}
		} else if t.isSymbol(";") && depth == 0 {
			return
		}
	}
}

func (p *parser) parseStatement(scope *queryScope) (*Statement, error) {
	// WITH ... prefix
	if p.isKw("WITH") {
		if err := p.parseWith(scope); err != nil {
			return nil, err
		}
	}
	switch {
	case p.isKw("SELECT") || p.isSym("("):
		d, err := p.parseQuery(scope)
		if err != nil {
			return nil, err
		}
		return statementFromSelect(KindSelect, nil, nil, d), nil
	case p.isKw("CREATE"):
		return p.parseCreate(scope)
	case p.isKw("INSERT"):
		return p.parseInsert(scope)
	default:
		if p.cur().kind == tokEOF || p.isSym(";") {
			return nil, errSkipStatement
		}
		return nil, errSkipStatement
	}
}

// parseWith parses a WITH clause and registers CTEs in scope.
func (p *parser) parseWith(scope *queryScope) error {
	if err := p.expectKw("WITH"); err != nil {
		return err
	}
	recursive := p.acceptKw("RECURSIVE")
	for {
		nameTok := p.cur()
		if nameTok.kind != tokIdent && nameTok.kind != tokQuotedIdent {
			return p.errAt(nameTok, "expected CTE name")
		}
		p.next()
		name := strings.ToLower(nameTok.val)
		var colAliases []string
		if p.acceptSym("(") {
			for {
				ct := p.cur()
				if ct.kind != tokIdent && ct.kind != tokQuotedIdent {
					return p.errAt(ct, "expected CTE column name")
				}
				p.next()
				colAliases = append(colAliases, strings.ToLower(ct.val))
				if p.acceptSym(",") {
					continue
				}
				break
			}
			if err := p.expectSym(")"); err != nil {
				return err
			}
		}
		if err := p.expectKw("AS"); err != nil {
			return err
		}
		p.acceptKw("NOT")
		p.acceptKw("MATERIALIZED")
		if err := p.expectSym("("); err != nil {
			return err
		}
		// Pre-register for recursive CTEs so self references resolve to an opaque relation.
		scope.ctes[name] = &derived{unknown: true}
		_ = recursive
		d, err := p.parseQuery(scope)
		if err != nil {
			return err
		}
		if err := p.expectSym(")"); err != nil {
			return err
		}
		d = d.clone()
		if len(colAliases) > 0 && !d.unknown {
			renameDerivedColumns(d, colAliases)
		}
		scope.ctes[name] = d
		if !p.acceptSym(",") {
			break
		}
	}
	return nil
}

func renameDerivedColumns(d *derived, names []string) {
	idx := 0
	for i := range d.items {
		if d.items[i].Star {
			continue
		}
		if idx < len(names) {
			d.items[i].Name = names[idx]
		}
		idx++
	}
}

// parseQuery parses a query expression including set operations.
func (p *parser) parseQuery(scope *queryScope) (*derived, error) {
	left, err := p.parseQueryBranch(scope)
	if err != nil {
		return nil, err
	}
	for p.isKw("UNION") || p.isKw("INTERSECT") || p.isKw("EXCEPT") {
		op := p.next().upper
		if !p.acceptKw("ALL") {
			p.acceptKw("DISTINCT")
		}
		right, err := p.parseQueryBranch(scope)
		if err != nil {
			return nil, err
		}
		left = combineSetOp(op, left, right)
	}
	return left, nil
}

func (p *parser) parseQueryBranch(scope *queryScope) (*derived, error) {
	if p.isSym("(") {
		p.next()
		d, err := p.parseQuery(scope)
		if err != nil {
			return nil, err
		}
		if err := p.expectSym(")"); err != nil {
			return nil, err
		}
		p.skipTrailingQueryClauses(scope)
		return d, nil
	}
	return p.parseSelectCore(scope)
}

// skipTrailingQueryClauses handles ORDER BY / LIMIT after a parenthesized query.
func (p *parser) skipTrailingQueryClauses(scope *queryScope) {
	for p.isKw("ORDER") || p.isKw("LIMIT") || p.isKw("OFFSET") || p.isKw("FETCH") {
		if p.isKw("ORDER") {
			p.next()
			p.acceptKw("BY")
		} else {
			p.next()
		}
		p.consumeExprUntil(map[string]bool{"UNION": true, "INTERSECT": true, "EXCEPT": true}, scope)
	}
}

func combineSetOp(op string, left, right *derived) *derived {
	// Output column names come from the left branch. Column refs are merged by position.
	if left == nil {
		return right
	}
	if right == nil || right.unknown {
		return left
	}
	out := left.clone()
	if out.unknown {
		return out
	}
	// Map right items by position, ignoring star items if left has named items.
	rIdx := 0
	for i := range out.items {
		li := &out.items[i]
		// Advance to the right item at the same position.
		for rIdx < len(right.items) && right.items[rIdx].Star && !li.Star {
			rIdx++
		}
		if rIdx >= len(right.items) {
			break
		}
		ri := right.items[rIdx]
		rIdx++
		if li.Star {
			if ri.Star {
				li.Wildcards = append(li.Wildcards, ri.Wildcards...)
				li.Wildcards = dedupeWildcards(li.Wildcards)
			}
			continue
		}
		if ri.Star {
			// Right branch is SELECT *: wildcards contribute unknown columns.
			li.Wildcards = append(li.Wildcards, ri.Wildcards...)
			continue
		}
		// Set operations combine rows, not expressions. When the right branch
		// maps the output column through a different expression, the left
		// branch's expression no longer describes the column, so drop it
		// instead of attributing it to inputs from the other branch.
		if len(ri.Refs) > 0 && ri.Expr != li.Expr {
			li.Expr = ""
			li.Direct = false
		}
		li.Refs = dedupeRefs(append(li.Refs, ri.Refs...))
		li.Wildcards = dedupeWildcards(append(li.Wildcards, ri.Wildcards...))
		li.Direct = li.Direct && ri.Direct
		if li.Direct {
			li.Expr = ""
		}
	}
	return out
}

func dedupeWildcards(in []colRef) []colRef {
	seen := map[string]bool{}
	out := make([]colRef, 0, len(in))
	for _, w := range in {
		k := w.key()
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, w)
	}
	return out
}

// ---------------------------------------------------------------------------
// SELECT
// ---------------------------------------------------------------------------

func (p *parser) parseSelectCore(scope *queryScope) (*derived, error) {
	if err := p.expectKw("SELECT"); err != nil {
		return nil, err
	}
	// SELECT [ALL | DISTINCT [ON (...)]]
	if p.acceptKw("DISTINCT") {
		if p.acceptKw("ON") {
			if err := p.expectSym("("); err != nil {
				return nil, err
			}
			if err := p.skipBalanced(scope); err != nil {
				return nil, err
			}
		}
	} else {
		p.acceptKw("ALL")
	}

	rawItems, err := p.parseSelectList(scope)
	if err != nil {
		return nil, err
	}
	// Optional TOP n (T-SQL) is not supported after list; ignore INTO target.
	ctx := &selectContext{scope: scope, using: map[string][]*relation{}}
	if p.isKw("INTO") {
		// SELECT ... INTO table FROM ... : skip the INTO target name.
		p.next()
		if _, err := p.parseDottedName(); err != nil {
			return nil, err
		}
	}
	if p.acceptKw("FROM") {
		rels, err := p.parseFrom(scope, ctx)
		if err != nil {
			return nil, err
		}
		ctx.relations = rels
	}
	d, err := p.resolveSelectItems(ctx, rawItems)
	if err != nil {
		return nil, err
	}
	// Remaining clauses.
	if err := p.consumePostFromClauses(scope); err != nil {
		return nil, err
	}
	return d, nil
}

// parseSelectList reads select items up to FROM or the end of the query.
func (p *parser) parseSelectList(scope *queryScope) ([]rawItem, error) {
	var items []rawItem
	for {
		t := p.cur()
		if t.kind == tokEOF || t.isSymbol(";") || t.isSymbol(")") {
			break
		}
		if t.kind == tokIdent && clauseStop[t.upper] {
			break
		}
		if t.isSymbol(",") {
			return nil, p.errAt(t, "unexpected ',' in select list")
		}
		// Bare *
		if t.isSymbol("*") {
			p.next()
			items = append(items, rawItem{star: true, text: "*", pos: t})
			if p.acceptSym(",") {
				continue
			}
			break
		}
		// alias.* or table.*
		if (t.kind == tokIdent || t.kind == tokQuotedIdent) && !(t.kind == tokIdent && keywords[t.upper] && !isClauseStartForStar(t)) {
			if w, consumed := p.tryParseQualifiedStar(); consumed {
				_ = w
				items = append(items, w)
				if p.acceptSym(",") {
					continue
				}
				break
			}
		}
		// General expression item
		start := p.pos
		depth := 0
		for {
			c := p.cur()
			if c.kind == tokEOF {
				break
			}
			if c.isSymbol("(") {
				depth++
				p.next()
				continue
			}
			if c.isSymbol(")") {
				if depth == 0 {
					break
				}
				depth--
				p.next()
				continue
			}
			if depth == 0 {
				if c.isSymbol(",") || c.isSymbol(";") {
					break
				}
				if c.kind == tokIdent && clauseStop[c.upper] {
					break
				}
			}
			p.next()
		}
		if p.pos == start {
			return nil, p.errAt(p.cur(), "expected select item")
		}
		toks := p.toks[start:p.pos]
		item, err := splitSelectAlias(toks, p.src)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		if p.acceptSym(",") {
			// trailing comma before FROM is an error
			if p.cur().kind == tokEOF || p.isKw("FROM") || p.isSym(")") || p.isSym(";") {
				return nil, p.errAt(p.cur(), "expected select item after ','")
			}
			continue
		}
		break
	}
	if len(items) == 0 {
		return nil, p.errAt(p.cur(), "select list is empty")
	}
	return items, nil
}

func isClauseStartForStar(t token) bool {
	// A keyword token can still start an expression (e.g. CAST(...), CASE ...).
	return true
}

// tryParseQualifiedStar recognises alias.* / schema.table.*.
func (p *parser) tryParseQualifiedStar() (rawItem, bool) {
	save := p.pos
	first := p.cur()
	if first.kind != tokIdent && first.kind != tokQuotedIdent {
		return rawItem{}, false
	}
	// Look ahead: ident ('.' ident)* '.' '*'
	i := p.pos + 1
	for i+1 < len(p.toks) && p.toks[i].isSymbol(".") {
		next := p.toks[i+1]
		if next.isSymbol("*") {
			// Consume through '*'
			qual := first.val
			if i > p.pos+1 {
				qual = p.toks[i-1].val
			}
			start := p.toks[p.pos]
			end := next
			p.pos = i + 2
			return rawItem{star: true, starQual: strings.ToLower(qual), text: strings.TrimSpace(p.src[start.start:end.end]), pos: start}, true
		}
		if next.kind == tokIdent || next.kind == tokQuotedIdent {
			i += 2
			continue
		}
		break
	}
	p.pos = save
	return rawItem{}, false
}

// splitSelectAlias separates the trailing alias from the expression tokens.
func splitSelectAlias(toks []token, src string) (rawItem, error) {
	item := rawItem{pos: toks[0]}
	if len(toks) == 0 {
		return item, fmt.Errorf("empty select item")
	}
	exprEnd := len(toks) // exclusive
	depth := 0
	asIdx := -1
	for i, t := range toks {
		if t.isSymbol("(") {
			depth++
		} else if t.isSymbol(")") {
			depth--
		} else if depth == 0 && t.isKeyword("AS") {
			asIdx = i
		}
	}
	if asIdx >= 0 {
		if asIdx == 0 || asIdx+2 != len(toks) {
			if asIdx+1 < len(toks) {
				last := toks[len(toks)-1]
				if last.kind == tokIdent || last.kind == tokQuotedIdent {
					// Expression with internal AS (e.g. CAST handled by parens); accept trailing alias.
					item.alias = strings.ToLower(last.val)
					item.hasAlias = true
					exprEnd = asIdx
				} else {
					return item, fmt.Errorf("line %d: invalid alias after AS", posLine(toks[asIdx].pos))
				}
			} else {
				return item, fmt.Errorf("line %d: expected alias after AS", posLine(toks[asIdx].pos))
			}
		} else {
			a := toks[asIdx+1]
			if a.kind != tokIdent && a.kind != tokQuotedIdent {
				return item, fmt.Errorf("line %d: expected alias after AS", posLine(toks[asIdx].pos))
			}
			item.alias = strings.ToLower(a.val)
			item.hasAlias = true
			exprEnd = asIdx
		}
	} else if len(toks) >= 2 {
		last := toks[len(toks)-1]
		prev := toks[len(toks)-2]
		if (last.kind == tokIdent || last.kind == tokQuotedIdent) &&
			!(last.kind == tokIdent && (keywords[last.upper] || nonAlias[last.upper])) &&
			(prev.kind == tokIdent || prev.kind == tokQuotedIdent || prev.kind == tokString || prev.kind == tokNumber || prev.isSymbol(")") || prev.isSymbol("]")) &&
			!(prev.kind == tokIdent && (keywords[prev.upper] || nonAlias[prev.upper])) {
			item.alias = strings.ToLower(last.val)
			item.hasAlias = true
			exprEnd = len(toks) - 1
		}
	}
	if exprEnd <= 0 {
		return item, fmt.Errorf("line %d: empty expression", posLine(toks[0].pos))
	}
	exprToks := toks[:exprEnd]
	item.exprToks = exprToks
	item.text = strings.TrimSpace(src[exprToks[0].start:exprToks[len(exprToks)-1].end])
	return item, nil
}

// resolveSelectItems turns raw select items into a derived relation.
func (p *parser) resolveSelectItems(ctx *selectContext, raw []rawItem) (*derived, error) {
	d := &derived{}
	names := map[string]int{}
	appendItem := func(it selectItem) {
		if it.Star || it.Name == "" || it.Name == "*" {
			d.items = append(d.items, it)
			return
		}
		base := it.Name
		if n, ok := names[base]; ok {
			names[base] = n + 1
			it.Name = fmt.Sprintf("%s_%d", base, n+1)
		} else {
			names[base] = 1
		}
		d.items = append(d.items, it)
	}
	pos := 0
	for _, r := range raw {
		if r.star {
			pos++
			var rels []*relation
			if r.starQual == "" {
				rels = ctx.relations
			} else {
				for _, rel := range ctx.relations {
					if strings.EqualFold(rel.alias, r.starQual) {
						rels = append(rels, rel)
						break
					}
				}
				if len(rels) == 0 && len(ctx.relations) == 1 {
					// Unknown qualifier with a single relation (e.g. schema.table.*): use it.
					rels = ctx.relations
				}
			}
			for _, rel := range rels {
				if rel.base != nil {
					appendItem(selectItem{Name: "*", Star: true, Wildcards: []colRef{{NS: rel.base.Namespace, Name: rel.base.Name, Column: "*"}}, Expr: r.text, Direct: true})
					continue
				}
				if rel.sub == nil || rel.sub.unknown {
					continue
				}
				expanded := false
				for _, it := range rel.sub.items {
					if it.Star {
						appendItem(selectItem{Name: "*", Star: true, Wildcards: append([]colRef(nil), it.Wildcards...), Expr: r.text, Direct: true})
						expanded = true
						continue
					}
					cp := it
					cp.Refs = append([]colRef(nil), it.Refs...)
					appendItem(cp)
					expanded = true
				}
				_ = expanded
			}
			if len(rels) == 0 {
				// SELECT * with no FROM (e.g. SELECT * in some dialects): keep as unknown wildcard.
				appendItem(selectItem{Name: "*", Star: true, Expr: "*", Direct: true})
			}
			continue
		}
		pos++
		refs, wildcards, direct, err := p.analyzeExpr(r.exprToks, ctx)
		if err != nil {
			return nil, err
		}
		name := ""
		if r.hasAlias {
			name = r.alias
		} else {
			name = inferOutputName(r.exprToks)
			if name == "" {
				name = fmt.Sprintf("col_%d", pos)
			}
		}
		it := selectItem{Name: name, Refs: refs, Wildcards: wildcards, Expr: r.text, Direct: direct}
		if direct && len(refs) == 1 && len(wildcards) == 0 {
			it.Expr = ""
		} else {
			it.Direct = false
		}
		appendItem(it)
	}
	return d, nil
}

// inferOutputName derives a default output column name for an unaliased expression.
func inferOutputName(toks []token) string {
	toks = stripOuterParens(toks)
	if len(toks) == 0 {
		return ""
	}
	// Single identifier
	if len(toks) == 1 && (toks[0].kind == tokIdent || toks[0].kind == tokQuotedIdent) {
		if toks[0].kind == tokIdent && keywords[toks[0].upper] {
			return ""
		}
		return strings.ToLower(toks[0].val)
	}
	// qualifier.column
	if len(toks) == 3 && (toks[0].kind == tokIdent || toks[0].kind == tokQuotedIdent) && toks[1].isSymbol(".") && (toks[2].kind == tokIdent || toks[2].kind == tokQuotedIdent) {
		return strings.ToLower(toks[2].val)
	}
	// Whole expression is a function call: name(...)
	if toks[0].kind == tokIdent && len(toks) >= 3 && toks[1].isSymbol("(") {
		if end := matchParen(toks, 1); end == len(toks)-1 {
			up := toks[0].upper
			if keywords[up] && up != "CAST" && up != "TRIM" && up != "EXTRACT" && up != "SUBSTRING" && up != "POSITION" {
				return ""
			}
			return strings.ToLower(toks[0].val)
		}
	}
	return ""
}

func stripOuterParens(toks []token) []token {
	for len(toks) >= 2 && toks[0].isSymbol("(") {
		if end := matchParen(toks, 0); end == len(toks)-1 {
			toks = toks[1:end]
			continue
		}
		break
	}
	return toks
}

// matchParen returns the index of the ')' matching toks[open], or -1.
func matchParen(toks []token, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		if toks[i].isSymbol("(") {
			depth++
		} else if toks[i].isSymbol(")") {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// ---------------------------------------------------------------------------
// Expression analysis
// ---------------------------------------------------------------------------

func (p *parser) analyzeExpr(toks []token, ctx *selectContext) (refs []colRef, wildcards []colRef, direct bool, err error) {
	stripped := stripOuterParens(toks)
	refs, starRefs, err := p.collectExpr(toks, ctx)
	if err != nil {
		return nil, nil, false, err
	}
	refs = dedupeRefs(refs)
	// Direct reference patterns: col, alias.col, schema.table.col
	if isDirectPattern(stripped) {
		// A direct pattern resolves to exactly one ref for it to be a pass-through.
		if len(refs) == 1 && len(starRefs) == 0 {
			// Check whether the source itself passes through unchanged.
			if d := p.directPassThrough(stripped, ctx); d {
				return refs, nil, true, nil
			}
		}
	}
	return refs, starRefs, false, nil
}

func isDirectPattern(toks []token) bool {
	if len(toks) == 1 && (toks[0].kind == tokIdent || toks[0].kind == tokQuotedIdent) {
		if toks[0].kind == tokIdent && keywords[toks[0].upper] {
			return false
		}
		return true
	}
	if len(toks) == 3 && (toks[0].kind == tokIdent || toks[0].kind == tokQuotedIdent) && toks[1].isSymbol(".") && (toks[2].kind == tokIdent || toks[2].kind == tokQuotedIdent) {
		return true
	}
	return false
}

// directPassThrough reports whether the column reference itself resolves to a
// direct source column (not through a derived CTE expression).
func (p *parser) directPassThrough(toks []token, ctx *selectContext) bool {
	var rel *relation
	var col string
	if len(toks) == 1 {
		col = toks[0].val
		rs := ctx.resolveUnqualifiedRelations(col)
		if len(rs) != 1 {
			return false
		}
		rel = rs[0]
	} else {
		for _, r := range ctx.relations {
			if strings.EqualFold(r.alias, toks[0].val) {
				rel = r
				break
			}
		}
		if rel == nil {
			return false
		}
		col = toks[2].val
	}
	if rel.base != nil {
		return true
	}
	if rel.sub != nil {
		_, d, _, ok := rel.sub.lookup(col)
		return ok && d
	}
	return false
}

// collectExpr walks an expression token slice and collects all column references.
func (p *parser) collectExpr(toks []token, ctx *selectContext) (refs []colRef, starRefs []colRef, err error) {
	i := 0
	for i < len(toks) {
		t := toks[i]
		if t.isSymbol("(") {
			// Scalar / EXISTS / IN subquery
			if i+1 < len(toks) && (toks[i+1].isKeyword("SELECT") || toks[i+1].isKeyword("WITH")) {
				end := matchParen(toks, i)
				if end < 0 {
					return nil, nil, p.errAt(t, "unbalanced parentheses in subquery")
				}
				subToks := make([]token, 0, end-i)
				subToks = append(subToks, toks[i+1:end]...)
				subToks = append(subToks, token{kind: tokEOF, pos: t.pos})
				sub := &parser{toks: subToks, src: p.src}
				var d *derived
				if toks[i+1].isKeyword("WITH") {
					d, err = sub.parseWithThenQuery(ctx.scope)
				} else {
					d, err = sub.parseQuery(ctx.scope)
				}
				if err != nil {
					return nil, nil, err
				}
				if d != nil && !d.unknown {
					refs = append(refs, d.allRefs()...)
				}
				i = end + 1
				continue
			}
			// Parenthesised expression: just continue inside.
			i++
			continue
		}
		if t.kind != tokIdent && t.kind != tokQuotedIdent {
			i++
			continue
		}
		// Previous-token context shortcuts
		if i > 0 {
			prev := toks[i-1]
			if prev.isKeyword("COLLATE") || prev.isKeyword("OVER") {
				i++
				continue
			}
			if prev.kind == tokString && i > 1 && toks[i-2].isKeyword("INTERVAL") && t.kind == tokIdent && timeUnitWords[t.upper] {
				i++
				continue
			}
		}
		// Keyword handling
		if t.kind == tokIdent && keywords[t.upper] {
			switch t.upper {
			case "CAST":
				if i+1 < len(toks) && toks[i+1].isSymbol("(") {
					end := matchParen(toks, i+1)
					if end > 0 {
						inner := toks[i+2 : end]
						part := inner
						if asIdx := topLevelKeyword(inner, "AS"); asIdx >= 0 {
							part = inner[:asIdx]
						}
						r2, _, e2 := p.collectExpr(part, ctx)
						if e2 != nil {
							return nil, nil, e2
						}
						refs = append(refs, r2...)
						i = end + 1
						continue
					}
				}
			case "EXTRACT":
				if i+1 < len(toks) && toks[i+1].isSymbol("(") {
					end := matchParen(toks, i+1)
					if end > 0 {
						inner := toks[i+2 : end]
						if fromIdx := topLevelKeyword(inner, "FROM"); fromIdx >= 0 && fromIdx+1 < len(inner) {
							r2, _, e2 := p.collectExpr(inner[fromIdx+1:], ctx)
							if e2 != nil {
								return nil, nil, e2
							}
							refs = append(refs, r2...)
						}
						i = end + 1
						continue
					}
				}
			}
			i++
			continue
		}
		// Typed literal: DATE '2024-01-01'
		if i+1 < len(toks) && toks[i+1].kind == tokString {
			up := ""
			if t.kind == tokIdent {
				up = t.upper
			}
			if typedLiteralPrefixes[up] {
				i += 2
				continue
			}
		}
		// Cast target: ::type[(n)]
		if i > 0 && toks[i-1].isSymbol("::") {
			i++
			if i < len(toks) && toks[i].isSymbol("(") {
				if end := matchParen(toks, i); end > 0 {
					i = end + 1
				}
			}
			for i < len(toks) && toks[i].kind == tokIdent && typeContinuation[toks[i].upper] {
				i++
			}
			continue
		}
		// Function call: ident immediately followed by '('
		if i+1 < len(toks) && toks[i+1].isSymbol("(") {
			i++
			continue
		}
		// Identifier chain: a.b.c or a.*
		if i+1 < len(toks) && toks[i+1].isSymbol(".") {
			parts := []string{t.val}
			j := i
			star := false
			for j+2 < len(toks) && toks[j+1].isSymbol(".") {
				nxt := toks[j+2]
				if nxt.kind == tokIdent || nxt.kind == tokQuotedIdent {
					parts = append(parts, nxt.val)
					j += 2
					continue
				}
				if nxt.isSymbol("*") {
					star = true
					j += 2
					break
				}
				break
			}
			// Schema-qualified function call: schema.func(...)
			if !star && j+1 < len(toks) && toks[j+1].isSymbol("(") {
				i = j + 1
				continue
			}
			next := j + 1
			if star {
				alias := parts[0]
				if len(parts) > 1 {
					alias = parts[len(parts)-1]
				}
				starRefs = append(starRefs, ctx.starRefsFor(alias)...)
				i = next
				continue
			}
			if len(parts) >= 2 {
				qual := parts[len(parts)-2]
				col := parts[len(parts)-1]
				refs = append(refs, ctx.resolveQualified(qual, col)...)
			}
			i = next
			continue
		}
		// Plain unqualified column reference
		refs = append(refs, ctx.resolveUnqualified(t.val)...)
		i++
	}
	return refs, starRefs, nil
}

func topLevelKeyword(toks []token, kw string) int {
	depth := 0
	for i, t := range toks {
		if t.isSymbol("(") {
			depth++
		} else if t.isSymbol(")") {
			depth--
		} else if depth == 0 && t.isKeyword(kw) {
			return i
		}
	}
	return -1
}

func (ctx *selectContext) resolveQualified(qual, col string) []colRef {
	for _, r := range ctx.relations {
		if strings.EqualFold(r.alias, qual) {
			refs, _, _ := r.colRef(col)
			return refs
		}
	}
	return nil
}

func (ctx *selectContext) starRefsFor(alias string) []colRef {
	for _, r := range ctx.relations {
		if strings.EqualFold(r.alias, alias) {
			if r.base != nil {
				return []colRef{{NS: r.base.Namespace, Name: r.base.Name, Column: "*"}}
			}
			if r.sub != nil {
				var out []colRef
				for _, it := range r.sub.items {
					if it.Star {
						out = append(out, it.Wildcards...)
					}
				}
				return out
			}
		}
	}
	return nil
}

// resolveUnqualifiedRelations lists the relations an unqualified column resolves to.
func (ctx *selectContext) resolveUnqualifiedRelations(col string) []*relation {
	var derivedMatches []*relation
	for _, r := range ctx.relations {
		if r.sub != nil && !r.sub.unknown {
			if _, _, _, ok := r.sub.lookup(col); ok {
				derivedMatches = append(derivedMatches, r)
			}
		}
	}
	if len(derivedMatches) > 0 {
		// A known derived column takes precedence over star pass-through only when
		// there is no ambiguity between several derived relations.
		if len(derivedMatches) > 1 {
			// Narrow to relations that define the column explicitly.
			var explicit []*relation
			for _, r := range derivedMatches {
				for _, it := range r.sub.items {
					if !it.Star && strings.EqualFold(it.Name, col) {
						explicit = append(explicit, r)
						break
					}
				}
			}
			if len(explicit) > 0 {
				return explicit
			}
		}
		return derivedMatches
	}
	if rs, ok := ctx.using[strings.ToLower(col)]; ok && len(rs) > 0 {
		return rs
	}
	if len(ctx.relations) == 1 {
		return ctx.relations
	}
	return nil
}

func (ctx *selectContext) resolveUnqualified(col string) []colRef {
	rels := ctx.resolveUnqualifiedRelations(col)
	var refs []colRef
	for _, r := range rels {
		rs, _, _ := r.colRef(col)
		refs = append(refs, rs...)
	}
	return refs
}

// ---------------------------------------------------------------------------
// FROM clause
// ---------------------------------------------------------------------------

func (p *parser) parseFrom(scope *queryScope, ctx *selectContext) ([]*relation, error) {
	var rels []*relation
	rel, extra, err := p.parseTableFactor(scope, ctx)
	if err != nil {
		return nil, err
	}
	rels = append(rels, rel)
	rels = append(rels, extra...)
	for {
		if p.isSymbol(",") {
			p.next()
			r, ex, err := p.parseTableFactor(scope, ctx)
			if err != nil {
				return nil, err
			}
			rels = append(rels, r)
			rels = append(rels, ex...)
			continue
		}
		save := p.pos
		natural := p.acceptKw("NATURAL")
		joined := false
		if p.acceptKw("INNER") {
			joined = true
		} else if p.acceptKw("CROSS") {
			joined = true
		} else if p.acceptKw("LEFT") || p.acceptKw("RIGHT") || p.acceptKw("FULL") {
			p.acceptKw("OUTER")
			joined = true
		}
		if !p.acceptKw("JOIN") {
			if joined || natural {
				return nil, p.errAt(p.cur(), "expected JOIN")
			}
			p.pos = save
			break
		}
		r, ex, err := p.parseTableFactor(scope, ctx)
		if err != nil {
			return nil, err
		}
		combined := append(append([]*relation{}, rels...), r)
		combined = append(combined, ex...)
		if p.acceptKw("ON") {
			ctx.relations = combined
			if err := p.consumeJoinCondition(scope, ctx); err != nil {
				return nil, err
			}
		} else if p.acceptKw("USING") {
			if err := p.expectSym("("); err != nil {
				return nil, err
			}
			for {
				ct := p.cur()
				if ct.kind != tokIdent && ct.kind != tokQuotedIdent {
					return nil, p.errAt(ct, "expected column name in USING")
				}
				p.next()
				lc := strings.ToLower(ct.val)
				// Mark the joined column on the new relation and on all relations in the join tree.
				ctx.using[lc] = append([]*relation{}, combined...)
				if !p.acceptSym(",") {
					break
				}
			}
			if err := p.expectSym(")"); err != nil {
				return nil, err
			}
		} else if !natural && !joined {
			return nil, p.errAt(p.cur(), "expected ON or USING after JOIN")
		} else if natural {
			// Natural join: nothing to record explicitly; unqualified lookups still work for single-base columns.
		}
		rels = combined
	}
	return rels, nil
}

// consumeJoinCondition consumes an ON expression, parsing any subqueries.
func (p *parser) consumeJoinCondition(scope *queryScope, ctx *selectContext) error {
	stop := map[string]bool{
		"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "FULL": true, "CROSS": true,
		"NATURAL": true, "WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true,
		"OFFSET": true, "FETCH": true, "UNION": true, "INTERSECT": true, "EXCEPT": true,
		"WINDOW": true, "QUALIFY": true,
	}
	return p.consumeExprUntilStop(stop, true, scope, ctx)
}

// consumeExprUntil consumes tokens until a keyword in stop (depth 0), ',', ';',
// ')' (depth 0) or EOF.
func (p *parser) consumeExprUntil(stop map[string]bool, scope *queryScope) {
	_ = p.consumeExprUntilStop(stop, false, scope, nil)
}

func (p *parser) consumeExprUntilStop(stop map[string]bool, stopComma bool, scope *queryScope, ctx *selectContext) error {
	depth := 0
	for {
		t := p.cur()
		if t.kind == tokEOF {
			if depth > 0 {
				return p.errAt(t, "unbalanced parentheses")
			}
			return nil
		}
		if t.isSymbol("(") {
			if p.peek(1).isKeyword("SELECT") || p.peek(1).isKeyword("WITH") {
				start := p.pos
				end := matchParen(p.toks, start)
				if end < 0 {
					return p.errAt(t, "unbalanced parentheses in subquery")
				}
				subToks := make([]token, 0, end-start)
				subToks = append(subToks, p.toks[start+1:end]...)
				subToks = append(subToks, token{kind: tokEOF, pos: t.pos})
				sub := &parser{toks: subToks, src: p.src}
				var err error
				if p.peek(1).isKeyword("WITH") {
					_, err = sub.parseWithThenQuery(scope)
				} else {
					_, err = sub.parseQuery(scope)
				}
				if err != nil {
					return err
				}
				p.pos = end + 1
				continue
			}
			depth++
			p.next()
			continue
		}
		if t.isSymbol(")") {
			if depth == 0 {
				return nil
			}
			depth--
			p.next()
			continue
		}
		if depth == 0 {
			if t.isSymbol(";") {
				return nil
			}
			if stopComma && t.isSymbol(",") {
				return nil
			}
			if t.kind == tokIdent && stop[t.upper] {
				return nil
			}
		}
		p.next()
	}
}

func (p *parser) skipBalanced(scope *queryScope) error {
	// Current token is inside the parentheses; consume through the matching ')'.
	depth := 1
	for depth > 0 {
		t := p.cur()
		if t.kind == tokEOF {
			return p.errAt(t, "unbalanced parentheses")
		}
		if t.isSymbol("(") {
			depth++
			p.next()
			continue
		}
		if t.isSymbol(")") {
			depth--
			p.next()
			continue
		}
		p.next()
	}
	return nil
}

// parseTableFactor parses one table reference, subquery or parenthesized join.
// extra relations are returned for parenthesized joins.
func (p *parser) parseTableFactor(scope *queryScope, ctx *selectContext) (*relation, []*relation, error) {
	p.acceptKw("LATERAL")
	t := p.cur()
	if t.isSymbol("(") {
		// Subquery or parenthesized join
		if p.peek(1).isKeyword("SELECT") || p.peek(1).isKeyword("WITH") {
			p.next()
			var d *derived
			var err error
			if p.isKw("WITH") {
				d, err = p.parseWithThenQuery(scope)
			} else {
				d, err = p.parseQuery(scope)
			}
			if err != nil {
				return nil, nil, err
			}
			if err := p.expectSym(")"); err != nil {
				return nil, nil, err
			}
			alias, colAliases, err := p.parseTableAlias()
			if err != nil {
				return nil, nil, err
			}
			d = d.clone()
			if len(colAliases) > 0 && !d.unknown {
				renameDerivedColumns(d, colAliases)
			}
			if alias == "" {
				alias = "__subquery"
			}
			return &relation{alias: alias, sub: d}, nil, nil
		}
		// Parenthesized join expression
		p.next()
		rels, err := p.parseFrom(scope, ctx)
		if err != nil {
			return nil, nil, err
		}
		if err := p.expectSym(")"); err != nil {
			return nil, nil, err
		}
		// Optional alias on a parenthesized join is ignored for lineage.
		p.parseTableAlias()
		if len(rels) == 0 {
			return nil, nil, p.errAt(t, "empty parenthesized join")
		}
		return rels[0], rels[1:], nil
	}
	if t.kind != tokIdent && t.kind != tokQuotedIdent {
		return nil, nil, p.errAt(t, "expected table name or subquery")
	}
	if t.kind == tokIdent && keywords[t.upper] {
		return nil, nil, p.errAt(t, "unexpected keyword in FROM clause")
	}
	// Table function: name(...)
	if p.peek(1).isSymbol("(") {
		p.next()
		p.next() // '('
		// Consume arguments, parsing any subqueries.
		if err := p.consumeTableFunctionArgs(scope, ctx); err != nil {
			return nil, nil, err
		}
		alias, _, err := p.parseTableAlias()
		if err != nil {
			return nil, nil, err
		}
		if alias == "" {
			alias = strings.ToLower(t.val)
		}
		return &relation{alias: alias, sub: &derived{unknown: true}}, nil, nil
	}
	parts, err := p.parseDottedName()
	if err != nil {
		return nil, nil, err
	}
	// CTE reference: single unqualified name visible in scope
	if len(parts) == 1 {
		if d, ok := scope.ctes[strings.ToLower(parts[0])]; ok {
			alias, colAliases, err := p.parseTableAlias()
			if err != nil {
				return nil, nil, err
			}
			d = d.clone()
			if len(colAliases) > 0 && !d.unknown {
				renameDerivedColumns(d, colAliases)
			}
			if alias == "" {
				alias = strings.ToLower(parts[0])
			}
			return &relation{alias: alias, sub: d}, nil, nil
		}
	}
	ns, name := resolveTableName(parts, scope.defaultNS)
	ref := scope.addTable(ns, name)
	alias, colAliases, err := p.parseTableAlias()
	if err != nil {
		return nil, nil, err
	}
	if alias == "" {
		alias = strings.ToLower(name)
	}
	rel := &relation{alias: alias, base: &ref}
	if len(colAliases) > 0 {
		// Column aliases on a base table rename its columns: treat as an opaque renamed list.
		d := &derived{}
		for _, c := range colAliases {
			d.items = append(d.items, selectItem{Name: c, Star: true, Wildcards: []colRef{{NS: ref.Namespace, Name: ref.Name, Column: "*"}}})
		}
		// Store positional mapping: alias column i -> source column i is not known
		// without the catalog, so keep both the base and the alias mapping.
		rel = &relation{alias: alias, base: &ref}
		_ = d
	}
	return rel, nil, nil
}

func (p *parser) consumeTableFunctionArgs(scope *queryScope, ctx *selectContext) error {
	depth := 1
	for depth > 0 {
		t := p.cur()
		if t.kind == tokEOF {
			return p.errAt(t, "unbalanced parentheses in table function")
		}
		if t.isSymbol("(") {
			if p.peek(1).isKeyword("SELECT") || p.peek(1).isKeyword("WITH") {
				start := p.pos
				end := matchParen(p.toks, start)
				if end < 0 {
					return p.errAt(t, "unbalanced parentheses in subquery")
				}
				subToks := make([]token, 0, end-start)
				subToks = append(subToks, p.toks[start+1:end]...)
				subToks = append(subToks, token{kind: tokEOF, pos: t.pos})
				sub := &parser{toks: subToks, src: p.src}
				var err error
				if p.peek(1).isKeyword("WITH") {
					_, err = sub.parseWithThenQuery(scope)
				} else {
					_, err = sub.parseQuery(scope)
				}
				if err != nil {
					return err
				}
				p.pos = end + 1
				continue
			}
			depth++
			p.next()
			continue
		}
		if t.isSymbol(")") {
			depth--
			p.next()
			continue
		}
		p.next()
	}
	return nil
}

// parseTableAlias parses an optional [AS] alias [(col, ...)].
func (p *parser) parseTableAlias() (alias string, cols []string, err error) {
	explicitAs := p.acceptKw("AS")
	t := p.cur()
	isName := t.kind == tokQuotedIdent || (t.kind == tokIdent && !keywords[t.upper] && !nonAlias[t.upper])
	if isName {
		p.next()
		alias = strings.ToLower(t.val)
		if p.isSymbol("(") {
			p.next()
			for {
				ct := p.cur()
				if ct.kind != tokIdent && ct.kind != tokQuotedIdent {
					return "", nil, p.errAt(ct, "expected column alias")
				}
				p.next()
				cols = append(cols, strings.ToLower(ct.val))
				if p.acceptSym(",") {
					continue
				}
				break
			}
			if err := p.expectSym(")"); err != nil {
				return "", nil, err
			}
		}
		return alias, cols, nil
	}
	if explicitAs {
		return "", nil, p.errAt(t, "expected alias after AS")
	}
	return "", nil, nil
}

// parseDottedName reads ident(.ident)*.
func (p *parser) parseDottedName() ([]string, error) {
	t := p.cur()
	if t.kind != tokIdent && t.kind != tokQuotedIdent {
		return nil, p.errAt(t, "expected identifier")
	}
	p.next()
	parts := splitDotted(t)
	for p.isSymbol(".") {
		nt := p.peek(1)
		if nt.kind != tokIdent && nt.kind != tokQuotedIdent {
			return nil, p.errAt(nt, "expected identifier after '.'")
		}
		p.next()
		p.next()
		parts = append(parts, splitDotted(nt)...)
	}
	return parts, nil
}

// splitDotted splits quoted identifiers that contain dots (BigQuery style
// `project.dataset.table`) into their parts.
func splitDotted(t token) []string {
	if t.kind == tokQuotedIdent && strings.Contains(t.val, ".") && !strings.HasPrefix(t.val, " ") {
		var out []string
		for _, part := range strings.Split(t.val, ".") {
			if part != "" {
				out = append(out, part)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return []string{t.val}
}

func resolveTableName(parts []string, defaultNS string) (ns, name string) {
	switch len(parts) {
	case 1:
		return defaultNS, parts[0]
	case 2:
		return strings.ToLower(parts[0]), parts[1]
	default:
		// catalog.schema.table (or project.dataset.table): use the last two parts.
		return strings.ToLower(parts[len(parts)-2]), parts[len(parts)-1]
	}
}

// ---------------------------------------------------------------------------
// Post-FROM clauses
// ---------------------------------------------------------------------------

var postFromStop = map[string]bool{
	"WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true,
	"OFFSET": true, "FETCH": true, "WINDOW": true, "QUALIFY": true, "UNION": true,
	"INTERSECT": true, "EXCEPT": true, "RETURNING": true, "FOR": true,
}

func (p *parser) consumePostFromClauses(scope *queryScope) error {
	stop := postFromStop
	for {
		t := p.cur()
		if t.kind == tokEOF || t.isSymbol(";") || t.isSymbol(")") {
			return nil
		}
		if t.kind != tokIdent {
			return p.errAt(t, "unexpected token after SELECT")
		}
		switch t.upper {
		case "WHERE", "HAVING", "QUALIFY":
			p.next()
			if err := p.consumeExprUntilStop(stop, false, scope, nil); err != nil {
				return err
			}
		case "GROUP":
			p.next()
			if err := p.expectKw("BY"); err != nil {
				return err
			}
			if err := p.consumeExprUntilStop(stop, false, scope, nil); err != nil {
				return err
			}
		case "WINDOW":
			p.next()
			if err := p.consumeExprUntilStop(stop, false, scope, nil); err != nil {
				return err
			}
		case "ORDER":
			p.next()
			if err := p.expectKw("BY"); err != nil {
				return err
			}
			if err := p.consumeExprUntilStop(stop, false, scope, nil); err != nil {
				return err
			}
		case "LIMIT", "OFFSET", "FETCH", "FOR":
			p.next()
			// LIMIT ALL / FETCH FIRST n ROWS ONLY / FOR UPDATE
			if err := p.consumeExprUntilStop(stop, false, scope, nil); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}

// parseWithThenQuery parses WITH ... SELECT and returns the derived relation.
func (p *parser) parseWithThenQuery(scope *queryScope) (*derived, error) {
	sub := &queryScope{ctes: map[string]*derived{}, defaultNS: scope.defaultNS, seen: map[string]bool{}}
	for k, v := range scope.ctes {
		sub.ctes[k] = v
	}
	if err := p.parseWith(sub); err != nil {
		return nil, err
	}
	var d *derived
	var err error
	if p.isKw("SELECT") || p.isSym("(") {
		d, err = p.parseQuery(sub)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, p.errAt(p.cur(), "expected SELECT after WITH clause")
	}
	mergeScope(scope, sub)
	return d, nil
}

func mergeScope(dst, src *queryScope) {
	dst.tables = src.tables
	dst.seen = src.seen
}

// ---------------------------------------------------------------------------
// CREATE / INSERT
// ---------------------------------------------------------------------------

func (p *parser) parseCreate(scope *queryScope) (*Statement, error) {
	if err := p.expectKw("CREATE"); err != nil {
		return nil, err
	}
	p.acceptKw("OR")
	p.acceptKw("REPLACE")
	isTemp := p.acceptKw("TEMP") || p.acceptKw("TEMPORARY")
	_ = isTemp
	p.acceptKw("EXTERNAL")
	isView := false
	if p.acceptKw("MATERIALIZED") {
		isView = true
	}
	if p.acceptKw("VIEW") {
		isView = true
	} else if p.acceptKw("TABLE") {
		isView = false
	} else {
		return nil, errSkipStatement
	}
	if p.isKw("IF") {
		p.next()
		if err := p.expectKw("NOT"); err != nil {
			return nil, err
		}
		if err := p.expectKw("EXISTS"); err != nil {
			return nil, err
		}
	}
	parts, err := p.parseDottedName()
	if err != nil {
		return nil, err
	}
	ns, name := resolveTableName(parts, scope.defaultNS)
	target := &TableRef{Namespace: ns, Name: name}
	var explicitCols []string
	hasColDefs := false
	if p.isSymbol("(") {
		// Column list or column definitions.
		cols, err := p.parseColumnDefsOrList()
		if err != nil {
			return nil, err
		}
		explicitCols = cols
		hasColDefs = true
	}
	isCTAS := p.acceptKw("AS")
	if isView && !isCTAS {
		return nil, p.errAt(p.cur(), "expected AS SELECT in CREATE VIEW")
	}
	if !isCTAS {
		// Plain CREATE TABLE: no lineage, unless UNSUPPORTED tokens follow.
		if p.isKw("LIKE") || p.isKw("CLONE") || p.isKw("COPY") {
			return nil, errSkipStatement
		}
		if p.cur().kind == tokEOF || p.isSym(";") {
			stmt := &Statement{Kind: KindCTAS, TargetNamespace: ns, TargetName: name}
			if hasColDefs {
				stmt.TargetColumns = explicitCols
				stmt.OutputColumns = explicitCols
			}
			stmt.Tables = scope.tables
			return stmt, nil
		}
		return nil, p.errAt(p.cur(), "expected AS SELECT or end of statement in CREATE TABLE")
	}
	// CREATE ... AS query
	var d *derived
	if p.isKw("WITH") {
		d, err = p.parseWithThenQuery(scope)
	} else {
		d, err = p.parseQuery(scope)
	}
	if err != nil {
		return nil, err
	}
	kind := KindCTAS
	if isView {
		kind = KindView
	}
	var targetCols []string
	if hasColDefs {
		targetCols = explicitCols
	}
	return statementFromSelect(kind, target, targetCols, d), nil
}

// parseColumnDefsOrList parses "(a, b)" or "(a int primary key, b text, ...)".
func (p *parser) parseColumnDefsOrList() ([]string, error) {
	if err := p.expectSym("("); err != nil {
		return nil, err
	}
	var cols []string
	depth := 1
	expectName := true
	skipDef := false
	for depth > 0 {
		t := p.cur()
		if t.kind == tokEOF {
			return nil, p.errAt(t, "unterminated column list")
		}
		if t.isSymbol("(") {
			depth++
			p.next()
			continue
		}
		if t.isSymbol(")") {
			depth--
			p.next()
			continue
		}
		if depth == 1 {
			if t.isSymbol(",") {
				expectName = true
				skipDef = false
				p.next()
				continue
			}
			if expectName {
				// Distinguish a plain column list from column definitions by looking
				// at what follows the identifier: ',' or ')' means a name list.
				if t.kind == tokIdent || t.kind == tokQuotedIdent {
					next := p.peek(1)
					if next.isSymbol(",") || next.isSymbol(")") {
						cols = append(cols, strings.ToLower(t.val))
						p.next()
						expectName = false
						skipDef = true
						continue
					}
					// Column definition: skip constraint keywords at start.
					if t.kind == tokIdent && (t.upper == "PRIMARY" || t.upper == "FOREIGN" || t.upper == "UNIQUE" || t.upper == "CHECK" || t.upper == "CONSTRAINT") {
						expectName = false
						skipDef = true
						p.next()
						continue
					}
					cols = append(cols, strings.ToLower(t.val))
					expectName = false
					skipDef = true
					p.next()
					continue
				}
			}
			_ = skipDef
		}
		p.next()
	}
	return cols, nil
}

func (p *parser) parseInsert(scope *queryScope) (*Statement, error) {
	if err := p.expectKw("INSERT"); err != nil {
		return nil, err
	}
	p.acceptKw("OVERWRITE")
	p.acceptKw("INTO")
	parts, err := p.parseDottedName()
	if err != nil {
		return nil, err
	}
	ns, name := resolveTableName(parts, scope.defaultNS)
	target := &TableRef{Namespace: ns, Name: name}
	// Optional table alias before column list is rare; skip "AS alias".
	if p.isKw("AS") {
		p.next()
		if _, _, err := p.parseTableAlias(); err != nil {
			return nil, err
		}
	}
	var explicitCols []string
	if p.isSymbol("(") {
		// Could be column list "(a, b)" or a parenthesized SELECT.
		if p.peek(1).isKeyword("SELECT") || p.peek(1).isKeyword("WITH") {
			// INSERT INTO t (SELECT ...)
		} else {
			cols, err := p.parseColumnDefsOrList()
			if err != nil {
				return nil, err
			}
			explicitCols = cols
		}
	}
	var d *derived
	switch {
	case p.isKw("VALUES") || p.isKw("DEFAULT"):
		// No lineage from VALUES. Consume the remainder of the statement.
		p.consumeStatementTail()
		return &Statement{Kind: KindInsert, TargetNamespace: ns, TargetName: name, TargetColumns: explicitCols, Tables: scope.tables, Mappings: []ColumnMapping{}}, nil
	case p.isKw("WITH"):
		d, err = p.parseWithThenQuery(scope)
	case p.isKw("SELECT") || p.isSym("("):
		d, err = p.parseQuery(scope)
	default:
		return nil, p.errAt(p.cur(), "expected SELECT or VALUES in INSERT")
	}
	if err != nil {
		return nil, err
	}
	stmt := statementFromSelect(KindInsert, target, explicitCols, d)
	// Consume ON CONFLICT / RETURNING tails without eating the statement terminator.
	p.consumeStatementTail()
	return stmt, nil
}

// consumeStatementTail consumes tokens up to (but not including) the next ';' or EOF.
func (p *parser) consumeStatementTail() {
	depth := 0
	for {
		t := p.cur()
		if t.kind == tokEOF {
			break
		}
		if t.isSymbol("(") {
			depth++
		} else if t.isSymbol(")") && depth > 0 {
			depth--
		} else if t.isSymbol(";") && depth == 0 {
			break
		}
		p.next()
	}
}

// statementFromSelect converts a derived relation into a Statement.
func statementFromSelect(kind string, target *TableRef, targetCols []string, d *derived) *Statement {
	st := &Statement{Kind: kind, Mappings: []ColumnMapping{}}
	if target != nil {
		st.TargetNamespace = target.Namespace
		st.TargetName = target.Name
		st.TargetColumns = targetCols
	}
	if d == nil || d.unknown {
		return st
	}
	var outCols []string
	colIdx := 0
	for _, it := range d.items {
		if it.Star {
			st.Mappings = append(st.Mappings, wildcardMappings(it.Wildcards, targetCols, colIdx)...)
			continue
		}
		outCols = append(outCols, it.Name)
		targetCol := it.Name
		if target != nil && len(targetCols) > 0 && colIdx < len(targetCols) {
			targetCol = targetCols[colIdx]
		}
		colIdx++
		if target == nil {
			targetCol = it.Name
		}
		tc := strings.ToLower(targetCol)
		for _, r := range it.Refs {
			if r.Column == "*" || r.Column == "" {
				continue
			}
			m := ColumnMapping{
				SourceNamespace: r.NS,
				SourceAsset:     r.Name,
				SourceColumn:    strings.ToLower(r.Column),
				TargetColumn:    tc,
				Direct:          it.Direct,
			}
			if !m.Direct {
				m.Transform = it.Expr
			}
			st.Mappings = append(st.Mappings, m)
		}
		// Wildcard inputs inside an explicit select item (e.g. cte.* column lookup)
		for _, w := range it.Wildcards {
			m := ColumnMapping{
				SourceNamespace: w.NS,
				SourceAsset:     w.Name,
				SourceColumn:    "*",
				TargetColumn:    tc,
				Transform:       it.Expr,
				Direct:          false,
			}
			if w.Column != "*" && w.Column != "" {
				m.SourceColumn = strings.ToLower(w.Column)
				m.Direct = it.Direct && len(it.Refs) == 0 && len(it.Wildcards) == 1
				if m.Direct {
					m.Transform = ""
				}
			}
			st.Mappings = append(st.Mappings, m)
		}
	}
	st.OutputColumns = outCols
	if target != nil && len(targetCols) > 0 {
		st.TargetColumns = targetCols
	}
	return st
}

// wildcardMappings emits placeholder mappings for SELECT * items.
func wildcardMappings(wildcards []colRef, targetCols []string, offset int) []ColumnMapping {
	var out []ColumnMapping
	for _, w := range wildcards {
		m := ColumnMapping{
			SourceNamespace: w.NS,
			SourceAsset:     w.Name,
			SourceColumn:    "*",
			TargetColumn:    "*",
			Direct:          true,
		}
		// If the target has an explicit positional column list, the n-th source
		// column maps to the (offset+n)-th target column; the catalog resolves
		// this when it expands the wildcard.
		if len(targetCols) > offset {
			m.TargetColumn = targetCols[offset]
		}
		out = append(out, m)
	}
	return out
}

// sortRefs is used in tests and debugging.
func sortRefs(refs []colRef) []colRef {
	sort.Slice(refs, func(i, j int) bool { return refs[i].key() < refs[j].key() })
	return refs
}
