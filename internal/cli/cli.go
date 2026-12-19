// Package cli implements the catalogd command line interface.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/auzzybuilds/catalogd"
	"github.com/auzzybuilds/catalogd/client"
	"github.com/auzzybuilds/catalogd/internal/api"
	"github.com/auzzybuilds/catalogd/internal/catalog"
	"github.com/auzzybuilds/catalogd/internal/seed"
	"github.com/auzzybuilds/catalogd/internal/store"
)

const usageText = `Catalogd - self-hosted data and AI asset catalog

Usage:
  catalogd serve [--addr :8080] [--db catalogd.db] [--admin-token TOKEN]
  catalogd seed [--db catalogd.db] [--assets 540] [--reset]
  catalogd version

  catalogd asset create --namespace NS --name NAME [--type table] [--description ...]
                        [--owner ...] [--tags a,b] [--visibility public|restricted]
                        [--format ...] [--definition SQL | --sql-file FILE]
                        [--column "name:type:description"] [--file asset.json]
  catalogd asset list [--namespace NS] [--type T] [--owner O] [--tag T] [--health H]
                      [--sort updated|name|created|version] [--limit N] [--offset N]
  catalogd asset get <namespace/name>
  catalogd asset update <namespace/name> [--description ...] [--owner ...] [--tags a,b]
                        [--visibility ...] [--sql-file FILE] [--message ...]
  catalogd asset delete <namespace/name>
  catalogd asset versions <namespace/name>

  catalogd lineage <namespace/name> [--direction both|upstream|downstream] [--depth 3] [--columns]
  catalogd lineage sql (--sql SQL | --file FILE) [--target namespace.name]

  catalogd search <query...> [--type T] [--namespace NS] [--owner O] [--tag T] [--health H] [--limit N]

  catalogd check list --asset <ns/name>
  catalogd check add --asset <ns/name> --name NAME --kind KIND [--description ...] [--config JSON]
  catalogd check record --asset <ns/name> --check NAME_OR_ID --status pass|warn|fail|error
                        [--message ...] [--duration-ms N]

  catalogd grant list
  catalogd grant add --subject user:NAME|role:ROLE --scope asset:ns.name|namespace:ns
                     --permission read|write|admin
  catalogd grant remove <id>

  catalogd import --driver sqlite|postgres --dsn DSN_OR_PATH [--namespace NS] [--schema S]
                  [--owner OWNER] [--dry-run]
  catalogd audit [--actor A] [--action A] [--resource-type T] [--limit N]
  catalogd user create --username NAME --role admin|editor|viewer
  catalogd user list
  catalogd token create [--user NAME] [--name NAME]
  catalogd token list [--user NAME]
  catalogd token revoke <id>

Global environment:
  CATALOGD_URL    server URL (default http://localhost:8080)
  CATALOGD_TOKEN  API token used by client commands
  CATALOGD_DB     database path for serve and seed (default catalogd.db)
  CATALOGD_ADDR   listen address for serve (default :8080)
  CATALOGD_ADMIN_TOKEN  fixed bootstrap admin token (min 16 chars)

Every client command accepts --url, --token and --json.
`

// Run executes the CLI and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	var err error
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return 0
	case "version", "--version":
		fmt.Fprintf(stdout, "catalogd %s\n", catalog.Version)
		return 0
	case "serve":
		err = runServe(args[1:], stdout, stderr)
	case "seed":
		err = runSeed(args[1:], stdout, stderr)
	case "asset":
		err = runAsset(args[1:], stdout, stderr)
	case "lineage":
		err = runLineage(args[1:], stdout, stderr)
	case "search":
		err = runSearch(args[1:], stdout, stderr)
	case "check":
		err = runCheck(args[1:], stdout, stderr)
	case "grant":
		err = runGrant(args[1:], stdout, stderr)
	case "import":
		err = runImport(args[1:], stdout, stderr)
	case "audit":
		err = runAudit(args[1:], stdout, stderr)
	case "user":
		err = runUser(args[1:], stdout, stderr)
	case "token":
		err = runToken(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usageText)
		return 2
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// shared flags and output helpers
// ---------------------------------------------------------------------------

type globalFlags struct {
	url   string
	token string
	json  bool
}

func (g *globalFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&g.url, "url", envOr("CATALOGD_URL", "http://localhost:8080"), "Catalogd server URL")
	fs.StringVar(&g.token, "token", os.Getenv("CATALOGD_TOKEN"), "API token")
	fs.BoolVar(&g.json, "json", false, "print raw JSON output")
}

func (g *globalFlags) client() *client.Client { return client.New(g.url, g.token) }

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func table(w io.Writer, headers []string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	_ = tw.Flush()
}

func parseArgs(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	return nil
}

type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

