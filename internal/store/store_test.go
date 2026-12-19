package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/auzzybuilds/catalogd/internal/catalog"
)

const testAdminToken = "test-admin-token-0123456789"

func testStore(t *testing.T) (*Store, Actor, *Access) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if _, created, err := st.BootstrapAdmin(ctx, testAdminToken); err != nil || !created {
		t.Fatalf("bootstrap admin: created=%v err=%v", created, err)
	}
	actor, err := st.Authenticate(ctx, testAdminToken)
	if err != nil {
		t.Fatalf("authenticate admin: %v", err)
	}
	access, err := st.AccessFor(ctx, *actor)
	if err != nil {
		t.Fatalf("access for admin: %v", err)
	}
	return st, *actor, access
}

func mustCreateAsset(t *testing.T, st *Store, actor Actor, access *Access, in catalog.AssetInput) *catalog.Asset {
	t.Helper()
	if in.Name == "" {
		t.Fatal("mustCreateAsset: name required")
	}
	a, err := st.CreateAsset(context.Background(), actor, access, in)
	if err != nil {
		t.Fatalf("create asset %s: %v", in.Name, err)
	}
	return a
}

// userActor creates a user and a token for it, then returns the authenticated actor and access.
func userActor(t *testing.T, st *Store, admin Actor, username, role string) (Actor, *Access, string) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.CreateUser(ctx, admin, username, role); err != nil {
		t.Fatalf("create user %s: %v", username, err)
	}
	tok, err := st.CreateToken(ctx, admin, username, "test-token")
	if err != nil {
		t.Fatalf("create token for %s: %v", username, err)
	}
	if !strings.HasPrefix(tok.Secret, "cd_") {
		t.Fatalf("token secret %q does not start with cd_", tok.Secret)
	}
	actor, err := st.Authenticate(ctx, tok.Secret)
	if err != nil {
		t.Fatalf("authenticate %s: %v", username, err)
	}
	access, err := st.AccessFor(ctx, *actor)
	if err != nil {
		t.Fatalf("access for %s: %v", username, err)
	}
	return *actor, access, tok.Secret
}

func cols(names ...string) []catalog.Column {
	out := make([]catalog.Column, len(names))
	for i, n := range names {
		out[i] = catalog.Column{Name: n, Type: "text", Nullable: true}
	}
	return out
}

func TestBootstrapAdminFixedToken(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, _, err := st.BootstrapAdmin(ctx, "short"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short fixed token: want ErrInvalid, got %v", err)
	}
	tok, created, err := st.BootstrapAdmin(ctx, testAdminToken)
	if err != nil || !created {
		t.Fatalf("first bootstrap: created=%v err=%v", created, err)
	}
	if tok != testAdminToken {
		t.Fatalf("returned token = %q, want fixed token", tok)
	}
	// A second call must not create another admin or change the token.
	if _, created, err := st.BootstrapAdmin(ctx, "another-admin-token-123456"); err != nil || created {
		t.Fatalf("second bootstrap: created=%v err=%v", created, err)
	}
	actor, err := st.Authenticate(ctx, testAdminToken)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if actor.Username != "admin" || actor.Role != catalog.RoleAdmin || actor.Type != "user" {
		t.Fatalf("unexpected actor: %+v", actor)
	}
}

func TestBootstrapAdminFixedTokenOnExistingDatabase(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	first, created, err := st.BootstrapAdmin(ctx, "")
	if err != nil || !created {
		t.Fatalf("first bootstrap: created=%v err=%v", created, err)
	}
	const fixed = "fixed-admin-token-0123456789"
	if _, created, err := st.BootstrapAdmin(ctx, fixed); err != nil || created {
		t.Fatalf("fixed token on existing database: created=%v err=%v", created, err)
	}
	actor, err := st.Authenticate(ctx, fixed)
	if err != nil {
		t.Fatalf("authenticate fixed token: %v", err)
	}
	if actor.Username != "admin" || actor.Role != catalog.RoleAdmin {
		t.Fatalf("unexpected actor: %+v", actor)
	}
	if _, err := st.Authenticate(ctx, first); err != nil {
		t.Fatalf("first token must keep working: %v", err)
	}
	// Repeated calls are idempotent and do not duplicate the token row.
	for i := 0; i < 2; i++ {
		if _, created, err := st.BootstrapAdmin(ctx, fixed); err != nil || created {
			t.Fatalf("repeat bootstrap: created=%v err=%v", created, err)
		}
	}
	admin := Actor{Username: "admin", Role: catalog.RoleAdmin, Type: "user"}
	tokens, err := st.ListTokens(ctx, admin, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 2 {
		t.Fatalf("want 2 tokens (generated + fixed), got %d", len(tokens))
	}
}

func TestBootstrapAdminFixedTokenReclaimsRevokedOrForeignToken(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, _, err := st.BootstrapAdmin(ctx, ""); err != nil {
		t.Fatal(err)
	}
	admin := Actor{Username: "admin", Role: catalog.RoleAdmin, Type: "user"}
	if _, err := st.CreateUser(ctx, admin, "viewer", catalog.RoleViewer); err != nil {
		t.Fatal(err)
	}
	const fixed = "reclaimed-admin-token-0123456789"
	if _, err := st.CreateTokenWithSecret(ctx, admin, "viewer", "foreign", fixed); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.BootstrapAdmin(ctx, fixed); err != nil {
		t.Fatal(err)
	}
	actor, err := st.Authenticate(ctx, fixed)
	if err != nil {
		t.Fatalf("authenticate fixed token: %v", err)
	}
	if actor.Username != "admin" || actor.Role != catalog.RoleAdmin {
		t.Fatalf("fixed token must belong to admin after bootstrap, got %+v", actor)
	}
}

func TestBootstrapAdminGeneratedToken(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tok, created, err := st.BootstrapAdmin(ctx, "")
	if err != nil || !created {
		t.Fatalf("bootstrap: created=%v err=%v", created, err)
	}
	if !strings.HasPrefix(tok, "cd_") || len(tok) < 20 {
		t.Fatalf("generated token looks wrong: %q", tok)
	}
	if _, err := st.Authenticate(ctx, tok); err != nil {
		t.Fatalf("authenticate generated token: %v", err)
	}
}

func TestAuthenticateRejectsBadTokens(t *testing.T) {
	st, _, _ := testStore(t)
	ctx := context.Background()
	for _, tok := range []string{"", "   ", "wrong", "cd_000000_nope", testAdminToken + "x"} {
		if _, err := st.Authenticate(ctx, tok); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("token %q: want ErrUnauthorized, got %v", tok, err)
		}
	}
}

func TestTokenLifecycle(t *testing.T) {
	st, admin, _ := testStore(t)
	ctx := context.Background()
	actor, _, secret := userActor(t, st, admin, "maya", catalog.RoleEditor)
	if actor.Role != catalog.RoleEditor || actor.Username != "maya" {
		t.Fatalf("unexpected actor: %+v", actor)
	}
	tokens, err := st.ListTokens(ctx, actor, "maya")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].Secret != "" || tokens[0].RevokedAt != nil {
		t.Fatalf("unexpected token list: %+v", tokens)
	}
	// An actor cannot revoke the token that is authenticating the current request.
	if err := st.RevokeToken(ctx, actor, tokens[0].ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self revoke of active token: want ErrInvalid, got %v", err)
	}
	if err := st.RevokeToken(ctx, admin, tokens[0].ID); err != nil {
		t.Fatalf("admin revoke: %v", err)
	}
	if _, err := st.Authenticate(ctx, secret); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked token: want ErrUnauthorized, got %v", err)
	}
	// A non-admin cannot mint tokens for other users.
	if _, err := st.CreateToken(ctx, actor, "admin", "escalate"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-admin token for admin: want ErrForbidden, got %v", err)
	}
	// Admins can mint for another user, and the plaintext secret is returned once.
	tok, err := st.CreateToken(ctx, admin, "maya", "ci")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok.Secret, "cd_") {
		t.Fatalf("secret = %q", tok.Secret)
	}
	if _, err := st.Authenticate(ctx, tok.Secret); err != nil {
		t.Fatalf("authenticate new token: %v", err)
	}
}

