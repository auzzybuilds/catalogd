// Package seed builds a deterministic demo catalog with realistic namespaces,
// tables, SQL transformations, lineage, quality checks, grants and audit data.
package seed

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/verkstaddev/catalogd/internal/catalog"
	"github.com/verkstaddev/catalogd/internal/store"
)

// DemoTokens are the deterministic API tokens created by the seed command.
const (
	AdminToken  = "demo-admin-token-catalogd-2026"
	MayaToken   = "demo-editor-token-maya-2026"
	LiamToken   = "demo-editor-token-liam-2026"
	DanaToken   = "demo-viewer-token-dana-2026"
	PriyaToken  = "demo-editor-token-priya-2026"
	SamToken    = "demo-viewer-token-sam-2026"
	DemoToken16 = "demo-admin-token-catalogd-2026"
)

// DefaultTarget is the default number of assets the seed creates.
const DefaultTarget = 540

// Options configures Seed.
type Options struct {
	Target int       // total assets to create (default DefaultTarget)
	Reset  bool      // wipe existing data first
	Now    time.Time // clock for timestamps (default time.Now)
}

// Summary describes what Seed created.
type Summary struct {
	Assets       int               `json:"assets"`
	Columns      int               `json:"columns"`
	Namespaces   int               `json:"namespaces"`
	LineageEdges int               `json:"lineageEdges"`
	Checks       int               `json:"checks"`
	CheckRuns    int               `json:"checkRuns"`
	Grants       int               `json:"grants"`
	Users        int               `json:"users"`
	Versions     int               `json:"versions"`
	Failing      int               `json:"failingChecks"`
	Tokens       map[string]string `json:"tokens"`
}

// DemoTokens lists the demo users and their tokens for README and CLI output.
func DemoTokens() map[string]string {
	return map[string]string{
		"admin": AdminToken,
		"maya":  MayaToken,
		"liam":  LiamToken,
		"priya": PriyaToken,
		"dana":  DanaToken,
		"sam":   SamToken,
	}
}

type seeder struct {
	st      *store.Store
	ctx     context.Context
	now     time.Time
	admin   store.Actor
	access  *store.Access
	rnd     *rand.Rand
	summary Summary
	assets  int
	colCnt  int
	checks  int
	runs    int
	vers    int
	created []*catalog.Asset
	checkOK map[string]int // asset fqn -> check count
}

// Seed populates the store with the demo catalog.
func Seed(ctx context.Context, st *store.Store, opts Options) (*Summary, error) {
	if opts.Target <= 0 {
		opts.Target = DefaultTarget
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if opts.Reset {
		if err := st.Reset(ctx); err != nil {
			return nil, fmt.Errorf("reset store: %w", err)
		}
	} else {
		n, err := st.CountAssets(ctx)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, fmt.Errorf("database already contains %d assets: use --reset to rebuild the demo catalog", n)
		}
	}
	adminToken := AdminToken
	if _, _, err := st.BootstrapAdmin(ctx, adminToken); err != nil {
		return nil, fmt.Errorf("bootstrap admin: %w", err)
	}
	actor := store.Actor{Username: "admin", Role: catalog.RoleAdmin, Type: "user", IP: "127.0.0.1"}
	access, err := st.AccessFor(ctx, actor)
	if err != nil {
		return nil, err
	}
	sd := &seeder{st: st, ctx: ctx, now: opts.Now.UTC(), admin: actor, access: access, rnd: rand.New(rand.NewSource(20261219)), checkOK: map[string]int{}}
	sd.summary.Tokens = DemoTokens()
	sd.summary.Users = 6
	if err := sd.setupUsersAndNamespaces(); err != nil {
		return nil, err
	}
	if err := sd.createRawTables(); err != nil {
		return nil, err
	}
	if err := sd.createSQLModels(); err != nil {
		return nil, err
	}
	if err := sd.createMLAndAgents(); err != nil {
		return nil, err
	}
	if err := sd.createGrants(); err != nil {
		return nil, err
	}
	if err := sd.createChecks(); err != nil {
		return nil, err
	}
	if err := sd.createVersions(); err != nil {
		return nil, err
	}
	if err := sd.fillToTarget(opts.Target); err != nil {
		return nil, err
	}
	// Total assets and columns from the database for an accurate summary.
	if n, err := st.CountAssets(ctx); err == nil {
		sd.summary.Assets = n
	}
	if n, err := st.LineageEdgeCount(ctx); err == nil {
		sd.summary.LineageEdges = n
	}
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM asset_columns`).Scan(&sd.colCnt)
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM namespaces`).Scan(&sd.summary.Namespaces)
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM quality_checks`).Scan(&sd.summary.Checks)
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM check_runs`).Scan(&sd.summary.CheckRuns)
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM grants`).Scan(&sd.summary.Grants)
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM asset_versions`).Scan(&sd.summary.Versions)
	_ = st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM assets a JOIN asset_health h ON h.asset_id = a.id WHERE h.failing_checks > 0`).Scan(&sd.summary.Failing)
	sd.summary.Columns = sd.colCnt
	return &sd.summary, nil
}

func (sd *seeder) setupUsersAndNamespaces() error {
	users := []struct {
		name, role, token string
	}{
		{"maya", catalog.RoleEditor, MayaToken},
		{"liam", catalog.RoleEditor, LiamToken},
		{"priya", catalog.RoleEditor, PriyaToken},
		{"dana", catalog.RoleViewer, DanaToken},
		{"sam", catalog.RoleViewer, SamToken},
	}
	for _, u := range users {
		if _, err := sd.st.CreateUser(sd.ctx, sd.admin, u.name, u.role); err != nil {
			return err
		}
		if _, err := sd.st.CreateTokenWithSecret(sd.ctx, sd.admin, u.name, "demo-"+u.name, u.token); err != nil {
			return err
		}
	}
	namespaces := []store.NamespaceInput{
		{Name: "raw", Description: "Raw landing tables replicated from the production databases. No transformations.", Owner: "maya"},
		{Name: "staging", Description: "Cleaned and typed views over raw tables. One view per source table.", Owner: "maya"},
		{Name: "analytics", Description: "Core facts, dimensions and marts modelled with SQL.", Owner: "liam"},
		{Name: "marts", Description: "Curated, business-facing data marts consumed by dashboards and reports.", Owner: "liam"},
		{Name: "finance", Description: "Revenue, margin, cash and board reporting models.", Owner: "priya"},
		{Name: "growth", Description: "Acquisition, campaign, lifecycle and retention models.", Owner: "priya"},
		{Name: "ops", Description: "Fulfilment, inventory and support operations models.", Owner: "liam"},
		{Name: "ml", Description: "Feature tables, trained models and evaluation runs.", Owner: "maya"},
		{Name: "dashboards", Description: "Business dashboards and the SQL that powers them.", Owner: "liam"},
		{Name: "agents", Description: "AI agents and skills that read and reason over catalog assets.", Owner: "maya"},
		{Name: "datasets", Description: "Published datasets and feature snapshots shared across teams.", Owner: "maya"},
		{Name: "files", Description: "File drops and exports in object storage (CSV, Parquet, JSON).", Owner: "priya"},
		{Name: "reporting", Description: "Generated rollup tables for operational reporting.", Owner: "liam"},
	}
	for _, ns := range namespaces {
		if _, err := sd.st.CreateNamespace(sd.ctx, sd.admin, sd.access, ns); err != nil {
			return fmt.Errorf("namespace %s: %w", ns.Name, err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// cols parses a compact column spec: "name:type:description[:pk|req]".
func cols(specs ...string) []catalog.Column {
	out := make([]catalog.Column, 0, len(specs))
	for i, s := range specs {
		parts := strings.Split(s, ":")
		c := catalog.Column{Name: strings.TrimSpace(parts[0]), Nullable: true, Ordinal: i + 1}
		if len(parts) > 1 {
			c.Type = strings.TrimSpace(parts[1])
		}
		if len(parts) > 2 {
			c.Description = strings.Join(parts[2:], ":")
		}
		for _, flag := range parts[3:] {
			switch strings.TrimSpace(flag) {
			case "pk":
				c.PrimaryKey = true
				c.Nullable = false
			case "req":
				c.Nullable = false
			}
		}
		if strings.HasSuffix(c.Description, ":pk") || strings.HasSuffix(c.Description, ":req") {
			if strings.HasSuffix(c.Description, ":pk") {
				c.Description = strings.TrimSuffix(c.Description, ":pk")
				c.PrimaryKey = true
				c.Nullable = false
			}
			if strings.HasSuffix(c.Description, ":req") {
				c.Description = strings.TrimSuffix(c.Description, ":req")
				c.Nullable = false
			}
		}
		out = append(out, c)
	}
	return out
}

func (sd *seeder) asset(in catalog.AssetInput) (*catalog.Asset, error) {
	if in.Owner == "" {
		in.Owner = "maya"
	}
	a, err := sd.st.CreateAsset(sd.ctx, sd.admin, sd.access, in)
	if err != nil {
		return nil, fmt.Errorf("create %s.%s: %w", in.Namespace, in.Name, err)
	}
	sd.assets++
	sd.created = append(sd.created, a)
	return a, nil
}

func (sd *seeder) sqlModel(ns, name string, typ catalog.AssetType, owner, desc string, tags []string, sql string, extra ...string) (*catalog.Asset, error) {
	in := catalog.AssetInput{Namespace: ns, Name: name, Type: typ, Description: desc, Owner: owner, Tags: tags, Definition: sql, Visibility: catalog.VisibilityPublic, Columns: cols(extra...)}
	return sd.asset(in)
}

func (sd *seeder) plain(ns, name string, typ catalog.AssetType, owner, desc string, tags []string, format, definition string, columns []catalog.Column) (*catalog.Asset, error) {
	return sd.asset(catalog.AssetInput{Namespace: ns, Name: name, Type: typ, Description: desc, Owner: owner, Tags: tags, Format: format, Definition: definition, Visibility: catalog.VisibilityPublic, Columns: columns})
}

// ---------------------------------------------------------------------------
// Raw tables
// ---------------------------------------------------------------------------

func (sd *seeder) createRawTables() error {
	type raw struct {
		name, desc, owner string
		tags              []string
		columns           []catalog.Column
	}
	tables := []raw{
		{"customers", "One row per registered customer account.", "maya", []string{"raw", "core", "pii"},
			cols("customer_id:bigint:Surrogate customer key:pk", "email:varchar(255):Primary contact email:req", "first_name:varchar(80):Given name", "last_name:varchar(80):Family name", "country_code:char(2):ISO country code", "segment:varchar(32):Marketing segment (smb, mid-market, enterprise)", "is_active:boolean:False after account deletion", "created_at:timestamp:Account creation time:req", "updated_at:timestamp:Last profile change")},
		{"orders", "Order headers captured at checkout.", "maya", []string{"raw", "core", "revenue"},
			cols("order_id:bigint:Order identifier:pk", "customer_id:bigint:FK to customers.customer_id:req", "order_status:varchar(24):pending, paid, shipped, delivered, cancelled, refunded", "channel:varchar(24):web, mobile_app, marketplace, retail", "currency:char(3):ISO currency code:req", "total_amount:numeric(14;2):Gross order amount in order currency", "discount_amount:numeric(14;2):Total discount applied", "ordered_at:timestamp:Checkout timestamp:req", "updated_at:timestamp:Last status change")},
		{"order_items", "Line items of each order.", "maya", []string{"raw", "core", "revenue"},
			cols("order_item_id:bigint:Line item identifier:pk", "order_id:bigint:FK to orders.order_id:req", "product_id:bigint:FK to products.product_id:req", "quantity:integer:Units ordered:req", "unit_price:numeric(12;2):Price per unit", "discount_amount:numeric(12;2):Line level discount", "created_at:timestamp:Row creation time")},
		{"products", "Product catalog with pricing attributes.", "liam", []string{"raw", "core", "catalog"},
			cols("product_id:bigint:Product identifier:pk", "sku:varchar(32):Stock keeping unit:req", "product_name:varchar(200):Display name", "category_id:bigint:FK to categories.category_id", "supplier_id:bigint:FK to suppliers.supplier_id", "unit_cost:numeric(12;2):Landed cost per unit", "list_price:numeric(12;2):Current list price", "status:varchar(16):active, discontinued, draft", "launched_at:date:First sale date")},
		{"categories", "Product category hierarchy.", "liam", []string{"raw", "catalog"},
			cols("category_id:bigint:Category identifier:pk", "category_name:varchar(120):Display name:req", "parent_category_id:bigint:Parent category for hierarchy", "department:varchar(64):Merchandising department")},
		{"payments", "Payment attempts and captures per order.", "maya", []string{"raw", "finance"},
			cols("payment_id:bigint:Payment identifier:pk", "order_id:bigint:FK to orders.order_id:req", "payment_method:varchar(24):card, paypal, bank_transfer, gift_card", "payment_status:varchar(16):authorized, captured, failed, voided", "amount:numeric(14;2):Captured amount", "currency:char(3):ISO currency code", "processor:varchar(32):Payment service provider", "processed_at:timestamp:Capture timestamp")},
		{"refunds", "Refunds issued against orders.", "priya", []string{"raw", "finance"},
			cols("refund_id:bigint:Refund identifier:pk", "order_id:bigint:FK to orders.order_id:req", "payment_id:bigint:FK to payments.payment_id", "refund_amount:numeric(14;2):Refunded amount", "reason_code:varchar(32):damaged, wrong_item, late_delivery, changed_mind, other", "refunded_at:timestamp:Refund timestamp")},
		{"shipments", "Outbound shipments for orders.", "liam", []string{"raw", "ops"},
			cols("shipment_id:bigint:Shipment identifier:pk", "order_id:bigint:FK to orders.order_id:req", "warehouse_id:bigint:FK to warehouses.warehouse_id", "carrier:varchar(48):Carrier name", "tracking_number:varchar(64):Carrier tracking number", "shipped_at:timestamp:Handover timestamp", "delivered_at:timestamp:Delivery timestamp", "status:varchar(16):packed, in_transit, delivered, lost")},
		{"warehouses", "Fulfilment warehouses.", "liam", []string{"raw", "ops"},
			cols("warehouse_id:bigint:Warehouse identifier:pk", "warehouse_name:varchar(80):Display name", "country_code:char(2):ISO country code", "region:varchar(32):Operational region", "capacity_units:integer:Storage capacity in units")},
		{"inventory", "Current stock on hand per product and warehouse.", "liam", []string{"raw", "ops"},
			cols("inventory_id:bigint:Inventory row identifier:pk", "product_id:bigint:FK to products.product_id:req", "warehouse_id:bigint:FK to warehouses.warehouse_id:req", "on_hand:integer:Units available", "reserved:integer:Units reserved for open orders", "reorder_point:integer:Reorder threshold", "snapshot_at:timestamp:Snapshot time")},
		{"suppliers", "Product suppliers and lead times.", "liam", []string{"raw", "ops"},
			cols("supplier_id:bigint:Supplier identifier:pk", "supplier_name:varchar(120):Legal name", "country_code:char(2):ISO country code", "lead_time_days:integer:Average lead time in days", "rating:numeric(3;1):Quality score from 0 to 5")},
		{"invoices", "Invoices issued for orders.", "priya", []string{"raw", "finance"},
			cols("invoice_id:bigint:Invoice identifier:pk", "order_id:bigint:FK to orders.order_id:req", "invoice_number:varchar(32):Sequential invoice number", "issued_at:date:Issue date", "due_at:date:Payment due date", "amount_due:numeric(14;2):Outstanding amount", "paid_at:timestamp:Payment timestamp")},
		{"subscriptions", "Recurring subscriptions.", "priya", []string{"raw", "finance", "growth"},
			cols("subscription_id:bigint:Subscription identifier:pk", "customer_id:bigint:FK to customers.customer_id:req", "plan_id:bigint:FK to plans.plan_id", "status:varchar(16):trialing, active, past_due, cancelled", "started_at:date:Start date", "cancelled_at:date:Cancellation date", "billing_interval:varchar(8):month or year")},
		{"plans", "Subscription plans and list prices.", "priya", []string{"raw", "finance"},
			cols("plan_id:bigint:Plan identifier:pk", "plan_name:varchar(64):Plan display name", "monthly_price:numeric(10;2):List price per month", "seat_limit:integer:Included seats", "is_enterprise:boolean:True for enterprise plans")},
		{"sessions", "Web and app sessions.", "maya", []string{"raw", "growth", "web"},
			cols("session_id:varchar(64):Session identifier:pk", "customer_id:bigint:FK to customers.customer_id", "anonymous_id:varchar(64):Cookie identifier for guests", "device_type:varchar(16):desktop, mobile, tablet", "channel:varchar(24):web, mobile_app", "campaign_id:bigint:FK to campaigns.campaign_id", "started_at:timestamp:Session start", "ended_at:timestamp:Session end")},
		{"page_views", "Server side page view events.", "maya", []string{"raw", "growth", "events"},
			cols("view_id:bigint:Page view identifier:pk", "session_id:varchar(64):FK to sessions.session_id", "customer_id:bigint:FK to customers.customer_id", "page_path:varchar(255):URL path", "referrer:varchar(255):HTTP referrer", "viewed_at:timestamp:Event timestamp", "duration_ms:integer:Time on page in milliseconds")},
		{"app_events", "Mobile application analytics events.", "maya", []string{"raw", "events"},
			cols("event_id:bigint:Event identifier:pk", "session_id:varchar(64):FK to sessions.session_id", "customer_id:bigint:FK to customers.customer_id", "event_name:varchar(64):Event name (screen_view, add_to_cart, purchase)", "event_properties:json:Event payload", "app_version:varchar(16):Application version", "occurred_at:timestamp:Event timestamp")},
		{"campaigns", "Marketing campaigns across paid channels.", "priya", []string{"raw", "growth"},
			cols("campaign_id:bigint:Campaign identifier:pk", "campaign_name:varchar(160):Campaign display name", "channel:varchar(32):google_ads, meta, tiktok, email, affiliate", "objective:varchar(32):awareness, acquisition, retention", "started_at:date:Campaign start date", "ended_at:date:Campaign end date", "budget:numeric(14;2):Planned budget")},
		{"ad_spend", "Daily advertising spend per campaign.", "priya", []string{"raw", "growth"},
			cols("spend_id:bigint:Spend row identifier:pk", "campaign_id:bigint:FK to campaigns.campaign_id:req", "spend_date:date:Spend date:req", "impressions:bigint:Ad impressions", "clicks:bigint:Ad clicks", "spend:numeric(14;2):Amount spent", "conversions:integer:Attributed conversions", "conversion_value:numeric(14;2):Attributed revenue")},
		{"email_events", "Lifecycle email sends, opens and clicks.", "priya", []string{"raw", "growth"},
			cols("email_event_id:bigint:Email event identifier:pk", "customer_id:bigint:FK to customers.customer_id", "campaign_id:bigint:FK to campaigns.campaign_id", "event_type:varchar(16):sent, delivered, opened, clicked, bounced, unsubscribed", "occurred_at:timestamp:Event timestamp", "message_id:varchar(64):Provider message identifier")},
		{"support_tickets", "Customer support tickets.", "liam", []string{"raw", "ops", "support"},
			cols("ticket_id:bigint:Ticket identifier:pk", "customer_id:bigint:FK to customers.customer_id", "order_id:bigint:FK to orders.order_id", "agent_id:bigint:FK to support_agents.agent_id", "priority:varchar(8):low, normal, high, urgent", "category:varchar(32):delivery, refund, product, account, billing", "status:varchar(16):open, pending, resolved, closed", "created_at:timestamp:Ticket creation time", "first_response_at:timestamp:First agent response", "resolved_at:timestamp:Resolution time")},
		{"support_agents", "Support agents who handle tickets.", "liam", []string{"raw", "ops", "support"},
			cols("agent_id:bigint:Agent identifier:pk", "agent_name:varchar(80):Display name", "team:varchar(32):Support team", "shift:varchar(16):day, evening, night", "hired_at:date:Hire date")},
		{"currencies", "ISO currencies used across orders and payments.", "priya", []string{"raw", "finance", "reference"},
			cols("currency:char(3):ISO currency code:pk", "currency_name:varchar(64):Display name", "minor_unit:integer:Number of decimal digits")},
		{"exchange_rates", "Daily exchange rates relative to USD.", "priya", []string{"raw", "finance", "reference"},
			cols("currency:char(3):ISO currency code:pk", "rate_date:date:Rate date", "rate:numeric(16;6):Units of USD per unit of currency")},
		{"reviews", "Customer product reviews.", "maya", []string{"raw", "catalog"},
			cols("review_id:bigint:Review identifier:pk", "product_id:bigint:FK to products.product_id", "customer_id:bigint:FK to customers.customer_id", "rating:integer:Rating from 1 to 5", "review_text:text:Review body", "submitted_at:timestamp:Submission time")},
		{"employees", "Workforce roster used for compensation planning.", "priya", []string{"raw", "hr", "restricted"},
			cols("employee_id:bigint:Employee identifier:pk", "full_name:varchar(160):Legal name", "department:varchar(64):Department", "level:varchar(8):Career level", "country_code:char(2):Work location country", "base_salary:numeric(14;2):Annual base salary in USD", "bonus_target:numeric(6;3):Target bonus as fraction of base", "hired_at:date:Hire date", "left_at:date:Termination date if applicable")},
	}
	for _, t := range tables {
		if _, err := sd.plain("raw", t.name, catalog.TypeTable, t.owner, t.desc, t.tags, "postgres", "", t.columns); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// SQL models
// ---------------------------------------------------------------------------

func (sd *seeder) createSQLModels() error {
	type model struct {
		ns, name string
		typ      catalog.AssetType
		owner    string
		desc     string
		tags     []string
		sql      string
	}
	models := []model{
		// ---------------- staging views ----------------
		{"staging", "stg_customers", catalog.TypeTable, "maya", "Cleaned customer profiles with a normalized full name and lowercased email.", []string{"staging", "core"}, `CREATE VIEW staging.stg_customers AS