// ---------------------------------------------------------------------------
// serve / seed
// ---------------------------------------------------------------------------

func runServe(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("serve", stderr)
	addr := fs.String("addr", envOr("CATALOGD_ADDR", ":8080"), "listen address")
	dbPath := fs.String("db", envOr("CATALOGD_DB", "catalogd.db"), "SQLite database path")
	adminToken := fs.String("admin-token", os.Getenv("CATALOGD_ADMIN_TOKEN"), "fixed bootstrap admin token (min 16 chars)")
	logLevel := fs.String("log-level", envOr("CATALOGD_LOG_LEVEL", "info"), "log level: debug, info, warn, error")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	lvl := slog.LevelInfo
	switch strings.ToLower(*logLevel) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	}
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: lvl}))
	st, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	token, created, err := st.BootstrapAdmin(ctx, *adminToken)
	if err != nil {
		return err
	}
	if created {
		if strings.TrimSpace(*adminToken) != "" {
			fmt.Fprintln(stderr, "catalogd: created bootstrap admin user 'admin' with the token from --admin-token/CATALOGD_ADMIN_TOKEN")
		} else {
			fmt.Fprintf(stdout, "Catalogd bootstrap admin token (shown once, store it now):\n  %s\n\n", token)
		}
	}
	handler := api.New(st, api.Options{StaticFS: catalogd.WebFS(), OpenAPI: catalogd.OpenAPI, Logger: logger, Version: catalog.Version})
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      180 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		fmt.Fprintf(stdout, "Catalogd %s listening on %s (database: %s)\n", catalog.Version, displayURL(*addr), *dbPath)
		logger.Info("server listening", "addr", *addr, "db", *dbPath, "version", catalog.Version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	logger.Info("shutting down")
	return srv.Shutdown(shutdownCtx)
}

// displayURL turns a listen address into a browsable URL.
func displayURL(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "http://localhost" + addr
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "http://localhost:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	return "http://" + addr
}

func runSeed(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("seed", stderr)
	dbPath := fs.String("db", envOr("CATALOGD_DB", "catalogd.db"), "SQLite database path")
	target := fs.Int("assets", seed.DefaultTarget, "target number of assets")
	reset := fs.Bool("reset", false, "wipe existing catalog data before seeding")
	jsonOut := fs.Bool("json", false, "print summary as JSON")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	if *target < 20 || *target > 20000 {
		return fmt.Errorf("--assets must be between 20 and 20000")
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	start := time.Now()
	sum, err := seed.Seed(context.Background(), st, seed.Options{Target: *target, Reset: *reset, Now: time.Now()})
	if err != nil {
		return err
	}
	if *jsonOut {
		return printJSON(stdout, sum)
	}
	fmt.Fprintf(stdout, "Seeded demo catalog in %s\n\n", time.Since(start).Round(time.Millisecond))
	table(stdout, []string{"metric", "count"}, [][]string{
		{"assets", strconv.Itoa(sum.Assets)},
		{"columns", strconv.Itoa(sum.Columns)},
		{"namespaces", strconv.Itoa(sum.Namespaces)},
		{"lineage edges", strconv.Itoa(sum.LineageEdges)},
		{"quality checks", strconv.Itoa(sum.Checks)},
		{"check runs", strconv.Itoa(sum.CheckRuns)},
		{"failing checks", strconv.Itoa(sum.Failing)},
		{"versions", strconv.Itoa(sum.Versions)},
		{"grants", strconv.Itoa(sum.Grants)},
		{"users", strconv.Itoa(sum.Users)},
	})
	fmt.Fprintln(stdout, "\nDemo API tokens (use one in the dashboard login or CLI --token):")
	names := make([]string, 0, len(sum.Tokens))
	for n := range sum.Tokens {
		names = append(names, n)
	}
	sort.Strings(names)
	rows := make([][]string, 0, len(names))
	for _, n := range names {
		rows = append(rows, []string{n, sum.Tokens[n]})
	}
	table(stdout, []string{"user", "token"}, rows)
	fmt.Fprintf(stdout, "\nNext steps:\n  catalogd serve --db %s\n  open http://localhost:8080 and sign in with a token above\n", *dbPath)
	return nil
}

// ---------------------------------------------------------------------------
// asset commands
// ---------------------------------------------------------------------------

func runAsset(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: catalogd asset create|list|get|update|delete|versions ...")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "create":
		return assetCreate(rest, stdout, stderr)
	case "list", "ls":
		return assetList(rest, stdout, stderr)
	case "get", "show":
		return assetGet(rest, stdout, stderr)
	case "update", "edit":
		return assetUpdate(rest, stdout, stderr)
	case "delete", "rm":
		return assetDelete(rest, stdout, stderr)
	case "versions", "history":
		return assetVersions(rest, stdout, stderr)
	default:
		return fmt.Errorf("unknown asset subcommand %q", sub)
	}
}

