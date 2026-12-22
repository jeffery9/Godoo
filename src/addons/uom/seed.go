package uom

import (
	"embed"
	"fmt"
	"sort"

	"godoo/internal/orm"
	"godoo/internal/seed"
)

//go:embed data/uom_data.xml views/uom_views.xml
var seedFS embed.FS

const (
	dataPath  = "data/uom_data.xml"
	viewsPath = "views/uom_views.xml"
)

// Seed loads the uom module's own Odoo-style XML seed files idempotently:
// data/uom_data.xml (categories and units) followed by views/uom_views.xml
// (uom.uom views, the Units of Measure action and its menu entry). It
// neither reads nor writes product records.
func Seed(env *orm.Env) error {
	for _, path := range []string{dataPath, viewsPath} {
		content, err := seedFS.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read seed file %s: %w", path, err)
		}
		if err := seed.XML(env, string(content)); err != nil {
			return fmt.Errorf("seed %s: %w", path, err)
		}
	}
	return nil
}

// findNamed returns the lowest id of a record of model whose name equals
// name, or 0 when none exists. Store.Search is exact-match, which is what
// lookups want; ids are sorted so repeats resolve deterministically.
func findNamed(env *orm.Env, model, name string) int {
	ids := env.Store.Search(model, "name", name)
	if len(ids) == 0 {
		return 0
	}
	sort.Ints(ids)
	return ids[0]
}

// DefaultUnitID returns the id of a seeded unit by name (e.g. "Units"),
// falling back to the reference unit of the named category, then to 0.
// Useful for consumers' dynamic defaults (product.template.uom_id).
func DefaultUnitID(env *orm.Env, name, category string) int {
	if id := findNamed(env, "uom.uom", name); id != 0 {
		return id
	}
	catID := findNamed(env, "uom.category", category)
	if catID == 0 {
		return 0
	}
	for id, rec := range env.Store.All("uom.uom") {
		if c, _ := orm.ToInt(rec["category_id"]); c != catID {
			continue
		}
		if t, _ := rec["uom_type"].(string); t == "reference" {
			return id
		}
	}
	return 0
}

// EnsureReferenceUnit returns the reference unit id of categoryID, used by
// tests to keep the invariant explicit.
func EnsureReferenceUnit(env *orm.Env, categoryID int) int {
	for id, rec := range env.Store.All("uom.uom") {
		if c, _ := orm.ToInt(rec["category_id"]); c != categoryID {
			continue
		}
		if t, _ := rec["uom_type"].(string); t == "reference" {
			return id
		}
	}
	return 0
}
