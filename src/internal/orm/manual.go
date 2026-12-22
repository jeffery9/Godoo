package orm

// Manual models and fields: Odoo's ir.model / ir.model.fields records with
// state='manual', persisted as ordinary rows in the generic JSONB store and
// merged into the immutable registry at boot. Because records are JSONB
// maps, a manual field needs no DDL: validation is metadata composition
// here, and every runtime path (CRUD, domains, relations, fields_get)
// already interprets the composed model.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// ManualField describes one user-defined field stored as runtime metadata
// instead of Go code.
type ManualField struct {
	Name      string
	Type      string
	Label     string // field_description
	Comodel   string // relation for relational types
	Inverse   string // relation_field for one2many
	Required  bool
	Readonly  bool
	Selection []string
	Default   any
	Help      string
}

// ManualFieldRef attaches a manual field to an existing composed model.
type ManualFieldRef struct {
	Model string
	Field ManualField
}

// ManualModel describes one user-defined model (technical names start with
// x_, like Odoo's manual models). Fields live on the new model; fields for
// existing models go into ManualSpec.Fields.
type ManualModel struct {
	Name      string
	Label     string
	Fields    []ManualField
	Delegates map[string]string // _inherits: delegate model -> m2o field
}

// ManualSpec is the complete set of persisted manual definitions merged into
// a registry at boot.
type ManualSpec struct {
	Models []ManualModel
	Fields []ManualFieldRef
}

var manualIdent = regexp.MustCompile(`^x_[a-z][a-z0-9_]*$`)

var manualFieldTypes = map[string]bool{
	"char": true, "text": true, "integer": true, "float": true, "boolean": true,
	"date": true, "datetime": true, "selection": true,
	"many2one": true, "one2many": true, "many2many": true,
}

type stagedField struct {
	typ     string
	comodel string
}