func splitFQN(s string) (string, string, error) {
	parts := strings.SplitN(strings.TrimSpace(s), "/", 2)
	if len(parts) != 2 {
		parts = strings.SplitN(strings.TrimSpace(s), ".", 2)
	}
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid asset reference %q: use namespace/name", s)
	}
	return parts[0], parts[1], nil
}

func assetCreate(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("asset create", stderr)
	var g globalFlags
	g.bind(fs)
	ns := fs.String("namespace", "", "namespace")
	name := fs.String("name", "", "asset name")
	typ := fs.String("type", "table", "asset type: table, file, dataset, dashboard, model, agent, skill")
	desc := fs.String("description", "", "description")
	owner := fs.String("owner", "", "owner username")
	tags := fs.String("tags", "", "comma separated tags")
	vis := fs.String("visibility", "", "public or restricted")
	format := fs.String("format", "", "format (parquet, csv, xgboost, ...)")
	definition := fs.String("definition", "", "definition text or SQL")
	sqlFile := fs.String("sql-file", "", "read SQL definition from a file")
	file := fs.String("file", "", "read the whole AssetInput from a JSON file")
	message := fs.String("message", "", "version message")
	var cols stringList
	fs.Var(&cols, "column", "column spec name:type[:description] (repeatable)")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	in := client.AssetInput{}
	if *file != "" {
		data, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &in); err != nil {
			return fmt.Errorf("parse %s: %w", *file, err)
		}
	}
	if *ns != "" {
		in.Namespace = *ns
	}
	if *name != "" {
		in.Name = *name
	}
	if *typ != "" {
		in.Type = *typ
	}
	if *desc != "" {
		in.Description = *desc
	}
	if *owner != "" {
		in.Owner = *owner
	}
	if *tags != "" {
		for _, t := range strings.Split(*tags, ",") {
			if t = strings.TrimSpace(t); t != "" {
				in.Tags = append(in.Tags, t)
			}
		}
	}
	if *vis != "" {
		in.Visibility = *vis
	}
	if *format != "" {
		in.Format = *format
	}
	if *definition != "" {
		in.Definition = *definition
	}
	if *sqlFile != "" {
		data, err := os.ReadFile(*sqlFile)
		if err != nil {
			return err
		}
		in.Definition = string(data)
	}
	if *message != "" {
		in.Message = *message
	}
	for _, spec := range cols {
		parts := strings.SplitN(spec, ":", 3)
		c := client.Column{Name: parts[0], Nullable: true}
		if len(parts) > 1 {
			c.Type = parts[1]
		}
		if len(parts) > 2 {
			c.Description = parts[2]
		}
		in.Columns = append(in.Columns, c)
	}
	if in.Name == "" {
		return fmt.Errorf("--name is required (or provide --file)")
	}
	a, err := g.client().CreateAsset(context.Background(), in)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, a)
	}
	fmt.Fprintf(stdout, "Created %s (%s, version %d, %d columns)\n", a.FullName, a.Type, a.Version, len(a.Columns))
	return nil
}

func assetList(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("asset list", stderr)
	var g globalFlags
	g.bind(fs)
	var f client.AssetListFilter
	fs.StringVar(&f.Namespace, "namespace", "", "filter by namespace")
	fs.StringVar(&f.Type, "type", "", "filter by type")
	fs.StringVar(&f.Owner, "owner", "", "filter by owner")
	fs.StringVar(&f.Tag, "tag", "", "filter by tag")
	fs.StringVar(&f.Health, "health", "", "filter by health")
	fs.StringVar(&f.Sort, "sort", "updated", "sort: updated, name, created, version")
	fs.IntVar(&f.Limit, "limit", 50, "maximum results")
	fs.IntVar(&f.Offset, "offset", 0, "offset")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	res, err := g.client().ListAssets(context.Background(), f)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, res)
	}
	rows := make([][]string, 0, len(res.Items))
	for _, a := range res.Items {
		rows = append(rows, []string{a.FullName, a.Type, a.Owner, a.Health, fmt.Sprintf("v%d", a.Version), strings.Join(a.Tags, ","), truncate(a.Description, 60)})
	}
	table(stdout, []string{"ASSET", "TYPE", "OWNER", "HEALTH", "VER", "TAGS", "DESCRIPTION"}, rows)
	fmt.Fprintf(stdout, "\nshowing %d of %d assets\n", len(res.Items), res.Total)
	return nil
}

