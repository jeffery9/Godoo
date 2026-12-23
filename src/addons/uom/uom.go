// Package uom is Godoo's port of Odoo's uom addon: units of measure grouped
// into categories, with conversion factors relative to the category's
// reference unit.
//
// factor is the number of reference units in one unit of this record
// (Units: 1, Dozens: 12, Grams: 0.001 relative to Kilograms). All units of
// a category must share the same reference unit, so a category can hold at
// most one uom_type="reference" record and its factor must be 1.
package uom

import (
	"math"
	"strconv"
	"strings"

	"godoo/internal/orm"
)

// Module returns the uom addon definition.
func Module() *orm.Module {
	mod := Addon("uom", []string{"base"},

		Define("uom.category").Fields(
			Str("name").Required(),
			Many("uom_ids", "uom.uom", "category_id"),
		),

		Define("uom.uom").Fields(
			Str("name").Required(),
			Ref("category_id", "uom.category").Required(),
			Pick("uom_type", "bigger", "reference", "smaller").Required().Default("reference"),
			Number("factor").Required().Default(1.0),
			Number("factor_inv").Computed(factorInv, "factor"),
			Number("rounding").Required().Default(0.01),
			Bool("active").Default(true),
		).
			Check(checkReferenceFactor, "uom_type", "factor").
			Check(checkPositiveValues, "factor", "rounding").
			Check(checkUniqueReference, "category_id", "uom_type").
			Method("_compute_quantity", computeQuantity).
			Method("_compute_price", computePrice).
			Method("_has_common_reference", hasCommonReference),
	)
	mod.AutoInstall = true
	return mod
}

// factorInv returns the inverse ratio (reference units per unit).
func factorInv(r Rec) any {
	factor := r.Num("factor")
	if factor == 0 {
		return 0.0
	}
	return 1 / factor
}

// checkReferenceFactor enforces factor == 1 on the reference unit, the
// anchor every other ratio in the category is measured against.
func checkReferenceFactor(r Rec) error {
	if r.Str("uom_type") == "reference" && r.Num("factor") != 1.0 {
		return NewUserErr("The reference unit of measure must have a factor of 1.")
	}
	return nil
}

// checkPositiveValues rejects non-positive ratios and rounding precisions.
func checkPositiveValues(r Rec) error {
	if r.Num("factor") <= 0 {
		return NewUserErr("The ratio of a unit of measure must be strictly positive.")
	}
	if r.Num("rounding") <= 0 {
		return NewUserErr("The rounding precision must be strictly positive.")
	}
	return nil
}

