package manual

import (
	"regexp"
	"strings"

	"godoo/internal/orm"
)

// manualNameRe matches Odoo manual technical names: x_ prefix, lowercase
// alphanumeric and underscores.
var manualNameRe = regexp.MustCompile(`^x_[a-z][a-z0-9_]*$`)

// manualFieldTypes mirrors orm's supported manual field type whitelist.
var manualFieldTypes = map[string]bool{
	"char": true, "text": true, "integer": true, "float": true, "boolean": true,
	"date": true, "datetime": true, "selection": true,
	"many2one": true, "one2many": true, "many2many": true,
}

// Module returns the manual-metadata module: the persistence models behind
// manual models and fields plus their save-time validation.
func Module() *orm.Module {
	mod := Addon("manual", []string{"base"},

		// Base models are seeded as state='base' and must not be edited into
		// manual definitions; manual model technical names carry the x_ prefix.
		Extend("ir.model").Check(checkManualModel, "model", "state"),

		Define("ir.model.fields").Fields(
			Str("name").Required(),
			Str("field_description"),
			Ref("model_id", "ir.model").Required(),
			// Technical model name derived from model_id (stored so the boot
			// loader can read plain rows without joins).
			Str("model").Computed(computeFieldModel, "model_id"),
			Pick("ttype",
				"char", "text", "integer", "float", "boolean", "date", "datetime",
				"selection", "many2one", "one2many", "many2many",
			).Required(),
			Str("relation"),
			Str("relation_field"),
			Bool("required").Default(false),
			Bool("readonly").Default(false),
			Str("default_value"),
			LongTextBuilder("help"),
			Pick("state", "manual", "base").Default("manual"),
			Many("selection_ids", "ir.model.fields.selection", "field_id"),
		).Check(checkManualField,
			"name", "model", "ttype", "relation", "relation_field",
			"default_value", "state"),

		Define("ir.model.fields.selection").Fields(
			Ref("field_id", "ir.model.fields").Required(),
			Str("value").Required(),
			Str("name"),
			Whole("sequence").Default(10),
		),
	)
	// Enabled by default on a fresh database; persisted ir.module.module
	// state can still disable it.
	mod.AutoInstall = true
	return mod
}

// computeFieldModel derives the technical target model name (ir.model.model)
// from model_id.
func computeFieldModel(r Rec) any {
	parent := r.Follow("model_id")
	if parent.ID == 0 {
		return ""
	}
	return parent.Str("model")
}

// checkManualModel enforces the x_ technical-name convention and uniqueness
// for manual-model rows; base rows are framework-seeded and skipped.
func checkManualModel(r Rec) error {
	if r.Str("state") != "manual" {
		return nil
	}
	name := r.Str("model")
	if !manualNameRe.MatchString(name) {
		return orm.NewUserError("Manual model technical name must start with x_ and use lowercase letters, digits and underscores.")
	}
	for _, id := range r.Env.Search("ir.model", "model", name) {
		if id != r.ID {
			return orm.NewUserError("Model %q already exists.", name)
		}
	}
	return nil
}

// checkManualField validates one manual field definition at save time:
// naming, supported type, required relational attributes and duplicate names
// on the same model. Deep referential validation (comodel existence,
// one2many inverse consistency) runs when the registry reloads at boot.
func checkManualField(r Rec) error {
	if r.Str("state") != "manual" {
		return nil
	}
	name := r.Str("name")
	model := r.Str("model")
	displayName := name == "name" && strings.HasPrefix(model, "x_")
	if !manualNameRe.MatchString(name) && !displayName {
		return orm.NewUserError("Manual field technical name must start with x_ and use lowercase letters, digits and underscores.")
	}
	ttype := r.Str("ttype")
	if !manualFieldTypes[ttype] {
		return orm.NewUserError("Unsupported manual field type %q.", ttype)
	}
	if ttype == "many2one" || ttype == "one2many" || ttype == "many2many" {
		if r.Str("relation") == "" {
			return orm.NewUserError("Field %q: relation is required for %s fields.", name, ttype)
		}
	}
	if ttype == "one2many" && r.Str("relation_field") == "" {
		return orm.NewUserError("Field %q: relation_field is required for one2many fields.", name)
	}
	if model == "" {
		return orm.NewUserError("Field %q: a target model is required.", name)
	}
	if !strings.HasPrefix(model, "x_") && r.Env.Reg.Models[model] == nil {
		return orm.NewUserError("Field %q: unknown target model %q.", name, model)
	}
	for _, id := range r.Env.Search("ir.model.fields", "name", name) {
		if id == r.ID {
			continue
		}
		otherModel, _ := r.Env.Read("ir.model.fields", id, "model").(string)
		if otherModel == model {
			return orm.NewUserError("Field %q already exists on model %q.", name, model)
		}
	}
	return nil
}