func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func assetGet(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("asset get", stderr)
	var g globalFlags
	g.bind(fs)
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: catalogd asset get <namespace/name>")
	}
	ns, name, err := splitFQN(fs.Arg(0))
	if err != nil {
		return err
	}
	a, err := g.client().GetAsset(context.Background(), ns, name)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, a)
	}
	fmt.Fprintf(stdout, "%s\n", a.FullName)
	fmt.Fprintf(stdout, "  type:        %s\n  owner:       %s\n  visibility:  %s\n  health:      %s\n  version:     v%d\n  tags:        %s\n", a.Type, a.Owner, a.Visibility, a.Health, a.Version, strings.Join(a.Tags, ", "))
	if a.Format != "" {
		fmt.Fprintf(stdout, "  format:      %s\n", a.Format)
	}
	fmt.Fprintf(stdout, "  description: %s\n", a.Description)
	if len(a.Columns) > 0 {
		fmt.Fprintln(stdout, "\nColumns:")
		rows := make([][]string, 0, len(a.Columns))
		for _, c := range a.Columns {
			flags := ""
			if c.PrimaryKey {
				flags += "PK "
			}
			if !c.Nullable {
				flags += "NOT NULL"
			}
			rows = append(rows, []string{c.Name, c.Type, strings.TrimSpace(flags), c.Description})
		}
		table(stdout, []string{"COLUMN", "TYPE", "KEY", "DESCRIPTION"}, rows)
	}
	if a.Definition != "" {
		fmt.Fprintf(stdout, "\nDefinition:\n%s\n", a.Definition)
	}
	return nil
}

func assetUpdate(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("asset update", stderr)
	var g globalFlags
	g.bind(fs)
	desc := fs.String("description", "", "new description")
	owner := fs.String("owner", "", "new owner")
	tags := fs.String("tags", "", "new comma separated tags")
	vis := fs.String("visibility", "", "new visibility")
	definition := fs.String("definition", "", "new definition")
	sqlFile := fs.String("sql-file", "", "read new SQL definition from file")
	format := fs.String("format", "", "new format")
	message := fs.String("message", "", "version message")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: catalogd asset update <namespace/name> [flags]")
	}
	ns, name, err := splitFQN(fs.Arg(0))
	if err != nil {
		return err
	}
	var patch client.AssetPatch
	patch.Message = *message
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["description"] {
		patch.Description = desc
	}
	if set["owner"] {
		patch.Owner = owner
	}
	if set["tags"] {
		list := []string{}
		for _, t := range strings.Split(*tags, ",") {
			if t = strings.TrimSpace(t); t != "" {
				list = append(list, t)
			}
		}
		patch.Tags = &list
	}
	if set["visibility"] {
		patch.Visibility = vis
	}
	if set["definition"] {
		patch.Definition = definition
	}
	if set["sql-file"] {
		if *sqlFile == "" {
			empty := ""
			patch.Definition = &empty
		} else {
			data, err := os.ReadFile(*sqlFile)
			if err != nil {
				return err
			}
			s := string(data)
			patch.Definition = &s
		}
	}
	if set["format"] {
		patch.Format = format
	}
	a, err := g.client().UpdateAsset(context.Background(), ns, name, patch)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, a)
	}
	fmt.Fprintf(stdout, "Updated %s to version %d\n", a.FullName, a.Version)
	return nil
}

func assetDelete(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("asset delete", stderr)
	var g globalFlags
	g.bind(fs)
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: catalogd asset delete <namespace/name>")
	}
	ns, name, err := splitFQN(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := g.client().DeleteAsset(context.Background(), ns, name); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Deleted %s/%s\n", ns, name)
	return nil
}

func assetVersions(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("asset versions", stderr)
	var g globalFlags
	g.bind(fs)
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: catalogd asset versions <namespace/name>")
	}
	ns, name, err := splitFQN(fs.Arg(0))
	if err != nil {
		return err
	}
	items, err := g.client().ListVersions(context.Background(), ns, name)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, items)
	}
	rows := make([][]string, 0, len(items))
	for _, v := range items {
		rows = append(rows, []string{fmt.Sprintf("v%d", v.Version), v.CreatedAt.Format(time.RFC3339), v.CreatedBy, v.Message})
	}
	table(stdout, []string{"VERSION", "CREATED", "BY", "MESSAGE"}, rows)
	return nil
}

// ---------------------------------------------------------------------------
// lineage / search
// ---------------------------------------------------------------------------