// checkUniqueReference allows at most one reference unit per category
// (Odoo's partial unique index on (category_id) where uom_type='reference').
func checkUniqueReference(r Rec) error {
	if r.Str("uom_type") != "reference" {
		return nil
	}
	catID := r.Int("category_id")
	if catID == 0 {
		return nil
	}
	ids, err := r.Env.SearchDomain("uom.uom", []any{
		[]any{"category_id", "=", catID},
		[]any{"uom_type", "=", "reference"},
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id != r.ID {
			return NewUserErr("Only one reference unit of measure is allowed per category.")
		}
	}
	return nil
}

// unit is the resolved conversion data of one uom.uom record.
type unit struct {
	id         int
	name       string
	categoryID int
	factor     float64
	rounding   float64
}

func loadUnit(env *orm.Env, id int) (unit, error) {
	rec, ok := env.Store.Get("uom.uom", id)
	if !ok {
		return unit{}, NewUserErr("Unit of measure %d does not exist.", id)
	}
	catID, _ := orm.ToInt(rec["category_id"])
	name, _ := rec["name"].(string)
	return unit{
		id:         id,
		name:       name,
		categoryID: catID,
		factor:     orm.ToFloat(rec["factor"]),
		rounding:   orm.ToFloat(rec["rounding"]),
	}, nil
}

// loadUnits resolves source and target units and checks they can convert:
// both must exist, have a positive factor and share a category.
func loadUnits(env *orm.Env, fromID, toID int) (unit, unit, error) {
	from, err := loadUnit(env, fromID)
	if err != nil {
		return unit{}, unit{}, err
	}
	to, err := loadUnit(env, toID)
	if err != nil {
		return unit{}, unit{}, err
	}
	if from.factor <= 0 || to.factor <= 0 {
		return unit{}, unit{}, NewUserErr("Cannot convert between units with a non-positive ratio.")
	}
	if from.categoryID != to.categoryID {
		return unit{}, unit{}, NewUserErr(
			"Cannot convert from %q to %q: units belong to different categories.",
			from.name, to.name)
	}
	return from, to, nil
}

// roundTo rounds v to the nearest multiple of step (Odoo float_round with
// the unit's rounding precision). Non-positive steps leave v unchanged.
func roundTo(v, step float64) float64 {
	if step <= 0 {
		return v
	}
	return math.Round(v/step) * step
}

// ConvertQuantity converts qty expressed in fromID into toID. When round is
// true the result is rounded to the target unit's rounding precision (e.g.
// 12 units converted to Dozens with rounding 0.01 stays 1).
func ConvertQuantity(env *orm.Env, fromID, toID int, qty float64, round bool) (float64, error) {
	from, to, err := loadUnits(env, fromID, toID)
	if err != nil {
		return 0, err
	}
	amount := qty * from.factor / to.factor
	if round {
		amount = roundTo(amount, to.rounding)
	}
	return amount, nil
}

// ConvertPrice converts price (per one fromID unit) into the price per one
// toID unit: 24 per Dozen becomes 2 per Unit; 2 per Unit becomes 24 per
// Dozen. No rounding is applied (prices use their own currency rounding).
func ConvertPrice(env *orm.Env, fromID, toID int, price float64) (float64, error) {
	from, to, err := loadUnits(env, fromID, toID)
	if err != nil {
		return 0, err
	}
	return price * to.factor / from.factor, nil
}

// argID parses a unit id passed through a method call (numeric JSON values
// or a numeric string).
func argID(v any) (int, bool) {
	if id, ok := orm.ToInt(v); ok {
		return id, true
	}
	if s, ok := v.(string); ok {
		id, err := strconv.Atoi(strings.TrimSpace(s))
		if err == nil && id != 0 {
			return id, true
		}
	}
	return 0, false
}

// methodUnits returns the single self unit and the target id argument.
func methodUnits(c *orm.Call, args ...any) (int, int, error) {
	if len(c.IDs) != 1 {
		return 0, 0, NewUserErr("This method expects exactly one unit of measure record.")
	}
	if len(args) < 2 {
		return 0, 0, NewUserErr("Missing quantity/price or target unit of measure argument.")
	}
	toID, ok := argID(args[1])
	if !ok {
		return 0, 0, NewUserErr("Invalid target unit of measure %v.", args[1])
	}
	return c.IDs[0], toID, nil
}

// computeQuantity implements uom.uom._compute_quantity(qty, to_unit,
// round=True): convert a quantity from the record's unit into to_unit.
func computeQuantity(c *orm.Call, args ...any) (any, error) {
	fromID, toID, err := methodUnits(c, args...)
	if err != nil {
		return nil, err
	}
	round := true
	if len(args) >= 3 {
		if b, ok := args[2].(bool); ok {
			round = b
		}
	}
	return ConvertQuantity(c.Env, fromID, toID, orm.ToFloat(args[0]), round)
}

// computePrice implements uom.uom._compute_price(price, to_unit): convert a
// unit price from the record's unit into to_unit.
func computePrice(c *orm.Call, args ...any) (any, error) {
	fromID, toID, err := methodUnits(c, args...)
	if err != nil {
		return nil, err
	}
	return ConvertPrice(c.Env, fromID, toID, orm.ToFloat(args[0]))
}

// hasCommonReference implements uom.uom._has_common_reference(to_unit):
// whether both units belong to the same category.
func hasCommonReference(c *orm.Call, args ...any) (any, error) {
	if len(c.IDs) != 1 {
		return nil, NewUserErr("This method expects exactly one unit of measure record.")
	}
	if len(args) < 1 {
		return nil, NewUserErr("Missing target unit of measure argument.")
	}
	toID, ok := argID(args[0])
	if !ok {
		return nil, NewUserErr("Invalid target unit of measure %v.", args[0])
	}
	from, err := loadUnit(c.Env, c.IDs[0])
	if err != nil {
		return nil, err
	}
	to, err := loadUnit(c.Env, toID)
	if err != nil {
		return nil, err
	}
	return from.categoryID == to.categoryID, nil
}
