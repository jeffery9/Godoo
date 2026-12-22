package orm

import "fmt"

// ModelBuilder assembles one ModelDef fluently (the orm-godoo DSL style).
// The built ModelDefs are exactly what LoadRegistry composes: builders
// are sugar over the same runtime metadata as the verbose literals.
type ModelBuilder struct{ def ModelDef }

// Define starts a builder for a new model with the given name.
func Define(name string) ModelBuilder {
	return ModelBuilder{def: ModelDef{Name: name, Methods: map[string]Method{}}}
}

// Extend starts a builder that adds fields or methods to an existing model.
func Extend(name string) ModelBuilder {
	return ModelBuilder{def: ModelDef{Inherit: []string{name}, Methods: map[string]Method{}}}
}

// Mixin adds inherited models whose fields and methods are copied
// underneath this layer.
func (b ModelBuilder) Mixin(names ...string) ModelBuilder {
	b.def.Inherit = append(append([]string(nil), b.def.Inherit...), names...)
	return b
}

// Delegates declares Odoo-style `_inherits` delegation: delegate model ->
// many2one field on this model. The delegate's fields are exposed as proxy
// fields stored on the delegate record (see delegation.go).
func (b ModelBuilder) Delegates(delegates map[string]string) ModelBuilder {
	if b.def.Delegates == nil {
		b.def.Delegates = map[string]string{}
	}
	for model, field := range delegates {
		b.def.Delegates[model] = field
	}
	return b
}

// Method adds an arbitrary method layer to the model's method chain, for
// methods that are not computed-field computes or record actions (e.g.
// uom.uom's _compute_quantity / _compute_price helpers and crm.lead's
// action_set_won).
func (b ModelBuilder) Method(name string, fn Method) ModelBuilder {
	b.def.Methods[name] = fn
	return b
}

// Fields adds field definitions and registers compute methods from
// computed fields.
func (b ModelBuilder) Fields(fields ...FieldBuilder) ModelBuilder {
	for _, field := range fields {
		b.def.Fields = append(b.def.Fields, field.def)
		if field.compute != nil {
			b.def.Methods["_compute_"+field.def.Name] = field.compute
		}
	}
	return b
}

// applyToRecords runs fn once for each record in a method call, stopping
// at the first error.
func applyToRecords(c *Call, fn func(Rec) error) error {
	for _, id := range c.IDs {
		if err := fn(Rec{Env: c.Env, Model: c.Model.Name, ID: id}); err != nil {
			return err
		}
	}
	return nil
}

// fallbackToSuper uses inner when present, otherwise delegates to the
// next-older method layer.
func fallbackToSuper(inner Method) Method {
	if inner != nil {
		return inner
	}
	return func(c *Call, args ...any) (any, error) {
		return c.InvokeSuper(args...)
	}
}

// Action adds a method that applies a record-level action to every
// called record.
func (b ModelBuilder) Action(name string, fn func(Rec) error) ModelBuilder {
	b.def.Methods[name] = func(c *Call, _ ...any) (any, error) {
		return true, applyToRecords(c, fn)
	}
	return b
}

// Transition adds a state-changing method that rejects records outside
// from (the "state" field must move to to).
func (b ModelBuilder) Transition(name, to string, from ...string) ModelBuilder {
	b.def.Methods[name] = func(c *Call, _ ...any) (any, error) {
		for _, id := range c.IDs {
			record := Rec{Env: c.Env, Model: c.Model.Name, ID: id}
			if state := record.Str("state"); !containsString(from, state) {
				return nil, NewUserError("%s: cannot move from %q to %q", record.Label(), state, to)
			}
		}
		return true, c.Env.Write(c.Model.Name, c.IDs, Attrs{"state": to})
	}
	return b
}

// Before wraps a method so fn runs on every record before the existing
// method.
func (b ModelBuilder) Before(name string, fn func(Rec) error) ModelBuilder {
	next := fallbackToSuper(b.def.Methods[name])
	b.def.Methods[name] = func(c *Call, args ...any) (any, error) {
		if err := applyToRecords(c, fn); err != nil {
			return nil, err
		}
		return next(c, args...)
	}
	return b
}

// After wraps a method so fn runs after the existing method succeeds.
func (b ModelBuilder) After(name string, fn func(Rec) error) ModelBuilder {
	next := fallbackToSuper(b.def.Methods[name])
	b.def.Methods[name] = func(c *Call, args ...any) (any, error) {
		result, err := next(c, args...)
		if err != nil {
			return nil, err
		}
		return result, applyToRecords(c, fn)
	}
	return b
}

var checkSequence int

// Check registers a constraint method that runs when any listed field
// changes.
func (b ModelBuilder) Check(fn func(Rec) error, fields ...string) ModelBuilder {
	checkSequence++
	name := fmt.Sprintf("_check_%d", checkSequence)
	b.def.Methods[name] = func(c *Call, _ ...any) (any, error) {
		return nil, applyToRecords(c, fn)
	}
	b.def.Constrains = append(append([]Constraint(nil), b.def.Constrains...),
		Constraint{Fields: fields, Method: name})
	return b
}

// Addon assembles model builders into a module with the given
// dependencies.
func Addon(name string, depends []string, builders ...ModelBuilder) *Module {
	module := &Module{Name: name, Depends: depends}
	for _, builder := range builders {
		module.Models = append(module.Models, builder.def)
	}
	return module
}

// containsString reports whether value occurs in values.
func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