func runLineage(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "sql" {
		args = args[1:]
		fs := newFlagSet("lineage sql", stderr)
		var g globalFlags
		g.bind(fs)
		sqlText := fs.String("sql", "", "SQL text")
		file := fs.String("file", "", "SQL file")
		target := fs.String("target", "", "target asset namespace.name for bare SELECT statements")
		if err := parseArgs(fs, args); err != nil {
			return err
		}
		text := *sqlText
		if *file != "" {
			data, err := os.ReadFile(*file)
			if err != nil {
				return err
			}
			text = string(data)
		}
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("provide --sql or --file")
		}
		res, err := g.client().LineageSQL(context.Background(), text, *target)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, res)
		}
		if res.Preview {
			fmt.Fprintf(stdout, "Preview (nothing stored): %d source tables, %d output columns\n", len(res.Tables), len(res.Columns))
			rows := make([][]string, 0, len(res.Mappings))
			for _, m := range res.Mappings {
				kind := "derived"
				if m.Direct {
					kind = "direct"
				}
				rows = append(rows, []string{m.SourceNamespace + "." + m.SourceAsset + "." + m.SourceColumn, m.TargetColumn, kind, truncate(m.Transform, 60)})
			}
			table(stdout, []string{"SOURCE COLUMN", "TARGET COLUMN", "KIND", "TRANSFORM"}, rows)
			return nil
		}
		fmt.Fprintf(stdout, "Applied lineage: %d edges added, targets: %s\n", res.EdgesAdded, strings.Join(res.Targets, ", "))
		rows := make([][]string, 0, len(res.Statements))
		for _, s := range res.Statements {
			rows = append(rows, []string{s.Kind, s.Target, strings.Join(s.SourceTables, ", "), strconv.Itoa(s.TableEdges), strconv.Itoa(s.ColumnEdges)})
		}
		table(stdout, []string{"KIND", "TARGET", "SOURCES", "TABLE EDGES", "COLUMN EDGES"}, rows)
		if len(res.AssetsCreated) > 0 {
			fmt.Fprintf(stdout, "Auto-registered assets: %s\n", strings.Join(res.AssetsCreated, ", "))
		}
		return nil
	}
	fs := newFlagSet("lineage", stderr)
	var g globalFlags
	g.bind(fs)
	direction := fs.String("direction", "both", "both, upstream or downstream")
	depth := fs.Int("depth", 3, "maximum hops (1-10)")
	columns := fs.Bool("columns", false, "include column-level lineage")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: catalogd lineage <namespace/name> [--direction ...] [--depth N] [--columns]")
	}
	ns, name, err := splitFQN(fs.Arg(0))
	if err != nil {
		return err
	}
	graph, err := g.client().GetLineage(context.Background(), ns, name, client.LineageOptions{Direction: *direction, Depth: *depth, Columns: *columns})
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, graph)
	}
	fmt.Fprintf(stdout, "Lineage for %s (%s, depth %d)\n\n", graph.Root, graph.Direction, graph.Depth)
	fmt.Fprintf(stdout, "Upstream (%d): %s\n", len(graph.Upstream), orNone(graph.Upstream))
	fmt.Fprintf(stdout, "Downstream (%d): %s\n\n", len(graph.Downstream), orNone(graph.Downstream))
	rows := make([][]string, 0, len(graph.Edges))
	for _, e := range graph.Edges {
		src, dst := e.Source, e.Target
		if e.SourceColumn != "" || e.TargetColumn != "" {
			src += "." + e.SourceColumn
			dst += "." + e.TargetColumn
		}
		rows = append(rows, []string{e.Kind, src, dst, truncate(e.Transform, 50)})
	}
	table(stdout, []string{"KIND", "SOURCE", "TARGET", "TRANSFORM"}, rows)
	fmt.Fprintf(stdout, "\n%d nodes, %d edges\n", len(graph.Nodes), len(graph.Edges))
	return nil
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

func runSearch(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("search", stderr)
	var g globalFlags
	g.bind(fs)
	typeF := fs.String("type", "", "filter by type (comma separated)")
	nsF := fs.String("namespace", "", "filter by namespace")
	ownerF := fs.String("owner", "", "filter by owner")
	tagF := fs.String("tag", "", "filter by tag (comma separated)")
	healthF := fs.String("health", "", "filter by health")
	limit := fs.Int("limit", 20, "maximum results")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	opts := client.SearchOptions{Q: strings.Join(fs.Args(), " "), Namespace: *nsF, Owner: *ownerF, Health: *healthF, Limit: *limit}
	for _, t := range strings.Split(*typeF, ",") {
		if t = strings.TrimSpace(t); t != "" {
			opts.Types = append(opts.Types, t)
		}
	}
	for _, t := range strings.Split(*tagF, ",") {
		if t = strings.TrimSpace(t); t != "" {
			opts.Tags = append(opts.Tags, t)
		}
	}
	res, err := g.client().Search(context.Background(), opts)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, res)
	}
	for i, h := range res.Hits {
		a := h.Asset
		fmt.Fprintf(stdout, "%2d. %-45s %-9s score %.2f  %s\n", i+1, a.FullName, a.Type, h.Score, strings.Join(a.Tags, ","))
		fmt.Fprintf(stdout, "    owner: %s  health: %s  v%d\n", a.Owner, a.Health, a.Version)
		if h.Snippet != "" {
			fmt.Fprintf(stdout, "    %s\n", truncate(h.Snippet, 120))
		}
		if len(h.MatchedColumns) > 0 {
			fmt.Fprintf(stdout, "    matched columns: %s\n", strings.Join(h.MatchedColumns, ", "))
		}
	}
	if res.Warning != "" {
		fmt.Fprintf(stdout, "\nnote: %s\n", res.Warning)
	}
	fmt.Fprintf(stdout, "\n%d results of %d matches (%.2f ms)\n", len(res.Hits), res.Total, res.TookMs)
	return nil
}