SELECT c.customer_id,
       TRIM(c.first_name || ' ' || c.last_name) AS full_name,
       LOWER(TRIM(c.email)) AS email,
       c.country_code,
       c.segment,
       c.is_active,
       c.created_at
FROM raw.customers c
WHERE c.email IS NOT NULL`},
		{"staging", "stg_orders", catalog.TypeTable, "maya", "Orders converted to USD using the daily exchange rate.", []string{"staging", "revenue"}, `CREATE VIEW staging.stg_orders AS
SELECT o.order_id,
       o.customer_id,
       o.order_status AS status,
       o.channel,
       o.currency,
       o.total_amount,
       ROUND(o.total_amount / NULLIF(fx.rate, 0), 2) AS total_amount_usd,
       o.discount_amount,
       o.ordered_at
FROM raw.orders o
LEFT JOIN raw.exchange_rates fx
       ON fx.currency = o.currency
      AND fx.rate_date = CAST(o.ordered_at AS DATE)`},
		{"staging", "stg_order_items", catalog.TypeTable, "maya", "Order line items with computed line totals.", []string{"staging", "revenue"}, `CREATE VIEW staging.stg_order_items AS
SELECT oi.order_item_id,
       oi.order_id,
       oi.product_id,
       oi.quantity,
       oi.unit_price,
       oi.quantity * oi.unit_price AS gross_line_amount,
       oi.discount_amount,
       oi.quantity * oi.unit_price - oi.discount_amount AS line_total
FROM raw.order_items oi`},
		{"staging", "stg_products", catalog.TypeTable, "liam", "Products joined with category and supplier attributes.", []string{"staging", "catalog"}, `CREATE VIEW staging.stg_products AS
SELECT p.product_id,
       p.sku,
       p.product_name,
       p.category_id,
       c.category_name,
       c.department,
       p.supplier_id,
       s.supplier_name,
       p.unit_cost,
       p.list_price,
       p.list_price - p.unit_cost AS gross_margin,
       p.status,
       p.launched_at
FROM raw.products p
LEFT JOIN raw.categories c ON c.category_id = p.category_id
LEFT JOIN raw.suppliers s ON s.supplier_id = p.supplier_id`},
		{"staging", "stg_payments", catalog.TypeTable, "maya", "Captured payments joined to orders for reconciliation.", []string{"staging", "finance"}, `CREATE VIEW staging.stg_payments AS
SELECT p.payment_id,
       p.order_id,
       o.customer_id,
       p.payment_method,
       p.payment_status AS status,
       p.processor,
       p.amount,
       p.currency,
       p.processed_at
FROM raw.payments p
JOIN raw.orders o ON o.order_id = p.order_id`},
		{"staging", "stg_refunds", catalog.TypeTable, "priya", "Refunds with order context and refund rate flags.", []string{"staging", "finance"}, `CREATE VIEW staging.stg_refunds AS
SELECT r.refund_id,
       r.order_id,
       o.customer_id,
       r.payment_id,
       r.refund_amount,
       r.reason_code,
       r.refunded_at,
       CAST(r.refunded_at AS DATE) AS refund_date
FROM raw.refunds r
JOIN raw.orders o ON o.order_id = r.order_id`},
		{"staging", "stg_sessions", catalog.TypeTable, "maya", "Sessions enriched with campaign channel and session duration.", []string{"staging", "growth"}, `CREATE VIEW staging.stg_sessions AS
SELECT s.session_id,
       s.customer_id,
       s.anonymous_id,
       s.device_type,
       s.channel,
       s.campaign_id,
       cp.channel AS campaign_channel,
       s.started_at,
       s.ended_at,
       CAST((JULIANDAY(s.ended_at) - JULIANDAY(s.started_at)) * 86400 AS INTEGER) AS duration_seconds
FROM raw.sessions s
LEFT JOIN raw.campaigns cp ON cp.campaign_id = s.campaign_id`},
		{"staging", "stg_page_views", catalog.TypeTable, "maya", "Page views with the first path segment as a page group.", []string{"staging", "growth"}, `CREATE VIEW staging.stg_page_views AS
SELECT pv.view_id,
       pv.session_id,
       pv.customer_id,
       pv.page_path,
       pv.referrer,
       pv.viewed_at,
       pv.duration_ms
FROM raw.page_views pv`},
		{"staging", "stg_events", catalog.TypeTable, "maya", "Unified web and mobile analytics events.", []string{"staging", "events"}, `CREATE VIEW staging.stg_events AS
SELECT 'web' AS platform,
       pv.session_id,
       pv.customer_id,
       'page_view' AS event_name,
       pv.page_path AS page_path,
       pv.viewed_at AS occurred_at
FROM raw.page_views pv
UNION ALL
SELECT 'mobile' AS platform,
       ae.session_id,
       ae.customer_id,
       ae.event_name,
       CAST(NULL AS VARCHAR(255)) AS page_path,
       ae.occurred_at
FROM raw.app_events ae`},
		{"staging", "stg_campaigns", catalog.TypeTable, "priya", "Campaigns with lifetime spend and click metrics rolled up from ad spend.", []string{"staging", "growth"}, `WITH spend AS (
    SELECT campaign_id,
           SUM(spend) AS total_spend,
           SUM(impressions) AS impressions,
           SUM(clicks) AS clicks,
           SUM(conversions) AS conversions,
           SUM(conversion_value) AS conversion_value
    FROM raw.ad_spend
    GROUP BY campaign_id
)
SELECT c.campaign_id,
       c.campaign_name,
       c.channel,
       c.objective,
       c.started_at,
       c.ended_at,
       c.budget,
       COALESCE(s.total_spend, 0) AS total_spend,
       COALESCE(s.impressions, 0) AS impressions,
       COALESCE(s.clicks, 0) AS clicks,
       COALESCE(s.conversions, 0) AS conversions,
       COALESCE(s.conversion_value, 0) AS conversion_value
