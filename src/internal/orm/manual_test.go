package orm

import (
	"reflect"
	"strings"
	"testing"
)

// manualRegistry builds a small module registry with res.partner and a
// delegating res.users (partner_id), mirroring the res.users -> res.partner
// _inherits relation used by the manual-delegation tests.
func manualRegistry(t *testing.T) *Registry {
	t.Helper()
	base := &Module{Name: "base", Models: []ModelDef{
		{Name: "res.partner", Fields: []FieldDef{
			{Name: "name", Type: "char"},
			{Name: "email", Type: "char"},
		}},
		{
			Name: "res.users",
			Fields: []FieldDef{
				{Name: "login", Type: "char"},
				{Name: "partner_id", Type: "many2one", Attrs: Attrs{
					"comodel": "res.partner", "required": true, "ondelete": "cascade",
				}},
			},
			Delegates: map[string]string{"res.partner": "partner_id"},
		},
	}}
	reg, err := LoadRegistry(map[string]*Module{"base": base}, []string{"base"})
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestApplyManualModelAndFields(t *testing.T) {
	reg := manualRegistry(t)
	env := NewEnvironment(reg)

	spec := ManualSpec{
		Models: []ManualModel{
			{
				Name:  "x_tag",
				Label: "Tag",
				Fields: []ManualField{
					{Name: "name", Type: "char", Label: "Name", Required: true},
					{Name: "x_active", Type: "boolean", Default: true},
				},
			},
			{
				Name:  "x_ticket",
				Label: "Ticket",
				Fields: []ManualField{
					{Name: "name", Type: "char", Label: "Title", Required: true},
					{Name: "x_qty", Type: "integer", Default: 3},
					{Name: "x_state", Type: "selection", Selection: []string{"open", "done"}, Default: "open"},
					{Name: "x_done", Type: "boolean", Label: "Done"},
					{Name: "x_note", Type: "text"},
					{Name: "x_tag_id", Type: "many2one", Comodel: "x_tag"},
				},
			},
		},
		Fields: []ManualFieldRef{
			{Model: "res.partner", Field: ManualField{Name: "x_code", Type: "char", Label: "Code"}},
		},
	}
	if err := reg.ApplyManual(spec); err != nil {
		t.Fatalf("ApplyManual: %v", err)
	}

	// Composed metadata: new models carry audit fields too.
	ticket := reg.Models["x_ticket"]
	if ticket == nil {
		t.Fatal("x_ticket was not created")
	}
	for _, fn := range []string{"name", "x_qty", "x_state", "x_done", "x_note", "x_tag_id",
		"create_uid", "write_uid", "create_date", "write_date"} {
		if ticket.Fields[fn] == nil {
			t.Fatalf("x_ticket missing field %q", fn)
		}
	}
	if got, _ := ticket.Fields["x_state"].Attrs["selection"].([]string); !reflect.DeepEqual(got, []string{"open", "done"}) {
		t.Fatalf("selection = %v", got)
	}
	if ticket.Fields["x_state"].Attrs["string"] != nil {
		t.Fatalf("empty label should not set string attr: %v", ticket.Fields["x_state"].Attrs)
	}
	if ticket.Fields["name"].Attrs["string"] != "Title" {
		t.Fatalf("label not mapped: %v", ticket.Fields["name"].Attrs)
	}
	if ticket.Fields["x_qty"].Attrs["default"] != 3 {
		t.Fatalf("default = %v", ticket.Fields["x_qty"].Attrs["default"])
	}

	// CRUD on the manual model through the ordinary engine.
	tagID, err := env.Create("x_tag", Attrs{"name": "Urgent"})
	if err != nil {
		t.Fatal(err)
	}
	tid, err := env.Create("x_ticket", Attrs{"name": "Fix printer", "x_state": "open", "x_tag_id": tagID})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if got := env.Read("x_ticket", tid, "name"); got != "Fix printer" {
		t.Fatalf("name = %v", got)
	}
	if got := env.DisplayName("x_ticket", tid); got != "Fix printer" {
		t.Fatalf("DisplayName = %q", got)
	}
	if got := env.Read("x_ticket", tid, "x_qty"); got != 3 {
		t.Fatalf("default x_qty = %v", got)
	}
	if v, err := env.FieldValue("x_ticket", tid, "x_tag_id"); err != nil ||
		!reflect.DeepEqual(v, []any{tagID, "Urgent"}) {
		t.Fatalf("FieldValue(x_tag_id) = %#v, %v", v, err)
	}
	if ids, err := env.SearchDomain("x_ticket", []any{[]any{"x_tag_id", "=", tagID}}); err != nil ||
		!reflect.DeepEqual(ids, []int{tid}) {
		t.Fatalf("SearchDomain = %v, %v", ids, err)
	}

	// Manual field added to an existing model, plus propagation to a
	// delegating host through _inherits.
	if reg.Models["res.partner"].Fields["x_code"] == nil {
		t.Fatal("res.partner missing x_code")
	}
	proxy := reg.Models["res.users"].Fields["x_code"]
	if proxy == nil || proxy.DelegatedFrom != "res.partner" || proxy.DelegatedField != "partner_id" {
		t.Fatalf("res.users x_code proxy = %+v", proxy)
	}
	uid, err := env.Create("res.users", Attrs{
		"login": "alice", "name": "Alice", "x_code": "VIP",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("res.users", uid, "x_code"); got != "VIP" {
		t.Fatalf("delegated manual read via host = %v", got)
	}
	if got := env.Read("res.users", uid, "name"); got != "Alice" {
		t.Fatalf("delegated name via host = %v", got)
	}
	if ids, err := env.SearchDomain("res.users", []any{[]any{"x_code", "=", "VIP"}}); err != nil ||
		!reflect.DeepEqual(ids, []int{uid}) {
		t.Fatalf("delegated SearchDomain = %v, %v", ids, err)
	}
	// Writing the delegated manual field through the host routes to partner.
	if err := env.Write("res.users", []int{uid}, Attrs{"x_code": "GOLD"}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	partnerID, _ := ToInt(env.Read("res.users", uid, "partner_id"))
	if got := env.Read("res.partner", partnerID, "x_code"); got != "GOLD" {
		t.Fatalf("write through host did not reach delegate: %v", got)
	}
}

func TestApplyManualDelegationOnManualModel(t *testing.T) {
	reg := manualRegistry(t)
	spec := ManualSpec{Models: []ManualModel{
		{
			Name: "x_customer",
			Fields: []ManualField{
				{Name: "name", Type: "char", Required: true},
				{Name: "x_kind", Type: "selection", Selection: []string{"person", "company"}},
			},
		},
		{
			Name:      "x_account",
			Delegates: map[string]string{"x_customer": "customer_id"},
			Fields:    []ManualField{{Name: "x_code", Type: "char"}},
		},
	}}
	if err := reg.ApplyManual(spec); err != nil {
		t.Fatalf("ApplyManual: %v", err)
	}
	account := reg.Models["x_account"]
	if account == nil {
		t.Fatal("x_account missing")
	}
	link := account.Fields["customer_id"]
	if link == nil || link.Type != "many2one" || link.Attrs["comodel"] != "x_customer" ||
		link.Attrs["required"] != true || link.Attrs["ondelete"] != "cascade" {
		t.Fatalf("auto delegate link = %+v", link)
	}
	if proxy := account.Fields["name"]; proxy == nil || proxy.DelegatedFrom != "x_customer" {
		t.Fatalf("x_account name proxy = %+v", proxy)
	}
	if proxy := account.Fields["x_kind"]; proxy == nil || proxy.DelegatedFrom != "x_customer" {
		t.Fatalf("x_account x_kind proxy = %+v", proxy)
	}

	env := NewEnvironment(reg)
	id, err := env.Create("x_account", Attrs{"name": "ACME", "x_code": "A1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("x_account", id, "name"); got != "ACME" {
		t.Fatalf("delegated manual model read = %v", got)
	}
	if got := env.DisplayName("x_account", id); got != "ACME" {
		t.Fatalf("DisplayName = %q", got)
	}
}

func TestApplyManualValidation(t *testing.T) {
	baseSpec := func() ManualSpec {
		return ManualSpec{Models: []ManualModel{{
			Name:   "x_ok",
			Fields: []ManualField{{Name: "name", Type: "char"}},
		}}}
	}
	cases := []struct {
		name string
		spec func() ManualSpec
		want string
	}{
		{"bad model name", func() ManualSpec {
			return ManualSpec{Models: []ManualModel{{Name: "ticket"}}}
		}, "technical name must match"},
		{"existing model", func() ManualSpec {
			return ManualSpec{Models: []ManualModel{{Name: "res.partner"}}}
		}, "already exists"},
		{"duplicate model", func() ManualSpec {
			return ManualSpec{Models: []ManualModel{{Name: "x_dup"}, {Name: "x_dup"}}}
		}, "declared twice"},
		{"bad field name", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "title", Type: "char"})
			return s
		}, "technical name must match"},
		{"unsupported type", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_blob", Type: "binary"})
			return s
		}, "unsupported type"},
		{"empty selection", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_sel", Type: "selection"})
			return s
		}, "selection requires"},
		{"m2o missing comodel", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_ref", Type: "many2one"})
			return s
		}, "requires a comodel"},
		{"m2o unknown comodel", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_ref", Type: "many2one", Comodel: "x_nope"})
			return s
		}, "unknown comodel"},
		{"o2m missing inverse", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_children", Type: "one2many", Comodel: "x_ok"})
			return s
		}, "requires comodel and inverse"},
		{"o2m inverse missing", func() ManualSpec {
			return ManualSpec{Models: []ManualModel{
				{Name: "x_a", Fields: []ManualField{{Name: "name", Type: "char"}}},
				{Name: "x_b", Fields: []ManualField{{Name: "x_as", Type: "one2many", Comodel: "x_a", Inverse: "x_parent_id"}}},
			}}
		}, "inverse field \"x_parent_id\" not found"},
		{"o2m inverse wrong type", func() ManualSpec {
			return ManualSpec{Models: []ManualModel{
				{Name: "x_a", Fields: []ManualField{{Name: "x_parent_id", Type: "char"}}},
				{Name: "x_b", Fields: []ManualField{{Name: "x_as", Type: "one2many", Comodel: "x_a", Inverse: "x_parent_id"}}},
			}}
		}, "must be many2one"},
		{"o2m inverse wrong comodel", func() ManualSpec {
			return ManualSpec{Models: []ManualModel{
				{Name: "x_a", Fields: []ManualField{{Name: "x_parent_id", Type: "many2one", Comodel: "res.partner"}}},
				{Name: "x_b", Fields: []ManualField{{Name: "x_as", Type: "one2many", Comodel: "x_a", Inverse: "x_parent_id"}}},
			}}
		}, "must be many2one to x_b"},
		{"m2m unknown comodel", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_tags", Type: "many2many", Comodel: "x_missing"})
			return s
		}, "unknown comodel"},
		{"boolean default wrong type", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_flag", Type: "boolean", Default: "yes"})
			return s
		}, "boolean default must be bool"},
		{"integer default wrong type", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{Name: "x_num", Type: "integer", Default: "nope"})
			return s
		}, "integer default must be numeric"},
		{"selection default outside options", func() ManualSpec {
			s := baseSpec()
			s.Models[0].Fields = append(s.Models[0].Fields, ManualField{
				Name: "x_sel", Type: "selection", Selection: []string{"a", "b"}, Default: "c",
			})
			return s
		}, "is not one of"},
		{"unknown ref model", func() ManualSpec {
			return ManualSpec{Fields: []ManualFieldRef{{Model: "no.such", Field: ManualField{Name: "x_a", Type: "char"}}}}
		}, "unknown model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := manualRegistry(t)
			err := reg.ApplyManual(tc.spec())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
			if reg.Models["x_ok"] != nil {
				t.Fatal("registry mutated on failed validation")
			}
		})
	}

	t.Run("collision with existing field", func(t *testing.T) {
		reg := manualRegistry(t)
		err := reg.ApplyManual(ManualSpec{Fields: []ManualFieldRef{
			{Model: "res.partner", Field: ManualField{Name: "x_code", Type: "char"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		err = reg.ApplyManual(ManualSpec{Fields: []ManualFieldRef{
			{Model: "res.partner", Field: ManualField{Name: "x_code", Type: "char"}},
		}})
		if err == nil || !strings.Contains(err.Error(), "already exists on res.partner") {
			t.Fatalf("duplicate field err = %v", err)
		}
	})

	t.Run("collision with delegated proxy", func(t *testing.T) {
		reg := manualRegistry(t)
		if err := reg.ApplyManual(ManualSpec{Fields: []ManualFieldRef{
			{Model: "res.partner", Field: ManualField{Name: "x_code", Type: "char"}},
		}}); err != nil {
			t.Fatal(err)
		}
		// res.users inherited x_code as a proxy from res.partner; a manual
		// field with that name on the host would silently shadow it.
		err := reg.ApplyManual(ManualSpec{Fields: []ManualFieldRef{
			{Model: "res.users", Field: ManualField{Name: "x_code", Type: "char"}},
		}})
		if err == nil || !strings.Contains(err.Error(), "already exists on res.users") {
			t.Fatalf("proxy collision err = %v", err)
		}
	})

	t.Run("delegation cycle rejected before mutation", func(t *testing.T) {
		reg := manualRegistry(t)
		spec := ManualSpec{Models: []ManualModel{
			{Name: "x_node", Fields: []ManualField{{Name: "name", Type: "char"}},
				Delegates: map[string]string{"x_other": "x_other_id"}},
			{Name: "x_other", Fields: []ManualField{{Name: "name", Type: "char"}},
				Delegates: map[string]string{"x_node": "x_node_id"}},
		}}
		err := reg.ApplyManual(spec)
		if err == nil || !strings.Contains(err.Error(), "delegation cycle") {
			t.Fatalf("err = %v", err)
		}
		if reg.Models["x_node"] != nil || reg.Models["x_other"] != nil {
			t.Fatal("registry mutated on delegation cycle")
		}
	})

	t.Run("delegation link field validated", func(t *testing.T) {
		reg := manualRegistry(t)
		spec := ManualSpec{Models: []ManualModel{{
			Name:      "x_child",
			Fields:    []ManualField{{Name: "x_parent_id", Type: "char"}},
			Delegates: map[string]string{"x_ok": "x_parent_id"},
			// x_ok is not defined, so the delegate model check fires first.
		}}}
		err := reg.ApplyManual(spec)
		if err == nil || !strings.Contains(err.Error(), "delegates unknown model") {
			t.Fatalf("err = %v", err)
		}
	})
}