// ---------------------------------------------------------------------------
// checks
// ---------------------------------------------------------------------------

func runCheck(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: catalogd check list|add|record ...")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls":
		fs := newFlagSet("check list", stderr)
		var g globalFlags
		g.bind(fs)
		asset := fs.String("asset", "", "asset namespace/name")
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		if *asset == "" {
			return fmt.Errorf("--asset is required")
		}
		ns, name, err := splitFQN(*asset)
		if err != nil {
			return err
		}
		items, err := g.client().ListChecks(context.Background(), ns, name)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, items)
		}
		rows := make([][]string, 0, len(items))
		for _, c := range items {
			last := c.LastStatus
			if last == "" {
				last = "pending"
			}
			rows = append(rows, []string{strconv.FormatInt(c.ID, 10), c.Name, c.Kind, boolStr(c.Enabled), last, strconv.Itoa(c.RunCount), truncate(c.LastMessage, 50)})
		}
		table(stdout, []string{"ID", "NAME", "KIND", "ENABLED", "LAST STATUS", "RUNS", "MESSAGE"}, rows)
		return nil
	case "add", "create":
		fs := newFlagSet("check add", stderr)
		var g globalFlags
		g.bind(fs)
		asset := fs.String("asset", "", "asset namespace/name")
		name := fs.String("name", "", "check name")
		kind := fs.String("kind", "not_null", "check kind: "+strings.Join(catalog.CheckKinds, ", "))
		desc := fs.String("description", "", "description")
		config := fs.String("config", "", "JSON config, e.g. '{\"column\":\"order_id\"}'")
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		if *asset == "" || *name == "" {
			return fmt.Errorf("--asset and --name are required")
		}
		ns, aname, err := splitFQN(*asset)
		if err != nil {
			return err
		}
		in := client.CheckInput{Name: *name, Kind: *kind, Description: *desc}
		if *config != "" {
			if err := json.Unmarshal([]byte(*config), &in.Config); err != nil {
				return fmt.Errorf("invalid --config JSON: %w", err)
			}
		}
		c, err := g.client().CreateCheck(context.Background(), ns, aname, in)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, c)
		}
		fmt.Fprintf(stdout, "Added check %q (id %d) to %s\n", c.Name, c.ID, c.Asset)
		return nil
	case "record", "run":
		fs := newFlagSet("check record", stderr)
		var g globalFlags
		g.bind(fs)
		asset := fs.String("asset", "", "asset namespace/name")
		checkRef := fs.String("check", "", "check name or id")
		status := fs.String("status", "", "pass, warn, fail or error")
		message := fs.String("message", "", "result message")
		duration := fs.Int("duration-ms", 0, "duration in milliseconds")
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		if *asset == "" || *checkRef == "" || *status == "" {
			return fmt.Errorf("--asset, --check and --status are required")
		}
		ns, aname, err := splitFQN(*asset)
		if err != nil {
			return err
		}
		cl := g.client()
		ctx := context.Background()
		checks, err := cl.ListChecks(ctx, ns, aname)
		if err != nil {
			return err
		}
		var id int64
		for _, c := range checks {
			if strings.EqualFold(c.Name, *checkRef) || strconv.FormatInt(c.ID, 10) == *checkRef {
				id = c.ID
				break
			}
		}
		if id == 0 {
			return fmt.Errorf("check %q not found on %s/%s", *checkRef, ns, aname)
		}
		run, err := cl.RecordCheckRun(ctx, ns, aname, id, client.CheckRunInput{Status: *status, Message: *message, DurationMs: *duration})
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, run)
		}
		fmt.Fprintf(stdout, "Recorded %s for check %q (id %d) on %s/%s\n", run.Status, run.CheckName, run.CheckID, ns, aname)
		return nil
	default:
		return fmt.Errorf("unknown check subcommand %q", sub)
	}
}

