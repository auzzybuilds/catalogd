package store

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/auzzybuilds/catalogd/internal/catalog"
)

const ftsCandidateLimit = 5000

// parseSearchText extracts inline facet filters (type:, ns:, owner:, tag:,
// health:) and free-text terms from a search string.
func parseSearchText(raw string) (terms []string, filters map[string][]string) {
	filters = map[string][]string{}
	for _, tok := range strings.Fields(raw) {
		lower := strings.ToLower(tok)
		idx := strings.Index(lower, ":")
		if idx > 0 {
			key := lower[:idx]
			val := strings.Trim(strings.TrimSpace(tok[idx+1:]), `"'`)
			if val != "" {
				switch key {
				case "type":
					filters["type"] = append(filters["type"], strings.ToLower(val))
					continue
				case "ns", "namespace":
					filters["namespace"] = append(filters["namespace"], strings.ToLower(val))
					continue
				case "owner":
					filters["owner"] = append(filters["owner"], strings.ToLower(val))
					continue
				case "tag":
					filters["tag"] = append(filters["tag"], strings.ToLower(val))
					continue
				case "health":
					filters["health"] = append(filters["health"], strings.ToLower(val))
					continue
				}
			}
		}
		// Strip punctuation from free terms and keep unicode letters/digits.
		for _, part := range splitSearchWords(lower) {
			terms = append(terms, part)
		}
	}
	return terms, filters
}

func splitSearchWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_')
	})
}

