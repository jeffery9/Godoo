// Package product is Godoo's port of Odoo's product catalog: product
// categories, product templates with pricing/units/inventory attributes and
// product variants.
//
// Variants use Odoo's `_inherits` delegation: product.product delegates to
// product.template through product_tmpl_id, so every template field (name,
// list_price, uom_id, ...) is readable and writable on a variant record and
// physically stored on its template.
package product

import (
	"sort"
	"strings"

	"godoo/addons/uom"
	"godoo/internal/orm"
)

// Module returns the product addon definition. It depends on uom for the
// unit-of-measure records referenced by product.template.
func Module() *orm.Module {
	mod := Addon("product", []string{"base", "uom"},

		Define("product.category").Fields(
			Str("name").Required(),
			Ref("parent_id", "product.category"),
			Many("child_ids", "product.category", "parent_id"),
			Str("complete_name").Computed(categoryCompleteName, "name", "parent_id.complete_name"),
		),

		Define("product.template").Fields(
			Str("name").Required(),
			Str("default_code"),
			Str("barcode"),
			Pick("type", "consu", "service", "combo").Required().Default("consu"),
			Ref("categ_id", "product.category").Required().Default(DefaultFn(defaultCategID)),
			Ref("uom_id", "uom.uom").Required().Default(DefaultFn(defaultUomID)),
			// uom_po_id defaults to the reference unit independently of
			// uom_id; callers supplying a different purchase unit pass it
			// explicitly (a computed dependency would overwrite it).
			Ref("uom_po_id", "uom.uom").Required().Default(DefaultFn(defaultUomID)),
			Number("list_price").Default(0.0),
			Number("standard_price").Default(0.0),
			Ref("currency_id", "res.currency"),
			LongTextBuilder("description"),
			LongTextBuilder("description_sale"),
			LongTextBuilder("description_purchase"),
			Bool("active").Default(true),
			Bool("sale_ok").Default(true),
			Bool("purchase_ok").Default(true),
			Number("weight").Default(0.0),
			Number("volume").Default(0.0),
			Image("image_1920"),
			Image("image_1024"),
			Image("image_512"),
			Image("image_256"),
			Image("image_128"),
			Many("product_variant_ids", "product.product", "product_tmpl_id"),
			Whole("product_variant_count").Computed(productVariantCount, "product_variant_ids"),
		),

		Define("product.product").
			Delegates(map[string]string{"product.template": "product_tmpl_id"}).
			Fields(
				Ref("product_tmpl_id", "product.template").Required().Attrs("ondelete", "cascade"),
			),
	)
	mod.AutoInstall = true
	return mod
}

// defaultCategID picks the "All" category when it exists, else the
// lowest-id category, else 0 (no category yet). Used as categ_id's dynamic
// default so templates created without an explicit category are categorized
// like Odoo's default "All".
func defaultCategID(env *orm.Env) any {
	if ids := env.Store.Search("product.category", "name", "All"); len(ids) > 0 {
		sort.Ints(ids)
		return ids[0]
	}
	best := 0
	for id := range env.Store.All("product.category") {
		if best == 0 || id < best {
			best = id
		}
	}
	return best
}

// defaultUomID picks the seeded reference "Units" unit for new templates.
func defaultUomID(env *orm.Env) any {
	return uom.DefaultUnitID(env, "Units", "Unit")
}

// categoryCompleteName walks the parent chain by name (same pattern as
// simple.category.complete_name), so it is correct regardless of whether
// parents in the same batch have been recomputed yet.
func categoryCompleteName(r Rec) any {
	var parts []string
	seen := map[int]bool{}
	for cur := r; cur.ID != 0 && !seen[cur.ID]; cur = cur.Follow("parent_id") {
		seen[cur.ID] = true
		if name := cur.Str("name"); name != "" {
			parts = append([]string{name}, parts...)
		}
	}
	return strings.Join(parts, " / ")
}

// productVariantCount returns the number of variants of this template.
func productVariantCount(r Rec) any {
	return len(r.Rel("product_variant_ids"))
}