func boolStr(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// ---------------------------------------------------------------------------
// grants / audit / users / tokens / import
// ---------------------------------------------------------------------------

func runGrant(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: catalogd grant list|add|remove ...")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls":
		fs := newFlagSet("grant list", stderr)
		var g globalFlags
		g.bind(fs)
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		items, err := g.client().ListGrants(context.Background())
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, items)
		}
		rows := make([][]string, 0, len(items))
		for _, gr := range items {
			rows = append(rows, []string{strconv.FormatInt(gr.ID, 10), gr.SubjectType + ":" + gr.Subject, gr.ScopeType + ":" + gr.Scope, gr.Permission, gr.CreatedBy})
		}
		table(stdout, []string{"ID", "SUBJECT", "SCOPE", "PERMISSION", "CREATED BY"}, rows)
		return nil
	case "add", "create":
		fs := newFlagSet("grant add", stderr)
		var g globalFlags
		g.bind(fs)
		subject := fs.String("subject", "", "user:NAME or role:ROLE")
		scope := fs.String("scope", "", "asset:ns.name or namespace:ns")
		permission := fs.String("permission", "read", "read, write or admin")
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		sp := strings.SplitN(*subject, ":", 2)
		scp := strings.SplitN(*scope, ":", 2)
		if len(sp) != 2 || len(scp) != 2 {
			return fmt.Errorf("--subject must be user:NAME or role:ROLE and --scope must be asset:ns.name or namespace:ns")
		}
		gr, err := g.client().CreateGrant(context.Background(), client.GrantInput{SubjectType: sp[0], Subject: sp[1], ScopeType: scp[0], Scope: scp[1], Permission: *permission})
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, gr)
		}
		fmt.Fprintf(stdout, "Granted %s on %s:%s to %s:%s (grant id %d)\n", gr.Permission, gr.ScopeType, gr.Scope, gr.SubjectType, gr.Subject, gr.ID)
		return nil
	case "remove", "rm", "delete", "revoke":
		fs := newFlagSet("grant remove", stderr)
		var g globalFlags
		g.bind(fs)
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: catalogd grant remove <id>")
		}
		id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil {
			return fmt.Errorf("grant id must be a number")
		}
		if err := g.client().DeleteGrant(context.Background(), id); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Removed grant %d\n", id)
		return nil
	default:
		return fmt.Errorf("unknown grant subcommand %q", sub)
	}
}

func runAudit(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("audit", stderr)
	var g globalFlags
	g.bind(fs)
	var opts client.AuditOptions
	fs.StringVar(&opts.Actor, "actor", "", "filter by actor")
	fs.StringVar(&opts.Action, "action", "", "filter by action (prefix match with *)")
	fs.StringVar(&opts.ResourceType, "resource-type", "", "filter by resource type")
	fs.StringVar(&opts.ResourceID, "resource-id", "", "filter by resource id")
	fs.IntVar(&opts.Limit, "limit", 50, "maximum entries")
	fs.IntVar(&opts.Offset, "offset", 0, "offset")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	res, err := g.client().ListAudit(context.Background(), opts)
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, res)
	}
	rows := make([][]string, 0, len(res.Items))
	for _, e := range res.Items {
		details, _ := json.Marshal(e.Details)
		rows = append(rows, []string{e.Time.Format("2006-01-02 15:04:05"), e.Actor, e.Action, e.ResourceType + ":" + e.ResourceID, truncate(string(details), 70)})
	}
	table(stdout, []string{"TIME (UTC)", "ACTOR", "ACTION", "RESOURCE", "DETAILS"}, rows)
	fmt.Fprintf(stdout, "\nshowing %d of %d audit entries\n", len(res.Items), res.Total)
	return nil
}

func runUser(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: catalogd user create --username NAME --role ROLE | catalogd user list")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "create", "add":
		fs := newFlagSet("user create", stderr)
		var g globalFlags
		g.bind(fs)
		username := fs.String("username", "", "username")
		role := fs.String("role", "viewer", "admin, editor or viewer")
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		if *username == "" {
			return fmt.Errorf("--username is required")
		}
		u, err := g.client().CreateUser(context.Background(), *username, *role)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, u)
		}
		fmt.Fprintf(stdout, "Created user %s with role %s\n", u.Username, u.Role)
		return nil
	case "list", "ls":
		fs := newFlagSet("user list", stderr)
		var g globalFlags
		g.bind(fs)
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		items, err := g.client().ListUsers(context.Background())
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, items)
		}
		rows := make([][]string, 0, len(items))
		for _, u := range items {
			rows = append(rows, []string{u.Username, u.Role, u.CreatedAt.Format(time.RFC3339)})
		}
		table(stdout, []string{"USERNAME", "ROLE", "CREATED"}, rows)
		return nil
	default:
		return fmt.Errorf("unknown user subcommand %q", sub)
	}
}