func ftsQuery(terms []string) string {
	parts := make([]string, 0, len(terms))
	for _, t := range terms {
		t = strings.ReplaceAll(t, `"`, `""`)
		if t == "" {
			continue
		}
		parts = append(parts, `"`+t+`"*`)
	}
	return strings.Join(parts, " AND ")
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func scoreHit(a *catalog.Asset, base float64, terms []string, fullQuery string) (float64, []string, []string, []string) {
	score := base
	name := strings.ToLower(a.Name)
	fqn := strings.ToLower(a.FullName)
	ns := strings.ToLower(a.Namespace)
	owner := strings.ToLower(a.Owner)
	desc := strings.ToLower(a.Description)
	if fullQuery != "" && (name == fullQuery || fqn == fullQuery) {
		score += 25
	}
	fields := map[string]bool{}
	var matchedCols []string
	seenCol := map[string]bool{}
	for _, t := range terms {
		if name == t {
			score += 10
		} else if strings.HasPrefix(name, t) {
			score += 6
		} else if strings.Contains(name, t) {
			score += 3
		}
		if ns == t {
			score += 2
		}
		if strings.Contains(name, t) {
			fields["name"] = true
		}
		if strings.Contains(ns, t) {
			fields["namespace"] = true
		}
		if strings.Contains(desc, t) {
			fields["description"] = true
			score += 1
		}
		if owner == t {
			score += 4
			fields["owner"] = true
		} else if strings.Contains(owner, t) {
			score += 1
			fields["owner"] = true
		}
		for _, tag := range a.Tags {
			if strings.EqualFold(tag, t) {
				score += 4
				fields["tags"] = true
			} else if containsFold(tag, t) {
				score += 1
				fields["tags"] = true
			}
		}
		for _, c := range a.Columns {
			if c.Name == t || strings.EqualFold(c.Name, t) {
				score += 3
				fields["columns"] = true
				if !seenCol[strings.ToLower(c.Name)] {
					seenCol[strings.ToLower(c.Name)] = true
					matchedCols = append(matchedCols, c.Name)
				}
			} else if containsFold(c.Name, t) || containsFold(c.Description, t) {
				score += 1
				fields["columns"] = true
				if !seenCol[strings.ToLower(c.Name)] {
					seenCol[strings.ToLower(c.Name)] = true
					matchedCols = append(matchedCols, c.Name)
				}
			}
		}
	}
	order := []string{"name", "namespace", "columns", "tags", "owner", "description"}
	var matchedFields []string
	for _, f := range order {
		if fields[f] {
			matchedFields = append(matchedFields, f)
		}
	}
	return score, matchedCols, matchedFields, nil
}

func makeSnippet(a *catalog.Asset) string {
	src := strings.TrimSpace(a.Description)
	if src == "" {
		src = strings.TrimSpace(a.Definition)
	}
	src = strings.Join(strings.Fields(src), " ")
	if len(src) > 200 {
		cut := 200
		for cut > 150 && cut < len(src) && src[cut] != ' ' {
			cut--
		}
		src = strings.TrimSpace(src[:cut]) + "…"
	}
	return src
}

// Search runs full-text search over accessible assets, with facet filters and
// ranking. When FTS returns nothing for a term, it falls back to substring
// matching so typos-free partial names still resolve.
func (s *Store) Search(ctx context.Context, access *Access, q catalog.SearchQuery) (*catalog.SearchResult, error) {
	started := time.Now()
	res := &catalog.SearchResult{Query: q.Q, Hits: []catalog.SearchHit{}}
	terms, inline := parseSearchText(q.Q)
	for _, t := range inline["type"] {
		if !catalog.ValidType(catalog.AssetType(t)) {
			return nil, invalidf("invalid type filter %q", t)
		}
		q.Types = append(q.Types, catalog.AssetType(t))
	}
	q.Namespace = firstNonEmpty(q.Namespace, inline["namespace"]...)
	q.Owner = firstNonEmpty(q.Owner, inline["owner"]...)
	q.Tags = append(q.Tags, inline["tag"]...)
	q.Health = firstNonEmpty(q.Health, inline["health"]...)
	if q.Health != "" {
		switch q.Health {
		case catalog.HealthHealthy, catalog.HealthFailing, catalog.HealthPending, catalog.HealthUnknown:
		default:
			return nil, invalidf("invalid health filter %q", q.Health)
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	fullQuery := strings.ToLower(strings.Join(terms, " "))
	res.Terms = terms
	res.Limit = limit
	res.Offset = offset

	// 1. Candidate retrieval.
	type cand struct {
		id    int64
		score float64
	}
	var cands []cand
	warning := ""
	ftsText := ftsQuery(terms)
	if len(terms) == 0 {
		rows, err := s.db.QueryContext(ctx, `SELECT id FROM assets ORDER BY updated_at DESC, id DESC LIMIT ?`, ftsCandidateLimit)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			cands = append(cands, cand{id: id, score: 1})
		}
		rows.Close()
	} else {
		rows, err := s.db.QueryContext(ctx,
			`SELECT rowid, bm25(assets_fts, 10.0, 4.0, 2.0, 3.0, 4.0, 6.0) AS rank FROM assets_fts WHERE assets_fts MATCH ? ORDER BY rank LIMIT ?`,
			ftsText, ftsCandidateLimit)
		if err != nil {
			// Should not happen with sanitized terms, but degrade to substring search.
			warning = "full-text index error; used substring fallback"
		} else {
			for rows.Next() {
				var id int64
				var rank float64
				if err := rows.Scan(&id, &rank); err != nil {
					rows.Close()
					return nil, err
				}
				cands = append(cands, cand{id: id, score: 1.0 - rank})
			}
			rows.Close()
		}
		if len(cands) == 0 {
			// 2. Substring fallback: every term must appear in name, namespace,
			// description, tags, owner or a column name/description.
			where := []string{"1=1"}
			var args []any
			for _, t := range terms {
				like := "%" + escapeLike(t) + "%"
				where = append(where, `(a.name LIKE ? ESCAPE '\' OR a.namespace LIKE ? ESCAPE '\' OR a.description LIKE ? ESCAPE '\' OR a.tags LIKE ? ESCAPE '\' OR a.owner LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM asset_columns c WHERE c.asset_id = a.id AND (c.name LIKE ? ESCAPE '\' OR c.description LIKE ? ESCAPE '\')))`)
				for i := 0; i < 7; i++ {
					args = append(args, like)
				}
			}
			rows, err := s.db.QueryContext(ctx, `SELECT a.id FROM assets a WHERE `+strings.Join(where, " AND ")+` ORDER BY a.updated_at DESC LIMIT ?`, append(args, ftsCandidateLimit)...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return nil, err
				}
				cands = append(cands, cand{id: id, score: 1.0})
			}
			rows.Close()
			if len(cands) > 0 {
				warning = "no exact full-text match; showing substring matches"
			}
		}
	}
	res.Warning = warning

	// 3. Load candidate assets (with health and columns).
	assetsByID := map[int64]*catalog.Asset{}
	if len(cands) > 0 {
		ids := make([]any, 0, len(cands))
		for _, c := range cands {
			ids = append(ids, c.id)
		}
		rows, err := s.db.QueryContext(ctx, assetSelect+` WHERE a.id IN (`+placeholders(len(ids))+`)`, ids...)
		if err != nil {
			return nil, err
		}
		var list []*catalog.Asset
		for rows.Next() {
			a, err := scanAssetRow(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			list = append(list, a)
			assetsByID[a.ID] = a
		}
		rows.Close()
		if err := s.loadColumns(ctx, list); err != nil {
			return nil, err
		}
	}
	metas, err := s.namespaceMetas(ctx)
	if err != nil {
		return nil, err
	}
	// Total checks per asset (for hasChecks filter).
	checkCounts := map[int64]int{}
	if q.HasChecks != nil && len(cands) > 0 {
		ids := make([]any, 0, len(cands))
		for _, c := range cands {
			ids = append(ids, c.id)
		}
		rows, err := s.db.QueryContext(ctx, `SELECT asset_id, COUNT(*) FROM quality_checks WHERE asset_id IN (`+placeholders(len(ids))+`) GROUP BY asset_id`, ids...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				rows.Close()
				return nil, err
			}
			checkCounts[id] = n
		}
		rows.Close()
	}

	// 4. Access filter, scoring and facets.
	facets := catalog.Facets{Types: map[string]int{}, Namespaces: map[string]int{}, Owners: map[string]int{}, Tags: map[string]int{}, Health: map[string]int{}}
	type scored struct {
		hit catalog.SearchHit
		id  int64
	}
	var pool []scored
	for _, c := range cands {
		a := assetsByID[c.id]
		if a == nil {
			continue
		}
		m := nsMetaFor(metas, a.Namespace)
		if !access.CanReadAsset(a.Namespace, m.Visibility, a.Name, a.Visibility, a.Owner) {
			continue
		}
		score, mcols, mfields, _ := scoreHit(a, c.score, terms, fullQuery)
		facets.Types[string(a.Type)]++
		facets.Namespaces[a.Namespace]++
		if a.Owner != "" {
			facets.Owners[a.Owner]++
		}
		for _, t := range a.Tags {
			facets.Tags[t]++
		}
		facets.Health[a.Health]++
		pool = append(pool, scored{hit: catalog.SearchHit{Asset: *a, Score: score, Snippet: makeSnippet(a), MatchedColumns: mcols, MatchedFields: mfields}, id: a.ID})
	}
	res.Facets = facets

	// 5. Apply facet filters.
	filtered := make([]scored, 0, len(pool))
	for _, sc := range pool {
		a := &sc.hit.Asset
		if len(q.Types) > 0 {
			ok := false
			for _, t := range q.Types {
				if a.Type == t {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		if q.Namespace != "" && !strings.EqualFold(a.Namespace, q.Namespace) {
			continue
		}
		if q.Owner != "" && !strings.EqualFold(a.Owner, q.Owner) {
			continue
		}
		if q.Health != "" && a.Health != q.Health {
			continue
		}
		tagOK := true
		for _, t := range q.Tags {
			if !hasTag(a.Tags, t) {
				tagOK = false
				break
			}
		}
		if !tagOK {
			continue
		}
		if q.HasChecks != nil {
			has := checkCounts[sc.id] > 0
			if has != *q.HasChecks {
				continue
			}
		}
		filtered = append(filtered, sc)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].hit.Score != filtered[j].hit.Score {
			return filtered[i].hit.Score > filtered[j].hit.Score
		}
		if !filtered[i].hit.Asset.UpdatedAt.Equal(filtered[j].hit.Asset.UpdatedAt) {
			return filtered[i].hit.Asset.UpdatedAt.After(filtered[j].hit.Asset.UpdatedAt)
		}
		return filtered[i].id < filtered[j].id
	})
	res.Total = len(filtered)
	if offset < res.Total {
		end := offset + limit
		if end > res.Total {
			end = res.Total
		}
		for _, sc := range filtered[offset:end] {
			res.Hits = append(res.Hits, sc.hit)
		}
	}
	res.TookMs = float64(time.Since(started).Microseconds()) / 1000.0
	return res, nil
}

func firstNonEmpty(v string, alts ...string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	if len(alts) > 0 {
		return alts[0]
	}
	return ""
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
