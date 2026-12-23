// Package crm is Godoo's port of Odoo's CRM pipeline: leads and
// opportunities grouped into stages, owned by sales teams and salespeople,
// qualified with tags and closed as won or lost with a reason.
//
// Odoo's crm.lead references res.partner through partner_id and stores the
// snapshotted contact fields (contact_name, partner_name, email_from, ...)
// used before a partner is linked. Godoo's base module does not yet define
// res.partner, so this module keeps the snapshot fields and omits the
// partner many2one until base owns that model.
package crm

import (
	"errors"
	"sort"

	"godoo/internal/orm"
)

var errBadRecordID = errors.New("bad record id")

// Module returns the crm addon definition.
func Module() *orm.Module {
	mod := Addon("crm", []string{"base"},

		Define("crm.tag").Fields(
			Str("name").Required(),
			Whole("color").Default(0),
		),

		Define("crm.stage").Fields(
			Str("name").Required(),
			Whole("sequence").Default(10),
			Bool("is_won").Default(false),
			Bool("fold").Default(false),
		).Check(checkUniqueWonStage, "is_won"),

		Define("crm.lost.reason").Fields(
			Str("name").Required(),
			Bool("active").Default(true),
		),

		Define("crm.team").Fields(
			Str("name").Required(),
			Whole("sequence").Default(10),
			Ref("user_id", "res.users"),
			Many2Many("member_ids", "res.users"),
			Ref("company_id", "res.company"),
			Bool("active").Default(true),
		),

		Define("crm.lead").Fields(
			Str("name").Required().Default("New"),
			Pick("type", "lead", "opportunity").Required().Default("lead"),
			Bool("active").Default(true),
			Pick("priority", "0", "1", "2", "3").Required().Default("0"),
			Whole("color").Default(0),
			Ref("stage_id", "crm.stage").Required().Default(DefaultFn(defaultStageID)),
			Ref("team_id", "crm.team").Default(DefaultFn(defaultTeamID)),
			Ref("user_id", "res.users").Default(DefaultFn(defaultUserID)),
			// Contact snapshot (Odoo keeps these on crm.lead alongside
			// partner_id; partner_id itself is deferred, see package doc).
			Str("contact_name"),
			Str("partner_name"),
			Str("function"),
			Str("email_from"),
			Str("phone"),
			Str("mobile"),
			Str("website"),
			Str("street"),
			Str("street2"),
			Str("city"),
			Str("zip"),
			Many2Many("tag_ids", "crm.tag"),
			LongTextBuilder("description"),
			Monetary("expected_revenue").Default(0.0).Attrs("currency_field", "currency_id"),
			Number("probability").Default(10.0),
			Monetary("prorated_revenue").Computed(proratedRevenue, "expected_revenue", "probability").
				Attrs("currency_field", "currency_id"),
			Ref("currency_id", "res.currency"),
			Day("date_deadline"),
			Time("date_closed"),
			Pick("won_status", "pending", "won", "lost").
				Computed(wonStatus, "active", "stage_id.is_won"),
			Ref("lost_reason_id", "crm.lost.reason"),
		).
			Check(checkProbability, "probability").
			Check(checkExpectedRevenue, "expected_revenue").
			Method("action_convert_to_opportunity", actionConvertToOpportunity).
			Method("action_set_won", actionSetWon).
			Method("action_set_lost", actionSetLost).
			Method("action_reopen", actionReopen),
	)
	// Enabled by default on a fresh database; persisted ir.module.module
	// state can still disable it.
	mod.AutoInstall = true
	return mod
}

// defaultStageID picks the first open (non-won) stage in pipeline order:
// lowest sequence, then lowest id. It falls back to the first stage when
// every stage is marked won, and returns 0 when no stage exists yet.
func defaultStageID(env *orm.Env) any {
	best, bestSeq := 0, 0
	all := env.Store.All("crm.stage")
	for id, rec := range all {
		if won, _ := rec["is_won"].(bool); won {
			continue
		}
		seq := int(orm.ToFloat(rec["sequence"]))
		if best == 0 || seq < bestSeq || (seq == bestSeq && id < best) {
			best, bestSeq = id, seq
		}
	}
	if best != 0 {
		return best
	}
	for id := range all {
		if best == 0 || id < best {
			best = id
		}
	}
	return best
}

// defaultTeamID picks the active sales team with the lowest sequence, then
// lowest id, or 0 when no active team exists.
func defaultTeamID(env *orm.Env) any {
	best, bestSeq := 0, 0
	for id, rec := range env.Store.All("crm.team") {
		if active, ok := rec["active"].(bool); ok && !active {
			continue
		}
		seq := int(orm.ToFloat(rec["sequence"]))
		if best == 0 || seq < bestSeq || (seq == bestSeq && id < best) {
			best, bestSeq = id, seq
		}
	}
	return best
}

// defaultUserID assigns the creating user as salesperson, mirroring Odoo's
// user_id default; system-created records (UID 0) stay unassigned.
func defaultUserID(env *orm.Env) any {
	if env.UID != 0 {
		return env.UID
	}
	return 0
}

