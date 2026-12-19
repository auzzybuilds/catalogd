// Package lineage implements a small, dependency-free SQL parser that derives
// table-level and column-level lineage from SELECT, CTAS, VIEW and INSERT
// statements. It is intentionally tolerant: statements that do not produce
// lineage (SET, DROP, CREATE INDEX, ...) are skipped, while broken lineage
// statements return an error with the source position.
package lineage

import (
	"fmt"
	"sort"
	"strings"
)

// Statement kinds.
const (
	KindCTAS   = "ctas"
	KindView   = "view"
	KindInsert = "insert"
	KindSelect = "select"
)

// TableRef is a base table referenced by a statement.
type TableRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// FQN returns namespace.name.
func (t TableRef) FQN() string { return t.Namespace + "." + t.Name }

// ColumnMapping links a source column of a base table to an output column of
// the statement target. A SourceColumn or TargetColumn of "*" is a wildcard
// that must be expanded against the catalog when the statement is applied.
type ColumnMapping struct {
	SourceNamespace string `json:"sourceNamespace"`
	SourceAsset     string `json:"sourceAsset"`
	SourceColumn    string `json:"sourceColumn"`
	TargetColumn    string `json:"targetColumn"`
	Transform       string `json:"transform,omitempty"`
	Direct          bool   `json:"direct"`
}

// Statement is the lineage extracted from one SQL statement.
type Statement struct {
	Kind            string          `json:"kind"`
	TargetNamespace string          `json:"targetNamespace,omitempty"`
	TargetName      string          `json:"targetName,omitempty"`
	TargetColumns   []string        `json:"targetColumns,omitempty"`
	Tables          []TableRef      `json:"tables"`
	Mappings        []ColumnMapping `json:"mappings"`
	OutputColumns   []string        `json:"outputColumns,omitempty"`
	SQL             string          `json:"sql"`
	Position        int             `json:"position"`
}

// TargetFQN returns the target namespace.name, or "" for a bare SELECT.
func (s Statement) TargetFQN() string {
	if s.TargetName == "" {
		return ""
	}
	return s.TargetNamespace + "." + s.TargetName
}

// Script is the result of parsing a SQL script with one or more statements.
type Script struct {
	Statements []Statement `json:"statements"`
	Tables     []TableRef  `json:"tables"`
}

// ParseScript parses zero or more SQL statements and returns lineage for all
// statements that produce lineage. Unqualified identifiers are resolved into
// defaultNamespace.
func ParseScript(sql, defaultNamespace string) (*Script, error) {
	if strings.TrimSpace(defaultNamespace) == "" {
		defaultNamespace = "default"
	}
	lex, err := lexSQL(sql)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: lex.tokens, src: sql}
	stmts, err := p.parseScript(strings.ToLower(defaultNamespace))
	if err != nil {
		return nil, err
	}
	out := &Script{Statements: stmts}
	seen := map[string]bool{}
	for _, st := range stmts {
		for _, t := range st.Tables {
			if !seen[t.FQN()] {
				seen[t.FQN()] = true
				out.Tables = append(out.Tables, t)
			}
		}
	}
	sort.Slice(out.Tables, func(i, j int) bool { return out.Tables[i].FQN() < out.Tables[j].FQN() })
	return out, nil
}

// Parse parses exactly one lineage-producing statement. A script with several
// statements returns an error; use ParseScript for scripts.
func Parse(sql, defaultNamespace string) (*Statement, error) {
	sc, err := ParseScript(sql, defaultNamespace)
	if err != nil {
		return nil, err
	}
	if len(sc.Statements) == 0 {
		return nil, fmt.Errorf("no lineage statement found: expected SELECT, CREATE TABLE AS, CREATE VIEW or INSERT ... SELECT")
	}
	if len(sc.Statements) > 1 {
		return nil, fmt.Errorf("expected one statement, found %d: use ParseScript for multi-statement SQL", len(sc.Statements))
	}
	return &sc.Statements[0], nil
}

// LooksLikeSQL reports whether s starts with a SQL statement that can carry
// lineage (SELECT, WITH, CREATE, INSERT), ignoring leading whitespace and
// comments.
func LooksLikeSQL(s string) bool {
	t := strings.TrimSpace(s)
	for {
		switch {
		case strings.HasPrefix(t, "--"):
			if i := strings.IndexByte(t, '\n'); i >= 0 {
				t = strings.TrimSpace(t[i+1:])
				continue
			}
			return false
		case strings.HasPrefix(t, "/*"):
			if i := strings.Index(t[2:], "*/"); i >= 0 {
				t = strings.TrimSpace(t[4+i:])
				continue
			}
			return false
		}
		break
	}
	up := strings.ToUpper(t)
	for _, kw := range []string{"SELECT", "WITH", "CREATE", "INSERT"} {
		if strings.HasPrefix(up, kw) {
			if len(up) == len(kw) {
				return true
			}
			c := up[len(kw)]
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '(' {
				return true
			}
		}
	}
	return false
}
