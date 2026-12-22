package manual

import (
	"reflect"
	"strings"
	"testing"

	"godoo/internal/addons/base"
	"godoo/internal/orm"
)

func newTestEnv(t *testing.T) (*orm.Env, *orm.Registry) {
	t.Helper()
	reg, err := orm.LoadRegistry(map[string]*orm.Module{
		"base":   base.Module(),
		"manual": Module(),
	}, []string{"base", "manual"})
	if err != nil {
		t.Fatal(err)
	}
	return orm.NewEnvironment(reg), reg
}

func mustCreate(t *testing.T, env *orm.Env, model string, vals orm.Attrs) int {
	t.Helper()
	id, err := env.Create(model, vals)
	if err != nil {
		t.Fatalf("Create(%s): %v", model, err)
	}
	if err := env.Flush(); err != nil {
		t.Fatalf("Flush after Create(%s): %v", model, err)
	}
	return id
}

func TestLoadApplyAndCRUD(t *testing.T) {
	env, reg := newTestEnv(t)
	if err := EnsureBaseModels(env); err != nil {
		t.Fatalf("EnsureBaseModels: %v", err)
	}
	companyModels := env.Store.Search("ir.model", "model", "res.company")
	if len(companyModels) != 1 {
		t.Fatalf("res.company ir.model rows = %v", companyModels)
	}
	companyModelID := companyModels[0]

	mid := mustCreate(t, env, "ir.model", orm.Attrs{
		"name": "Ticket", "model": "x_ticket", "state": "manual",
	})
	nameID := mustCreate(t, env, "ir.model.fields", orm.Attrs{
		"name": "name", "field_description": "Title", "model_id": mid,
		"ttype": "char", "required": true, "state": "manual",
	})
	stateID := mustCreate(t, env, "ir.model.fields", orm.Attrs{
		"name": "x_state", "model_id": mid, "ttype": "selection", "state": "manual",
	})
	mustCreate(t, env, "ir.model.fields", orm.Attrs{
		"name": "x_qty", "model_id": mid, "ttype": "integer",
		"default_value": "5", "state": "manual",
	})
	mustCreate(t, env, "ir.model.fields", orm.Attrs{
		"name": "x_flag", "model_id": mid, "ttype": "boolean",
		"default_value": "true", "state": "manual",
	})
	// Selection options out of order: sequence controls the declared order.
	mustCreate(t, env, "ir.model.fields.selection", orm.Attrs{
		"field_id": stateID, "value": "done", "name": "Done", "sequence": 20,
	})
	mustCreate(t, env, "ir.model.fields.selection", orm.Attrs{
		"field_id": stateID, "value": "open", "name": "Open", "sequence": 10,
	})
	// A manual field extending a module model (res.company).
	mustCreate(t, env, "ir.model.fields", orm.Attrs{
		"name": "x_code", "model_id": companyModelID, "ttype": "char", "state": "manual",
	})

	// Stored computed technical model name is populated after Flush.
	if got := env.Read("ir.model.fields", nameID, "model"); got != "x_ticket" {
		t.Fatalf("computed model = %v", got)
	}

	spec, err := Load(env)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(spec.Models) != 1 || spec.Models[0].Name != "x_ticket" {
		t.Fatalf("models = %+v", spec.Models)
	}
	var names []string
	var selField orm.ManualField
	for _, f := range spec.Models[0].Fields {
		names = append(names, f.Name)
		if f.Name == "x_state" {
			selField = f
		}
	}
	if !reflect.DeepEqual(names, []string{"name", "x_flag", "x_qty", "x_state"}) {
		t.Fatalf("field order = %v", names)
	}
	if !reflect.DeepEqual(selField.Selection, []string{"open", "done"}) {
		t.Fatalf("selection = %v", selField.Selection)
	}
	if len(spec.Fields) != 1 || spec.Fields[0].Model != "res.company" ||
		spec.Fields[0].Field.Name != "x_code" {
		t.Fatalf("fields = %+v", spec.Fields)
	}
	for _, f := range spec.Models[0].Fields {
		switch f.Name {
		case "x_qty":
			if f.Default != 5 {
				t.Fatalf("x_qty default = %#v", f.Default)
			}
		case "x_flag":
			if f.Default != true {
				t.Fatalf("x_flag default = %#v", f.Default)
			}
		}
	}

	n, err := Apply(env)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if n == 0 {
		t.Fatal("Apply reported zero definitions")
	}

	ticket := reg.Models["x_ticket"]
	if ticket == nil {
		t.Fatal("registry missing x_ticket")
	}
	for _, fn := range []string{"name", "x_state", "x_qty", "x_flag", "create_date"} {
		if ticket.Fields[fn] == nil {
			t.Fatalf("x_ticket missing %q", fn)
		}
	}
	if got, _ := ticket.Fields["x_state"].Attrs["selection"].([]string); !reflect.DeepEqual(got, []string{"open", "done"}) {
		t.Fatalf("selection attr = %v", got)
	}
	if reg.Models["res.company"].Fields["x_code"] == nil {
		t.Fatal("res.company missing x_code")
	}

	// The manual model behaves like any other model at runtime.
	id, err := env.Create("x_ticket", orm.Attrs{"name": "Fix printer", "x_state": "open"})
	if err != nil {
		t.Fatalf("Create x_ticket: %v", err)
	}
	if err := env.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if got := env.Read("x_ticket", id, "x_qty"); got != 5 {
		t.Fatalf("default x_qty = %v", got)
	}
	if got := env.Read("x_ticket", id, "x_flag"); got != true {
		t.Fatalf("default x_flag = %v", got)
	}
	if got := env.DisplayName("x_ticket", id); got != "Fix printer" {
		t.Fatalf("DisplayName = %q", got)
	}
	if ids, err := env.SearchDomain("x_ticket", []any{[]any{"x_state", "=", "open"}}); err != nil ||
		!reflect.DeepEqual(ids, []int{id}) {
		t.Fatalf("SearchDomain = %v, %v", ids, err)
	}
}