func TestUsersCRUD(t *testing.T) {
	st, admin, _ := testStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, admin, "Priya", catalog.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	if u.Username != "priya" {
		t.Fatalf("username = %q, want lowercased", u.Username)
	}
	if _, err := st.CreateUser(ctx, admin, "priya", catalog.RoleViewer); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate user: want ErrConflict, got %v", err)
	}
	if _, err := st.CreateUser(ctx, admin, "sam", "superuser"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid role: want ErrInvalid, got %v", err)
	}
	if _, err := st.CreateUser(ctx, admin, "x", catalog.RoleViewer); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short username: want ErrInvalid, got %v", err)
	}
	if _, err := st.CreateUser(ctx, admin, "Bad Name!", catalog.RoleViewer); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid username: want ErrInvalid, got %v", err)
	}
	updated, err := st.UpdateUserRole(ctx, admin, "priya", catalog.RoleAdmin)
	if err != nil || updated.Role != catalog.RoleAdmin {
		t.Fatalf("update role: %+v err=%v", updated, err)
	}
	got, err := st.GetUser(ctx, "PRIYA")
	if err != nil || got.Username != "priya" {
		t.Fatalf("get user: %+v err=%v", got, err)
	}
	users, err := st.ListUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("list users: %d err=%v", len(users), err)
	}
	if err := st.DeleteUser(ctx, admin, "priya"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetUser(ctx, "priya"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted user: want ErrNotFound, got %v", err)
	}
	if err := st.DeleteUser(ctx, admin, "admin"); err == nil {
		t.Fatalf("deleting yourself should fail")
	}
}

func TestNonAdminCannotManageUsers(t *testing.T) {
	st, admin, _ := testStore(t)
	ctx := context.Background()
	editor, _, _ := userActor(t, st, admin, "maya", catalog.RoleEditor)
	if _, err := st.CreateUser(ctx, editor, "liam", catalog.RoleViewer); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor create user: want ErrForbidden, got %v", err)
	}
	if _, err := st.UpdateUserRole(ctx, editor, "admin", catalog.RoleViewer); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor update user: want ErrForbidden, got %v", err)
	}
	if err := st.DeleteUser(ctx, editor, "admin"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor delete user: want ErrForbidden, got %v", err)
	}
}

