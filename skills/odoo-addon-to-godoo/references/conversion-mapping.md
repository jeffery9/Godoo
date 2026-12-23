# Odoo → Godoo Conversion Mapping

Working notes for porting one addon. Verify signatures against
`src/internal/orm/*.go` and the reference port `src/addons/simple_task/` before
relying on any entry here; this file records intent and known gaps, not the
current API surface.

## Module layout

```
src/addons/<snake_name>/
├── manifest.json          # {"name","depends":["base"],"modules":["<name>"],"package":"godoo/addons/<name>"}
├── common.go              # DSL aliases + init(): orm.RegisterModule("<name>", Module); orm.RegisterSeed("<name>", Seed)
├── <module>.go            # Module(): Addon(name, depends, Define(...).Fields(...), ...) (+ AutoInstall if default-on)
├── seed.go                # the module's only seed file: go:embed + Seed(env) calling seed.XML
├── views/<name>_views.xml # ir.ui.view / ir.actions.act_window / menuitem (Odoo XML)
├── data/<name>_data.xml   # records (noupdate="1" for demo)
└── <module>_test.go       # registry + computes + seed idempotency
```

Seed rule: one `seed.go` per module, owning that module's records only. A
module seed must not write or depend on another module's seed records; keep
view/action/menu/data definitions in the module's XML files (`views/`,
`data/`) loaded by `seed.go` — do not put record definitions in extra Go
files or Go-literal tables.

The Go package name is not the directory name; the module name in
`manifest.json` → `"modules"` → `RegisterModule` must match. Loading is
on-demand: the addon is compiled in and discovered, but only composed into the
registry when its persisted `ir.module.module` state says `installed` (enabled
from Settings → Apps; applied at the next boot).

## Manifest

| Odoo `__manifest__.py` | Godoo `manifest.json` |
|---|---|
| `name` | `name` (module id; also the key registered in code) |
| `depends` | `depends` (only modules present in Godoo: `base`, …) |
| `data` / `demo` | Not listed; embedded and seeded by the Go seeder |
| `auto_install` | `Module.AutoInstall = true` set in the Go `Module()` (enables the module on a fresh database; an existing `ir.module.module` row still wins) |
| `version`, `license`, `author`, `installable` | Omit unless a consumer needs them; not used by discovery |
| `assets` (JS/SCSS) | Out of scope unless ported into the embedded web client |

## Fields

Field builders in the DSL (`src/internal/orm/field_builder.go`) map to Python
`fields.*`. Verify exact names/signatures in the source before use; this table
records the semantic mapping:

| Odoo | Godoo builder / type | Notes |
|---|---|---|
| `Char` | `Str` / `char` | `required`, `default`, `translate` via attrs |
| `Text` | `LongTextBuilder` / `text` | raw `FieldDef` style: `orm.LongText` |
| `Integer` | `Whole` / `integer` | |
| `Float` | `Number` / `float` | |
| `Monetary` | `Monetary` / `monetary` | pair with `currency_field` attr |
| `Boolean` | `Bool` / `boolean` | |
| `Date` | `Day` / `date` | |
| `Datetime` | `Time` / `datetime` | |
| `Selection` | `Pick` / `selection` | `selection_add` handled by registry merge |
| `Many2one` | `Ref` / `many2one` | `comodel` attr |
| `One2many` | `Many` / `one2many` | inverse field must exist |
| `Many2many` | `Many2Many` / `many2many` | no relation/column overrides in DSL |
| `Binary` | `Binary` / `binary` | storage is deferred; keep stubs when views reference them |
| `Image` | `Image` / `image` | present for web specs; not a full image pipeline |
| `Html` | none | no `html` type in the DSL — map to `text` or flag gap |
| `Properties`, `Json`, `Reference`, `Serialized` | none | flag gap; do not silently drop |
| `_inherits` (delegation) | `ModelDef.Delegates` / `Define(...).Delegates(map[string]string{parent: "m2o_field"})` | host stores only the required m2o (`ondelete` cascade/restrict); parent fields become delegated proxies; local declarations win; chains, searches, domains, computes and cascades follow the link (see `internal/orm/delegation.go`) |