func runToken(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: catalogd token create|list|revoke ...")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "create":
		fs := newFlagSet("token create", stderr)
		var g globalFlags
		g.bind(fs)
		user := fs.String("user", "", "user name (defaults to the token owner)")
		name := fs.String("name", "", "token name")
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		t, err := g.client().CreateToken(context.Background(), *user, *name)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, t)
		}
		fmt.Fprintf(stdout, "Token %q for %s created (id %d). Store it now, it is shown only once:\n\n  %s\n", t.Name, t.User, t.ID, t.Secret)
		return nil
	case "list", "ls":
		fs := newFlagSet("token list", stderr)
		var g globalFlags
		g.bind(fs)
		user := fs.String("user", "", "filter by user (admin only)")
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		items, err := g.client().ListTokens(context.Background(), *user)
		if err != nil {
			return err
		}
		if g.json {
			return printJSON(stdout, items)
		}
		rows := make([][]string, 0, len(items))
		for _, t := range items {
			status := "active"
			if t.RevokedAt != nil {
				status = "revoked"
			}
			last := "-"
			if t.LastUsedAt != nil {
				last = t.LastUsedAt.Format(time.RFC3339)
			}
			rows = append(rows, []string{strconv.FormatInt(t.ID, 10), t.User, t.Name, t.Prefix, status, last})
		}
		table(stdout, []string{"ID", "USER", "NAME", "PREFIX", "STATUS", "LAST USED"}, rows)
		return nil
	case "revoke", "delete", "rm":
		fs := newFlagSet("token revoke", stderr)
		var g globalFlags
		g.bind(fs)
		if err := parseArgs(fs, rest); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: catalogd token revoke <id>")
		}
		id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil {
			return fmt.Errorf("token id must be a number")
		}
		if err := g.client().RevokeToken(context.Background(), id); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Revoked token %d\n", id)
		return nil
	default:
		return fmt.Errorf("unknown token subcommand %q", sub)
	}
}

func runImport(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("import", stderr)
	var g globalFlags
	g.bind(fs)
	driver := fs.String("driver", "", "sqlite or postgres")
	dsn := fs.String("dsn", "", "SQLite file path or PostgreSQL DSN")
	namespace := fs.String("namespace", "", "register all tables in this namespace (default: schema or 'default')")
	schema := fs.String("schema", "", "PostgreSQL schema filter")
	owner := fs.String("owner", "", "asset owner (defaults to the acting user)")
	dryRun := fs.Bool("dry-run", false, "scan and report without writing to the catalog")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	if *dsn == "" {
		return fmt.Errorf("--dsn is required")
	}
	drv := strings.ToLower(strings.TrimSpace(*driver))
	if drv == "" {
		if strings.HasPrefix(*dsn, "postgres://") || strings.HasPrefix(*dsn, "postgresql://") || strings.Contains(*dsn, "host=") {
			drv = "postgres"
		} else {
			drv = "sqlite"
		}
	}
	cl := g.client()
	ctx := context.Background()
	var (
		res *client.ImportResult
		err error
	)
	switch drv {
	case "sqlite", "sqlite3":
		f, ferr := os.Open(*dsn)
		if ferr != nil {
			return fmt.Errorf("open sqlite file: %w", ferr)
		}
		defer f.Close()
		res, err = cl.ImportSQLite(ctx, f, *namespace, *owner, *dryRun)
	case "postgres", "postgresql", "pg":
		res, err = cl.ImportPostgres(ctx, client.ImportRequest{Driver: "postgres", DSN: *dsn, Schema: *schema, Namespace: *namespace, Owner: *owner, DryRun: *dryRun})
	default:
		return fmt.Errorf("unsupported driver %q: use sqlite or postgres", *driver)
	}
	if err != nil {
		return err
	}
	if g.json {
		return printJSON(stdout, res)
	}
	if *dryRun {
		fmt.Fprintf(stdout, "Scan complete (%s): %d tables, %d columns. Nothing was written.\n\n", res.Driver, res.Tables, res.Columns)
		rows := make([][]string, 0, len(res.Scanned))
		for _, t := range res.Scanned {
			rows = append(rows, []string{t.Schema + "." + t.Name, t.Kind, strconv.Itoa(len(t.Columns)), truncate(t.Description, 50)})
		}
		table(stdout, []string{"TABLE", "KIND", "COLUMNS", "DESCRIPTION"}, rows)
		return nil
	}
	fmt.Fprintf(stdout, "Import complete (%s)\n\n", res.Driver)
	table(stdout, []string{"metric", "count"}, [][]string{
		{"tables scanned", strconv.Itoa(res.Tables)},
		{"columns", strconv.Itoa(res.Columns)},
		{"assets created", strconv.Itoa(res.AssetsCreated)},
		{"assets updated", strconv.Itoa(res.AssetsUpdated)},
		{"assets unchanged", strconv.Itoa(res.AssetsUnchanged)},
		{"reference edges", strconv.Itoa(res.ReferenceEdges)},
		{"namespaces", strings.Join(res.Namespaces, ", ")},
	})
	return nil
}
