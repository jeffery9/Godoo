package crm

import "godoo/internal/orm"

// Builder aliases keep the model declarations close to Odoo's field names.
type Attrs = orm.Attrs
type Rec = orm.Rec
type DefaultFn = orm.DefaultFn

var (
	Addon           = orm.Addon
	Bool            = orm.Bool
	Day             = orm.Day
	Define          = orm.Define
	LongTextBuilder = orm.LongTextBuilder
	Many2Many       = orm.Many2Many
	Monetary        = orm.Monetary
	NewUserErr      = orm.NewUserError
	Number          = orm.Number
	Pick            = orm.Pick
	Ref             = orm.Ref
	Str             = orm.Str
	Time            = orm.Time
	Whole           = orm.Whole
)

// init makes the crm module available to manifest-based addon discovery
// (orm.DiscoverModulesFromRoots in cmd/server) and binds its boot seed so
// enablement decides when it runs.
func init() {
	orm.RegisterModule("crm", Module)
	orm.RegisterSeed("crm", Seed)
}