Field attributes that are not modelled (e.g. `groups=`, `company_dependent`,
`inverse=`, `search=`, `copy=`, `context=`, `domain=` on m2o) are ignored by
the engine unless a specific consumer reads them; record such omissions.

Implicit audit fields (`create_uid`, `write_uid`, `create_date`, `write_date`)
are added by the registry — do not redeclare them.

## Models: define vs extend vs mixin

- New model: `Define("model.name").Fields(...)`.
- `_inherit = "existing"` with no new `_name`: `Extend("existing").Fields(...)`
  or `.Mixin("existing")` when copying fields/methods from another model as
  mixin under the new layer. Check registry semantics in
  `internal/orm/registry.go` (`applyModelDefinition`, `applyModelLayer`,
  `inheritMixin`) before choosing.
- Method layering: methods on the same name form a chain (oldest module first);
  each layer calls `c.InvokeSuper(args...)` to reach the earlier layer. DSL
  helpers `Before` / `After` wrap an existing method layer; `Action` runs a
  record function for every id in `c.IDs`; `Transition(name, to, from...)`
  enforces the `state` field.
- Public RPC method names must stay unchanged (`action_*`, `_compute_*`
  generated by `Computed`).

## Computes and constraints

- Python `@api.depends("a","b.c")` + `_compute_x`:
  `Str("x").Computed(func(r orm.Rec) any { ... }, "a", "b.c")`. Stored computes
  recompute through dependency triggers; paths are validated at load time.
- Read via `r.Str/Num/Int/Bool/Rel/Follow`; `Follow` walks m2o, `Rel` loads
  o2m children. Avoid relying on recompute order across records — walk the data
  you need (see `completeName` walking `parent_id` in `simple_task`).
- `@api.constrains(...)`: `.Check(func(r orm.Rec) error { ... }, fields...)`;
  raise `orm.NewUserError(...)` (check exact helper in `internal/orm/errors.go`).

## Methods, defaults, sequences

- Arbitrary method signature: `func(c *orm.Call, args ...any) (any, error)`
  defined on a raw `orm.ModelDef{Methods: map[string]orm.Method{...}}` (see
  `internal/addons/base/base.go`); DSL helpers cover record actions/transitions.
  `Action` returns `(true, err)` — keep Odoo's truthy-return shape unless the
  caller expects data.
- Default values: `.Default(value)` on builders; `DefaultFn` (`func(*orm.Env)
  any`) exists in `internal/orm/sequences.go` for env-dependent defaults.
- Sequences: `Env.NextSeq(code)`; `ir.sequence` Python model is not implemented.
- `onchange`, `search`, `inverse`, computed non-stored fields have limited or
  no support; check the engine before promising behaviour.

## Views, actions, menus, data

The web client is untouched Odoo OWL, so view arch XML largely ports as-is.
The seeder is the constraint. On branches that have `src/internal/seed`, the
generic loader `seed.XML(env, content)` (extracted from
`src/addons/simple_task/views.go`) handles the XML subset; read that file for
the exact supported tags and eval commands before relying on a detail. It
currently covers:

- `<record model="ir.ui.view">` with `name`, `model`, `arch` (stored as
  `arch_base`), plus view `inherit_id`/`priority`/`active` fields when present;
- `<record model="ir.actions.act_window">` with scalar fields;
- `<record>` for business models: scalar/string/selection/date fields,
  `ref="xmlid"`, restricted `eval=` literals (lists/tuples, dicts with string
  keys, numbers, strings, `ref('xmlid')` only — no Python expressions);
  a bare `ref` (no dot) is resolved relative to the module, `base.user_admin`
  and other dotted refs go through `ir.model.data`;
- many2many `eval` commands `4` and `6`; one2many `eval` command `0` (create,
  child bound to `<parent id>_<field>_<index>` in the module namespace; on
  reseed existing children are resolved/adopted through those ids instead of
  being recreated);
- `<menuitem>` with `id`, `name`, `parent`, `action`, `sequence`
  (only `ir.actions.act_window,<id>` action refs);