FROM raw.campaigns c
LEFT JOIN spend s ON s.campaign_id = c.campaign_id`},
		{"staging", "stg_subscriptions", catalog.TypeTable, "priya", "Subscriptions joined with plan pricing and normalized monthly price.", []string{"staging", "finance"}, `CREATE VIEW staging.stg_subscriptions AS
SELECT s.subscription_id,
       s.customer_id,
       s.plan_id,
       p.plan_name,
       p.is_enterprise,
       s.status,
       s.started_at,
       s.cancelled_at,
       s.billing_interval,
       CASE WHEN s.billing_interval = 'year' THEN p.monthly_price * 12 ELSE p.monthly_price END AS monthly_price
FROM raw.subscriptions s
JOIN raw.plans p ON p.plan_id = s.plan_id`},
		{"staging", "stg_shipments", catalog.TypeTable, "liam", "Shipments with warehouse region and delivery duration in hours.", []string{"staging", "ops"}, `CREATE VIEW staging.stg_shipments AS
SELECT sh.shipment_id,
       sh.order_id,
       o.customer_id,
       sh.warehouse_id,
       w.warehouse_name,
       w.region,
       sh.carrier,
       sh.status,
       sh.shipped_at,
       sh.delivered_at,
       CAST((JULIANDAY(sh.delivered_at) - JULIANDAY(sh.shipped_at)) * 24 AS INTEGER) AS delivery_hours
FROM raw.shipments sh
LEFT JOIN raw.warehouses w ON w.warehouse_id = sh.warehouse_id
LEFT JOIN raw.orders o ON o.order_id = sh.order_id`},
		{"staging", "stg_support_tickets", catalog.TypeTable, "liam", "Support tickets joined with the handling agent and first response time.", []string{"staging", "ops", "support"}, `CREATE VIEW staging.stg_support_tickets AS
SELECT t.ticket_id,
       t.customer_id,
       t.order_id,
       t.agent_id,
       a.agent_name,
       a.team AS support_team,
       t.priority,
       t.category,
       t.status,
       t.created_at,
       t.first_response_at,
       t.resolved_at,
       CAST((JULIANDAY(t.first_response_at) - JULIANDAY(t.created_at)) * 24 * 60 AS INTEGER) AS first_response_minutes,
       CAST((JULIANDAY(t.resolved_at) - JULIANDAY(t.created_at)) * 24 AS INTEGER) AS resolution_hours
FROM raw.support_tickets t
LEFT JOIN raw.support_agents a ON a.agent_id = t.agent_id`},
		{"staging", "stg_inventory", catalog.TypeTable, "liam", "Inventory positions with available units and stock value.", []string{"staging", "ops"}, `CREATE VIEW staging.stg_inventory AS
SELECT i.inventory_id,
       i.product_id,
       p.product_name,
       i.warehouse_id,
       w.warehouse_name,
       w.region,
       i.on_hand,
       i.reserved,
       i.on_hand - i.reserved AS available_units,
       i.reorder_point,
       i.on_hand * p.unit_cost AS stock_value,
       i.snapshot_at
FROM raw.inventory i
JOIN raw.products p ON p.product_id = i.product_id
JOIN raw.warehouses w ON w.warehouse_id = i.warehouse_id`},
		{"staging", "stg_invoices", catalog.TypeTable, "priya", "Invoices with aging buckets relative to the due date.", []string{"staging", "finance"}, `CREATE VIEW staging.stg_invoices AS
SELECT inv.invoice_id,
       inv.order_id,
       o.customer_id,
       inv.invoice_number,
       inv.issued_at,
       inv.due_at,
       inv.amount_due,
       inv.paid_at,
       CASE
           WHEN inv.paid_at IS NOT NULL THEN 'paid'
           WHEN inv.due_at < CURRENT_DATE THEN 'overdue'
           ELSE 'open'
       END AS invoice_status
FROM raw.invoices inv
JOIN raw.orders o ON o.order_id = inv.order_id`},
		{"staging", "stg_email_events", catalog.TypeTable, "priya", "Email engagement events with campaign attribution.", []string{"staging", "growth"}, `CREATE VIEW staging.stg_email_events AS
SELECT e.email_event_id,
       e.customer_id,
       e.campaign_id,
       c.campaign_name,
       e.event_type,
       e.occurred_at
FROM raw.email_events e
LEFT JOIN raw.campaigns c ON c.campaign_id = e.campaign_id`},
		{"staging", "stg_reviews", catalog.TypeTable, "maya", "Product reviews with normalized sentiment buckets.", []string{"staging", "catalog"}, `CREATE VIEW staging.stg_reviews AS
SELECT r.review_id,
       r.product_id,
       r.customer_id,
       r.rating,
       r.review_text,
       r.submitted_at,
       CASE WHEN r.rating >= 4 THEN 'positive' WHEN r.rating = 3 THEN 'neutral' ELSE 'negative' END AS sentiment
FROM raw.reviews r`},

		// ---------------- analytics core ----------------
		{"analytics", "int_orders_enriched", catalog.TypeTable, "liam", "Orders enriched with customer segment and captured payment totals.", []string{"analytics", "intermediate", "revenue"}, `CREATE TABLE analytics.int_orders_enriched AS
WITH payment_totals AS (
    SELECT order_id,
           SUM(CASE WHEN status = 'captured' THEN amount ELSE 0 END) AS captured_amount,
           MAX(status) AS last_payment_status
    FROM staging.stg_payments
    GROUP BY order_id
)
SELECT o.order_id,
       o.customer_id,
       c.full_name AS customer_name,
       c.segment AS customer_segment,
       c.country_code,
       o.status AS order_status,
       o.channel,
       o.ordered_at,
       CAST(o.ordered_at AS DATE) AS order_date,
       o.total_amount_usd,
       o.discount_amount,
       COALESCE(p.captured_amount, 0) AS captured_amount,
       COALESCE(p.last_payment_status, 'none') AS payment_status
FROM staging.stg_orders o
LEFT JOIN staging.stg_customers c ON c.customer_id = o.customer_id
LEFT JOIN payment_totals p ON p.order_id = o.order_id`},
		{"analytics", "int_customer_sessions", catalog.TypeTable, "maya", "Session level engagement metrics aggregated from page views.", []string{"analytics", "intermediate", "growth"}, `CREATE TABLE analytics.int_customer_sessions AS
WITH pv AS (
    SELECT session_id,
           COUNT(*) AS page_views,
           SUM(duration_ms) AS total_duration_ms,
           MIN(viewed_at) AS first_view_at,
           MAX(viewed_at) AS last_view_at
    FROM staging.stg_page_views
    GROUP BY session_id
)
SELECT s.session_id,
       s.customer_id,
       s.anonymous_id,
       s.device_type,
       s.channel,
       s.campaign_channel,
       s.started_at,
       s.duration_seconds,
       COALESCE(pv.page_views, 0) AS page_views,
       COALESCE(pv.total_duration_ms, 0) AS total_duration_ms,
       pv.last_view_at
FROM staging.stg_sessions s
LEFT JOIN pv ON pv.session_id = s.session_id`},
		{"analytics", "fct_orders", catalog.TypeTable, "liam", "Order fact table with payment reconciliation and net revenue.", []string{"analytics", "fact", "revenue"}, `CREATE TABLE analytics.fct_orders AS
SELECT o.order_id,
       o.customer_id,
       o.customer_segment,
       o.country_code,
       o.order_status,
       o.channel,
       o.order_date,
       o.ordered_at,
       o.total_amount_usd,
       o.discount_amount,
       o.captured_amount,
       o.total_amount_usd - o.discount_amount AS net_revenue,
       CASE WHEN o.order_status IN ('cancelled', 'refunded') THEN 1 ELSE 0 END AS is_cancelled,
       CASE WHEN o.captured_amount > 0 THEN 1 ELSE 0 END AS is_paid
FROM analytics.int_orders_enriched o`},
		{"analytics", "fct_order_items", catalog.TypeTable, "liam", "Order item fact with product and cost attributes.", []string{"analytics", "fact", "revenue"}, `CREATE TABLE analytics.fct_order_items AS
SELECT oi.order_item_id,
       oi.order_id,
       o.order_date,
       o.customer_id,
       oi.product_id,
       p.product_name,
       p.category_name,
       p.department,
       oi.quantity,
       oi.unit_price,
       oi.line_total,
       oi.quantity * p.unit_cost AS cogs,
       oi.line_total - oi.quantity * p.unit_cost AS gross_margin
FROM staging.stg_order_items oi
JOIN analytics.fct_orders o ON o.order_id = oi.order_id
LEFT JOIN staging.stg_products p ON p.product_id = oi.product_id`},
		{"analytics", "fct_payments", catalog.TypeTable, "liam", "Payment fact with a successful capture flag.", []string{"analytics", "fact", "finance"}, `CREATE TABLE analytics.fct_payments AS
SELECT p.payment_id,
       p.order_id,
       p.customer_id,
       p.payment_method,
       p.status AS payment_status,
       p.processor,
       p.amount,
       p.currency,
       p.processed_at,
       CAST(p.processed_at AS DATE) AS payment_date,
       CASE WHEN p.status = 'captured' THEN 1 ELSE 0 END AS is_captured
FROM staging.stg_payments p`},
		{"analytics", "fct_refunds", catalog.TypeTable, "priya", "Refund fact joined with the original order value to compute refund rate.", []string{"analytics", "fact", "finance"}, `CREATE TABLE analytics.fct_refunds AS
SELECT r.refund_id,
       r.order_id,
       r.customer_id,
       r.refund_amount,
       r.reason_code,
       r.refunded_at,
       r.refund_date,
       o.net_revenue AS order_net_revenue,
       r.refund_amount / NULLIF(o.net_revenue, 0) AS refund_ratio
FROM staging.stg_refunds r
LEFT JOIN analytics.fct_orders o ON o.order_id = r.order_id`},
		{"analytics", "fct_sessions", catalog.TypeTable, "maya", "Session fact with bounce and conversion flags.", []string{"analytics", "fact", "growth"}, `CREATE TABLE analytics.fct_sessions AS
SELECT s.session_id,
       s.customer_id,
       s.device_type,
       s.channel,
       s.campaign_channel,
       CAST(s.started_at AS DATE) AS session_date,
       s.started_at,
       s.page_views,
       s.duration_seconds,
       CASE WHEN s.page_views <= 1 THEN 1 ELSE 0 END AS is_bounce
FROM analytics.int_customer_sessions s`},
		{"analytics", "fct_subscriptions", catalog.TypeTable, "priya", "Subscription fact with monthly recurring revenue and churn flag.", []string{"analytics", "fact", "finance"}, `CREATE TABLE analytics.fct_subscriptions AS
SELECT s.subscription_id,
       s.customer_id,
       s.plan_id,
       s.plan_name,
       s.is_enterprise,
       s.status,
       s.started_at,
       s.cancelled_at,
       s.monthly_price,
       CASE WHEN s.status IN ('active', 'past_due', 'trialing') THEN s.monthly_price ELSE 0 END AS mrr,
       CASE WHEN s.status = 'cancelled' THEN 1 ELSE 0 END AS is_churned
FROM staging.stg_subscriptions s`},
		{"analytics", "dim_customers", catalog.TypeTable, "liam", "Customer dimension with order history, lifetime revenue and churn risk inputs.", []string{"analytics", "dimension", "core"}, `CREATE TABLE analytics.dim_customers AS
WITH order_stats AS (
    SELECT customer_id,
           COUNT(*) AS order_count,
           SUM(CASE WHEN is_paid = 1 THEN net_revenue ELSE 0 END) AS lifetime_revenue,
           MIN(order_date) AS first_order_date,
           MAX(order_date) AS last_order_date
    FROM analytics.fct_orders
    GROUP BY customer_id
)
SELECT c.customer_id,
       c.full_name,
       c.email,
       c.country_code,
       c.segment,
       c.is_active,
       c.created_at AS customer_since,
       COALESCE(o.order_count, 0) AS order_count,
       COALESCE(o.lifetime_revenue, 0) AS lifetime_revenue,
       o.first_order_date,
       o.last_order_date
FROM staging.stg_customers c
LEFT JOIN order_stats o ON o.customer_id = c.customer_id`},
		{"analytics", "dim_products", catalog.TypeTable, "liam", "Product dimension with review scores and sales velocity.", []string{"analytics", "dimension", "catalog"}, `CREATE TABLE analytics.dim_products AS
WITH review_stats AS (
    SELECT product_id,
           COUNT(*) AS review_count,
           AVG(CAST(rating AS DOUBLE PRECISION)) AS average_rating
    FROM staging.stg_reviews
    GROUP BY product_id
), sales AS (
    SELECT product_id,
           SUM(quantity) AS units_sold,
           SUM(line_total) AS item_revenue
    FROM analytics.fct_order_items
    GROUP BY product_id
)
SELECT p.product_id,
       p.sku,
       p.product_name,
       p.category_name,
       p.department,
       p.supplier_name,
       p.unit_cost,
       p.list_price,
       p.gross_margin,
       p.status,
       COALESCE(r.review_count, 0) AS review_count,
       COALESCE(r.average_rating, 0) AS average_rating,
       COALESCE(s.units_sold, 0) AS units_sold,
       COALESCE(s.item_revenue, 0) AS item_revenue
FROM staging.stg_products p
LEFT JOIN review_stats r ON r.product_id = p.product_id
LEFT JOIN sales s ON s.product_id = p.product_id`},
		{"analytics", "mart_revenue_daily", catalog.TypeTable, "liam", "Daily revenue, orders and average order value.", []string{"analytics", "mart", "revenue", "executive"}, `CREATE TABLE analytics.mart_revenue_daily AS