// ApplyManual merges persisted manual definitions into the registry. It runs
// at boot before the server starts serving requests (the registry is shared
// without locking and must not be mutated concurrently with requests). Every
// definition is validated before any mutation happens.
func (r *Registry) ApplyManual(spec ManualSpec) error {
	if len(spec.Models) == 0 && len(spec.Fields) == 0 {
		return nil
	}

	// Stage 1: validate names and build the staged field map (existing
	// registry fields plus all manual fields) so relations can be checked
	// against the final composition before mutating anything.
	newModels := map[string]bool{}
	for _, mm := range spec.Models {
		if _, exists := r.Models[mm.Name]; exists {
			return fmt.Errorf("manual model %q: model already exists", mm.Name)
		}
		if !manualIdent.MatchString(mm.Name) {
			return fmt.Errorf("manual model %q: technical name must match %s", mm.Name, manualIdent)
		}
		if newModels[mm.Name] {
			return fmt.Errorf("manual model %q declared twice", mm.Name)
		}
		newModels[mm.Name] = true
	}

	staged := make(map[string]map[string]stagedField, len(r.Models)+len(spec.Models))
	for name, m := range r.Models {
		fs := make(map[string]stagedField, len(m.Fields))
		for fn, f := range m.Fields {
			co, _ := f.Attrs["comodel"].(string)
			fs[fn] = stagedField{typ: f.Type, comodel: co}
		}
		staged[name] = fs
	}
	for _, mm := range spec.Models {
		staged[mm.Name] = map[string]stagedField{}
	}

	addStaged := func(target string, mf ManualField) error {
		// Manual models get the conventional display field "name"; every
		// other manual field (and all fields added to existing models) must
		// carry the x_ prefix to avoid collisions with module fields.
		allowDisplayName := newModels[target] && mf.Name == "name"
		if !manualIdent.MatchString(mf.Name) && !allowDisplayName {
			return fmt.Errorf("field %q: technical name must match %s", mf.Name, manualIdent)
		}
		if isMagicField(mf.Name) {
			return fmt.Errorf("field %q is reserved", mf.Name)
		}
		if !manualFieldTypes[mf.Type] {
			return fmt.Errorf("field %q: unsupported type %q", mf.Name, mf.Type)
		}
		if _, exists := staged[target][mf.Name]; exists {
			return fmt.Errorf("field %q already exists on %s", mf.Name, target)
		}
		switch mf.Type {
		case "selection":
			if len(mf.Selection) == 0 {
				return fmt.Errorf("field %q: selection requires at least one value", mf.Name)
			}
		case "many2one", "many2many":
			if mf.Comodel == "" {
				return fmt.Errorf("field %q: %s requires a comodel", mf.Name, mf.Type)
			}
		case "one2many":
			if mf.Comodel == "" || mf.Inverse == "" {
				return fmt.Errorf("field %q: one2many requires comodel and inverse", mf.Name)
			}
		}
		if err := checkManualDefault(mf); err != nil {
			return fmt.Errorf("field %q: %w", mf.Name, err)
		}
		staged[target][mf.Name] = stagedField{typ: mf.Type, comodel: mf.Comodel}
		return nil
	}

	// Validate new-model fields and fields on existing models.
	for _, mm := range spec.Models {
		for _, mf := range mm.Fields {
			if err := addStaged(mm.Name, mf); err != nil {
				return fmt.Errorf("manual model %s: %w", mm.Name, err)
			}
		}
	}
	for _, ref := range spec.Fields {
		if _, exists := r.Models[ref.Model]; !exists && !newModels[ref.Model] {
			return fmt.Errorf("manual field %s.%s: unknown model %q", ref.Model, ref.Field.Name, ref.Model)
		}
		if err := addStaged(ref.Model, ref.Field); err != nil {
			return fmt.Errorf("manual field %s.%s: %w", ref.Model, ref.Field.Name, err)
		}
	}

	// Stage 2: relation validation against the full staged schema.
	checkRelation := func(target string, mf ManualField) error {
		switch mf.Type {
		case "many2one", "many2many":
			if _, ok := staged[mf.Comodel]; !ok {
				return fmt.Errorf("%s.%s: unknown comodel %q", target, mf.Name, mf.Comodel)
			}
		case "one2many":
			coFields, ok := staged[mf.Comodel]
			if !ok {
				return fmt.Errorf("%s.%s: unknown comodel %q", target, mf.Name, mf.Comodel)
			}
			inv, ok := coFields[mf.Inverse]
			if !ok {
				return fmt.Errorf("%s.%s: inverse field %q not found on %s", target, mf.Name, mf.Inverse, mf.Comodel)
			}
			if inv.typ != "many2one" || inv.comodel != target {
				return fmt.Errorf("%s.%s: inverse %s.%s must be many2one to %s",
					target, mf.Name, mf.Comodel, mf.Inverse, target)
			}
		}
		return nil
	}
	for _, mm := range spec.Models {
		for _, mf := range mm.Fields {
			if err := checkRelation(mm.Name, mf); err != nil {
				return err
			}
		}
	}
	for _, ref := range spec.Fields {
		if err := checkRelation(ref.Model, ref.Field); err != nil {
			return err
		}
	}

	// Stage 3: validate delegates and detect delegation cycles before
	// mutating the registry.
	delegates := map[string]map[string]string{}
	for name, m := range r.Models {
		if del := m.Delegations(); len(del) > 0 {
			delegates[name] = del
		}
	}
	for _, mm := range spec.Models {
		fieldsByName := map[string]ManualField{}
		for _, mf := range mm.Fields {
			fieldsByName[mf.Name] = mf
		}
		for delModel, m2o := range mm.Delegates {
			if delModel == "" || m2o == "" {
				return fmt.Errorf("manual model %s: invalid delegate %q -> %q", mm.Name, delModel, m2o)
			}
			if _, ok := staged[delModel]; !ok {
				return fmt.Errorf("manual model %s: delegates unknown model %q", mm.Name, delModel)
			}
			if mf, declared := fieldsByName[m2o]; declared {
				if mf.Type != "many2one" || mf.Comodel != delModel {
					return fmt.Errorf("manual model %s: delegation field %q must be many2one to %q",
						mm.Name, m2o, delModel)
				}
			}
		}
		if len(mm.Delegates) > 0 {
			delegates[mm.Name] = mm.Delegates
		}
	}
	if err := checkDelegationCycles(delegates); err != nil {
		return err
	}

	// Stage 4: mutate. New models first, then their delegation links, then
	// fields added to existing models; finally rebuild derived indexes.
	manualMod := &Module{Name: "manual"}
	for _, mm := range spec.Models {
		defs := make([]FieldDef, 0, len(mm.Fields))
		for _, mf := range mm.Fields {
			defs = append(defs, manualFieldDef(mf))
		}
		for _, m2o := range mm.Delegates {
			for i := range defs {
				if defs[i].Name == m2o {
					defs[i].Attrs["required"] = true
					if _, ok := defs[i].Attrs["ondelete"]; !ok {
						defs[i].Attrs["ondelete"] = "cascade"
					}
				}
			}
		}
		if err := r.applyModelDefinition(manualMod, ModelDef{Name: mm.Name, Fields: defs}); err != nil {
			return err
		}
	}
	for _, mm := range spec.Models {
		if len(mm.Delegates) == 0 {
			continue
		}
		if err := r.installDelegates(r.Models[mm.Name], mm.Delegates); err != nil {
			return fmt.Errorf("manual model %s: %w", mm.Name, err)
		}
	}
	grouped := map[string][]FieldDef{}
	var modelOrder []string
	for _, ref := range spec.Fields {
		if _, ok := grouped[ref.Model]; !ok {
			modelOrder = append(modelOrder, ref.Model)
		}
		grouped[ref.Model] = append(grouped[ref.Model], manualFieldDef(ref.Field))
	}
	sort.Strings(modelOrder)
	for _, model := range modelOrder {
		d := ModelDef{Inherit: []string{model}, Fields: grouped[model]}
		if err := r.applyModelDefinition(manualMod, d); err != nil {
			return err
		}
	}
	// Manual fields added to a delegate model must become proxy fields on
	// hosts that delegate it, and dependency triggers/ranks are rebuilt over
	// the new composition.
	r.expandAllDelegatedFields()
	if err := r.validateDelegationCycles(); err != nil {
		return err
	}
	return r.buildDependencyTriggers()
}

