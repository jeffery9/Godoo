package webroutes

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"godoo/addons/product"
	"godoo/addons/uom"
	"godoo/internal/addons/base"
	"godoo/internal/config"
	"godoo/internal/orm"
	"godoo/internal/session"
)

func productTestServer(t *testing.T) (*Server, func() *orm.Env) {
	t.Helper()
	reg, err := orm.LoadRegistry(map[string]*orm.Module{
		"base": base.Module(), "uom": uom.Module(), "product": product.Module(),
	}, []string{"product"})
	if err != nil {
		t.Fatal(err)
	}
	mem := orm.NewMemoryStore()
	newEnv := func() *orm.Env { return orm.NewEnvironmentWithStore(reg, mem) }
	if err := SeedAdmin(newEnv()); err != nil {
		t.Fatal(err)
	}
	if err := SeedMetadata(newEnv()); err != nil {
		t.Fatal(err)
	}
	if err := uom.Seed(newEnv()); err != nil {
		t.Fatal(err)
	}
	if err := product.Seed(newEnv()); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DBName: "godoo_backend", HTTPPort: 8070}
	srv, err := New(cfg, reg, session.NewMemoryStore(session.DefaultTTL), newEnv)
	if err != nil {
		t.Fatal(err)
	}
	return srv, newEnv
}

func TestProductAndUOMWebRPC(t *testing.T) {
	srv, newEnv := productTestServer(t)
	mux := http.NewServeMux()
	srv.Register(mux)
	cookie := loginCookie(t, mux)
	env := newEnv()

	// The seeded Products action opens product.template with list+form.
	actionIDs := env.Store.Search("ir.actions.act_window", "name", "Products")
	if len(actionIDs) != 1 {
		t.Fatalf("Products action ids = %v", actionIDs)
	}
	rec := rpc(mux, "/web/action/load", "call",
		fmt.Sprintf(`{"action_id":%d,"context":{}}`, actionIDs[0]), []*http.Cookie{cookie})
	body := rec.Body.String()
	if !strings.Contains(body, `"res_model":"product.template"`) ||
		!strings.Contains(body, `"list"`) || !strings.Contains(body, `"form"`) {
		t.Fatalf("Products action/load = %s", body)
	}

	// get_views on the product.template form resolves embedded variant
	// fields (product.product) and the related uom comodel.
	result, _ := callKW(t, mux, cookie, "product.template", "get_views",
		`[[[null,"form"]]]`, "{}")
	models, ok := result.(map[string]any)["models"].(map[string]any)
	if !ok {
		t.Fatalf("get_views result = %v", result)
	}
	for _, model := range []string{"product.template", "product.product", "product.category", "uom.uom"} {
		entry, ok := models[model].(map[string]any)
		if !ok {
			t.Fatalf("get_views models missing %s: %v", model, models)
		}
		if _, ok := entry["fields"].(map[string]any); !ok {
			t.Fatalf("get_views model %s missing fields", model)
		}
	}

	// create product.template through call_kw with only the name: dynamic
	// defaults fill categ_id (All) and uom_id/uom_po_id (seeded Units).
	created, _ := callKW(t, mux, cookie, "product.template", "create",
		`[{"name":"RPC Widget","list_price":42.5,"default_code":"RPC-1"}]`, "{}")
	tmplID := int(orm.ToFloat(created))
	if tmplID == 0 {
		t.Fatalf("create product.template returned %v", created)
	}
	tmplCateg, _ := orm.ToInt(env.Read("product.template", tmplID, "categ_id"))
	if tmplCateg == 0 {
		t.Fatal("RPC-created template did not default categ_id")
	}
	allCat := env.Store.Search("product.category", "name", "All")
	if len(allCat) != 1 || tmplCateg != allCat[0] {
		t.Fatalf("template categ_id = %d, want All %v", tmplCateg, allCat)
	}
	unitsID := uom.DefaultUnitID(env, "Units", "Unit")
	tmplUom, _ := orm.ToInt(env.Read("product.template", tmplID, "uom_id"))
	if tmplUom != unitsID {
		t.Fatalf("template uom_id = %d, want Units %d", tmplUom, unitsID)
	}

	// Create a variant for the template and read delegated fields via
	// web_read (proves proxy fields serialize over the RPC surface).
	created, _ = callKW(t, mux, cookie, "product.product", "create",
		fmt.Sprintf(`[{"product_tmpl_id":%d}]`, tmplID), "{}")
	variantID := int(orm.ToFloat(created))
	if variantID == 0 {
		t.Fatalf("create product.product returned %v", created)
	}
	result, _ = callKW(t, mux, cookie, "product.product", "web_read",
		fmt.Sprintf(`[[%d],{"name":{},"default_code":{},"list_price":{},"uom_id":{},"product_tmpl_id":{"fields":{"name":{}}}}]`, variantID), "{}")
	rows, ok := result.([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("web_read product.product = %v", result)
	}
	row := rows[0].(map[string]any)
	if row["name"] != "RPC Widget" || row["default_code"] != "RPC-1" {
		t.Fatalf("variant delegated fields = %v", row)
	}
	if got := orm.ToFloat(row["list_price"]); got != 42.5 {
		t.Fatalf("variant list_price = %v, want 42.5", got)
	}
	uomPair, ok := row["uom_id"].([]any)
	if !ok || len(uomPair) != 2 || int(orm.ToFloat(uomPair[0])) != unitsID || uomPair[1] != "Units" {
		t.Fatalf("variant uom_id = %v, want [%d Units]", row["uom_id"], unitsID)
	}
	nested, ok := row["product_tmpl_id"].(map[string]any)
	if !ok || nested["name"] != "RPC Widget" {
		t.Fatalf("variant product_tmpl_id = %v", row["product_tmpl_id"])
	}
	// Template count reflects the variant.
	if got := env.Read("product.template", tmplID, "product_variant_count"); got != 1 {
		t.Fatalf("product_variant_count = %v, want 1", got)
	}

	// UoM conversion method callable over call_kw: 2 Dozens -> 24 Units.
	dozensID := uom.DefaultUnitID(env, "Dozens", "Unit")
	result, _ = callKW(t, mux, cookie, "uom.uom", "_compute_quantity",
		fmt.Sprintf(`[[%d],2.0,%d]`, dozensID, unitsID), "{}")
	if got := orm.ToFloat(result); got != 24 {
		t.Fatalf("_compute_quantity RPC = %v, want 24", got)
	}

	// Unit form/list views resolve as well.
	result, _ = callKW(t, mux, cookie, "uom.uom", "get_views",
		`[[[null,"list"]]]`, "{}")
	models = result.(map[string]any)["models"].(map[string]any)
	if _, ok := models["uom.uom"]; !ok {
		t.Fatalf("uom.uom list get_views models = %v", models)
	}
}