SELECT order_date,
       COUNT(*) AS orders,
       SUM(CASE WHEN is_paid = 1 THEN 1 ELSE 0 END) AS paid_orders,
       SUM(net_revenue) AS net_revenue,
       SUM(discount_amount) AS total_discount,
       SUM(net_revenue) / NULLIF(SUM(CASE WHEN is_paid = 1 THEN 1 ELSE 0 END), 0) AS average_order_value
FROM analytics.fct_orders
WHERE order_status <> 'cancelled'
GROUP BY order_date`},
		{"analytics", "mart_revenue_monthly", catalog.TypeTable, "liam", "Monthly revenue with month-over-month growth and margin.", []string{"analytics", "mart", "revenue", "executive"}, `WITH monthly AS (
    SELECT DATE_TRUNC('month', o.order_date) AS month,
           COUNT(DISTINCT o.order_id) AS orders,
           SUM(o.net_revenue) AS net_revenue,
           SUM(i.cogs) AS cogs,
           SUM(i.gross_margin) AS gross_margin
    FROM analytics.fct_orders o
    LEFT JOIN analytics.fct_order_items i ON i.order_id = o.order_id
    WHERE o.order_status <> 'cancelled'
    GROUP BY 1
)
SELECT month,
       orders,
       net_revenue,
       cogs,
       gross_margin,
       gross_margin / NULLIF(net_revenue, 0) AS gross_margin_pct,
       net_revenue - LAG(net_revenue) OVER (ORDER BY month) AS mom_revenue_change
FROM monthly`},
		{"analytics", "mart_customer_lifetime_value", catalog.TypeTable, "maya", "Customer lifetime value tiers used by lifecycle marketing.", []string{"analytics", "mart", "customer"}, `CREATE TABLE analytics.mart_customer_lifetime_value AS
SELECT c.customer_id,
       c.full_name,
       c.segment,
       c.country_code,
       c.order_count,
       c.lifetime_revenue,
       c.lifetime_revenue / NULLIF(c.order_count, 0) AS revenue_per_order,
       CASE
           WHEN c.lifetime_revenue >= 5000 THEN 'platinum'
           WHEN c.lifetime_revenue >= 1500 THEN 'gold'
           WHEN c.lifetime_revenue >= 300 THEN 'silver'
           ELSE 'bronze'
       END AS value_tier,
       c.last_order_date
FROM analytics.dim_customers c
WHERE c.lifetime_revenue > 0`},
		{"analytics", "mart_cohort_retention", catalog.TypeTable, "maya", "Monthly acquisition cohorts with retention by month since first order.", []string{"analytics", "mart", "retention"}, `WITH first_orders AS (
    SELECT customer_id,
           MIN(DATE_TRUNC('month', order_date)) AS cohort_month
    FROM analytics.fct_orders
    WHERE is_paid = 1
    GROUP BY customer_id
)
SELECT f.cohort_month,
       DATE_TRUNC('month', o.order_date) AS activity_month,
       COUNT(DISTINCT o.customer_id) AS active_customers,
       SUM(o.net_revenue) AS cohort_revenue
FROM analytics.fct_orders o
JOIN first_orders f ON f.customer_id = o.customer_id
WHERE o.is_paid = 1
GROUP BY 1, 2`},
		{"analytics", "mart_channel_attribution", catalog.TypeTable, "priya", "First-touch attribution by marketing channel from sessions and orders.", []string{"analytics", "mart", "growth"}, `WITH first_touch AS (
    SELECT customer_id,
           MIN(started_at) AS first_session_at
    FROM analytics.int_customer_sessions
    WHERE customer_id IS NOT NULL
    GROUP BY customer_id
)
SELECT s.campaign_channel AS channel,
       COUNT(DISTINCT s.customer_id) AS acquired_customers,
       COUNT(DISTINCT o.order_id) AS attributed_orders,
       SUM(o.net_revenue) AS attributed_revenue
FROM analytics.int_customer_sessions s
JOIN first_touch f ON f.customer_id = s.customer_id AND f.first_session_at = s.started_at
LEFT JOIN analytics.fct_orders o ON o.customer_id = s.customer_id
GROUP BY s.campaign_channel`},
		{"analytics", "mart_product_performance", catalog.TypeTable, "liam", "Product performance with revenue rank inside each category.", []string{"analytics", "mart", "catalog"}, `SELECT p.product_id,
       p.product_name,
       p.category_name,
       p.units_sold,
       p.item_revenue,
       p.average_rating,
       RANK() OVER (PARTITION BY p.category_name ORDER BY p.item_revenue DESC) AS category_rank
FROM analytics.dim_products p
WHERE p.status = 'active'`},
		{"analytics", "mart_subscription_mrr", catalog.TypeTable, "priya", "Monthly recurring revenue movements: new, churned and net MRR change.", []string{"analytics", "mart", "finance"}, `WITH monthly AS (
    SELECT DATE_TRUNC('month', s.started_at) AS month,
           SUM(CASE WHEN s.cancelled_at IS NULL THEN s.mrr ELSE 0 END) AS active_mrr,
           SUM(CASE WHEN s.cancelled_at IS NOT NULL THEN s.mrr ELSE 0 END) AS churned_mrr,
           COUNT(DISTINCT s.customer_id) AS subscribers
    FROM analytics.fct_subscriptions s
    GROUP BY 1
)
SELECT month,
       active_mrr,
       churned_mrr,
       subscribers,
       active_mrr - LAG(active_mrr) OVER (ORDER BY month) AS net_mrr_change
FROM monthly`},
		{"analytics", "mart_funnel_conversion", catalog.TypeTable, "maya", "Weekly session to order conversion funnel.", []string{"analytics", "mart", "growth"}, `WITH sessions AS (
    SELECT DATE_TRUNC('week', session_date) AS week,
           COUNT(*) AS sessions,
           SUM(CASE WHEN is_bounce = 0 THEN 1 ELSE 0 END) AS engaged_sessions
    FROM analytics.fct_sessions
    GROUP BY 1
), orders AS (
    SELECT DATE_TRUNC('week', order_date) AS week,
           COUNT(*) AS orders
    FROM analytics.fct_orders
    GROUP BY 1
)
SELECT s.week,
       s.sessions,
       s.engaged_sessions,
       COALESCE(o.orders, 0) AS orders,
       COALESCE(o.orders, 0) / NULLIF(s.sessions, 0) AS conversion_rate
FROM sessions s
LEFT JOIN orders o ON o.week = s.week`},
		{"analytics", "mart_refund_rate", catalog.TypeTable, "priya", "Refund rate by month and refund reason.", []string{"analytics", "mart", "finance"}, `SELECT DATE_TRUNC('month', r.refund_date) AS month,
       r.reason_code,
       COUNT(*) AS refunds,
       SUM(r.refund_amount) AS refunded_amount,
       AVG(r.refund_ratio) AS average_refund_ratio
FROM analytics.fct_refunds r
GROUP BY 1, 2`},
		{"analytics", "mart_support_health", catalog.TypeTable, "liam", "Support ticket volumes, response times and SLA attainment by team.", []string{"analytics", "mart", "ops"}, `SELECT DATE_TRUNC('week', t.created_at) AS week,
       t.support_team,
       t.priority,
       COUNT(*) AS tickets,
       AVG(t.first_response_minutes) AS avg_first_response_minutes,
       AVG(t.resolution_hours) AS avg_resolution_hours,
       SUM(CASE WHEN t.first_response_minutes <= 60 THEN 1 ELSE 0 END) AS within_sla
FROM staging.stg_support_tickets t
GROUP BY 1, 2, 3`},
		{"analytics", "exec_salary_bands", catalog.TypeTable, "priya", "Restricted compensation bands by department and level for planning.", []string{"analytics", "hr", "restricted", "executive"}, `SELECT e.department,
       e.level,
       e.country_code,
       COUNT(*) AS headcount,
       AVG(e.base_salary) AS average_base_salary,
       MIN(e.base_salary) AS minimum_base_salary,
       MAX(e.base_salary) AS maximum_base_salary,
       AVG(e.base_salary * (1 + e.bonus_target)) AS average_total_compensation
FROM raw.employees e
WHERE e.left_at IS NULL
GROUP BY e.department, e.level, e.country_code`},
		{"analytics", "rpt_top_customers", catalog.TypeTable, "maya", "Top 100 customers by lifetime revenue.", []string{"analytics", "report", "customer"}, `SELECT c.customer_id,
       c.full_name,
       c.segment,
       c.country_code,
       c.order_count,
       c.lifetime_revenue,
       c.last_order_date
FROM analytics.dim_customers c
ORDER BY c.lifetime_revenue DESC
LIMIT 100`},

		// ---------------- finance ----------------
		{"finance", "mart_pnl_monthly", catalog.TypeTable, "priya", "Monthly profit and loss statement.", []string{"finance", "mart", "executive"}, `SELECT m.month,
       m.net_revenue,
       m.cogs,
       m.gross_margin,
       m.gross_margin - COALESCE(s.active_mrr, 0) * 0.18 AS operating_profit_proxy,
       COALESCE(s.active_mrr, 0) AS recurring_revenue
FROM analytics.mart_revenue_monthly m
LEFT JOIN analytics.mart_subscription_mrr s ON s.month = m.month`},
		{"finance", "mart_cash_flow_daily", catalog.TypeTable, "priya", "Daily cash inflows from captured payments and outflows from refunds.", []string{"finance", "mart"}, `WITH inflows AS (
    SELECT payment_date AS flow_date,
           SUM(amount) AS inflow
    FROM analytics.fct_payments
    WHERE is_captured = 1
    GROUP BY 1
), outflows AS (
    SELECT refund_date AS flow_date,
           SUM(refund_amount) AS outflow
    FROM analytics.fct_refunds
    GROUP BY 1
)
SELECT COALESCE(i.flow_date, o.flow_date) AS flow_date,
       COALESCE(i.inflow, 0) AS cash_in,
       COALESCE(o.outflow, 0) AS cash_out,
       COALESCE(i.inflow, 0) - COALESCE(o.outflow, 0) AS net_cash_flow
FROM inflows i
FULL OUTER JOIN outflows o ON o.flow_date = i.flow_date`},
		{"finance", "mart_tax_summary", catalog.TypeTable, "priya", "Estimated tax collected by country and month.", []string{"finance", "mart"}, `SELECT DATE_TRUNC('month', o.order_date) AS month,
       o.country_code,
       COUNT(*) AS orders,
       SUM(o.net_revenue) AS net_revenue,
       SUM(o.net_revenue * 0.2) AS estimated_tax
FROM analytics.fct_orders o
GROUP BY 1, 2`},
		{"finance", "mart_invoice_aging", catalog.TypeTable, "priya", "Outstanding invoices grouped into aging buckets.", []string{"finance", "mart"}, `SELECT i.invoice_status,
       CASE
           WHEN i.due_at >= CURRENT_DATE THEN 'current'
           WHEN CURRENT_DATE - i.due_at <= 30 THEN '1-30 days'
           WHEN CURRENT_DATE - i.due_at <= 60 THEN '31-60 days'
           ELSE '60+ days'
       END AS aging_bucket,
       COUNT(*) AS invoices,
       SUM(i.amount_due) AS amount_due
FROM staging.stg_invoices i
GROUP BY 1, 2`},
		{"finance", "mart_cogs_margin", catalog.TypeTable, "priya", "Gross margin by product category and month.", []string{"finance", "mart"}, `SELECT DATE_TRUNC('month', i.order_date) AS month,
       i.category_name,
       SUM(i.line_total) AS revenue,
       SUM(i.cogs) AS cogs,
       SUM(i.gross_margin) AS gross_margin,
       SUM(i.gross_margin) / NULLIF(SUM(i.line_total), 0) AS margin_pct
FROM analytics.fct_order_items i
GROUP BY 1, 2`},
		{"finance", "board_pack_revenue", catalog.TypeTable, "priya", "Restricted board pack with revenue bridge and forecast comparison.", []string{"finance", "executive", "restricted"}, `SELECT m.month,
       m.net_revenue,
       m.gross_margin,
       m.gross_margin_pct,
       m.mom_revenue_change,
       COALESCE(s.active_mrr, 0) AS recurring_revenue
FROM analytics.mart_revenue_monthly m
LEFT JOIN analytics.mart_subscription_mrr s ON s.month = m.month`},
		{"finance", "mart_discount_impact", catalog.TypeTable, "priya", "Discount depth and its effect on order value.", []string{"finance", "mart"}, `SELECT o.channel,
       o.customer_segment,
       COUNT(*) AS orders,
       SUM(o.discount_amount) AS total_discount,
       SUM(o.net_revenue) AS net_revenue,
       AVG(o.discount_amount / NULLIF(o.total_amount_usd, 0)) AS avg_discount_rate
FROM analytics.fct_orders o
GROUP BY 1, 2`},

		// ---------------- growth ----------------
		{"growth", "mart_campaign_roas", catalog.TypeTable, "priya", "Return on ad spend by campaign with click-through and conversion rates.", []string{"growth", "mart", "marketing"}, `SELECT c.campaign_id,
       c.campaign_name,
       c.channel,
       c.objective,
       c.total_spend,
       c.conversion_value,
       c.conversion_value / NULLIF(c.total_spend, 0) AS roas,
       c.clicks / NULLIF(c.impressions, 0) AS ctr,
       c.conversions / NULLIF(c.clicks, 0) AS conversion_rate
FROM staging.stg_campaigns c
WHERE c.total_spend > 0`},
		{"growth", "mart_email_engagement", catalog.TypeTable, "priya", "Email engagement rates per campaign.", []string{"growth", "mart", "lifecycle"}, `SELECT e.campaign_id,
       e.campaign_name,
       COUNT(*) AS events,
       SUM(CASE WHEN e.event_type = 'opened' THEN 1 ELSE 0 END) AS opens,
       SUM(CASE WHEN e.event_type = 'clicked' THEN 1 ELSE 0 END) AS clicks,
       SUM(CASE WHEN e.event_type = 'unsubscribed' THEN 1 ELSE 0 END) AS unsubscribes