func TestAssetCRUDAndVersions(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	a := mustCreateAsset(t, st, admin, access, catalog.AssetInput{
		Namespace: "Analytics", Name: "fct_orders", Type: catalog.TypeTable,
		Description: "Order facts", Tags: []string{"Revenue", "core", "core"},
		Columns: []catalog.Column{{Name: "order_id", Type: "bigint", PrimaryKey: true, Description: "Order id"}, {Name: "net_revenue", Type: "numeric(14,2)"}},
		Message: "initial",
	})
	if a.FullName != "analytics.fct_orders" {
		t.Fatalf("full name = %q", a.FullName)
	}
	if a.Version != 1 || a.Health != catalog.HealthUnknown {
		t.Fatalf("version=%d health=%s", a.Version, a.Health)
	}
	if len(a.Columns) != 2 || !a.Columns[0].PrimaryKey || a.Columns[0].Ordinal != 1 {
		t.Fatalf("columns = %+v", a.Columns)
	}
	if strings.Join(a.Tags, ",") != "core,revenue" {
		t.Fatalf("tags = %v, want normalized sorted unique", a.Tags)
	}
	if a.Owner != "admin" || a.CreatedBy != "admin" || a.Visibility != catalog.VisibilityPublic {
		t.Fatalf("defaults wrong: %+v", a)
	}
	// Second create with the same name is a conflict.
	if _, err := st.CreateAsset(ctx, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "fct_orders"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate asset: want ErrConflict, got %v", err)
	}
	// Update description and columns.
	desc := "Order facts, net of refunds"
	colsPatch := cols("order_id", "net_revenue", "order_date")
	patch := catalog.AssetPatch{Description: &desc, Columns: &colsPatch, Message: "add order_date"}
	up, err := st.UpdateAsset(ctx, admin, access, "analytics", "fct_orders", patch)
	if err != nil {
		t.Fatal(err)
	}
	if up.Version != 2 || up.Description != desc || len(up.Columns) != 3 {
		t.Fatalf("updated asset wrong: %+v", up)
	}
	if up.UpdatedBy != "admin" {
		t.Fatalf("updatedBy = %q", up.UpdatedBy)
	}
	versions, err := st.ListVersions(ctx, admin, access, "analytics", "fct_orders")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[0].Version != 2 || versions[1].Version != 1 {
		t.Fatalf("versions = %+v", versions)
	}
	if versions[0].Message != "add order_date" || versions[1].Message != "initial" {
		t.Fatalf("version messages = %q / %q", versions[0].Message, versions[1].Message)
	}
	v1, err := st.GetVersion(ctx, admin, access, "analytics", "fct_orders", 1)
	if err != nil || v1.Version != 1 {
		t.Fatalf("get version 1: %+v err=%v", v1, err)
	}
	if !strings.Contains(string(v1.Snapshot), `"order_id"`) {
		t.Fatalf("snapshot missing columns: %s", v1.Snapshot)
	}
	if _, err := st.GetVersion(ctx, admin, access, "analytics", "fct_orders", 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version: want ErrNotFound, got %v", err)
	}
	// Full name lookup is case-insensitive on namespace and name.
	if got, err := st.GetAsset(ctx, admin, access, "ANALYTICS", "FCT_ORDERS"); err != nil || got.ID != a.ID {
		t.Fatalf("case-insensitive get: %+v err=%v", got, err)
	}
	if err := st.DeleteAsset(ctx, admin, access, "analytics", "fct_orders"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAsset(ctx, admin, access, "analytics", "fct_orders"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted asset: want ErrNotFound, got %v", err)
	}
	var left int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM asset_versions WHERE asset_id = ?`, a.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("versions after delete = %d err=%v", left, err)
	}
}

func TestAssetValidation(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	cases := []struct {
		name string
		in   catalog.AssetInput
	}{
		{"bad namespace", catalog.AssetInput{Namespace: "Analytics-2026", Name: "x"}},
		{"bad name", catalog.AssetInput{Namespace: "analytics", Name: "1bad"}},
		{"bad type", catalog.AssetInput{Namespace: "analytics", Name: "x", Type: "spreadsheet"}},
		{"bad visibility", catalog.AssetInput{Namespace: "analytics", Name: "x", Visibility: "secret"}},
		{"bad tag", catalog.AssetInput{Namespace: "analytics", Name: "x", Tags: []string{"Not A Tag!"}}},
		{"duplicate columns", catalog.AssetInput{Namespace: "analytics", Name: "x", Columns: cols("id", "ID")}},
		{"empty column name", catalog.AssetInput{Namespace: "analytics", Name: "x", Columns: []catalog.Column{{Type: "int"}}}},
	}
	for _, tc := range cases {
		if _, err := st.CreateAsset(ctx, admin, access, tc.in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", tc.name, err)
		}
	}
	// Empty namespace defaults to "default"; empty type defaults to "table".
	a := mustCreateAsset(t, st, admin, access, catalog.AssetInput{Name: "loose_asset"})
	if a.Namespace != "default" || a.Type != catalog.TypeTable || a.Visibility != catalog.VisibilityPublic {
		t.Fatalf("defaults not applied: %+v", a)
	}
}

func TestListAssetsFiltersSortAndPaging(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "fct_orders", Type: catalog.TypeTable, Owner: "maya", Tags: []string{"finance", "core"}})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "dim_customers", Type: catalog.TypeTable, Owner: "maya", Tags: []string{"core"}})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "ml", Name: "model_churn", Type: catalog.TypeModel, Owner: "liam", Tags: []string{"churn"}})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "dashboards", Name: "exec_revenue", Type: catalog.TypeDashboard, Owner: "priya", Tags: []string{"finance"}})

	check := func(name string, f AssetFilter, want int, first string) {
		t.Helper()
		items, total, err := st.ListAssets(ctx, access, f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if total != want || len(items) != want {
			t.Fatalf("%s: got %d items (total %d), want %d", name, len(items), total, want)
		}
		if want > 0 && first != "" && items[0].Name != first {
			t.Fatalf("%s: first = %q, want %q", name, items[0].Name, first)
		}
	}
	check("all sorted by name", AssetFilter{Sort: "name"}, 4, "dim_customers")
	check("namespace", AssetFilter{Namespace: "analytics"}, 2, "")
	check("type", AssetFilter{Type: "model"}, 1, "model_churn")
	check("owner", AssetFilter{Owner: "priya"}, 1, "exec_revenue")
	check("tag", AssetFilter{Tag: "finance"}, 2, "")
	check("no health", AssetFilter{Health: "failing"}, 0, "")

	items, total, err := st.ListAssets(ctx, access, AssetFilter{Sort: "name", Limit: 2, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Name sort orders by full name (namespace.name), so page 2 starts at analytics.fct_orders.
	if total != 4 || len(items) != 2 || items[0].Name != "fct_orders" || items[1].Name != "exec_revenue" {
		t.Fatalf("paging wrong: total=%d items=%v", total, items)
	}
	if _, _, err := st.ListAssets(ctx, access, AssetFilter{Type: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid type filter: want ErrInvalid, got %v", err)
	}
}

func TestRBACRestrictedAssetsAndGrants(t *testing.T) {
	st, admin, adminAccess := testStore(t)
	ctx := context.Background()
	dana, danaAccess, _ := userActor(t, st, admin, "dana", catalog.RoleViewer)
	liam, liamAccess, _ := userActor(t, st, admin, "liam", catalog.RoleEditor)

	secret := mustCreateAsset(t, st, admin, adminAccess, catalog.AssetInput{
		Namespace: "finance", Name: "board_pack_revenue", Type: catalog.TypeDashboard,
		Owner: "priya", Visibility: catalog.VisibilityRestricted,
	})
	mustCreateAsset(t, st, admin, adminAccess, catalog.AssetInput{Namespace: "finance", Name: "open_report", Type: catalog.TypeDashboard, Owner: "priya"})

	// Without grants: no read for viewer or editor, list hides the asset, stats do not count it.
	for _, u := range []struct {
		who    Actor
		access *Access
	}{{dana, danaAccess}, {liam, liamAccess}} {
		if _, err := st.GetAsset(ctx, u.who, u.access, "finance", "board_pack_revenue"); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%s read restricted: want ErrForbidden, got %v", u.who.Username, err)
		}
		items, total, err := st.ListAssets(ctx, u.access, AssetFilter{Namespace: "finance"})
		if err != nil || total != 1 || len(items) != 1 || items[0].Name != "open_report" {
			t.Fatalf("%s list: total=%d items=%v err=%v", u.who.Username, total, items, err)
		}
	}
	// Public assets are readable and writable by editors, not by viewers.
	if _, err := st.GetAsset(ctx, dana, danaAccess, "finance", "open_report"); err != nil {
		t.Fatalf("viewer read public: %v", err)
	}
	if _, err := st.UpdateAsset(ctx, dana, danaAccess, "finance", "open_report", catalog.AssetPatch{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer update public: want ErrForbidden, got %v", err)
	}
	if _, err := st.UpdateAsset(ctx, liam, liamAccess, "finance", "open_report", catalog.AssetPatch{}); err != nil {
		t.Fatalf("editor update public: %v", err)
	}
	if _, err := st.UpdateAsset(ctx, liam, liamAccess, "finance", "board_pack_revenue", catalog.AssetPatch{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor update restricted: want ErrForbidden, got %v", err)
	}

	// Non-admins cannot create grants.
	in := catalog.GrantInput{SubjectType: "user", Subject: "dana", ScopeType: "asset", Scope: "finance.board_pack_revenue", Permission: "read"}
	if _, err := st.CreateGrant(ctx, liam, in); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor create grant: want ErrForbidden, got %v", err)
	}
	if _, err := st.CreateGrant(ctx, admin, catalog.GrantInput{SubjectType: "user", Subject: "dana", ScopeType: "asset", Scope: "finance.board_pack_revenue", Permission: "owner"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid permission: want ErrInvalid, got %v", err)
	}
	g, err := st.CreateGrant(ctx, admin, in)
	if err != nil {
		t.Fatal(err)
	}
	if g.Scope != "finance.board_pack_revenue" || g.Subject != "dana" || g.Permission != "read" {
		t.Fatalf("grant = %+v", g)
	}
	// Refresh access; the viewer can now read but still cannot edit.
	danaAccess, _ = st.AccessFor(ctx, dana)
	got, err := st.GetAsset(ctx, dana, danaAccess, "finance", "board_pack_revenue")
	if err != nil || got.ID != secret.ID {
		t.Fatalf("granted read: %+v err=%v", got, err)
	}
	if _, err := st.UpdateAsset(ctx, dana, danaAccess, "finance", "board_pack_revenue", catalog.AssetPatch{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("read grant must not allow writes: %v", err)
	}
	// The editor still cannot see it.
	if _, err := st.GetAsset(ctx, liam, liamAccess, "finance", "board_pack_revenue"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor without grant: want ErrForbidden, got %v", err)
	}
	// A role grant for editors on the namespace gives read access.
	if _, err := st.CreateGrant(ctx, admin, catalog.GrantInput{SubjectType: "role", Subject: "editor", ScopeType: "namespace", Scope: "finance", Permission: "read"}); err != nil {
		t.Fatal(err)
	}
	liamAccess, _ = st.AccessFor(ctx, liam)
	if _, err := st.GetAsset(ctx, liam, liamAccess, "finance", "board_pack_revenue"); err != nil {
		t.Fatalf("role grant read: %v", err)
	}
	// Write grant lets the viewer edit.
	if _, err := st.CreateGrant(ctx, admin, catalog.GrantInput{SubjectType: "user", Subject: "dana", ScopeType: "asset", Scope: "finance.board_pack_revenue", Permission: "write"}); err != nil {
		t.Fatal(err)
	}
	danaAccess, _ = st.AccessFor(ctx, dana)
	if _, err := st.UpdateAsset(ctx, dana, danaAccess, "finance", "board_pack_revenue", catalog.AssetPatch{Message: "via write grant"}); err != nil {
		t.Fatalf("write grant update: %v", err)
	}
	grants, err := st.ListGrants(ctx, admin, adminAccess)
	if err != nil || len(grants) != 3 {
		t.Fatalf("list grants: %d err=%v", len(grants), err)
	}
	if err := st.DeleteGrant(ctx, admin, g.ID); err != nil {
		t.Fatal(err)
	}
	danaAccess, _ = st.AccessFor(ctx, dana)
	if _, err := st.GetAsset(ctx, dana, danaAccess, "finance", "board_pack_revenue"); err != nil {
		// Still writable through the second grant, which implies read.
		t.Fatalf("write grant should keep read access: %v", err)
	}
}

func TestRBACRestrictedNamespace(t *testing.T) {
	st, admin, adminAccess := testStore(t)
	ctx := context.Background()
	viewer, viewerAccess, _ := userActor(t, st, admin, "sam", catalog.RoleViewer)
	ns, err := st.CreateNamespace(ctx, admin, adminAccess, NamespaceInput{Name: "exec", Description: "Executive metrics", Visibility: catalog.VisibilityRestricted, Owner: "priya"})
	if err != nil {
		t.Fatal(err)
	}
	if ns.Visibility != catalog.VisibilityRestricted {
		t.Fatalf("namespace visibility = %q", ns.Visibility)
	}
	a := mustCreateAsset(t, st, admin, adminAccess, catalog.AssetInput{Namespace: "exec", Name: "comp_bands", Type: catalog.TypeTable, Owner: "priya"})
	if a.Visibility != catalog.VisibilityRestricted {
		t.Fatalf("asset in restricted namespace should inherit restricted visibility, got %q", a.Visibility)
	}
	if _, err := st.GetAsset(ctx, viewer, viewerAccess, "exec", "comp_bands"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer read restricted namespace asset: want ErrForbidden, got %v", err)
	}
	if _, err := st.CreateAsset(ctx, viewer, viewerAccess, catalog.AssetInput{Namespace: "exec", Name: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer create in restricted namespace: want ErrForbidden, got %v", err)
	}
	if _, err := st.CreateGrant(ctx, admin, catalog.GrantInput{SubjectType: "user", Subject: "sam", ScopeType: "namespace", Scope: "exec", Permission: "read"}); err != nil {
		t.Fatal(err)
	}
	viewerAccess, _ = st.AccessFor(ctx, viewer)
	if _, err := st.GetAsset(ctx, viewer, viewerAccess, "exec", "comp_bands"); err != nil {
		t.Fatalf("granted namespace read: %v", err)
	}
	// Namespaces the viewer cannot read are hidden from ListNamespaces.
	names, err := st.ListNamespaces(ctx, viewerAccess)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range names {
		if n.Name == "exec" {
			found = true
			if n.AssetCount != 1 {
				t.Fatalf("asset count = %d", n.AssetCount)
			}
		}
	}
	if !found {
		t.Fatal("granted namespace should be listed")
	}
}

func TestSQLLineageApplyAndGraph(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "raw", Name: "orders", Columns: cols("order_id", "customer_id", "order_status", "total_amount", "ordered_at")})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "raw", Name: "customers", Columns: cols("customer_id", "country_code", "segment")})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "fct_orders", Columns: cols("order_id", "customer_id", "country_code", "net_revenue"), Description: "Order facts"})

	sql := `CREATE TABLE analytics.fct_orders AS
SELECT o.order_id,
       o.customer_id,
       c.country_code,
       o.total_amount * 0.9 AS net_revenue
FROM raw.orders o
JOIN raw.customers c ON c.customer_id = o.customer_id
WHERE o.order_status = 'paid'`
	res, err := st.ApplySQLLineage(ctx, admin, access, sql, "")
	if err != nil {
		t.Fatalf("apply lineage: %v", err)
	}
	if res.Preview {
		t.Fatal("CTAS must not be a preview")
	}
	if len(res.Targets) != 1 || res.Targets[0] != "analytics.fct_orders" {
		t.Fatalf("targets = %v", res.Targets)
	}
	if len(res.Sources) != 2 {
		t.Fatalf("sources = %v", res.Sources)
	}
	if res.EdgesAdded == 0 || len(res.Statements) != 1 {
		t.Fatalf("result = %+v", res)
	}
	gr, err := st.GetLineage(ctx, admin, access, "analytics", "fct_orders", "both", 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if gr.Root != "analytics.fct_orders" || len(gr.Upstream) != 2 || len(gr.Downstream) != 0 {
		t.Fatalf("graph root=%s upstream=%v downstream=%v", gr.Root, gr.Upstream, gr.Downstream)
	}
	var tableEdges, colEdges, refEdges int
	transforms := map[string]string{}
	for _, e := range gr.Edges {
		switch e.Kind {
		case catalog.EdgeTable:
			tableEdges++
		case catalog.EdgeColumn:
			colEdges++
			transforms[e.Source+"."+e.SourceColumn+" -> "+e.TargetColumn] = e.Transform
		case catalog.EdgeReference:
			refEdges++
		}
	}
	if tableEdges != 2 || colEdges != 4 || refEdges != 0 {
		t.Fatalf("edges: table=%d column=%d reference=%d", tableEdges, colEdges, refEdges)
	}
	if tr, ok := transforms["raw.orders.total_amount -> net_revenue"]; !ok || tr == "" {
		t.Fatalf("expected computed column mapping with transform, got %v", transforms)
	}
	if _, ok := transforms["raw.customers.country_code -> country_code"]; !ok {
		t.Fatalf("expected joined column mapping, got %v", transforms)
	}
	// Upstream traversal from raw.orders reaches analytics.fct_orders.
	down, err := st.GetLineage(ctx, admin, access, "raw", "orders", "downstream", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(down.Downstream) != 1 || down.Downstream[0] != "analytics.fct_orders" {
		t.Fatalf("downstream = %v", down.Downstream)
	}
	for _, e := range down.Edges {
		if e.Kind == catalog.EdgeColumn {
			t.Fatalf("columns=false must not return column edges: %+v", e)
		}
	}
	// Depth 1 on the same graph works and invalid inputs fail.
	if _, err := st.GetLineage(ctx, admin, access, "analytics", "fct_orders", "sideways", 1, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid direction: want ErrInvalid, got %v", err)
	}
	if _, err := st.GetLineage(ctx, admin, access, "analytics", "fct_orders", "both", 99, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid depth: want ErrInvalid, got %v", err)
	}
	// Re-applying replaces the previous edges for the target instead of duplicating them.
	sql2 := `CREATE TABLE analytics.fct_orders AS SELECT order_id, operation_amount AS net_revenue FROM raw.orders`
	// operation_amount does not exist on raw.orders; use total_amount for a valid mapping.
	sql2 = `CREATE TABLE analytics.fct_orders AS SELECT order_id, total_amount AS net_revenue FROM raw.orders`
	if _, err := st.ApplySQLLineage(ctx, admin, access, sql2, ""); err != nil {
		t.Fatal(err)
	}
	gr2, err := st.GetLineage(ctx, admin, access, "analytics", "fct_orders", "upstream", 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(gr2.Upstream) != 1 || gr2.Upstream[0] != "raw.orders" {
		t.Fatalf("after re-apply upstream = %v", gr2.Upstream)
	}
}

func TestLineageAutoRegistersAndPreview(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "raw", Name: "events", Columns: cols("event_id", "user_id", "event_type", "occurred_at")})

	// Bare SELECT without a target is a preview: nothing is stored.
	pre, err := st.ApplySQLLineage(ctx, admin, access, `SELECT user_id, COUNT(*) AS events FROM raw.events GROUP BY user_id`, "")
	if err != nil {
		t.Fatal(err)
	}
	if !pre.Preview || len(pre.Mappings) == 0 {
		t.Fatalf("preview = %+v", pre)
	}
	if _, err := st.GetAssetRaw(ctx, "analytics", "never_created"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("preview must not create assets: %v", err)
	}
	// Bare SELECT with a target is stored and target/sources are auto-registered.
	res, err := st.ApplySQLLineage(ctx, admin, access, `SELECT event_type AS type, COUNT(*) AS event_count FROM warehouse.events GROUP BY event_type`, "analytics.event_counts")
	if err != nil {
		t.Fatal(err)
	}
	if res.Preview {
		t.Fatal("targeted SELECT must not be a preview")
	}
	created := strings.Join(res.AssetsCreated, ",")
	if !strings.Contains(created, "analytics.event_counts") || !strings.Contains(created, "warehouse.events") {
		t.Fatalf("assets created = %v", res.AssetsCreated)
	}
	tgt, err := st.GetAssetRaw(ctx, "analytics", "event_counts")
	if err != nil {
		t.Fatal(err)
	}
	if tgt.Type != catalog.TypeTable || len(tgt.Columns) != 2 || tgt.Columns[0].Name != "type" {
		t.Fatalf("auto-registered target = %+v columns=%+v", tgt, tgt.Columns)
	}
	if !strings.Contains(strings.Join(tgt.Tags, ","), "auto-lineage") {
		t.Fatalf("target tags = %v", tgt.Tags)
	}
	// A multi-statement script builds a chain.
	script := `CREATE TABLE analytics.event_counts_v2 AS SELECT type, event_count FROM analytics.event_counts;
INSERT INTO analytics.event_totals SELECT type, event_count FROM analytics.event_counts_v2;`
	res2, err := st.ApplySQLLineage(ctx, admin, access, script, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Statements) != 2 || len(res2.Targets) != 2 {
		t.Fatalf("multi-statement result = %+v", res2)
	}
	g, err := st.GetLineage(ctx, admin, access, "analytics", "event_counts", "downstream", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Downstream) < 2 {
		t.Fatalf("downstream chain = %v", g.Downstream)
	}
	// Parse errors and empty SQL are invalid input.
	if _, err := st.ApplySQLLineage(ctx, admin, access, "   ", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty sql: want ErrInvalid, got %v", err)
	}
	if _, err := st.ApplySQLLineage(ctx, admin, access, "DROP TABLE everything", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-lineage sql: want ErrInvalid, got %v", err)
	}
	if _, err := st.ApplySQLLineage(ctx, admin, access, "SELECT 1 FROM", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("broken sql: want ErrInvalid, got %v", err)
	}
}

func TestLineageStarExpansion(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "raw", Name: "customers", Columns: cols("customer_id", "email", "country_code")})
	res, err := st.ApplySQLLineage(ctx, admin, access, `CREATE TABLE analytics.customers_copy AS SELECT * FROM raw.customers`, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Statements[0].ColumnEdges != 3 {
		t.Fatalf("star expansion edges = %d, want 3", res.Statements[0].ColumnEdges)
	}
	g, err := st.GetLineage(ctx, admin, access, "analytics", "customers_copy", "upstream", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	var mapped []string
	for _, e := range g.Edges {
		if e.Kind == catalog.EdgeColumn {
			mapped = append(mapped, e.SourceColumn)
		}
	}
	if len(mapped) != 3 {
		t.Fatalf("column edges = %v", mapped)
	}
}

func TestLineagePermissionsAndReferenceEdges(t *testing.T) {
	st, admin, adminAccess := testStore(t)
	ctx := context.Background()
	viewer, viewerAccess, _ := userActor(t, st, admin, "sam", catalog.RoleViewer)
	mustCreateAsset(t, st, admin, adminAccess, catalog.AssetInput{Namespace: "raw", Name: "orders", Columns: cols("order_id", "customer_id")})
	mustCreateAsset(t, st, admin, adminAccess, catalog.AssetInput{Namespace: "raw", Name: "customers", Columns: []catalog.Column{{Name: "customer_id", Type: "bigint", PrimaryKey: true}, {Name: "email", Type: "text", Nullable: true}}})
	_ = viewer

	// A viewer cannot create the target through lineage.
	if _, err := st.ApplySQLLineage(ctx, viewer, viewerAccess, `CREATE TABLE analytics.orders_v AS SELECT order_id, customer_id FROM raw.orders`, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer lineage: want ErrForbidden, got %v", err)
	}
	// After a write grant on a restricted target, the viewer can update its lineage.
	mustCreateAsset(t, st, admin, adminAccess, catalog.AssetInput{Namespace: "analytics", Name: "orders_v", Visibility: catalog.VisibilityRestricted, Owner: "priya"})
	if _, err := st.ApplySQLLineage(ctx, viewer, viewerAccess, `CREATE TABLE analytics.orders_v AS SELECT order_id FROM raw.orders`, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer restricted target: want ErrForbidden, got %v", err)
	}
	if _, err := st.CreateGrant(ctx, admin, catalog.GrantInput{SubjectType: "user", Subject: "sam", ScopeType: "asset", Scope: "analytics.orders_v", Permission: "write"}); err != nil {
		t.Fatal(err)
	}
	viewerAccess, _ = st.AccessFor(ctx, viewer)
	if _, err := st.ApplySQLLineage(ctx, viewer, viewerAccess, `CREATE TABLE analytics.orders_v AS SELECT order_id FROM raw.orders`, ""); err != nil {
		t.Fatalf("viewer with write grant: %v", err)
	}

	// Reference edges model foreign keys.
	n, err := st.ReplaceReferenceEdges(ctx, admin, "raw", "orders", []RefEdge{{SrcNamespace: "raw", SrcName: "customers", SrcColumn: "customer_id", DstColumn: "customer_id"}})
	if err != nil || n != 1 {
		t.Fatalf("reference edges added = %d err=%v", n, err)
	}
	g, err := st.GetLineage(ctx, admin, adminAccess, "raw", "orders", "upstream", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	foundRef := false
	for _, e := range g.Edges {
		if e.Kind == catalog.EdgeReference && e.Source == "raw.customers" && e.SourceColumn == "customer_id" && e.TargetColumn == "customer_id" {
			foundRef = true
		}
	}
	if !foundRef {
		t.Fatalf("reference edge missing: %+v", g.Edges)
	}
	// Unknown sources and empty columns are skipped; replacing is idempotent.
	n2, err := st.ReplaceReferenceEdges(ctx, admin, "raw", "orders", []RefEdge{
		{SrcNamespace: "raw", SrcName: "missing_table", SrcColumn: "id", DstColumn: "id"},
		{SrcNamespace: "raw", SrcName: "customers", SrcColumn: "", DstColumn: "customer_id"},
		{SrcNamespace: "raw", SrcName: "customers", SrcColumn: "customer_id", DstColumn: "customer_id"},
	})
	if err != nil || n2 != 1 {
		t.Fatalf("second replace added = %d err=%v", n2, err)
	}
	if _, err := st.ReplaceReferenceEdges(ctx, admin, "raw", "nope", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing target: want ErrNotFound, got %v", err)
	}
}

func TestLineageGraphTruncationCap(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	// Build a fan-out tree: raw.root -> 30 children -> 8 grandchildren each (271 nodes).
	var sb strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&sb, "CREATE TABLE chain.t_%03d AS SELECT id, val FROM raw.root;\n", i)
		for j := 0; j < 8; j++ {
			fmt.Fprintf(&sb, "CREATE TABLE leaf.l_%03d_%02d AS SELECT id, val FROM chain.t_%03d;\n", i, j, i)
		}
	}
	if _, err := st.ApplySQLLineage(ctx, admin, access, sb.String(), ""); err != nil {
		t.Fatalf("fan-out lineage: %v", err)
	}
	// raw.root is auto-registered as the source of every child.
	g, err := st.GetLineage(ctx, admin, access, "raw", "root", "downstream", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Truncated {
		t.Fatalf("expected truncated graph for a 271 node tree (nodes=%d)", len(g.Nodes))
	}
	if len(g.Nodes) > 200 {
		t.Fatalf("graph returned %d nodes, cap is 200", len(g.Nodes))
	}
	if len(g.Downstream) > 200 {
		t.Fatalf("downstream list has %d entries, cap is 200", len(g.Downstream))
	}
}

func TestSearchRankingFiltersAndFacets(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{
		Namespace: "analytics", Name: "revenue_daily", Type: catalog.TypeTable, Owner: "maya",
		Description: "Daily revenue by region", Tags: []string{"finance", "revenue"},
		Columns: []catalog.Column{{Name: "net_revenue", Type: "numeric", Description: "Net revenue in USD"}, {Name: "order_date", Type: "date"}},
	})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{
		Namespace: "analytics", Name: "fct_orders", Type: catalog.TypeTable, Owner: "maya",
		Description: "Order facts used for billing and revenue reporting", Tags: []string{"core"},
		Columns: cols("order_id", "total_amount"),
	})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{
		Namespace: "ml", Name: "churn_model", Type: catalog.TypeModel, Owner: "liam", Description: "Predicts customer churn", Tags: []string{"ml"},
	})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{
		Namespace: "finance", Name: "board_pack", Type: catalog.TypeDashboard, Owner: "priya", Description: "Board revenue pack", Visibility: catalog.VisibilityRestricted,
	})

	res, err := st.Search(ctx, access, catalog.SearchQuery{Q: "revenue"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total < 2 || len(res.Hits) < 2 {
		t.Fatalf("expected at least 2 hits, got %d", res.Total)
	}
	// Name and column matches should rank above a description-only mention.
	var firstName string
	for _, h := range res.Hits {
		if h.Asset.Name == "revenue_daily" && firstName == "" {
			firstName = h.Asset.Name
		}
		if h.Asset.Name == "board_pack" && res.Hits[0].Asset.Name == "board_pack" {
			t.Fatalf("description-only match ranked first: %+v", res.Hits[0])
		}
	}
	if firstName == "" {
		t.Fatalf("revenue_daily missing from hits: %+v", res.Hits)
	}
	if res.Hits[0].Asset.Name != "revenue_daily" {
		t.Fatalf("top hit = %q, want revenue_daily", res.Hits[0].Asset.Name)
	}
	if len(res.Hits[0].MatchedFields) == 0 || len(res.Hits[0].MatchedColumns) == 0 {
		t.Fatalf("top hit should report matched fields and columns: %+v", res.Hits[0])
	}
	if res.Facets.Types["table"] != 2 || res.Facets.Owners["maya"] != 2 || res.Facets.Tags["finance"] != 1 {
		t.Fatalf("facets = %+v", res.Facets)
	}
	if res.TookMs < 0 {
		t.Fatalf("tookMs = %v", res.TookMs)
	}

	// Inline operators.
	byType, err := st.Search(ctx, access, catalog.SearchQuery{Q: "type:model churn"})
	if err != nil || byType.Total != 1 || byType.Hits[0].Asset.Name != "churn_model" {
		t.Fatalf("inline type operator: total=%d err=%v", byType.Total, err)
	}
	byOwner, err := st.Search(ctx, access, catalog.SearchQuery{Q: "owner:liam"})
	if err != nil || byOwner.Total != 1 || byOwner.Hits[0].Asset.Name != "churn_model" {
		t.Fatalf("inline owner operator: total=%d err=%v", byOwner.Total, err)
	}
	byTag, err := st.Search(ctx, access, catalog.SearchQuery{Q: "tag:core revenue"})
	if err != nil || byTag.Total != 1 || byTag.Hits[0].Asset.Name != "fct_orders" {
		t.Fatalf("inline tag operator: total=%d hits=%v err=%v", byTag.Total, byTag.Hits, err)
	}
	byNS, err := st.Search(ctx, access, catalog.SearchQuery{Q: "ns:ml"})
	if err != nil || byNS.Total != 1 {
		t.Fatalf("inline ns operator: total=%d err=%v", byNS.Total, err)
	}

	// Structured filters.
	filtered, err := st.Search(ctx, access, catalog.SearchQuery{Q: "revenue", Types: []catalog.AssetType{catalog.TypeDashboard}})
	if err != nil || filtered.Total != 1 || filtered.Hits[0].Asset.Name != "board_pack" {
		t.Fatalf("type filter: total=%d err=%v", filtered.Total, err)
	}
	tagged, err := st.Search(ctx, access, catalog.SearchQuery{Tags: []string{"finance"}})
	if err != nil || tagged.Total != 1 || tagged.Hits[0].Asset.Name != "revenue_daily" {
		t.Fatalf("tag filter: total=%d err=%v", tagged.Total, err)
	}
	ownerRes, err := st.Search(ctx, access, catalog.SearchQuery{Owner: "maya"})
	if err != nil || ownerRes.Total != 2 {
		t.Fatalf("owner filter: total=%d err=%v", ownerRes.Total, err)
	}
	// Empty query lists everything readable.
	all, err := st.Search(ctx, access, catalog.SearchQuery{})
	if err != nil || all.Total != 4 {
		t.Fatalf("empty query: total=%d err=%v", all.Total, err)
	}
	// Pagination.
	page, err := st.Search(ctx, access, catalog.SearchQuery{Limit: 1, Offset: 1})
	if err != nil || len(page.Hits) != 1 || page.Total != 4 {
		t.Fatalf("pagination: hits=%d total=%d err=%v", len(page.Hits), page.Total, err)
	}
	// Viewer sees only public assets.
	viewer, viewerAccess, _ := userActor(t, st, admin, "dana", catalog.RoleViewer)
	_ = viewer
	viewerRes, err := st.Search(ctx, viewerAccess, catalog.SearchQuery{Q: "revenue"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range viewerRes.Hits {
		if h.Asset.FullName == "finance.board_pack" {
			t.Fatalf("viewer must not see restricted asset in search: %+v", viewerRes.Hits)
		}
	}
}

func TestSearchSubstringFallback(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "dim_customers", Description: "Customer dimension"})
	// "custom" is a prefix of "customers", not a full token: the substring fallback still finds it.
	res, err := st.Search(ctx, access, catalog.SearchQuery{Q: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || res.Hits[0].Asset.Name != "dim_customers" {
		t.Fatalf("substring fallback: total=%d err=%v", res.Total, err)
	}
}

func TestSearchIndexUpdatesOnUpdateAndDelete(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "ledger", Description: "Old description mentions zebra"})
	if res, _ := st.Search(ctx, access, catalog.SearchQuery{Q: "zebra"}); res == nil || res.Total != 1 {
		t.Fatalf("expected zebra hit, got %+v", res)
	}
	newDesc := "New description mentions unicorn"
	oldDesc := "Old description mentions zebra"
	// Update only the description: the old term must disappear from the index.
	descOnly := catalog.AssetPatch{Description: &newDesc, Message: "rename"}
	if _, err := st.UpdateAsset(ctx, admin, access, "analytics", "ledger", descOnly); err != nil {
		t.Fatal(err)
	}
	_ = oldDesc
	if res, _ := st.Search(ctx, access, catalog.SearchQuery{Q: "unicorn"}); res == nil || res.Total != 1 {
		t.Fatalf("expected unicorn hit after update, got %+v", res)
	}
	if res, _ := st.Search(ctx, access, catalog.SearchQuery{Q: "zebra"}); res == nil || res.Total != 0 {
		t.Fatalf("zebra should be gone after update, got %+v", res)
	}
	if err := st.DeleteAsset(ctx, admin, access, "analytics", "ledger"); err != nil {
		t.Fatal(err)
	}
	if res, _ := st.Search(ctx, access, catalog.SearchQuery{Q: "unicorn"}); res == nil || res.Total != 0 {
		t.Fatalf("unicorn should be gone after delete, got %+v", res)
	}
}

func TestChecksLifecycleAndHealth(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "fct_orders", Owner: "maya"})
	chk, err := st.CreateCheck(ctx, admin, access, "analytics", "fct_orders", catalog.CheckInput{
		Name: "not_null_order_id", Kind: "not_null", Description: "Order id must be set", Config: map[string]any{"column": "order_id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if chk.ID == 0 || chk.Kind != "not_null" || chk.LastStatus != "" || !chk.Enabled || chk.Asset != "analytics.fct_orders" {
		t.Fatalf("check = %+v", chk)
	}
	a, _ := st.GetAssetRaw(ctx, "analytics", "fct_orders")
	if a.Health != catalog.HealthPending {
		t.Fatalf("health with unrun check = %q, want pending", a.Health)
	}
	// Duplicate check names conflict; invalid kinds fail.
	if _, err := st.CreateCheck(ctx, admin, access, "analytics", "fct_orders", catalog.CheckInput{Name: "not_null_order_id", Kind: "not_null"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate check: want ErrConflict, got %v", err)
	}
	if _, err := st.CreateCheck(ctx, admin, access, "analytics", "fct_orders", catalog.CheckInput{Name: "weird", Kind: "vibes"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid kind: want ErrInvalid, got %v", err)
	}
	run, err := st.RecordCheckRun(ctx, admin, access, "analytics", "fct_orders", chk.ID, catalog.CheckRunInput{Status: "pass", Message: "0 NULLs", DurationMs: 12})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "pass" || run.CheckID != chk.ID || run.RanBy != "admin" {
		t.Fatalf("run = %+v", run)
	}
	a, _ = st.GetAssetRaw(ctx, "analytics", "fct_orders")
	if a.Health != catalog.HealthHealthy {
		t.Fatalf("health after pass = %q, want healthy", a.Health)
	}
	if _, err := st.RecordCheckRun(ctx, admin, access, "analytics", "fct_orders", chk.ID, catalog.CheckRunInput{Status: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid run status: want ErrInvalid, got %v", err)
	}
	if _, err := st.RecordCheckRun(ctx, admin, access, "analytics", "fct_orders", chk.ID, catalog.CheckRunInput{Status: "fail", Message: "4 NULLs", DurationMs: 9}); err != nil {
		t.Fatal(err)
	}
	a, _ = st.GetAssetRaw(ctx, "analytics", "fct_orders")
	if a.Health != catalog.HealthFailing {
		t.Fatalf("health after fail = %q, want failing", a.Health)
	}
	checks, err := st.ListChecks(ctx, admin, access, "analytics", "fct_orders")
	if err != nil || len(checks) != 1 || checks[0].LastStatus != "fail" || checks[0].RunCount != 2 || checks[0].LastMessage != "4 NULLs" {
		t.Fatalf("checks = %+v err=%v", checks, err)
	}
	runs, err := st.ListCheckRuns(ctx, admin, access, "analytics", "fct_orders", chk.ID, 10)
	if err != nil || len(runs) != 2 || runs[0].Status != "fail" || runs[1].Status != "pass" {
		t.Fatalf("runs = %+v err=%v", runs, err)
	}
	failing, err := st.ListFailingChecks(ctx, access, 10)
	if err != nil || len(failing) != 1 || failing[0].Asset != "analytics.fct_orders" || failing[0].Check != "not_null_order_id" || failing[0].Status != "fail" {
		t.Fatalf("failing = %+v err=%v", failing, err)
	}
	// Disabling the check removes it from health and failing lists.
	disabled := false
	upd, err := st.UpdateCheck(ctx, admin, access, "analytics", "fct_orders", chk.ID, CheckPatch{Enabled: &disabled})
	if err != nil || upd.Enabled {
		t.Fatalf("disable check: %+v err=%v", upd, err)
	}
	a, _ = st.GetAssetRaw(ctx, "analytics", "fct_orders")
	if a.Health != catalog.HealthUnknown {
		t.Fatalf("health with only disabled checks = %q, want unknown", a.Health)
	}
	if failing, _ := st.ListFailingChecks(ctx, access, 10); len(failing) != 0 {
		t.Fatalf("disabled check still failing: %+v", failing)
	}
	// Viewers cannot record runs or create checks; the owner can.
	viewer, viewerAccess, _ := userActor(t, st, admin, "sam", catalog.RoleViewer)
	if _, err := st.CreateCheck(ctx, viewer, viewerAccess, "analytics", "fct_orders", catalog.CheckInput{Name: "x", Kind: "custom"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer create check: want ErrForbidden, got %v", err)
	}
	if _, err := st.RecordCheckRun(ctx, viewer, viewerAccess, "analytics", "fct_orders", chk.ID, catalog.CheckRunInput{Status: "pass"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer record run: want ErrForbidden, got %v", err)
	}
	maya, mayaAccess, _ := userActor(t, st, admin, "maya", catalog.RoleViewer)
	// maya owns analytics.fct_orders, so she can record runs even as a viewer.
	if _, err := st.RecordCheckRun(ctx, maya, mayaAccess, "analytics", "fct_orders", chk.ID, catalog.CheckRunInput{Status: "warn", Message: "slow"}); err != nil {
		t.Fatalf("owner record run: %v", err)
	}
	if err := st.DeleteCheck(ctx, admin, access, "analytics", "fct_orders", chk.ID); err != nil {
		t.Fatal(err)
	}
	if checks, _ := st.ListChecks(ctx, admin, access, "analytics", "fct_orders"); len(checks) != 0 {
		t.Fatalf("checks after delete = %+v", checks)
	}
}

func TestNamespacesCRUD(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	// The default namespace exists at startup.
	def, err := st.GetNamespace(ctx, access, "default")
	if err != nil || def.Name != "default" {
		t.Fatalf("default namespace: %+v err=%v", def, err)
	}
	ns, err := st.CreateNamespace(ctx, admin, access, NamespaceInput{Name: "Marketing", Description: "Growth marketing", Owner: "maya"})
	if err != nil {
		t.Fatal(err)
	}
	if ns.Name != "marketing" || ns.Visibility != catalog.VisibilityPublic || ns.AssetCount != 0 {
		t.Fatalf("namespace = %+v", ns)
	}
	if _, err := st.CreateNamespace(ctx, admin, access, NamespaceInput{Name: "marketing"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate namespace: want ErrConflict, got %v", err)
	}
	if _, err := st.CreateNamespace(ctx, admin, access, NamespaceInput{Name: "Bad Name"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid namespace: want ErrInvalid, got %v", err)
	}
	editor, editorAccess, _ := userActor(t, st, admin, "liam", catalog.RoleEditor)
	if _, err := st.CreateNamespace(ctx, editor, editorAccess, NamespaceInput{Name: "ops", Description: "Operations"}); err != nil {
		t.Fatalf("editor create namespace: %v", err)
	}
	viewer, viewerAccess, _ := userActor(t, st, admin, "dana", catalog.RoleViewer)
	if _, err := st.CreateNamespace(ctx, viewer, viewerAccess, NamespaceInput{Name: "nope"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer create namespace: want ErrForbidden, got %v", err)
	}
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "marketing", Name: "campaigns", Owner: "maya"})
	got, err := st.GetNamespace(ctx, access, "marketing")
	if err != nil || got.AssetCount != 1 || got.Description != "Growth marketing" || got.Owner != "maya" {
		t.Fatalf("namespace after asset: %+v err=%v", got, err)
	}
	v := catalog.VisibilityRestricted
	desc := "Private marketing"
	upd, err := st.UpdateNamespace(ctx, admin, access, "marketing", NamespacePatch{Visibility: &v, Description: &desc})
	if err != nil || upd.Visibility != catalog.VisibilityRestricted || upd.Description != desc {
		t.Fatalf("update namespace: %+v err=%v", upd, err)
	}
	// Non-admins without namespace admin rights cannot change visibility.
	v2 := catalog.VisibilityPublic
	if _, err := st.UpdateNamespace(ctx, editor, editorAccess, "marketing", NamespacePatch{Visibility: &v2}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor update namespace visibility: want ErrForbidden, got %v", err)
	}
	// Non-empty namespaces cannot be deleted; empty ones can; default is protected.
	if err := st.DeleteNamespace(ctx, admin, access, "marketing"); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete non-empty namespace: want ErrConflict, got %v", err)
	}
	if err := st.DeleteNamespace(ctx, admin, access, "ops"); err != nil {
		t.Fatalf("delete empty namespace: %v", err)
	}
	if err := st.DeleteNamespace(ctx, admin, access, "default"); !errors.Is(err, ErrForbidden) && !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrConflict) {
		t.Fatalf("delete default namespace: got %v", err)
	}
	list, err := st.ListNamespaces(ctx, access)
	if err != nil {
		t.Fatal(err)
	}
	foundDefault := false
	for _, n := range list {
		if n.Name == "default" {
			foundDefault = true
		}
	}
	if !foundDefault {
		t.Fatalf("default namespace missing from list: %+v", list)
	}
}

func TestAuditLogFiltersAndPagination(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	a := mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "fct_orders", Description: "v1"})
	desc := "v2"
	if _, err := st.UpdateAsset(ctx, admin, access, "analytics", "fct_orders", catalog.AssetPatch{Description: &desc, Message: "edit"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAsset(ctx, admin, access, "analytics", "fct_orders"); err != nil {
		t.Fatal(err)
	}
	_ = a
	all, total, err := st.ListAudit(ctx, admin, access, catalog.AuditQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if total < 4 {
		t.Fatalf("expected bootstrap + asset.create + asset.update + asset.delete audit entries, got %d", total)
	}
	actions := map[string]int{}
	for _, e := range all {
		actions[e.Action]++
	}
	for _, want := range []string{"asset.create", "asset.update", "asset.delete", "user.bootstrap"} {
		if actions[want] == 0 {
			t.Errorf("missing audit action %q in %v", want, actions)
		}
	}
	byAction, total, err := st.ListAudit(ctx, admin, access, catalog.AuditQuery{Action: "asset.update"})
	if err != nil || total != 1 || len(byAction) != 1 || byAction[0].ResourceID != "analytics.fct_orders" {
		t.Fatalf("filter by action: total=%d items=%+v err=%v", total, byAction, err)
	}
	if byAction[0].Actor != "admin" || byAction[0].ActorType != "user" {
		t.Fatalf("audit actor = %+v", byAction[0])
	}
	byRes, total, err := st.ListAudit(ctx, admin, access, catalog.AuditQuery{ResourceType: "asset", ResourceID: "analytics.fct_orders"})
	if err != nil || total != 3 {
		t.Fatalf("filter by resource: total=%d err=%v", total, err)
	}
	_ = byRes
	future := time.Now().Add(time.Hour)
	if _, total, err := st.ListAudit(ctx, admin, access, catalog.AuditQuery{Since: &future}); err != nil || total != 0 {
		t.Fatalf("since in the future: total=%d err=%v", total, err)
	}
	past := time.Now().Add(-time.Hour)
	if _, total, err := st.ListAudit(ctx, admin, access, catalog.AuditQuery{Since: &past}); err != nil || total < 4 {
		t.Fatalf("since in the past: total=%d err=%v", total, err)
	}
	page, total, err := st.ListAudit(ctx, admin, access, catalog.AuditQuery{Limit: 2, Offset: 1})
	if err != nil || len(page) != 2 || total < 4 {
		t.Fatalf("pagination: len=%d total=%d err=%v", len(page), total, err)
	}
	// Viewers cannot read the audit log.
	viewer, viewerAccess, _ := userActor(t, st, admin, "dana", catalog.RoleViewer)
	if _, _, err := st.ListAudit(ctx, viewer, viewerAccess, catalog.AuditQuery{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer audit: want ErrForbidden, got %v", err)
	}
	if viewerAccess.CanReadAudit() {
		t.Fatal("viewer CanReadAudit should be false")
	}
}

func TestStatsCountsAndVisibility(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	a := mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "fct_orders", Owner: "maya", Columns: cols("order_id", "net_revenue")})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "mart_revenue", Owner: "maya", Columns: cols("net_revenue")})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "finance", Name: "board_pack", Owner: "priya", Visibility: catalog.VisibilityRestricted})
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "ml", Name: "churn_model", Type: catalog.TypeModel, Owner: "liam"})
	if _, err := st.ApplySQLLineage(ctx, admin, access, `CREATE TABLE analytics.mart_revenue AS SELECT SUM(net_revenue) AS net_revenue FROM analytics.fct_orders`, ""); err != nil {
		t.Fatal(err)
	}
	chk, err := st.CreateCheck(ctx, admin, access, "analytics", "fct_orders", catalog.CheckInput{Name: "row_count", Kind: "row_count"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordCheckRun(ctx, admin, access, "analytics", "fct_orders", chk.ID, catalog.CheckRunInput{Status: "fail", Message: "too few rows"}); err != nil {
		t.Fatal(err)
	}
	// A role grant for editors does not change what the viewer below can see.
	if _, err := st.CreateGrant(ctx, admin, catalog.GrantInput{SubjectType: "role", Subject: "editor", ScopeType: "namespace", Scope: "finance", Permission: "read"}); err != nil {
		t.Fatal(err)
	}
	stats, err := st.Stats(ctx, access)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Assets != 4 || stats.ByType["table"] != 3 || stats.ByType["model"] != 1 {
		t.Fatalf("asset counts: %+v byType=%v", stats, stats.ByType)
	}
	if stats.ByHealth["failing"] != 1 || stats.ByHealth["unknown"] != 3 {
		t.Fatalf("health counts = %v", stats.ByHealth)
	}
	if stats.Columns != 3 || stats.Owners != 3 || stats.Checks != 1 || stats.FailingChecks != 1 || stats.Grants != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if stats.LineageEdges != 2 {
		t.Fatalf("lineage edges = %d, want 1 table edge + 1 column edge", stats.LineageEdges)
	}
	if stats.Namespaces < 4 || stats.Users != 1 || stats.Tokens != 1 || stats.AuditEntries == 0 {
		t.Fatalf("stats meta = %+v", stats)
	}
	// A viewer with no applicable grant does not count the restricted finance asset.
	viewer, viewerAccess, _ := userActor(t, st, admin, "dana", catalog.RoleViewer)
	_ = viewer
	vs, err := st.Stats(ctx, viewerAccess)
	if err != nil {
		t.Fatal(err)
	}
	if vs.Assets != 3 || vs.Columns != 3 || vs.Grants != 1 {
		t.Fatalf("viewer stats = %+v", vs)
	}
	_ = a
}

func TestPersistenceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "persist.db")
	ctx := context.Background()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.BootstrapAdmin(ctx, testAdminToken); err != nil {
		t.Fatal(err)
	}
	actor, _ := st.Authenticate(ctx, testAdminToken)
	access, _ := st.AccessFor(ctx, *actor)
	mustCreateAsset(t, st, *actor, access, catalog.AssetInput{Namespace: "analytics", Name: "persisted_asset", Description: "Survives restarts", Columns: cols("id"), Tags: []string{"durable"}})
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	actor2, err := st2.Authenticate(ctx, testAdminToken)
	if err != nil {
		t.Fatalf("token should survive reopen: %v", err)
	}
	access2, _ := st2.AccessFor(ctx, *actor2)
	got, err := st2.GetAsset(ctx, *actor2, access2, "analytics", "persisted_asset")
	if err != nil || got.Description != "Survives restarts" || len(got.Columns) != 1 {
		t.Fatalf("asset after reopen: %+v err=%v", got, err)
	}
	res, err := st2.Search(ctx, access2, catalog.SearchQuery{Q: "durable"})
	if err != nil || res.Total != 1 {
		t.Fatalf("search after reopen: total=%d err=%v", res.Total, err)
	}
}

func TestResetClearsCatalog(t *testing.T) {
	st, admin, access := testStore(t)
	ctx := context.Background()
	mustCreateAsset(t, st, admin, access, catalog.AssetInput{Namespace: "analytics", Name: "fct_orders"})
	if err := st.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := st.CountAssets(ctx); err != nil || n != 0 {
		t.Fatalf("assets after reset = %d err=%v", n, err)
	}
	if _, err := st.Authenticate(ctx, testAdminToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("token after reset: want ErrUnauthorized, got %v", err)
	}
	if _, created, err := st.BootstrapAdmin(ctx, testAdminToken); err != nil || !created {
		t.Fatalf("bootstrap after reset: created=%v err=%v", created, err)
	}
}
