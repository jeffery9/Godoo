package uom

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"godoo/internal/addons/base"
	"godoo/internal/orm"
)

func testEnv(t *testing.T) *orm.Env {
	t.Helper()
	reg, err := orm.LoadRegistry(map[string]*orm.Module{
		"base": base.Module(), "uom": Module(),
	}, []string{"uom"})
	if err != nil {
		t.Fatal(err)
	}
	return orm.NewEnvironment(reg)
}

func approx(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestModuleShapeAndDefaults(t *testing.T) {
	env := testEnv(t)
	m := env.Reg.Models["uom.uom"]
	if m == nil {
		t.Fatal("uom.uom model missing")
	}
	for _, fn := range []string{"name", "category_id", "uom_type", "factor", "factor_inv", "rounding", "active"} {
		if m.Fields[fn] == nil {
			t.Fatalf("uom.uom.%s missing", fn)
		}
	}
	if got := m.MethodChain("_compute_quantity"); len(got) != 1 {
		t.Fatalf("_compute_quantity chain = %v", got)
	}
	for _, name := range []string{"_compute_price", "_has_common_reference"} {
		if got := m.MethodChain(name); len(got) != 1 {
			t.Fatalf("%s chain = %v", name, got)
		}
	}
	if _, ok := env.Reg.Models["uom.category"].Fields["uom_ids"]; !ok {
		t.Fatal("uom.category.uom_ids missing")
	}

	cat, err := env.Create("uom.category", orm.Attrs{"name": "Test"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := env.Create("uom.uom", orm.Attrs{"name": "Piece", "category_id": cat})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("uom.uom", u, "uom_type"); got != "reference" {
		t.Fatalf("default uom_type = %v, want reference", got)
	}
	if got := orm.ToFloat(env.Read("uom.uom", u, "factor")); got != 1.0 {
		t.Fatalf("default factor = %v, want 1", got)
	}
	if got := orm.ToFloat(env.Read("uom.uom", u, "factor_inv")); got != 1.0 {
		t.Fatalf("factor_inv = %v, want 1", got)
	}
	if got := orm.ToFloat(env.Read("uom.uom", u, "rounding")); got != 0.01 {
		t.Fatalf("default rounding = %v, want 0.01", got)
	}
	if got := env.Read("uom.uom", u, "active"); got != true {
		t.Fatalf("default active = %v, want true", got)
	}
	if ids := env.Reg.Models["uom.category"].Fields["uom_ids"]; ids == nil {
		t.Fatal("uom.category.uom_ids not resolvable")
	}
	rec := orm.Rec{Env: env, Model: "uom.category", ID: cat}
	if got := len(rec.Rel("uom_ids")); got != 1 {
		t.Fatalf("category uom_ids = %d, want 1", got)
	}
}

func TestUOMConversionAndPrice(t *testing.T) {
	env := testEnv(t)
	cat, err := env.Create("uom.category", orm.Attrs{"name": "Unit"})
	if err != nil {
		t.Fatal(err)
	}
	units, err := env.Create("uom.uom", orm.Attrs{
		"name": "Units", "category_id": cat, "uom_type": "reference", "factor": 1.0, "rounding": 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	dozens, err := env.Create("uom.uom", orm.Attrs{
		"name": "Dozens", "category_id": cat, "uom_type": "bigger", "factor": 12.0, "rounding": 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Round category: 1 reference unit = 1, bigger unit = 3 reference units.
	rcat, err := env.Create("uom.category", orm.Attrs{"name": "Pack"})
	if err != nil {
		t.Fatal(err)
	}
	one, err := env.Create("uom.uom", orm.Attrs{
		"name": "One", "category_id": rcat, "uom_type": "reference", "factor": 1.0, "rounding": 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	pack3, err := env.Create("uom.uom", orm.Attrs{
		"name": "Pack3", "category_id": rcat, "uom_type": "bigger", "factor": 3.0, "rounding": 0.05,
	})
	if err != nil {
		t.Fatal(err)
	}
	wcat, err := env.Create("uom.category", orm.Attrs{"name": "Weight"})
	if err != nil {
		t.Fatal(err)
	}
	kg, err := env.Create("uom.uom", orm.Attrs{
		"name": "Kilograms", "category_id": wcat, "uom_type": "reference", "factor": 1.0, "rounding": 0.001,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := orm.ToFloat(env.Read("uom.uom", dozens, "factor_inv")); !approx(got, 1.0/12.0) {
		t.Fatalf("Dozen factor_inv = %v, want 1/12", got)
	}

	// 2 Dozens -> 24 Units; 24 Units -> 2 Dozens.
	q, err := ConvertQuantity(env, dozens, units, 2, true)
	if err != nil || !approx(q, 24) {
		t.Fatalf("2 Dozens -> Units = %v, %v; want 24", q, err)
	}
	q, err = ConvertQuantity(env, units, dozens, 24, true)
	if err != nil || !approx(q, 2) {
		t.Fatalf("24 Units -> Dozens = %v, %v; want 2", q, err)
	}
	// Via the RPC method surface.
	got, err := env.Invoke("uom.uom", []int{dozens}, "_compute_quantity", 2.0, units)
	if err != nil || !approx(orm.ToFloat(got), 24) {
		t.Fatalf("_compute_quantity = %v, %v; want 24", got, err)
	}

	// Rounding to the target unit's precision (Pack3 rounding 0.05):
	// 1 One = 1/3 Pack3 ~ 0.3333 -> 0.35 rounded, 1/3 unrounded.
	q, err = ConvertQuantity(env, one, pack3, 1, true)
	if err != nil || !approx(q, 0.35) {
		t.Fatalf("rounded One -> Pack3 = %v, %v; want 0.35", q, err)
	}
	q, err = ConvertQuantity(env, one, pack3, 1, false)
	if err != nil || !approx(q, 1.0/3.0) {
		t.Fatalf("unrounded One -> Pack3 = %v, %v; want 1/3", q, err)
	}
	got, err = env.Invoke("uom.uom", []int{one}, "_compute_quantity", 1.0, pack3, false)
	if err != nil || !approx(orm.ToFloat(got), 1.0/3.0) {
		t.Fatalf("_compute_quantity(round=false) = %v, %v; want 1/3", got, err)
	}

	// Price conversion: 24 per Dozen = 2 per Unit; 2 per Unit = 24 per Dozen.
	p, err := ConvertPrice(env, dozens, units, 24)
	if err != nil || !approx(p, 2) {
		t.Fatalf("price Dozen -> Units = %v, %v; want 2", p, err)
	}
	p, err = ConvertPrice(env, units, dozens, 2)
	if err != nil || !approx(p, 24) {
		t.Fatalf("price Units -> Dozen = %v, %v; want 24", p, err)
	}
	got, err = env.Invoke("uom.uom", []int{units}, "_compute_price", 2.0, dozens)
	if err != nil || !approx(orm.ToFloat(got), 24) {
		t.Fatalf("_compute_price = %v, %v; want 24", got, err)
	}

	// Same-category check and incompatible-category rejection.
	same, err := env.Invoke("uom.uom", []int{units}, "_has_common_reference", dozens)
	if err != nil || same != true {
		t.Fatalf("_has_common_reference(Units, Dozens) = %v, %v; want true", same, err)
	}
	same, err = env.Invoke("uom.uom", []int{units}, "_has_common_reference", kg)
	if err != nil || same != false {
		t.Fatalf("_has_common_reference(Units, Kilograms) = %v, %v; want false", same, err)
	}
	if _, err := ConvertQuantity(env, units, kg, 1, true); err == nil {
		t.Fatal("Units -> Kilograms must fail: different categories")
	}
	if _, err := env.Invoke("uom.uom", []int{units}, "_compute_price", 1.0, kg); err == nil {
		t.Fatal("_compute_price across categories must fail")
	}
	if _, err := ConvertQuantity(env, units, 9999, 1, true); err == nil {
		t.Fatal("conversion to missing unit must fail")
	}
	if _, err := env.Invoke("uom.uom", []int{units}, "_compute_quantity", 1.0); err == nil {
		t.Fatal("_compute_quantity missing target must fail")
	}
}

func TestUOMConstraints(t *testing.T) {
	cases := []struct {
		name string
		run  func(env *orm.Env) error
		want string
	}{
		{
			name: "reference factor must be 1",
			run: func(env *orm.Env) error {
				cat, _ := env.Create("uom.category", orm.Attrs{"name": "C"})
				if _, err := env.Create("uom.uom", orm.Attrs{
					"name": "Ref", "category_id": cat, "uom_type": "reference", "factor": 2.0,
				}); err != nil {
					return err
				}
				return env.Flush()
			},
			want: "reference unit",
		},
		{
			name: "factor must be positive",
			run: func(env *orm.Env) error {
				cat, _ := env.Create("uom.category", orm.Attrs{"name": "C"})
				if _, err := env.Create("uom.uom", orm.Attrs{
					"name": "Zero", "category_id": cat, "uom_type": "smaller", "factor": 0.0,
				}); err != nil {
					return err
				}
				return env.Flush()
			},
			want: "strictly positive",
		},
		{
			name: "rounding must be positive",
			run: func(env *orm.Env) error {
				cat, _ := env.Create("uom.category", orm.Attrs{"name": "C"})
				if _, err := env.Create("uom.uom", orm.Attrs{
					"name": "NoRound", "category_id": cat, "uom_type": "bigger", "factor": 2.0, "rounding": 0.0,
				}); err != nil {
					return err
				}
				return env.Flush()
			},
			want: "rounding precision",
		},
		{
			name: "only one reference per category",
			run: func(env *orm.Env) error {
				cat, _ := env.Create("uom.category", orm.Attrs{"name": "C"})
				first, err := env.Create("uom.uom", orm.Attrs{
					"name": "First", "category_id": cat, "uom_type": "reference", "factor": 1.0,
				})
				if err != nil {
					return err
				}
				if err := env.Flush(); err != nil {
					return err
				}
				_ = first
				if _, err := env.Create("uom.uom", orm.Attrs{
					"name": "Second", "category_id": cat, "uom_type": "reference", "factor": 1.0,
				}); err != nil {
					return err
				}
				return env.Flush()
			},
			want: "Only one reference",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(testEnv(t))
			if err == nil {
				t.Fatalf("expected constraint error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestUOMSeedIdempotent(t *testing.T) {
	env := testEnv(t)
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	counts := func() (int, int) {
		return len(env.Store.All("uom.category")), len(env.Store.All("uom.uom"))
	}
	cats, units := counts()
	if cats != 5 || units != 14 {
		t.Fatalf("seed counts = %d categories, %d units; want %d, %d",
			cats, units, 5, 14)
	}
	unitsID := DefaultUnitID(env, "Units", "Unit")
	dozensID := DefaultUnitID(env, "Dozens", "Unit")
	if unitsID == 0 || dozensID == 0 {
		t.Fatalf("seeded Units/Dozens lookup failed: %d %d", unitsID, dozensID)
	}
	q, err := ConvertQuantity(env, dozensID, unitsID, 3, true)
	if err != nil || !approx(q, 36) {
		t.Fatalf("seeded 3 Dozens -> Units = %v, %v; want 36", q, err)
	}
	kgID := DefaultUnitID(env, "Kilograms", "Weight")
	gID := DefaultUnitID(env, "Grams", "Weight")
	if q, err := ConvertQuantity(env, kgID, gID, 2, true); err != nil || !approx(q, 2000) {
		t.Fatalf("seeded 2 Kilograms -> Grams = %v, %v; want 2000", q, err)
	}
	// Fallback by category when the name is unknown.
	if got := DefaultUnitID(env, "Unknown", "Weight"); got != kgID {
		t.Fatalf("DefaultUnitID fallback = %d, want reference %d", got, kgID)
	}
	if got := DefaultUnitID(env, "Unknown", "NoSuchCategory"); got != 0 {
		t.Fatalf("DefaultUnitID unknown category = %d, want 0", got)
	}

	// Seed also owns the uom.uom views and the Units of Measure action.
	if got := len(env.Store.All("ir.ui.view")); got != 3 {
		t.Fatalf("seeded uom views = %d, want 3", got)
	}
	for _, name := range []string{"uom.uom.list", "uom.uom.form", "uom.uom.search"} {
		if ids := env.Store.Search("ir.ui.view", "name", name); len(ids) != 1 {
			t.Fatalf("seeded view %q = %v, want 1", name, ids)
		}
	}
	actionIDs := env.Store.Search("ir.actions.act_window", "name", "Units of Measure")
	if len(actionIDs) != 1 {
		t.Fatalf("seeded uom action = %v, want 1", actionIDs)
	}
	if got := env.Read("ir.actions.act_window", actionIDs[0], "res_model"); got != "uom.uom" {
		t.Fatalf("seeded uom action res_model = %v, want uom.uom", got)
	}
	menuIDs := env.Store.Search("ir.ui.menu", "name", "Units of Measure")
	if len(menuIDs) != 1 {
		t.Fatalf("seeded uom menu = %v, want 1", menuIDs)
	}
	if rec, _ := env.Store.Get("ir.ui.menu", menuIDs[0]); rec["action"] != fmt.Sprintf("ir.actions.act_window,%d", actionIDs[0]) {
		t.Fatalf("seeded uom menu action = %v", rec["action"])
	}

	// Second run is idempotent: no duplicate categories/units/views/actions.
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	cats2, units2 := counts()
	if cats2 != cats || units2 != units {
		t.Fatalf("after re-seed counts = %d, %d; want %d, %d", cats2, units2, cats, units)
	}
	if got := len(env.Store.All("ir.ui.view")); got != 3 {
		t.Fatalf("uom views after re-seed = %d, want 3", got)
	}
	if got := len(env.Store.All("ir.actions.act_window")); got != 1 {
		t.Fatalf("uom actions after re-seed = %d, want 1", got)
	}
	if got := len(env.Store.All("ir.ui.menu")); got != 1 {
		t.Fatalf("uom menus after re-seed = %d, want 1", got)
	}
}