FROM staging.stg_email_events e
GROUP BY e.campaign_id, e.campaign_name`},
		{"growth", "mart_trial_conversion", catalog.TypeTable, "maya", "Trial to paid conversion by signup month.", []string{"growth", "mart", "lifecycle"}, `SELECT DATE_TRUNC('month', s.started_at) AS signup_month,
       COUNT(*) AS trials,
       SUM(CASE WHEN s.status IN ('active', 'past_due') THEN 1 ELSE 0 END) AS converted,
       SUM(CASE WHEN s.status IN ('active', 'past_due') THEN 1 ELSE 0 END) / NULLIF(COUNT(*), 0) AS conversion_rate
FROM staging.stg_subscriptions s
WHERE s.status <> 'cancelled' OR s.cancelled_at IS NOT NULL
GROUP BY 1`},
		{"growth", "mart_acquisition_funnel", catalog.TypeTable, "maya", "Acquisition funnel from first session to paid subscription.", []string{"growth", "mart", "funnel"}, `WITH visitors AS (
    SELECT DATE_TRUNC('week', started_at) AS week,
           COUNT(DISTINCT COALESCE(CAST(customer_id AS VARCHAR(32)), anonymous_id)) AS visitors
    FROM staging.stg_sessions
    GROUP BY 1
), signups AS (
    SELECT DATE_TRUNC('week', CAST(created_at AS TIMESTAMP)) AS week,
           COUNT(*) AS signups
    FROM raw.customers
    GROUP BY 1
), subscribers AS (
    SELECT DATE_TRUNC('week', CAST(started_at AS TIMESTAMP)) AS week,
           COUNT(*) AS subscriptions
    FROM raw.subscriptions
    GROUP BY 1
)
SELECT v.week,
       v.visitors,
       COALESCE(s.signups, 0) AS signups,
       COALESCE(sub.subscriptions, 0) AS subscriptions
FROM visitors v
LEFT JOIN signups s ON s.week = v.week
LEFT JOIN subscribers sub ON sub.week = v.week`},
		{"growth", "mart_landing_page_performance", catalog.TypeTable, "maya", "Top landing pages by views and average time on page.", []string{"growth", "mart", "web"}, `SELECT pv.page_path,
       COUNT(*) AS views,
       COUNT(DISTINCT pv.session_id) AS sessions,
       AVG(pv.duration_ms) AS average_duration_ms
FROM staging.stg_page_views pv
GROUP BY pv.page_path`},
		{"growth", "mart_churn_reasons", catalog.TypeTable, "maya", "Cancellation reasons from support tickets for churned customers.", []string{"growth", "mart", "retention"}, `SELECT t.category AS reason,
       DATE_TRUNC('month', t.created_at) AS month,
       COUNT(*) AS tickets,
       COUNT(DISTINCT t.customer_id) AS customers
FROM staging.stg_support_tickets t
JOIN raw.subscriptions s ON s.customer_id = t.customer_id
WHERE s.status = 'cancelled'
GROUP BY 1, 2`},
		{"growth", "mart_ltv_cac_ratio", catalog.TypeTable, "priya", "Lifetime value to acquisition cost ratio by campaign channel.", []string{"growth", "mart", "marketing"}, `WITH spend AS (
    SELECT c.channel,
           SUM(c.total_spend) AS total_spend,
           SUM(c.conversions) AS conversions
    FROM staging.stg_campaigns c
    GROUP BY c.channel
), revenue AS (
    SELECT a.channel,
           SUM(a.attributed_revenue) AS attributed_revenue,
           SUM(a.acquired_customers) AS acquired_customers
    FROM analytics.mart_channel_attribution a
    GROUP BY a.channel
)
SELECT s.channel,
       s.total_spend,
       r.attributed_revenue,
       s.total_spend / NULLIF(r.acquired_customers, 0) AS cac,
       r.attributed_revenue / NULLIF(r.acquired_customers, 0) AS ltv_proxy,
       r.attributed_revenue / NULLIF(s.total_spend, 0) AS ltv_cac_ratio
FROM spend s
LEFT JOIN revenue r ON r.channel = s.channel`},
		{"growth", "mart_session_devices", catalog.TypeTable, "maya", "Session volume and bounce rate by device type.", []string{"growth", "mart", "web"}, `SELECT device_type,
       COUNT(*) AS sessions,
       SUM(is_bounce) AS bounces,
       SUM(is_bounce) / NULLIF(COUNT(*), 0) AS bounce_rate,
       AVG(duration_seconds) AS avg_duration_seconds
FROM analytics.fct_sessions
GROUP BY device_type`},
		{"growth", "mart_referral_sources", catalog.TypeTable, "maya", "Signups grouped by the referrer domain of their first session.", []string{"growth", "mart", "web"}, `WITH first_session AS (
    SELECT customer_id,
           MIN(started_at) AS first_started_at
    FROM staging.stg_sessions
    WHERE customer_id IS NOT NULL
    GROUP BY customer_id
)
SELECT COALESCE(pv.referrer, 'direct') AS referrer,
       COUNT(*) AS views,
       COUNT(DISTINCT pv.customer_id) AS customers
FROM staging.stg_page_views pv
JOIN first_session f ON f.customer_id = pv.customer_id AND pv.viewed_at >= f.first_started_at
GROUP BY 1`},

		// ---------------- ops ----------------
		{"ops", "mart_fulfillment_sla", catalog.TypeTable, "liam", "Shipment delivery times and on-time rate by carrier and region.", []string{"ops", "mart", "logistics"}, `SELECT s.carrier,
       s.region,
       COUNT(*) AS shipments,
       AVG(s.delivery_hours) AS avg_delivery_hours,
       SUM(CASE WHEN s.delivery_hours <= 72 THEN 1 ELSE 0 END) / NULLIF(COUNT(*), 0) AS on_time_rate
FROM staging.stg_shipments s
WHERE s.delivered_at IS NOT NULL
GROUP BY s.carrier, s.region`},
		{"ops", "mart_warehouse_throughput", catalog.TypeTable, "liam", "Units shipped and orders fulfilled by warehouse.", []string{"ops", "mart", "logistics"}, `SELECT w.warehouse_id,
       w.warehouse_name,
       w.region,
       COUNT(DISTINCT sh.order_id) AS orders_shipped,
       COUNT(*) AS shipments
FROM staging.stg_shipments sh
JOIN raw.warehouses w ON w.warehouse_id = sh.warehouse_id
GROUP BY w.warehouse_id, w.warehouse_name, w.region`},
		{"ops", "mart_inventory_alerts", catalog.TypeTable, "liam", "Products below their reorder point by warehouse.", []string{"ops", "mart", "inventory"}, `SELECT i.product_id,
       i.product_name,
       i.warehouse_id,
       i.warehouse_name,
       i.available_units,
       i.reorder_point,
       i.reorder_point - i.available_units AS units_to_reorder,
       i.stock_value
FROM staging.stg_inventory i
WHERE i.available_units < i.reorder_point`},
		{"ops", "mart_returns_analysis", catalog.TypeTable, "priya", "Return and refund reasons by product category.", []string{"ops", "mart", "finance"}, `SELECT p.category_name,
       r.reason_code,
       COUNT(*) AS refunds,
       SUM(r.refund_amount) AS refunded_amount
FROM analytics.fct_refunds r
JOIN analytics.fct_order_items i ON i.order_id = r.order_id
JOIN analytics.dim_products p ON p.product_id = i.product_id
GROUP BY p.category_name, r.reason_code`},
		{"ops", "mart_support_backlog", catalog.TypeTable, "liam", "Open tickets by team, priority and age bucket.", []string{"ops", "mart", "support"}, `SELECT t.support_team,
       t.priority,
       CASE
           WHEN CURRENT_DATE - CAST(t.created_at AS DATE) <= 1 THEN '0-1 days'
           WHEN CURRENT_DATE - CAST(t.created_at AS DATE) <= 3 THEN '2-3 days'
           ELSE '4+ days'
       END AS age_bucket,
       COUNT(*) AS open_tickets
FROM staging.stg_support_tickets t
WHERE t.status IN ('open', 'pending')
GROUP BY 1, 2, 3`},

		// ---------------- ML feature tables ----------------
		{"ml", "features_customer_churn", catalog.TypeTable, "maya", "Churn model feature table: order recency, frequency and support contacts.", []string{"ml", "features", "churn"}, `CREATE TABLE ml.features_customer_churn AS
WITH ticket_stats AS (
    SELECT customer_id,
           COUNT(*) AS ticket_count,
           SUM(CASE WHEN priority IN ('high', 'urgent') THEN 1 ELSE 0 END) AS escalations
    FROM staging.stg_support_tickets
    GROUP BY customer_id
), session_stats AS (
    SELECT customer_id,
           COUNT(*) AS session_count_30d,
           AVG(duration_seconds) AS avg_session_seconds
    FROM analytics.fct_sessions
    WHERE session_date >= CURRENT_DATE - 30
    GROUP BY customer_id
)
SELECT c.customer_id,
       c.segment,
       c.country_code,
       c.is_active,
       c.order_count,
       c.lifetime_revenue,
       COALESCE(t.ticket_count, 0) AS ticket_count,
       COALESCE(t.escalations, 0) AS escalations,
       COALESCE(s.session_count_30d, 0) AS session_count_30d,
       COALESCE(s.avg_session_seconds, 0) AS avg_session_seconds,
       CASE WHEN c.last_order_date < CURRENT_DATE - 90 THEN 1 ELSE 0 END AS is_churn_label
FROM analytics.dim_customers c
LEFT JOIN ticket_stats t ON t.customer_id = c.customer_id
LEFT JOIN session_stats s ON s.customer_id = c.customer_id`},
		{"ml", "features_order_fraud", catalog.TypeTable, "maya", "Fraud scoring features: order value, discount depth and payment failures.", []string{"ml", "features", "fraud"}, `WITH payment_stats AS (
    SELECT order_id,
           COUNT(*) AS payment_attempts,
           SUM(CASE WHEN payment_status = 'failed' THEN 1 ELSE 0 END) AS failed_attempts
    FROM analytics.fct_payments
    GROUP BY order_id
)
SELECT o.order_id,
       o.customer_id,
       o.channel,
       o.net_revenue,
       o.discount_amount,
       o.total_amount_usd,
       o.discount_amount / NULLIF(o.total_amount_usd, 0) AS discount_ratio,
       COALESCE(p.payment_attempts, 0) AS payment_attempts,
       COALESCE(p.failed_attempts, 0) AS failed_attempts,
       o.is_cancelled AS fraud_label
FROM analytics.fct_orders o
LEFT JOIN payment_stats p ON p.order_id = o.order_id`},
		{"ml", "features_demand_forecast", catalog.TypeTable, "maya", "Weekly product demand features for the forecasting model.", []string{"ml", "features", "demand"}, `CREATE TABLE ml.features_demand_forecast AS
SELECT DATE_TRUNC('week', i.order_date) AS week,
       i.product_id,
       i.category_name,
       SUM(i.quantity) AS units_sold,
       SUM(i.line_total) AS revenue,
       COUNT(DISTINCT i.order_id) AS orders
FROM analytics.fct_order_items i
GROUP BY 1, 2, 3`},
		{"ml", "features_product_recommendation", catalog.TypeTable, "maya", "Customer-product interaction pairs for the recommendation model.", []string{"ml", "features", "recs"}, `SELECT o.customer_id,
       i.product_id,
       COUNT(*) AS purchase_count,
       SUM(i.line_total) AS total_spend,
       MAX(o.order_date) AS last_purchased_at
FROM analytics.fct_orders o
JOIN analytics.fct_order_items i ON i.order_id = o.order_id
WHERE o.is_paid = 1
GROUP BY o.customer_id, i.product_id`},
		{"ml", "features_ltv_prediction", catalog.TypeTable, "maya", "Features for the lifetime value regression model.", []string{"ml", "features", "ltv"}, `SELECT c.customer_id,
       c.segment,
       c.order_count,
       c.lifetime_revenue,
       COALESCE(s.sessions, 0) AS total_sessions,
       COALESCE(s.avg_pages, 0) AS avg_pages_per_session,
       c.lifetime_revenue AS ltv_label
FROM analytics.dim_customers c
LEFT JOIN (
    SELECT customer_id,
           COUNT(*) AS sessions,
           AVG(page_views) AS avg_pages
    FROM analytics.int_customer_sessions
    GROUP BY customer_id
) s ON s.customer_id = c.customer_id`},
		{"ml", "features_ticket_routing", catalog.TypeTable, "maya", "Support ticket features used by the routing classifier.", []string{"ml", "features", "support"}, `SELECT t.ticket_id,
       t.customer_id,
       t.priority,
       t.category,
       t.support_team,
       t.first_response_minutes,
       c.segment AS customer_segment,
       c.order_count
FROM staging.stg_support_tickets t
LEFT JOIN analytics.dim_customers c ON c.customer_id = t.customer_id`},

		// ---------------- datasets ----------------
		{"datasets", "customer_features_v3", catalog.TypeDataset, "maya", "Published feature snapshot for churn and LTV models (Parquet on S3).", []string{"dataset", "ml", "features"}, `CREATE TABLE datasets.customer_features_v3 AS
SELECT f.customer_id,
       f.segment,
       f.order_count,
       f.lifetime_revenue,
       f.ticket_count,
       f.session_count_30d,
       l.ltv_label AS predicted_ltv,
       d.email,
       d.country_code
FROM ml.features_customer_churn f
JOIN ml.features_ltv_prediction l ON l.customer_id = f.customer_id
JOIN analytics.dim_customers d ON d.customer_id = f.customer_id`},
		{"datasets", "revenue_daily_snapshot", catalog.TypeDataset, "liam", "Daily revenue snapshot published to the finance data share.", []string{"dataset", "finance", "revenue"}, `CREATE TABLE datasets.revenue_daily_snapshot AS
SELECT r.order_date,
       r.orders,
       r.paid_orders,
       r.net_revenue,
       r.average_order_value,
       p.gross_margin