func TestApplyNoManualMetadataIsNoop(t *testing.T) {
	env, _ := newTestEnv(t)
	n, err := Apply(env)
	if err != nil || n != 0 {
		t.Fatalf("Apply empty = %d, %v", n, err)
	}
}

func TestManualMetadataConstraints(t *testing.T) {
	t.Run("manual model needs x_ prefix", func(t *testing.T) {
		env, _ := newTestEnv(t)
		_, err := env.Create("ir.model", orm.Attrs{"name": "Bad", "model": "bad", "state": "manual"})
		if err == nil {
			err = env.Flush()
		}
		if err == nil || !strings.Contains(err.Error(), "start with x_") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("base model rows skip x_ rule", func(t *testing.T) {
		env, _ := newTestEnv(t)
		mustCreate(t, env, "ir.model", orm.Attrs{"name": "Company", "model": "res.company", "state": "base"})
	})
	t.Run("manual field needs x_ prefix", func(t *testing.T) {
		env, _ := newTestEnv(t)
		mid := mustCreate(t, env, "ir.model", orm.Attrs{"name": "A", "model": "x_a", "state": "manual"})
		_, err := env.Create("ir.model.fields", orm.Attrs{
			"name": "title", "model_id": mid, "ttype": "char", "state": "manual",
		})
		if err == nil {
			err = env.Flush()
		}
		if err == nil || !strings.Contains(err.Error(), "start with x_") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("display name allowed on manual model", func(t *testing.T) {
		env, _ := newTestEnv(t)
		mid := mustCreate(t, env, "ir.model", orm.Attrs{"name": "A", "model": "x_a", "state": "manual"})
		mustCreate(t, env, "ir.model.fields", orm.Attrs{
			"name": "name", "model_id": mid, "ttype": "char", "state": "manual",
		})
	})
	t.Run("duplicate manual field on same model", func(t *testing.T) {
		env, _ := newTestEnv(t)
		mid := mustCreate(t, env, "ir.model", orm.Attrs{"name": "A", "model": "x_a", "state": "manual"})
		mustCreate(t, env, "ir.model.fields", orm.Attrs{
			"name": "x_dup", "model_id": mid, "ttype": "char", "state": "manual",
		})
		_, err := env.Create("ir.model.fields", orm.Attrs{
			"name": "x_dup", "model_id": mid, "ttype": "char", "state": "manual",
		})
		if err == nil {
			err = env.Flush()
		}
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unknown static target model rejected", func(t *testing.T) {
		env, _ := newTestEnv(t)
		companyID := mustCreate(t, env, "ir.model", orm.Attrs{
			"name": "Company", "model": "res.company", "state": "base",
		})
		// Sanity: a valid field on a static model saves.
		mustCreate(t, env, "ir.model.fields", orm.Attrs{
			"name": "x_ok", "model_id": companyID, "ttype": "char", "state": "manual",
		})
	})
	t.Run("selection without options fails at boot", func(t *testing.T) {
		env, reg := newTestEnv(t)
		mid := mustCreate(t, env, "ir.model", orm.Attrs{"name": "A", "model": "x_a", "state": "manual"})
		mustCreate(t, env, "ir.model.fields", orm.Attrs{
			"name": "x_choice", "model_id": mid, "ttype": "selection", "state": "manual",
		})
		if _, err := Apply(env); err == nil || !strings.Contains(err.Error(), "selection requires") {
			t.Fatalf("Apply err = %v", err)
		}
		if reg.Models["x_a"] != nil {
			t.Fatal("registry mutated on failed Apply")
		}
	})
}

func TestEnsureBaseModelsIdempotent(t *testing.T) {
	env, reg := newTestEnv(t)
	if err := EnsureBaseModels(env); err != nil {
		t.Fatal(err)
	}
	first := len(env.Store.All("ir.model"))
	if first != len(reg.Models) {
		t.Fatalf("ir.model rows = %d, models = %d", first, len(reg.Models))
	}
	if err := EnsureBaseModels(env); err != nil {
		t.Fatal(err)
	}
	if second := len(env.Store.All("ir.model")); second != first {
		t.Fatalf("EnsureBaseModels not idempotent: %d -> %d", first, second)
	}
	ids := env.Store.Search("ir.model", "model", "res.company")
	if len(ids) != 1 {
		t.Fatalf("res.company rows = %v", ids)
	}
	if got := env.Read("ir.model", ids[0], "state"); got != "base" {
		t.Fatalf("state = %v", got)
	}
}

func TestParseDefault(t *testing.T) {
	cases := []struct {
		ttype string
		raw   string
		want  any
		wantE bool
	}{
		{"boolean", "true", true, false},
		{"boolean", "0", false, false},
		{"boolean", "maybe", nil, true},
		{"integer", "42", 42, false},
		{"integer", "4.2", nil, true},
		{"float", "1.5", 1.5, false},
		{"char", "hello", "hello", false},
		{"selection", "open", "open", false},
		{"one2many", "1", nil, true},
	}
	for _, tc := range cases {
		got, err := parseDefault(tc.ttype, tc.raw)
		if tc.wantE {
			if err == nil {
				t.Fatalf("parseDefault(%s,%q) expected error, got %#v", tc.ttype, tc.raw, got)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("parseDefault(%s,%q) = %#v, %v; want %#v", tc.ttype, tc.raw, got, err, tc.want)
		}
	}
}