- views with `<templates>` kanban blocks inside `arch` are carried through as
  serialized XML;
- identity and reload: each `<record id="x">` / `<menuitem id="x">` is bound
  to `<module>.x` in `ir.model.data`. Seed resolves by xmlid first, adopts a
  legacy record by natural key (models `name`/`login`, `act_window`
  `name`+`res_model`, views `name`+`model`, menus `name`+`parent`) only when
  no xmlid exists, then creates. `noupdate="1"` (file `<odoo noupdate="1">`,
  per-record override, or the stored row) preserves user edits and skips
  refresh; regular records are updated from XML on each seed (scalar fields,
  many2many commands, and one2many child ownership/adoption without duplicate
  creation). Code-owned metadata (base actions, menus, system views) is
  `noupdate=false` and rewritten on boot when it differs from code.

## External IDs (`ir.model.data`)

Godoo implements Odoo's external-identifier table in `base`:
`ir.model.data` (`module`, `name`, `model`, `res_id`, `noupdate`, unique
`module`+`name`) with helpers in `internal/orm/xmlid.go`:

| Odoo | Godoo |
|---|---|
| `ir.model.data` row / xmlid | `ir.model.data` model; `orm.XMLID` values (`Full()` = `module.name`) |
| `env.ref("module.name")` | `env.Ref(xmlid) (model, id, err)`; `env.LookupXMLID(xmlid)` for raw lookup |
| `_get_xmlid()` | `env.XMLIDFor(model, id)` (reverse lookup; lexicographically smallest wins) |
| create/update xmlid | `env.SetXMLID(module, name, model, resID, noupdate)` (idempotent, re-points in place) |
| module data ownership | disabling a module at boot removes its xmlid rows and the target records not referenced by another module's xmlid |

`base` seeds its own identifiers: `base.user_admin`, `base.main_company`,
`base.action_res_users`, `base.action_ir_module_module`, `base.menu_settings`,
`base.menu_users`, `base.menu_apps`, and `base.view_*` for the system views.
`load_menus` returns the menu's `xmlid`. Seeds may reference these; do not
look records up by login/name as a substitute for an xmlid.
Checklists for choosing a reference module: `src/addons/uom` and
`src/addons/product` use XML + `internal/seed` on `feature/product-uom`;
`src/addons/crm` does the same on `feature/crm`; `simple_task/views.go` is the
legacy loader (kept as standalone reference) and its own `Seed` does not go
through `internal/seed`.

Not handled by that seeder / engine: `ir.ui.view` xpath inheritance in
separate `<data>` records (view inheritance itself is resolved by `get_views`),
QWeb report templates, `ir.actions.server`/client actions, `ir.model.access`,
`ir.rule`, `ir.cron`, `res.groups`, `mail.*` chatter, `<function>` tags,
`delete`/`act_window` refs by xmlid beyond the business models. Port a seeder
extension or declare the gap — never assume the reference seeder covers it.

Odoo 19 view tags: use `<list>` (Odoo 17+ renamed/replaced `<tree>`), keep
`invisible`/`readonly`/`optional`/`widget` attributes as in the source addon;
the embedded web client is Odoo 19.

## Wiring checklist

1. `src/addons/<name>/manifest.json`
2. `init()` registers the module factory (`RegisterModule`) under
   `manifest.modules[0]` and its boot seed (`RegisterSeed`)
3. `src/cmd/server/main.go`: blank/side-effect import only — no install-list
   edit and no direct `Seed` call; enablement is persisted state applied at
   boot (Apps → Enable → reboot)
4. `go test ./...` passes, including a registry load with the new module

## Known project-level gaps (reviewed 2026-12-22)

Read `README.md` / `TODO.md` for current state:

- No ACL/record rules — every authenticated user has full model access.
- No PDF/reports, realtime bus, cron, attachment storage/import-export.
- Single database per server; no multi-company enforcement.
- Stored domain/context expressions and server actions return explicit errors.
- Asset bundling only covers the existing web client pipeline; addon JS/SCSS
  assets are not automatically bundled.