FROM analytics.mart_revenue_daily r
LEFT JOIN (
    SELECT DATE_TRUNC('month', order_date) AS month,
           SUM(gross_margin) AS gross_margin
    FROM analytics.fct_order_items
    GROUP BY 1
) p ON p.month = DATE_TRUNC('month', r.order_date)`},

		// ---------------- dashboards (SQL backed) ----------------
		{"dashboards", "exec_revenue_overview", catalog.TypeDashboard, "liam", "Executive revenue overview: MRR, net revenue, AOV and growth trend.", []string{"dashboard", "executive", "revenue"}, `SELECT m.month,
       m.net_revenue,
       m.orders,
       m.gross_margin_pct,
       m.mom_revenue_change,
       s.active_mrr
FROM analytics.mart_revenue_monthly m
LEFT JOIN analytics.mart_subscription_mrr s ON s.month = m.month`},
		{"dashboards", "customer_360", catalog.TypeDashboard, "maya", "Customer 360 view with value tier, orders and support contacts.", []string{"dashboard", "customer"}, `SELECT c.customer_id,
       c.full_name,
       c.segment,
       c.country_code,
       c.order_count,
       c.lifetime_revenue,
       l.value_tier,
       f.ticket_count,
       f.session_count_30d
FROM analytics.dim_customers c
LEFT JOIN analytics.mart_customer_lifetime_value l ON l.customer_id = c.customer_id
LEFT JOIN ml.features_customer_churn f ON f.customer_id = c.customer_id`},
		{"dashboards", "growth_command_center", catalog.TypeDashboard, "priya", "Growth command center: ROAS, funnel conversion and email engagement.", []string{"dashboard", "growth", "marketing"}, `SELECT r.campaign_name,
       r.channel,
       r.total_spend,
       r.roas,
       r.ctr,
       r.conversion_rate
FROM growth.mart_campaign_roas r`},
		{"dashboards", "ops_control_tower", catalog.TypeDashboard, "liam", "Operations control tower: SLA, inventory alerts and open ticket backlog.", []string{"dashboard", "ops"}, `SELECT s.carrier,
       s.region,
       s.avg_delivery_hours,
       s.on_time_rate,
       a.units_to_reorder
FROM ops.mart_fulfillment_sla s
LEFT JOIN ops.mart_inventory_alerts a ON a.warehouse_id IS NOT NULL`},
		{"dashboards", "finance_pnl_board", catalog.TypeDashboard, "priya", "Board level P&L with recurring revenue and cash flow.", []string{"dashboard", "finance", "executive"}, `SELECT p.month,
       p.net_revenue,
       p.cogs,
       p.gross_margin,
       p.operating_profit_proxy,
       c.cash_in,
       c.cash_out,
       c.net_cash_flow
FROM finance.mart_pnl_monthly p
LEFT JOIN finance.mart_cash_flow_daily c ON DATE_TRUNC('month', c.flow_date) = p.month`},
		{"dashboards", "marketing_attribution_board", catalog.TypeDashboard, "priya", "Channel attribution and LTV/CAC ratio for the marketing team.", []string{"dashboard", "growth", "marketing"}, `SELECT a.channel,
       a.acquired_customers,
       a.attributed_orders,
       a.attributed_revenue,
       l.cac,
       l.ltv_cac_ratio
FROM analytics.mart_channel_attribution a
LEFT JOIN growth.mart_ltv_cac_ratio l ON l.channel = a.channel`},
		{"dashboards", "product_analytics_board", catalog.TypeDashboard, "liam", "Product performance leaderboard with category ranks and ratings.", []string{"dashboard", "product"}, `SELECT p.category_name,
       p.product_name,
       p.units_sold,
       p.item_revenue,
       p.average_rating,
       p.category_rank
FROM analytics.mart_product_performance p`},
		{"dashboards", "support_sla_board", catalog.TypeDashboard, "liam", "Support response times, SLA attainment and backlog by team.", []string{"dashboard", "support", "ops"}, `SELECT h.week,
       h.support_team,
       h.tickets,
       h.avg_first_response_minutes,
       h.within_sla,
       b.open_tickets
FROM analytics.mart_support_health h
LEFT JOIN ops.mart_support_backlog b ON b.support_team = h.support_team`},
		{"dashboards", "retention_cohorts_board", catalog.TypeDashboard, "maya", "Cohort retention heat map with monthly activity and revenue.", []string{"dashboard", "retention", "growth"}, `SELECT c.cohort_month,
       c.activity_month,
       c.active_customers,
       c.cohort_revenue
