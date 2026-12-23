package uom

import "godoo/internal/orm"

type Rec = orm.Rec

// Builder aliases keep the model declarations close to Odoo's field names.
var (
	Addon      = orm.Addon
	Bool       = orm.Bool
	Define     = orm.Define
	Many       = orm.Many
	Number     = orm.Number
	Pick       = orm.Pick
	Ref        = orm.Ref
	Str        = orm.Str
	NewUserErr = orm.NewUserError
)

// init makes the module available to manifest-based addon discovery
// (orm.DiscoverModules in cmd/server) and binds its boot seed.
func init() {
	orm.RegisterModule("uom", Module)
	orm.RegisterSeed("uom", Seed)
}
