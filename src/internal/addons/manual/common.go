package manual

import "godoo/internal/orm"

// Package manual stores Odoo-style manual models and fields: user-defined
// metadata rows in ir.model / ir.model.fields (state='manual') that are
// merged into the registry at boot by Apply. The models here are static
// framework metadata; the definitions they describe are created through
// normal RPC and take effect on the next server start.

type Attrs = orm.Attrs
type Rec = orm.Rec

var Addon = orm.Addon
var Bool = orm.Bool
var Define = orm.Define
var Extend = orm.Extend
var LongTextBuilder = orm.LongTextBuilder
var Many = orm.Many
var Pick = orm.Pick
var Ref = orm.Ref
var Str = orm.Str
var Whole = orm.Whole

// init makes the manual module available to manifest-based addon discovery
// (orm.DiscoverModules in cmd/server) and binds its boot seed so enablement
// decides when it runs.
func init() {
	orm.RegisterModule("manual", Module)
	orm.RegisterSeed("manual", Seed)
}