FROM analytics.mart_cohort_retention c`},
		{"dashboards", "ml_model_monitor", catalog.TypeDashboard, "maya", "Model health dashboard: drift alerts, latency and quality-check status for ML assets.", []string{"dashboard", "ml", "monitoring"}, ``},
	}
	for _, m := range models {
		if m.sql == "" {
			if _, err := sd.plain(m.ns, m.name, m.typ, m.owner, m.desc, m.tags, "dashboard", "", nil); err != nil {
				return err
			}
			continue
		}
		if _, err := sd.sqlModel(m.ns, m.name, m.typ, m.owner, m.desc, m.tags, m.sql); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// ML models, agents, skills, files, datasets
// ---------------------------------------------------------------------------

func (sd *seeder) createMLAndAgents() error {
	type plainAsset struct {
		ns, name string
		typ      catalog.AssetType
		owner    string
		desc     string
		tags     []string
		format   string
		def      string
		vis      string
	}
	items := []plainAsset{
		{"ml", "model_churn_xgboost", catalog.TypeModel, "maya", "XGBoost churn classifier trained on ml.features_customer_churn.", []string{"model", "churn", "xgboost"}, "xgboost", "framework: xgboost 2.1\ntraining_table: ml.features_customer_churn\nlabel: is_churn_label\nauc: 0.87\nlast_trained: 2026-12-12", ""},
		{"ml", "model_fraud_isolation_forest", catalog.TypeModel, "maya", "Isolation Forest anomaly detector for order fraud screening.", []string{"model", "fraud", "anomaly"}, "sklearn", "framework: scikit-learn 1.5\ntraining_table: ml.features_order_fraud\ncontamination: 0.02\nprecision_at_1pct: 0.71", ""},
		{"ml", "model_demand_forecast", catalog.TypeModel, "maya", "Weekly SKU demand forecast using gradient boosted trees.", []string{"model", "demand", "forecast"}, "lightgbm", "framework: lightgbm 4.3\ntraining_table: ml.features_demand_forecast\nhorizon_weeks: 8\nwape: 0.19", ""},
		{"ml", "model_recommendation_als", catalog.TypeModel, "maya", "Alternating least squares product recommender.", []string{"model", "recs"}, "implicit", "framework: implicit 0.7\ntraining_table: ml.features_product_recommendation\nfactors: 64\nrecall_at_10: 0.34", ""},
		{"ml", "model_ltv_gradient_boosting", catalog.TypeModel, "maya", "Lifetime value regressor used by lifecycle marketing.", []string{"model", "ltv"}, "lightgbm", "framework: lightgbm 4.3\ntraining_table: ml.features_ltv_prediction\nlabel: ltv_label\nmae_usd: 42.10", ""},
		{"ml", "model_ticket_classifier", catalog.TypeModel, "liam", "Support ticket routing classifier.", []string{"model", "support", "nlp"}, "pytorch", "framework: pytorch 2.5\ntraining_table: ml.features_ticket_routing\nlabels: support_team\naccuracy: 0.82", ""},
		{"ml", "model_review_sentiment_bert", catalog.TypeModel, "maya", "DistilBERT sentiment model for product reviews.", []string{"model", "nlp", "catalog"}, "pytorch", "framework: pytorch 2.5\nbase: distilbert-base-uncased\nf1: 0.91", ""},
		{"ml", "model_search_ranker", catalog.TypeModel, "liam", "LambdaMART learning-to-rank model for catalog search.", []string{"model", "search"}, "lightgbm", "framework: lightgbm 4.3\nndcg_at_10: 0.68", ""},
		{"ml", "model_price_elasticity", catalog.TypeModel, "priya", "Price elasticity estimator per category.", []string{"model", "pricing", "finance"}, "statsmodels", "framework: statsmodels 0.14\nsegments: category\nr2: 0.74", ""},
		{"ml", "model_inventory_anomaly", catalog.TypeModel, "liam", "Autoencoder that flags abnormal warehouse stock movements.", []string{"model", "ops", "anomaly"}, "pytorch", "framework: pytorch 2.5\ntraining_table: staging.stg_inventory\nthreshold: 3.2 sigma", ""},
		{"agents", "support_triage_agent", catalog.TypeAgent, "liam", "Agent that classifies incoming support tickets, suggests a queue and drafts a first reply.", []string{"agent", "support", "triage"}, "agent-v1", "model: ml.model_ticket_classifier\ntools: [search_catalog, get_ticket, assign_queue]\nguardrails: no_refund_promises, cite_policy", ""},
		{"agents", "revenue_analyst_agent", catalog.TypeAgent, "liam", "Conversational analyst that explains revenue movements using certified marts.", []string{"agent", "analytics", "revenue"}, "agent-v1", "tools: [search_catalog, query_metric, get_lineage]\npreferred_tables: [analytics.mart_revenue_monthly, analytics.mart_revenue_daily]\nanswer_style: concise_with_numbers", ""},
		{"agents", "data_quality_sentinel", catalog.TypeAgent, "maya", "Agent that watches failing quality checks and opens triage notes with likely upstream causes.", []string{"agent", "quality", "monitoring"}, "agent-v1", "tools: [list_failing_checks, get_lineage, get_asset]\ntrigger: check status fail or error\noutput: incident note", ""},
		{"agents", "catalog_docs_agent", catalog.TypeAgent, "maya", "Agent that drafts missing asset and column descriptions from SQL and usage.", []string{"agent", "documentation", "catalog"}, "agent-v1", "tools: [search_catalog, get_asset, update_asset]\nrequires_review: true", ""},
		{"agents", "fraud_investigator_agent", catalog.TypeAgent, "priya", "Agent that summarises fraud alerts with the orders and payments behind them.", []string{"agent", "fraud", "finance"}, "agent-v1", "model: ml.model_fraud_isolation_forest\ntools: [query_metric, get_asset, get_lineage]\nescalation: risk_ops", ""},
		{"agents", "lineage_impact_agent", catalog.TypeAgent, "maya", "Agent that answers impact questions before schema changes using upstream and downstream lineage.", []string{"agent", "lineage", "developer"}, "agent-v1", "tools: [get_lineage, search_catalog]\noutput: impacted assets, dashboards, models", ""},
		{"skills", "sql_lineage_explainer", catalog.TypeSkill, "maya", "Skill: explain a SQL snippet's sources, joins and output columns in plain language.", []string{"skill", "sql", "lineage"}, "skill-v1", "inputs: [sql]\nsteps: [parse lineage, resolve catalog assets, summarise column flow]", ""},
		{"skills", "dbt_model_generator", catalog.TypeSkill, "liam", "Skill: turn a business question into a staging + mart SQL pair that follows team conventions.", []string{"skill", "sql", "modeling"}, "skill-v1", "inputs: [question, grain, metrics]\nconventions: [stg_ prefix, explicit column list, tests]", ""},
		{"skills", "pii_classifier_skill", catalog.TypeSkill, "maya", "Skill: flag columns that look like personal data and recommend a visibility level.", []string{"skill", "governance", "pii"}, "skill-v1", "inputs: [asset]\noutputs: [pii_columns, suggested_visibility, tags]", ""},
		{"skills", "incident_runbook_skill", catalog.TypeSkill, "liam", "Skill: produce a step-by-step incident runbook for a failing quality check.", []string{"skill", "quality", "ops"}, "skill-v1", "inputs: [check, asset]\noutputs: [triage_steps, owners, rollback_plan]", ""},
		{"skills", "schema_change_reviewer", catalog.TypeSkill, "maya", "Skill: review a proposed column change against downstream assets and contracts.", []string{"skill", "governance", "lineage"}, "skill-v1", "inputs: [asset, change]\noutputs: [breaking, impact_list, migration_steps]", ""},
		{"skills", "metric_definition_writer", catalog.TypeSkill, "priya", "Skill: write a precise metric definition with owner, formula, grain and caveats.", []string{"skill", "metrics", "documentation"}, "skill-v1", "inputs: [metric_name, sql]\noutputs: [definition_markdown]", ""},
		{"files", "orders_landing_drop", catalog.TypeFile, "maya", "Hourly Parquet drop of the orders table from the operational database.", []string{"file", "raw", "ingest"}, "parquet", "s3://lumen-lake/raw/orders/dt={{ds}}/orders.parquet", ""},
		{"files", "payments_processor_feed", catalog.TypeFile, "maya", "Daily CSV settlement file from the payment processor.", []string{"file", "finance", "ingest"}, "csv", "s3://lumen-lake/raw/payments/processor-settlement-{{ds}}.csv", ""},
		{"files", "campaign_spend_export", catalog.TypeFile, "priya", "Daily ad platform spend export covering all paid channels.", []string{"file", "growth", "ingest"}, "parquet", "s3://lumen-lake/raw/ad_spend/export-{{ds}}.parquet", ""},
		{"files", "support_tickets_export", catalog.TypeFile, "liam", "Nightly JSON export of support tickets.", []string{"file", "support", "ingest"}, "json", "s3://lumen-lake/raw/support_tickets/{{ds}}.jsonl", ""},
		{"files", "ml_feature_store_export", catalog.TypeFile, "maya", "Feature store snapshot used by offline training jobs.", []string{"file", "ml", "features"}, "parquet", "s3://lumen-ml/features/customer_features_v3/{{ds}}/part-*.parquet", ""},
		{"files", "board_pack_pdf", catalog.TypeFile, "priya", "Monthly board deck PDF generated from the finance board pack.", []string{"file", "finance", "restricted"}, "pdf", "s3://lumen-secure/board/2026-12/board-pack.pdf", "restricted"},
		{"datasets", "orders_analytics_share", catalog.TypeDataset, "liam", "Cleaned orders dataset shared with the finance analytics team (Parquet).", []string{"dataset", "revenue", "shared"}, "parquet", "s3://lumen-share/orders_analytics/2026-12-18/", ""},
		{"datasets", "campaign_performance_share", catalog.TypeDataset, "priya", "Campaign performance dataset shared with agency partners.", []string{"dataset", "growth", "shared"}, "parquet", "s3://lumen-share/campaign_performance/2026-12-15/", ""},
		{"datasets", "support_tickets_anonymized", catalog.TypeDataset, "liam", "Anonymised support ticket dataset for research and QA evaluation.", []string{"dataset", "support", "anonymized"}, "parquet", "s3://lumen-share/support_anonymized/2026-12-10/", ""},
		{"datasets", "product_catalog_snapshot", catalog.TypeDataset, "liam", "Daily product catalog snapshot with margin attributes.", []string{"dataset", "catalog"}, "json", "s3://lumen-share/product_catalog/2026-12-18/catalog.json", ""},
		{"datasets", "inventory_forecast_input", catalog.TypeDataset, "maya", "Weekly demand features prepared for the forecasting pipeline.", []string{"dataset", "ml", "demand"}, "parquet", "s3://lumen-ml/datasets/inventory_forecast_input/2026-12-14/", ""},
		{"datasets", "churn_model_training_set", catalog.TypeDataset, "maya", "Train/validation split for the churn classifier, versioned with the model.", []string{"dataset", "ml", "churn"}, "parquet", "s3://lumen-ml/datasets/churn_training_set/2026-12-12/", ""},
	}
	for _, it := range items {
		vis := it.vis
		if vis == "" {
			vis = catalog.VisibilityPublic
		}
		if _, err := sd.plain(it.ns, it.name, it.typ, it.owner, it.desc, it.tags, it.format, it.def, nil); err != nil {
			return err
		}
		if vis == catalog.VisibilityRestricted {
			if _, err := sd.st.UpdateAsset(sd.ctx, sd.admin, sd.access, it.ns, it.name, catalog.AssetPatch{Visibility: &vis, Message: "Restrict board pack to finance and executives"}); err != nil {
				return err
			}
		}
	}
	// Mark the two SQL assets restricted.
	for _, fqn := range []string{"finance.board_pack_revenue", "analytics.exec_salary_bands"} {
		ns, name, _ := catalog.ParseFQN(fqn)
		vis := catalog.VisibilityRestricted
		if _, err := sd.st.UpdateAsset(sd.ctx, sd.admin, sd.access, ns, name, catalog.AssetPatch{Visibility: &vis, Message: "Restrict to named users and admins"}); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Grants, checks, versions
// ---------------------------------------------------------------------------

func (sd *seeder) createGrants() error {
	grants := []catalog.GrantInput{
		{SubjectType: catalog.SubjectUser, Subject: "dana", ScopeType: catalog.ScopeAsset, Scope: "finance.board_pack_revenue", Permission: catalog.PermRead},
		{SubjectType: catalog.SubjectUser, Subject: "liam", ScopeType: catalog.ScopeAsset, Scope: "analytics.exec_salary_bands", Permission: catalog.PermWrite},
		{SubjectType: catalog.SubjectUser, Subject: "priya", ScopeType: catalog.ScopeAsset, Scope: "analytics.exec_salary_bands", Permission: catalog.PermRead},
		{SubjectType: catalog.SubjectRole, Subject: catalog.RoleEditor, ScopeType: catalog.ScopeNamespace, Scope: "ml", Permission: catalog.PermWrite},
		{SubjectType: catalog.SubjectUser, Subject: "dana", ScopeType: catalog.ScopeNamespace, Scope: "finance", Permission: catalog.PermRead},
	}
	for _, g := range grants {
		if _, err := sd.st.CreateGrant(sd.ctx, sd.admin, g); err != nil {
			return fmt.Errorf("grant %+v: %w", g, err)
		}
	}
	return nil
}

func (sd *seeder) createChecks() error {
	type chk struct {
		asset, name, kind, desc string
		config                  map[string]any
		fail                    bool
		runs                    int
	}
	var list []chk
	add := func(asset, kind, col string, fail bool, runs int) {
		desc := ""
		cfg := map[string]any{}
		switch kind {
		case "not_null":
			desc = "No NULL values allowed in " + col + "."
			cfg["column"] = col
		case "unique":
			desc = "Values in " + col + " must be unique."
			cfg["column"] = col
		case "row_count":
			desc = "Row count must stay within the expected range."
			cfg["min_rows"] = 100
			cfg["max_rows"] = 50000000
		case "freshness":
			desc = "Table must be refreshed within the freshness window."
			cfg["column"] = col
			cfg["max_age_hours"] = 26
		case "accepted_values":
			desc = "Column " + col + " must only contain accepted values."
			cfg["column"] = col
		case "expression":
			desc = "Custom SQL expression must return zero failing rows."
			cfg["sql"] = "SELECT COUNT(*) FROM " + asset + " WHERE 1=1"
		}
		list = append(list, chk{asset: asset, name: kind + "_" + col, kind: kind, desc: desc, config: cfg, fail: fail, runs: runs})
	}
	// Core revenue path: mostly healthy with a few failing/pending checks.
	add("raw.orders", "not_null", "order_id", false, 2)
	add("raw.orders", "unique", "order_id", false, 2)
	add("raw.orders", "freshness", "ordered_at", true, 2)
	add("raw.customers", "unique", "customer_id", false, 2)
	add("raw.customers", "not_null", "email", true, 1)
	add("raw.order_items", "not_null", "order_id", false, 2)
	add("raw.order_items", "expression", "quantity", false, 1)
	add("raw.payments", "accepted_values", "payment_status", false, 2)
	add("raw.payments", "not_null", "order_id", false, 2)
	add("raw.refunds", "not_null", "order_id", false, 1)
	add("raw.products", "unique", "sku", false, 2)
	add("raw.products", "not_null", "list_price", false, 1)
	add("raw.shipments", "freshness", "shipped_at", true, 2)
	add("raw.inventory", "expression", "on_hand", false, 2)
	add("raw.subscriptions", "accepted_values", "status", false, 1)
	add("raw.support_tickets", "row_count", "ticket_id", false, 2)
	add("raw.customers", "row_count", "customer_id", false, 2)
	add("raw.orders", "row_count", "order_id", false, 2)
	add("raw.exchange_rates", "unique", "currency", false, 0) // pending
	add("raw.invoices", "not_null", "amount_due", false, 1)
	add("staging.stg_orders", "not_null", "order_id", false, 2)
	add("staging.stg_orders", "accepted_values", "status", false, 2)
	add("staging.stg_customers", "unique", "customer_id", false, 2)
	add("staging.stg_customers", "not_null", "email", false, 2)
	add("staging.stg_products", "not_null", "sku", false, 1)
	add("staging.stg_payments", "accepted_values", "status", false, 1)
	add("staging.stg_events", "row_count", "event_name", false, 0) // pending
	add("staging.stg_sessions", "expression", "duration_seconds", true, 1)
	add("staging.stg_subscriptions", "accepted_values", "status", false, 1)
	add("staging.stg_inventory", "expression", "available_units", false, 1)
	add("analytics.fct_orders", "not_null", "order_id", false, 3)
	add("analytics.fct_orders", "unique", "order_id", false, 3)
	add("analytics.fct_orders", "freshness", "order_date", false, 2)
	add("analytics.fct_orders", "expression", "net_revenue", true, 2)
	add("analytics.fct_order_items", "not_null", "product_id", false, 2)
	add("analytics.fct_order_items", "expression", "gross_margin", false, 2)
	add("analytics.fct_payments", "not_null", "payment_id", false, 2)
	add("analytics.fct_refunds", "expression", "refund_ratio", false, 1)
	add("analytics.fct_sessions", "not_null", "session_id", false, 2)
	add("analytics.fct_subscriptions", "accepted_values", "status", false, 2)
	add("analytics.dim_customers", "unique", "customer_id", false, 2)
	add("analytics.dim_customers", "not_null", "email", false, 2)
	add("analytics.dim_products", "unique", "product_id", false, 2)
	add("analytics.dim_products", "expression", "average_rating", true, 1)
	add("analytics.mart_revenue_daily", "row_count", "order_date", false, 2)
	add("analytics.mart_revenue_daily", "not_null", "net_revenue", false, 2)
	add("analytics.mart_revenue_monthly", "not_null", "month", false, 2)
	add("analytics.mart_revenue_monthly", "expression", "gross_margin_pct", false, 1)
	add("analytics.mart_customer_lifetime_value", "accepted_values", "value_tier", false, 2)
	add("analytics.mart_cohort_retention", "row_count", "cohort_month", false, 1)
	add("analytics.mart_channel_attribution", "not_null", "channel", false, 1)
	add("analytics.mart_subscription_mrr", "expression", "active_mrr", false, 1)
	add("analytics.mart_funnel_conversion", "expression", "conversion_rate", false, 1)
	add("analytics.mart_refund_rate", "expression", "refunded_amount", false, 1)
	add("analytics.mart_support_health", "not_null", "support_team", false, 1)
	add("analytics.exec_salary_bands", "not_null", "department", false, 1)
	add("analytics.exec_salary_bands", "expression", "average_base_salary", false, 1)
	add("finance.mart_pnl_monthly", "not_null", "net_revenue", true, 2)
	add("finance.mart_pnl_monthly", "expression", "gross_margin", false, 2)
	add("finance.mart_cash_flow_daily", "expression", "net_cash_flow", false, 1)
	add("finance.mart_tax_summary", "expression", "estimated_tax", false, 1)
	add("finance.mart_invoice_aging", "not_null", "aging_bucket", false, 1)
	add("finance.mart_cogs_margin", "expression", "margin_pct", false, 1)
	add("finance.board_pack_revenue", "not_null", "month", false, 1)
	add("finance.mart_discount_impact", "expression", "avg_discount_rate", false, 1)
	add("growth.mart_campaign_roas", "expression", "roas", false, 2)
	add("growth.mart_campaign_roas", "not_null", "campaign_name", false, 2)
	add("growth.mart_email_engagement", "row_count", "events", false, 1)
	add("growth.mart_trial_conversion", "not_null", "signup_month", true, 1)
	add("growth.mart_acquisition_funnel", "expression", "visitors", false, 1)
	add("growth.mart_landing_page_performance", "not_null", "page_path", false, 1)
	add("growth.mart_churn_reasons", "not_null", "reason", false, 1)
	add("growth.mart_ltv_cac_ratio", "expression", "ltv_cac_ratio", false, 1)
	add("growth.mart_session_devices", "accepted_values", "device_type", false, 1)
	add("growth.mart_referral_sources", "row_count", "views", false, 1)
	add("ops.mart_fulfillment_sla", "expression", "on_time_rate", false, 2)
	add("ops.mart_warehouse_throughput", "not_null", "warehouse_name", false, 1)
	add("ops.mart_inventory_alerts", "expression", "units_to_reorder", true, 1)
	add("ops.mart_returns_analysis", "not_null", "reason_code", false, 1)
	add("ops.mart_support_backlog", "not_null", "support_team", false, 1)
	add("ml.features_customer_churn", "not_null", "customer_id", false, 2)
	add("ml.features_customer_churn", "unique", "customer_id", false, 2)
	add("ml.features_customer_churn", "expression", "is_churn_label", false, 1)
	add("ml.features_order_fraud", "not_null", "order_id", false, 2)
	add("ml.features_order_fraud", "expression", "discount_ratio", true, 1)
	add("ml.features_demand_forecast", "row_count", "units_sold", false, 1)
	add("ml.features_product_recommendation", "not_null", "product_id", false, 1)
	add("ml.features_ltv_prediction", "not_null", "customer_id", false, 1)
	add("ml.features_ticket_routing", "row_count", "ticket_id", false, 0) // pending
	add("ml.model_churn_xgboost", "expression", "auc", false, 2)
	add("ml.model_fraud_isolation_forest", "expression", "precision_at_1pct", false, 1)
	add("dashboards.exec_revenue_overview", "row_count", "month", false, 2)
	add("dashboards.customer_360", "not_null", "customer_id", false, 1)
	add("datasets.customer_features_v3", "not_null", "customer_id", false, 2)
	add("datasets.customer_features_v3", "unique", "customer_id", true, 1)
	add("datasets.revenue_daily_snapshot", "not_null", "order_date", false, 1)

	failMsgs := map[string]string{
		"freshness":       "Latest partition is 31 hours old (limit 26h).",
		"not_null":        "Found 14 rows with NULL values.",
		"unique":          "Found 3 duplicate keys.",
		"expression":      "Check query returned 27 failing rows.",
		"accepted_values": "Found 2 unexpected values outside the accepted list.",
		"row_count":       "Row count 42 is below the minimum of 100.",
	}
	passMsgs := map[string]string{
		"freshness":       "Fresh: latest row is 2 hours old.",
		"not_null":        "0 NULL values found.",
		"unique":          "0 duplicate keys found.",
		"expression":      "0 failing rows.",
		"accepted_values": "All values accepted.",
		"row_count":       "Row count within expected range.",
	}
	now := sd.now
	for i, c := range list {
		ns, name, err := catalog.ParseFQN(c.asset)
		if err != nil {
			return err
		}
		asset, err := sd.st.GetAssetRaw(sd.ctx, ns, name)
		if err != nil {
			return fmt.Errorf("check asset %s: %w", c.asset, err)
		}
		enabled := true
		created, err := sd.st.CreateCheck(sd.ctx, sd.admin, sd.access, ns, name, catalog.CheckInput{Name: c.name, Kind: c.kind, Description: c.desc, Config: c.config, Enabled: &enabled})
		if err != nil {
			return fmt.Errorf("check %s on %s: %w", c.name, c.asset, err)
		}
		sd.checks++
		status := catalog.StatusPass
		msg := passMsgs[c.kind]
		if c.fail {
			status = catalog.StatusFail
			msg = failMsgs[c.kind]
		}
		// Older runs mostly pass; the latest run carries the intended state.
		for r := c.runs - 1; r >= 0; r-- {
			st, m := status, msg
			if r > 0 {
				if c.fail && r == c.runs-1 {
					st, m = catalog.StatusPass, passMsgs[c.kind]
				} else if !c.fail && r == 1 && i%17 == 0 {
					st, m = catalog.StatusWarn, "Check passed with a warning: 2 rows are close to the threshold."
				}
			}
			_, err := sd.st.RecordCheckRun(sd.ctx, sd.admin, sd.access, ns, name, created.ID, catalog.CheckRunInput{
				Status: st, Message: m, DurationMs: 40 + (i*37+r*13)%900,
				Metrics: map[string]any{"checked_rows": 1000 + i*97, "run": c.runs - r},
			})
			if err != nil {
				return fmt.Errorf("record run for %s on %s: %w", c.name, c.asset, err)
			}
			sd.runs++
		}
		_ = asset
		_ = now
	}
	return nil
}

func (sd *seeder) createVersions() error {
	type upd struct {
		asset, msg, desc string
		colsBefore       []string
	}
	upds := []struct {
		asset, msg, desc string
	}{
		{"analytics.fct_orders", "Document net revenue definition and cancellation flag", "Order fact table with payment reconciliation and net revenue. Cancelled orders are flagged for revenue reporting."},
		{"analytics.mart_revenue_daily", "Add average order value metric", "Daily revenue, orders and average order value, refreshed after each payment capture."},
		{"analytics.dim_customers", "Add first and last order dates for lifecycle segmentation", "Customer dimension with order history, lifetime revenue and first/last order dates."},
		{"ml.features_customer_churn", "Add 30-day session engagement features", "Churn model feature table: order recency, frequency, support contacts and 30-day sessions."},
		{"dashboards.exec_revenue_overview", "Add MRR tile next to net revenue", "Executive revenue overview: MRR, net revenue, AOV and growth trend."},
		{"agents.revenue_analyst_agent", "Prefer certified marts and require numbers in answers", "Conversational analyst that explains revenue movements using certified marts and always cites the numbers."},
		{"raw.orders", "Document channel values", "Order headers captured at checkout across web, mobile_app, marketplace and retail channels."},
		{"growth.mart_campaign_roas", "Filter out campaigns without spend", "Return on ad spend by campaign with click-through and conversion rates. Campaigns without spend are excluded."},
	}
	for _, u := range upds {
		ns, name, err := catalog.ParseFQN(u.asset)
		if err != nil {
			return err
		}
		desc := u.desc
		if _, err := sd.st.UpdateAsset(sd.ctx, sd.admin, sd.access, ns, name, catalog.AssetPatch{Description: &desc, Message: "Improve documentation"}); err != nil {
			return fmt.Errorf("version update %s: %w", u.asset, err)
		}
		sd.vers++
		if _, err := sd.st.UpdateAsset(sd.ctx, sd.admin, sd.access, ns, name, catalog.AssetPatch{Description: &desc, Message: u.msg}); err != nil {
			return fmt.Errorf("version update %s: %w", u.asset, err)
		}
		sd.vers++
	}
	return nil
}

// ---------------------------------------------------------------------------
// Filler assets to reach the requested asset count
// ---------------------------------------------------------------------------

func (sd *seeder) fillToTarget(target int) error {
	areas := []string{"revenue", "orders", "customers", "products", "inventory", "support", "marketing", "finance", "logistics", "retention", "subscriptions", "fraud", "pricing", "demand", "fulfillment", "tax"}
	grains := []string{"day", "week", "month", "quarter"}
	aggs := []string{"revenue", "orders", "margin", "volume", "rate", "average", "score", "count"}
	dims := []string{"region", "channel", "segment", "category", "warehouse", "team", "carrier", "country"}
	sources := []struct{ asset, dateCol, metric string }{
		{"analytics.fct_orders", "order_date", "net_revenue"},
		{"analytics.fct_order_items", "order_date", "line_total"},
		{"analytics.fct_sessions", "session_date", "page_views"},
		{"analytics.fct_payments", "payment_date", "amount"},
		{"analytics.fct_refunds", "refund_date", "refund_amount"},
		{"analytics.fct_subscriptions", "started_at", "mrr"},
		{"ops.mart_fulfillment_sla", "avg_delivery_hours", "on_time_rate"},
		{"growth.mart_campaign_roas", "total_spend", "roas"},
		{"finance.mart_cogs_margin", "month", "gross_margin"},
		{"analytics.mart_product_performance", "item_revenue", "units_sold"},
	}
	// Add catalog tables as rollup sources so generated lineage fans out across
	// the catalog instead of piling onto a few core tables.
	if rows, err := sd.st.DB().QueryContext(sd.ctx, `
		SELECT a.namespace, a.name,
		       COALESCE((SELECT c.name FROM asset_columns c WHERE c.asset_id = a.id AND (lower(c.name) LIKE '%date%' OR lower(c.name) LIKE '%_at' OR lower(c.name) LIKE '%month%' OR lower(c.name) LIKE '%day%' OR lower(c.name) LIKE '%period%') ORDER BY c.ordinal LIMIT 1), '') AS date_col,
		       COALESCE((SELECT c.name FROM asset_columns c WHERE c.asset_id = a.id AND (lower(c.name) LIKE '%revenue%' OR lower(c.name) LIKE '%amount%' OR lower(c.name) LIKE '%total%' OR lower(c.name) LIKE '%count%' OR lower(c.name) LIKE '%rate%' OR lower(c.name) LIKE '%mrr%' OR lower(c.name) LIKE '%spend%' OR lower(c.name) LIKE '%score%' OR lower(c.name) LIKE '%price%' OR lower(c.name) LIKE '%quantity%' OR lower(c.name) LIKE '%qty%') ORDER BY c.ordinal LIMIT 1), '') AS metric_col,
		       COALESCE((SELECT c.name FROM asset_columns c WHERE c.asset_id = a.id ORDER BY c.ordinal LIMIT 1), '') AS first_col
		FROM assets a
		WHERE a.type = 'table' AND a.namespace NOT IN ('reporting', 'default')
		  AND EXISTS (SELECT 1 FROM asset_columns c WHERE c.asset_id = a.id)
		ORDER BY a.namespace, a.name`); err == nil {
		seen := map[string]bool{}
		for _, s := range sources {
			seen[s.asset] = true
		}
		for rows.Next() {
			var ns, name, dateCol, metricCol, firstCol string
			if err := rows.Scan(&ns, &name, &dateCol, &metricCol, &firstCol); err != nil {
				break
			}
			fqn := ns + "." + name
			if seen[fqn] || firstCol == "" {
				continue
			}
			seen[fqn] = true
			if dateCol == "" {
				dateCol = firstCol
			}
			if metricCol == "" {
				metricCol = firstCol
			}
			sources = append(sources, struct{ asset, dateCol, metric string }{fqn, dateCol, metricCol})
		}
		rows.Close()
	}
	ownerPool := []string{"maya", "liam", "priya"}
	i := 0
	for sd.assets < target {
		i++
		owner := ownerPool[i%len(ownerPool)]
		c := i / 8
		switch i % 8 {
		case 0, 1: // reporting rollup tables (SQL)
			area := areas[(i*7)%len(areas)]
			agg := aggs[(i*5)%len(aggs)]
			grain := grains[(i*3)%len(grains)]
			dim := dims[(i*11)%len(dims)]
			src := sources[(i*13)%len(sources)]
			baseName := fmt.Sprintf("rpt_%s_%s_by_%s_%s", area, agg, dim, grain)
			name := baseName
			for k := 2; ; k++ {
				if _, err := sd.st.GetAssetRaw(sd.ctx, "reporting", name); err != nil {
					break
				}
				name = fmt.Sprintf("%s_%d", baseName, k)
			}
			desc := fmt.Sprintf("Reporting rollup of %s by %s at %s grain, built from %s.", agg, dim, grain, src.asset)
			sql := fmt.Sprintf(`CREATE TABLE reporting.%s AS