// wonStageID returns the configured won stage, or 0 when none exists.
func wonStageID(env *orm.Env) int {
	best := 0
	for id, rec := range env.Store.All("crm.stage") {
		if won, _ := rec["is_won"].(bool); !won {
			continue
		}
		if best == 0 || id < best {
			best = id
		}
	}
	return best
}

// proratedRevenue weights expected revenue by win probability.
func proratedRevenue(r Rec) any {
	return r.Num("expected_revenue") * r.Num("probability") / 100.0
}

// wonStatus derives Odoo's won_status: archived leads are lost, active
// leads on a won stage are won, all others are pending.
func wonStatus(r Rec) any {
	if !r.Bool("active") {
		return "lost"
	}
	if r.Follow("stage_id").Bool("is_won") {
		return "won"
	}
	return "pending"
}

// checkProbability keeps probability within 0..100 (percent).
func checkProbability(r Rec) error {
	p := r.Num("probability")
	if p < 0 || p > 100 {
		return NewUserErr("Probability must be between 0 and 100.")
	}
	return nil
}

// checkExpectedRevenue rejects negative revenue forecasts.
func checkExpectedRevenue(r Rec) error {
	if r.Num("expected_revenue") < 0 {
		return NewUserErr("Expected revenue cannot be negative.")
	}
	return nil
}

// checkUniqueWonStage allows a single won stage, mirroring the unique
// property of Odoo's "Is Won Stage?" flag for action_set_won resolution.
func checkUniqueWonStage(r Rec) error {
	if !r.Bool("is_won") {
		return nil
	}
	ids, err := r.Env.SearchDomain("crm.stage", []any{[]any{"is_won", "=", true}})
	if err != nil {
		return err
	}
	sort.Ints(ids)
	for _, id := range ids {
		if id != r.ID {
			return NewUserErr("Only one won stage is allowed.")
		}
	}
	return nil
}

// actionConvertToOpportunity turns leads into opportunities.
func actionConvertToOpportunity(c *orm.Call, _ ...any) (any, error) {
	if len(c.IDs) == 0 {
		return true, nil
	}
	if err := c.Env.Write("crm.lead", c.IDs, Attrs{"type": "opportunity"}); err != nil {
		return nil, err
	}
	return true, nil
}

// actionSetWon marks the leads won on the configured won stage, sets
// probability to 100% and stamps date_closed.
func actionSetWon(c *orm.Call, _ ...any) (any, error) {
	won := wonStageID(c.Env)
	if won == 0 {
		return nil, NewUserErr("No won stage is configured for CRM.")
	}
	if len(c.IDs) == 0 {
		return true, nil
	}
	if err := c.Env.Write("crm.lead", c.IDs, Attrs{
		"active":         true,
		"stage_id":       won,
		"probability":    100.0,
		"lost_reason_id": 0,
		"date_closed":    orm.Clock(),
	}); err != nil {
		return nil, err
	}
	return true, nil
}

// optionalRecordID accepts an optional x2many-style argument: nil, false,
// 0 or an empty string mean "no record"; integers and JSON numbers carry
// the id.
func optionalRecordID(v any) (int, error) {
	switch t := v.(type) {
	case bool:
		if t {
			return 0, errBadRecordID
		}
		return 0, nil
	case int:
		return t, nil
	case int64:
		return int(t), nil
	case float64:
		return int(t), nil
	case float32:
		return int(t), nil
	case string:
		if t == "" {
			return 0, nil
		}
	}
	return 0, errBadRecordID
}

// actionSetLost archives the leads as lost, optionally recording a
// crm.lost.reason id passed as the first argument (e.g. from a wizard).
func actionSetLost(c *orm.Call, args ...any) (any, error) {
	reasonID := 0
	if len(args) > 0 && args[0] != nil {
		id, err := optionalRecordID(args[0])
		if err != nil {
			return nil, NewUserErr("Invalid lost reason %v.", args[0])
		}
		reasonID = id
	}
	if reasonID != 0 {
		if _, ok := c.Env.Store.Get("crm.lost.reason", reasonID); !ok {
			return nil, NewUserErr("Lost reason %d does not exist.", reasonID)
		}
	}
	if len(c.IDs) == 0 {
		return true, nil
	}
	if err := c.Env.Write("crm.lead", c.IDs, Attrs{
		"active":         false,
		"probability":    0.0,
		"lost_reason_id": reasonID,
		"date_closed":    orm.Clock(),
	}); err != nil {
		return nil, err
	}
	return true, nil
}

// actionReopen restores lost leads: active again, loss fields cleared, a
// zero probability reset to 10%, and a missing/won stage moved back to the
// default open stage.
func actionReopen(c *orm.Call, _ ...any) (any, error) {
	openStage, _ := orm.ToInt(defaultStageID(c.Env))
	for _, id := range c.IDs {
		rec := Rec{Env: c.Env, Model: "crm.lead", ID: id}
		vals := Attrs{
			"active":         true,
			"lost_reason_id": 0,
			"date_closed":    nil,
		}
		if rec.Num("probability") <= 0 {
			vals["probability"] = 10.0
		}
		cur := rec.Follow("stage_id")
		if (cur.ID == 0 || cur.Bool("is_won")) && openStage != 0 {
			vals["stage_id"] = openStage
		}
		if err := rec.Set(vals); err != nil {
			return nil, err
		}
	}
	return true, nil
}
