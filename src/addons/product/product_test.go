package product

import (
	"fmt"
	"strings"
	"testing"

	"godoo/addons/uom"
	"godoo/internal/addons/base"
	"godoo/internal/orm"
)

func testEnv(t *testing.T) *orm.Env {
	t.Helper()
	reg, err := orm.LoadRegistry(map[string]*orm.Module{
		"base": base.Module(), "uom": uom.Module(), "product": Module(),
	}, []string{"product"})
	if err != nil {
		t.Fatal(err)
	}
	return orm.NewEnvironment(reg)
}

// seedUnits creates a minimal Unit category with Units (reference) and
// Dozens (factor 12) for product tests that do not run uom.Seed.
func seedUnits(t *testing.T, env *orm.Env) (units, dozens int) {
	t.Helper()
	cat, err := env.Create("uom.category", orm.Attrs{"name": "Unit"})
	if err != nil {
		t.Fatal(err)
	}
	units, err = env.Create("uom.uom", orm.Attrs{
		"name": "Units", "category_id": cat, "uom_type": "reference", "factor": 1.0, "rounding": 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	dozens, err = env.Create("uom.uom", orm.Attrs{
		"name": "Dozens", "category_id": cat, "uom_type": "bigger", "factor": 12.0, "rounding": 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	return units, dozens
}

func TestProductCategoryAndDefaults(t *testing.T) {
	env := testEnv(t)
	units, dozens := seedUnits(t, env)

	all, err := env.Create("product.category", orm.Attrs{"name": "All"})
	if err != nil {
		t.Fatal(err)
	}
	widgets, err := env.Create("product.category", orm.Attrs{"name": "Widgets", "parent_id": all})
	if err != nil {
		t.Fatal(err)
	}
	bolts, err := env.Create("product.category", orm.Attrs{"name": "Bolts", "parent_id": widgets})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("product.category", bolts, "complete_name"); got != "All / Widgets / Bolts" {
		t.Fatalf("complete_name = %v", got)
	}

	// Defaults: type consu, booleans true, categ_id All, uom_id/uom_po_id Units.
	def, err := env.Create("product.template", orm.Attrs{"name": "Defaulted"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]any{
		"type": "consu", "categ_id": all, "uom_id": units, "uom_po_id": units,
		"active": true, "sale_ok": true, "purchase_ok": true,
	} {
		got := env.Read("product.template", def, field)
		if field == "categ_id" || field == "uom_id" || field == "uom_po_id" {
			id, _ := orm.ToInt(got)
			if id != want.(int) {
				t.Fatalf("default %s = %v, want %v", field, got, want)
			}
			continue
		}
		if got != want {
			t.Fatalf("default %s = %v, want %v", field, got, want)
		}
	}
	if got := orm.ToFloat(env.Read("product.template", def, "list_price")); got != 0 {
		t.Fatalf("default list_price = %v, want 0", got)
	}
	if got := len(orm.Rec{Env: env, Model: "product.template", ID: def}.Rel("product_variant_ids")); got != 0 {
		t.Fatalf("template with no variants has product_variant_count/dirs = %d", got)
	}

	// Explicit values win over defaults.
	explicit, err := env.Create("product.template", orm.Attrs{
		"name": "Widget", "type": "service", "categ_id": widgets, "uom_id": dozens,
		"uom_po_id": dozens, "list_price": 12.5, "standard_price": 4.25,
		"default_code": "W-1", "barcode": "1234567890123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("product.template", explicit, "type"); got != "service" {
		t.Fatalf("explicit type = %v", got)
	}
	if got := orm.ToFloat(env.Read("product.template", explicit, "list_price")); got != 12.5 {
		t.Fatalf("list_price = %v, want 12.5", got)
	}
	if got := orm.ToFloat(env.Read("product.template", explicit, "standard_price")); got != 4.25 {
		t.Fatalf("standard_price = %v, want 4.25", got)
	}

	// Variant delegation: template fields are proxy fields on product.product.
	variant, err := env.Create("product.product", orm.Attrs{"product_tmpl_id": explicit})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("product.product", variant, "name"); got != "Widget" {
		t.Fatalf("variant delegated name = %v, want Widget", got)
	}
	if got := env.Read("product.product", variant, "default_code"); got != "W-1" {
		t.Fatalf("variant delegated default_code = %v, want W-1", got)
	}
	if got := env.DisplayName("product.product", variant); got != "Widget" {
		t.Fatalf("variant DisplayName = %q, want Widget", got)
	}
	if got := orm.ToFloat(env.Read("product.product", variant, "list_price")); got != 12.5 {
		t.Fatalf("variant delegated list_price = %v, want 12.5", got)
	}
	uid, _ := orm.ToInt(env.Read("product.product", variant, "uom_id"))
	if uid != dozens {
		t.Fatalf("variant delegated uom_id = %v, want %d", env.Read("product.product", variant, "uom_id"), dozens)
	}

	// Variant writes to delegated fields reach the template record.
	if err := env.Write("product.product", []int{variant}, orm.Attrs{
		"list_price": 15.0, "default_code": "W-2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := orm.ToFloat(env.Read("product.template", explicit, "list_price")); got != 15.0 {
		t.Fatalf("template list_price after variant write = %v, want 15", got)
	}
	if got := env.Read("product.template", explicit, "default_code"); got != "W-2" {
		t.Fatalf("template default_code after variant write = %v, want W-2", got)
	}
	if got := orm.ToFloat(env.Read("product.product", variant, "list_price")); got != 15.0 {
		t.Fatalf("variant list_price after write = %v, want 15", got)
	}

	// Variant with delegated fields but no product_tmpl_id creates its
	// delegate template automatically (Odoo `_inherits` create semantics).
	standalone, err := env.Create("product.product", orm.Attrs{
		"name": "Standalone Item", "list_price": 7.5, "default_code": "S-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	tmplID, _ := orm.ToInt(env.Read("product.product", standalone, "product_tmpl_id"))
	if tmplID == 0 {
		t.Fatal("standalone variant has no product_tmpl_id")
	}
	if got := env.Read("product.template", tmplID, "name"); got != "Standalone Item" {
		t.Fatalf("auto-created template name = %v", got)
	}
	if got := orm.ToFloat(env.Read("product.template", tmplID, "list_price")); got != 7.5 {
		t.Fatalf("auto-created template list_price = %v, want 7.5", got)
	}
	if got := env.Read("product.product", standalone, "default_code"); got != "S-1" {
		t.Fatalf("standalone variant default_code = %v, want S-1", got)
	}
}

func TestProductVariantCountAndUnlink(t *testing.T) {
	env := testEnv(t)
	units, _ := seedUnits(t, env)
	cat, err := env.Create("product.category", orm.Attrs{"name": "All"})
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := env.Create("product.template", orm.Attrs{
		"name": "Bundle", "categ_id": cat, "uom_id": units,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("product.template", tmpl, "product_variant_count"); got != 0 {
		t.Fatalf("initial product_variant_count = %v, want 0", got)
	}

	v1, err := env.Create("product.product", orm.Attrs{"product_tmpl_id": tmpl})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := env.Create("product.product", orm.Attrs{"product_tmpl_id": tmpl})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("product.template", tmpl, "product_variant_count"); got != 2 {
		t.Fatalf("product_variant_count after 2 variants = %v, want 2", got)
	}
	variants := orm.Rec{Env: env, Model: "product.template", ID: tmpl}.Rel("product_variant_ids")
	if len(variants) != 2 {
		t.Fatalf("product_variant_ids = %d, want 2", len(variants))
	}

	// Removing one variant keeps the template and recounts to 1.
	if err := env.Unlink("product.product", []int{v1}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("product.template", tmpl, "product_variant_count"); got != 1 {
		t.Fatalf("product_variant_count after unlink one = %v, want 1", got)
	}
	if _, ok := env.Store.Get("product.template", tmpl); !ok {
		t.Fatal("template must survive while a variant still references it")
	}
	remaining := orm.Rec{Env: env, Model: "product.template", ID: tmpl}.Rel("product_variant_ids")
	if len(remaining) != 1 || remaining[0].ID != v2 {
		t.Fatalf("remaining variants = %+v", remaining)
	}
}

func TestProductSeedIdempotent(t *testing.T) {
	env := testEnv(t)
	if err := uom.Seed(env); err != nil {
		t.Fatal(err)
	}
	// uom.Seed owns every uom record (data, views, action, menu);
	// product.Seed only contributes product views/actions and the
	// Products menu tree.
	if got := len(env.Store.All("ir.ui.view")); got != 3 {
		t.Fatalf("views after uom.Seed = %d, want 3", got)
	}
	if got := len(env.Store.All("ir.actions.act_window")); got != 1 {
		t.Fatalf("actions after uom.Seed = %d, want 1", got)
	}
	if got := len(env.Store.All("ir.ui.menu")); got != 1 {
		t.Fatalf("menus after uom.Seed = %d, want 1", got)
	}
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	counts := func() map[string]int {
		out := map[string]int{}
		for _, model := range []string{
			"product.category", "ir.ui.view", "ir.actions.act_window", "ir.ui.menu",
		} {
			out[model] = len(env.Store.All(model))
		}
		return out
	}
	first := counts()
	if first["product.category"] != 1 {
		t.Fatalf("seeded product categories = %d, want 1 (All)", first["product.category"])
	}
	if first["ir.actions.act_window"] != 4 {
		t.Fatalf("seeded actions = %d, want 4", first["ir.actions.act_window"])
	}
	if first["ir.ui.menu"] != 4 {
		t.Fatalf("seeded menus = %d, want 4", first["ir.ui.menu"])
	}
	if first["ir.ui.view"] != 12 {
		t.Fatalf("seeded views = %d, want 12", first["ir.ui.view"])
	}

	// Seeded actions point at the product/category/uom models.
	wantActions := map[string]string{
		"Products": "product.template", "Product Variants": "product.product",
		"Product Categories": "product.category", "Units of Measure": "uom.uom",
	}
	for name, model := range wantActions {
		ids := env.Store.Search("ir.actions.act_window", "name", name)
		if len(ids) != 1 {
			t.Fatalf("action %q ids = %v, want 1", name, ids)
		}
		if got := env.Read("ir.actions.act_window", ids[0], "res_model"); got != model {
			t.Fatalf("action %q res_model = %v, want %s", name, got, model)
		}
	}
	// Seeded views cover list/form/search for each model.
	for _, name := range []string{
		"product.template.list", "product.template.form", "product.template.search",
		"product.product.list", "product.product.form", "product.product.search",
		"product.category.list", "product.category.form", "product.category.search",
		"uom.uom.list", "uom.uom.form", "uom.uom.search",
	} {
		if ids := env.Store.Search("ir.ui.view", "name", name); len(ids) != 1 {
			t.Fatalf("seeded view %q = %v, want 1", name, ids)
		}
	}
	// Every field referenced by a view exists on the view's model (proxies
	// included), so the web client can resolve them without errors.
	for _, v := range []struct{ name, model, fields string }{
		{"product.template.list", "product.template", "name default_code type categ_id list_price standard_price uom_id active"},
		{"product.product.list", "product.product", "name default_code barcode categ_id list_price uom_id active"},
		{"uom.uom.list", "uom.uom", "name category_id uom_type factor factor_inv rounding active"},
	} {
		m := env.Reg.Models[v.model]
		for _, f := range strings.Fields(v.fields) {
			if m.Fields[f] == nil {
				t.Fatalf("view %s references missing field %s.%s", v.name, v.model, f)
			}
		}
		if ids := env.Store.Search("ir.ui.view", "name", v.name); len(ids) != 1 {
			t.Fatalf("view %s missing", v.name)
		} else if arch, _ := env.Store.Get("ir.ui.view", ids[0]); arch["arch_base"] == "" {
			t.Fatalf("view %s has empty arch", v.name)
		}
	}

	// Menus: Products app plus two product children wired to actions.
	roots := env.Store.Search("ir.ui.menu", "name", "Products")
	if len(roots) != 1 {
		t.Fatalf("Products root menus = %v", roots)
	}
	rootRec, _ := env.Store.Get("ir.ui.menu", roots[0])
	if pid, _ := orm.ToInt(rootRec["parent_id"]); pid != 0 {
		t.Fatalf("Products menu parent_id = %v, want root", rootRec["parent_id"])
	}
	if act, _ := rootRec["action"].(string); !strings.HasPrefix(act, "ir.actions.act_window,") {
		t.Fatalf("Products menu action = %q", act)
	}
	for _, child := range []string{"Product Variants", "Product Categories"} {
		found := false
		for _, id := range env.Store.Search("ir.ui.menu", "name", child) {
			rec, _ := env.Store.Get("ir.ui.menu", id)
			if pid, _ := orm.ToInt(rec["parent_id"]); pid == roots[0] {
				found = true
				if act, _ := rec["action"].(string); !strings.HasPrefix(act, "ir.actions.act_window,") {
					t.Fatalf("menu %s action = %q", child, act)
				}
			}
		}
		if !found {
			t.Fatalf("child menu %q missing under Products", child)
		}
	}
	// Units of Measure is uom's own top-level menu, not part of product's.
	uomMenus := env.Store.Search("ir.ui.menu", "name", "Units of Measure")
	if len(uomMenus) != 1 {
		t.Fatalf("Units of Measure menus = %v, want 1", uomMenus)
	}
	uomMenu, _ := env.Store.Get("ir.ui.menu", uomMenus[0])
	if pid, _ := orm.ToInt(uomMenu["parent_id"]); pid != 0 {
		t.Fatalf("Units of Measure menu parent_id = %v, want standalone root", uomMenu["parent_id"])
	}
	uomActionIDs := env.Store.Search("ir.actions.act_window", "name", "Units of Measure")
	if len(uomActionIDs) != 1 || uomMenu["action"] != fmt.Sprintf("ir.actions.act_window,%d", uomActionIDs[0]) {
		t.Fatalf("Units of Measure menu action = %v (action ids %v)", uomMenu["action"], uomActionIDs)
	}

	// New templates pick up seeded defaults (All category, Units UoM).
	tmpl, err := env.Create("product.template", orm.Attrs{"name": "Seeded Default"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	allID, _ := orm.ToInt(env.Read("product.template", tmpl, "categ_id"))
	if allID == 0 {
		t.Fatal("new template did not default to the All category")
	}
	uomID, _ := orm.ToInt(env.Read("product.template", tmpl, "uom_id"))
	if want := uom.DefaultUnitID(env, "Units", "Unit"); uomID != want || want == 0 {
		t.Fatalf("new template uom_id = %d, want seeded Units %d", uomID, want)
	}

	// Second run is idempotent; it must not duplicate seeded records.
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	second := counts()
	for model, n := range first {
		if second[model] != n {
			t.Fatalf("after re-seed %s = %d, want %d", model, second[model], n)
		}
	}
}

// TestProductSeedIndependentOfUOMSeed verifies each module seeds only its
// own records: running product.Seed alone must succeed without creating
// any uom record (views, action, menu, data).
func TestProductSeedIndependentOfUOMSeed(t *testing.T) {
	env := testEnv(t)
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"uom.category", "uom.uom"} {
		if got := len(env.Store.All(model)); got != 0 {
			t.Fatalf("product.Seed created %d %s records, want 0", got, model)
		}
	}
	if got := len(env.Store.Search("ir.ui.view", "name", "uom.uom.list")); got != 0 {
		t.Fatal("product.Seed must not seed uom views")
	}
	if got := len(env.Store.Search("ir.actions.act_window", "name", "Units of Measure")); got != 0 {
		t.Fatal("product.Seed must not seed the Units of Measure action")
	}
	if got := len(env.Store.Search("ir.ui.menu", "name", "Units of Measure")); got != 0 {
		t.Fatal("product.Seed must not seed the Units of Measure menu")
	}
}