// manualFieldDef converts a manual field declaration to a FieldDef layer.
func manualFieldDef(mf ManualField) FieldDef {
	attrs := Attrs{}
	if mf.Label != "" {
		attrs["string"] = mf.Label
	}
	if mf.Required {
		attrs["required"] = true
	}
	if mf.Readonly {
		attrs["readonly"] = true
	}
	if mf.Help != "" {
		attrs["help"] = mf.Help
	}
	switch mf.Type {
	case "selection":
		attrs["selection"] = append([]string(nil), mf.Selection...)
	case "many2one", "many2many":
		attrs["comodel"] = mf.Comodel
	case "one2many":
		attrs["comodel"] = mf.Comodel
		attrs["inverse"] = mf.Inverse
	}
	if mf.Default != nil {
		attrs["default"] = mf.Default
	}
	return FieldDef{Name: mf.Name, Type: mf.Type, Attrs: attrs}
}

// checkManualDefault rejects default values that cannot fit the field type.
func checkManualDefault(mf ManualField) error {
	if mf.Default == nil {
		return nil
	}
	switch mf.Type {
	case "boolean":
		if _, ok := mf.Default.(bool); !ok {
			return fmt.Errorf("boolean default must be bool, got %T", mf.Default)
		}
	case "integer":
		switch mf.Default.(type) {
		case int, int32, int64, float64, json.Number:
		default:
			return fmt.Errorf("integer default must be numeric, got %T", mf.Default)
		}
	case "float":
		switch mf.Default.(type) {
		case int, int32, int64, float32, float64, json.Number:
		default:
			return fmt.Errorf("float default must be numeric, got %T", mf.Default)
		}
	case "char", "text", "date", "datetime":
		if _, ok := mf.Default.(string); !ok {
			return fmt.Errorf("%s default must be string, got %T", mf.Type, mf.Default)
		}
	case "selection":
		v, ok := mf.Default.(string)
		if !ok {
			return fmt.Errorf("selection default must be string, got %T", mf.Default)
		}
		if len(mf.Selection) > 0 {
			found := false
			for _, s := range mf.Selection {
				if s == v {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("selection default %q is not one of %v", v, mf.Selection)
			}
		}
	case "many2one":
		if _, ok := ToInt(mf.Default); !ok {
			return fmt.Errorf("many2one default must be a positive record id, got %T", mf.Default)
		}
	case "one2many", "many2many":
		return fmt.Errorf("%s fields cannot declare a default", mf.Type)
	default:
		return fmt.Errorf("unsupported type %q", mf.Type)
	}
	return nil
}

// checkDelegationCycles is the pre-mutation variant of
// validateDelegationCycles over a model -> delegate map.
func checkDelegationCycles(delegates map[string]map[string]string) error {
	state := map[string]int{}
	var stack []string
	var visit func(string) error
	visit = func(name string) error {
		switch state[name] {
		case 2:
			return nil
		case 1:
			cycle := append(append([]string(nil), stack...), name)
			return fmt.Errorf("delegation cycle: %s", strings.Join(cycle, " -> "))
		}
		state[name] = 1
		stack = append(stack, name)
		for dm := range delegates[name] {
			if err := visit(dm); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = 2
		return nil
	}
	names := make([]string, 0, len(delegates))
	for name := range delegates {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := visit(name); err != nil {
			return err
		}
	}
	return nil
}