SELECT DATE_TRUNC('%s', %s) AS period,
       %s AS dimension_value,
       SUM(%s) AS %s,
       COUNT(*) AS row_count
FROM %s
GROUP BY 1, 2`, name, grain, src.dateCol, dim, src.metric, agg, src.asset)
			if _, err := sd.sqlModel("reporting", name, catalog.TypeTable, owner, desc, []string{"reporting", area, grain}, sql); err != nil {
				// Fall back to a non-SQL asset if a generated name collides or SQL is invalid.
				if _, err2 := sd.plain("reporting", name+"_v2", catalog.TypeTable, owner, desc, []string{"reporting", area}, "table", "", nil); err2 != nil {
					return err2
				}
			}
		case 2, 4: // dashboard
			area := areas[(c*5+c/16)%len(areas)]
			topic := []string{"overview", "trends", "scorecard", "drilldown", "alerts", "benchmarks"}[(c*7+int(i%8))%6]
			name := fmt.Sprintf("dash_%s_%s", area, topic)
			if _, err := sd.st.GetAssetRaw(sd.ctx, "dashboards", name); err == nil {
				continue
			}
			desc := fmt.Sprintf("Generated %s %s dashboard for the %s team.", area, topic, owner)
			if _, err := sd.plain("dashboards", name, catalog.TypeDashboard, owner, desc, []string{"dashboard", area}, "dashboard", "", nil); err != nil {
				return err
			}
		case 3: // file export
			area := areas[(c*5+c/8)%len(areas)]
			cadence := []string{"hourly", "daily", "weekly", "monthly"}[(c*7+int(i%8))%4]
			name := fmt.Sprintf("export_%s_%s", area, cadence)
			if _, err := sd.st.GetAssetRaw(sd.ctx, "files", name); err == nil {
				continue
			}
			desc := fmt.Sprintf("%s %s export written to object storage for downstream consumers.", capitalized(cadence), area)
			if _, err := sd.plain("files", name, catalog.TypeFile, owner, desc, []string{"file", area, cadence}, "parquet", fmt.Sprintf("s3://lumen-lake/exports/%s/%s/dt={{ds}}/part-000.parquet", area, cadence), nil); err != nil {
				return err
			}
		default: // dataset / model / agent / skill mix
			group := i % 8
			area := areas[(c*5+(c/8)*3+group)%len(areas)]
			switch group {
			case 5: // dataset
				name := fmt.Sprintf("ds_%s_%s", area, []string{"sample", "full", "features", "labels"}[(c*3)%4])
				if _, err := sd.st.GetAssetRaw(sd.ctx, "datasets", name); err == nil {
					continue
				}
				desc := fmt.Sprintf("Published %s dataset for %s analytics and experimentation.", area, owner)
				if _, err := sd.plain("datasets", name, catalog.TypeDataset, owner, desc, []string{"dataset", area}, "parquet", fmt.Sprintf("s3://lumen-share/%s/%s/2026-12/", area, name), nil); err != nil {
					return err
				}
			case 6: // ml model
				algo := []string{"xgboost", "lightgbm", "ridge", "random_forest", "prophet"}[(c*7+int(i%8))%5]
				name := fmt.Sprintf("model_%s_%s", area, algo)
				if _, err := sd.st.GetAssetRaw(sd.ctx, "ml", name); err == nil {
					continue
				}
				desc := fmt.Sprintf("Experimental %s model for %s, tracked for promotion review.", algo, area)
				if _, err := sd.plain("ml", name, catalog.TypeModel, owner, desc, []string{"model", area, algo}, algo, fmt.Sprintf("framework: %s\nowner: %s\ntracking: mlflow", algo, owner), nil); err != nil {
					return err
				}
			case 7: // skill or copilot agent
				k := c / 8
				if k%2 == 0 {
					name := fmt.Sprintf("skill_%s_%s", area, []string{"assistant", "analyst", "reviewer", "explainer"}[(k/2)%4])
					if _, err := sd.st.GetAssetRaw(sd.ctx, "agents", name); err == nil {
						continue
					}
					desc := fmt.Sprintf("Skill that answers %s questions using certified catalog assets.", area)
					if _, err := sd.plain("agents", name, catalog.TypeSkill, owner, desc, []string{"skill", area}, "skill-v1", fmt.Sprintf("inputs: [question]\ndomain: %s\nuses: search_catalog, get_lineage", area), nil); err != nil {
						return err
					}
				} else {
					name := fmt.Sprintf("agent_%s_%s", area, []string{"copilot", "advisor", "coach", "helper"}[(k/2)%4])
					if _, err := sd.st.GetAssetRaw(sd.ctx, "agents", name); err == nil {
						continue
					}
					desc := fmt.Sprintf("Copilot agent for the %s domain. Answers with numbers and links to source assets.", area)
					if _, err := sd.plain("agents", name, catalog.TypeAgent, owner, desc, []string{"agent", area}, "agent-v1", fmt.Sprintf("tools: [search_catalog, query_metric, get_lineage]\ndomain: %s\nmodel: recommended", area), nil); err != nil {
						return err
					}
				}
			default: // evaluation run
				name := fmt.Sprintf("eval_%s_%02d", area, c%90)
				if _, err := sd.st.GetAssetRaw(sd.ctx, "ml", name); err == nil {
					continue
				}
				desc := fmt.Sprintf("Offline evaluation run for the %s model family.", area)
				if _, err := sd.plain("ml", name, catalog.TypeModel, owner, desc, []string{"evaluation", area}, "json", fmt.Sprintf("{\"area\":\"%s\",\"metrics\":{\"auc\":0.8%d}}", area, c%10), nil); err != nil {
					return err
				}
			}
		}
		if i > 5000 {
			return fmt.Errorf("could not reach target asset count %d (stopped at %d)", target, sd.assets)
		}
	}
	return nil
}

func capitalized(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
