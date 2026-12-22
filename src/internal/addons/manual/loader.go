package manual

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"godoo/internal/orm"
)

// Apply reads persisted manual metadata (ir.model / ir.model.fields /
// ir.model.fields.selection rows with state='manual') and merges it into the
// registry. It must run at boot after LoadRegistry and before the HTTP server
// starts handling requests. Returns the number of applied definitions.
func Apply(env *orm.Env) (int, error) {
	spec, err := Load(env)
	if err != nil {
		return 0, err
	}
	if len(spec.Models) == 0 && len(spec.Fields) == 0 {
		return 0, nil
	}
	if err := env.Reg.ApplyManual(spec); err != nil {
		return 0, err
	}
	return len(spec.Models) + len(spec.Fields), nil
}

// Load builds the manual specification from stored metadata rows without
// touching the registry (pure data conversion, exported for tests).
func Load(env *orm.Env) (orm.ManualSpec, error) {
	var spec orm.ManualSpec

	// ir.model rows: collect manual models and an id -> technical name map
	// for resolving fields that do not carry the stored model name.
	modelByID := map[int]string{}
	byModel := map[string]*orm.ManualModel{}
	for id, rec := range env.Store.All("ir.model") {
		tech := strVal(rec["model"])
		if tech == "" {
			continue
		}
		modelByID[id] = tech
		if strVal(rec["state"]) == "base" {
			continue
		}
		byModel[tech] = &orm.ManualModel{Name: tech, Label: strVal(rec["name"])}
	}

	// Selection rows grouped per field, ordered by sequence then id.
	type selEntry struct {
		id, seq int
		value   string
	}
	selByField := map[int][]selEntry{}
	for id, rec := range env.Store.All("ir.model.fields.selection") {
		fid, _ := orm.ToInt(rec["field_id"])
		if fid == 0 {
			continue
		}
		seq, _ := orm.ToInt(rec["sequence"])
		selByField[fid] = append(selByField[fid], selEntry{id: id, seq: seq, value: strVal(rec["value"])})
	}
	selectionValues := func(fieldID int) []string {
		entries := selByField[fieldID]
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].seq != entries[j].seq {
				return entries[i].seq < entries[j].seq
			}
			return entries[i].id < entries[j].id
		})
		var out []string
		for _, e := range entries {
			if e.value != "" {
				out = append(out, e.value)
			}
		}
		return out
	}

	// ir.model.fields rows: convert each to a ManualField and attach to its
	// manual model (or to the extension list for existing models).
	for id, rec := range env.Store.All("ir.model.fields") {
		if strVal(rec["state"]) == "base" {
			continue
		}
		target := strVal(rec["model"])
		if target == "" {
			if mid, _ := orm.ToInt(rec["model_id"]); mid != 0 {
				target = modelByID[mid]
			}
		}
		if target == "" {
			return spec, fmt.Errorf("manual field #%d (%s): missing target model", id, strVal(rec["name"]))
		}
		ttype := strVal(rec["ttype"])
		mf := orm.ManualField{
			Name:      strVal(rec["name"]),
			Type:      ttype,
			Label:     strVal(rec["field_description"]),
			Comodel:   strVal(rec["relation"]),
			Inverse:   strVal(rec["relation_field"]),
			Required:  boolVal(rec["required"]),
			Readonly:  boolVal(rec["readonly"]),
			Selection: selectionValues(id),
			Help:      strVal(rec["help"]),
		}
		if raw := strVal(rec["default_value"]); raw != "" {
			def, err := parseDefault(ttype, raw)
			if err != nil {
				return spec, fmt.Errorf("manual field #%d (%s): %w", id, mf.Name, err)
			}
			mf.Default = def
		}
		if mm := byModel[target]; mm != nil {
			mm.Fields = append(mm.Fields, mf)
		} else {
			spec.Fields = append(spec.Fields, orm.ManualFieldRef{Model: target, Field: mf})
		}
	}

	names := make([]string, 0, len(byModel))
	for name := range byModel {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		mm := byModel[name]
		sort.Slice(mm.Fields, func(i, j int) bool { return mm.Fields[i].Name < mm.Fields[j].Name })
		spec.Models = append(spec.Models, *mm)
	}
	sort.Slice(spec.Fields, func(i, j int) bool {
		if spec.Fields[i].Model != spec.Fields[j].Model {
			return spec.Fields[i].Model < spec.Fields[j].Model
		}
		return spec.Fields[i].Field.Name < spec.Fields[j].Field.Name
	})
	return spec, nil
}

// Seed is the manual module's boot seed: it records every loaded model as an
// ir.model row with state='base' so the UI can list and extend them.
func Seed(env *orm.Env) error {
	return EnsureBaseModels(env)
}

// EnsureBaseModels seeds ir.model rows (state='base') for every model in the
// registry so the metadata UI can target module models with manual fields.
// Existing rows (including manual ones) are left untouched; idempotent.
func EnsureBaseModels(env *orm.Env) error {
	existing := map[string]bool{}
	for _, rec := range env.Store.All("ir.model") {
		if tech := strVal(rec["model"]); tech != "" {
			existing[tech] = true
		}
	}
	names := make([]string, 0, len(env.Reg.Models))
	for name := range env.Reg.Models {
		if !existing[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if _, err := env.Create("ir.model", orm.Attrs{
			"name": name, "model": name, "state": "base",
		}); err != nil {
			return fmt.Errorf("seed ir.model %s: %w", name, err)
		}
	}
	return env.Flush()
}

// parseDefault converts the text default_value column into a typed default
// for the given field type.
func parseDefault(ttype, raw string) (any, error) {
	switch strings.ToLower(ttype) {
	case "boolean":
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean default %q", raw)
		}
		return b, nil
	case "integer", "many2one":
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid integer default %q", raw)
		}
		return n, nil
	case "float":
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid float default %q", raw)
		}
		return f, nil
	case "char", "text", "date", "datetime", "selection":
		return raw, nil
	case "one2many", "many2many":
		return nil, fmt.Errorf("%s fields cannot declare a default", ttype)
	default:
		return raw, nil
	}
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}

func boolVal(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case int:
		return t != 0
	case int64:
		return t != 0
	default:
		return false
	}
}
