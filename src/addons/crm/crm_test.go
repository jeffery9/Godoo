package crm

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"godoo/internal/addons/base"
	"godoo/internal/orm"
)

func testEnv(t *testing.T) *orm.Env {
	t.Helper()
	reg, err := orm.LoadRegistry(map[string]*orm.Module{
		"base": base.Module(), "crm": Module(),
	}, []string{"crm"})
	if err != nil {
		t.Fatal(err)
	}
	return orm.NewEnvironment(reg)
}

func seededEnv(t *testing.T) *orm.Env {
	t.Helper()
	env := testEnv(t)
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	return env
}

func recordID(t *testing.T, env *orm.Env, model, field string, val any) int {
	t.Helper()
	ids := env.Store.Search(model, field, val)
	if len(ids) == 0 {
		t.Fatalf("no %s with %s=%v", model, field, val)
	}
	return ids[0]
}

func approx(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestCRMSeedAndMetadata(t *testing.T) {
	env := seededEnv(t)

	counts := map[string]int{
		"crm.stage":             4,
		"crm.lost.reason":       4,
		"crm.team":              1,
		"ir.ui.view":            16,
		"ir.actions.act_window": 5,
		"ir.ui.menu":            7,
	}
	for model, want := range counts {
		got := len(env.Store.All(model))
		if got != want {
			t.Fatalf("after seed %s count = %d, want %d", model, got, want)
		}
	}

	// Stages are ordered and exactly one (Won) is the won stage.
	won := recordID(t, env, "crm.stage", "name", "Won")
	if got := env.Read("crm.stage", won, "is_won"); got != true {
		t.Fatalf("Won.is_won = %v, want true", got)
	}
	for name, seq := range map[string]int{"New": 1, "Qualified": 2, "Proposition": 3, "Won": 4} {
		id := recordID(t, env, "crm.stage", "name", name)
		if got := int(orm.ToFloat(env.Read("crm.stage", id, "sequence"))); got != seq {
			t.Fatalf("stage %s sequence = %d, want %d", name, got, seq)
		}
		if name != "Won" && env.Read("crm.stage", id, "is_won") == true {
			t.Fatalf("stage %s must not be a won stage", name)
		}
	}
	if got := len(env.Store.Search("crm.lost.reason", "active", true)); got != 4 {
		t.Fatalf("active lost reasons = %d, want 4", got)
	}

	// Menu tree: CRM root with Pipeline and Configuration; config owns the
	// four setup screens and Pipeline opens crm.lead.
	root := recordID(t, env, "ir.ui.menu", "name", "CRM")
	for _, child := range []string{"Pipeline", "Configuration"} {
		found := false
		for _, id := range env.Store.Search("ir.ui.menu", "name", child) {
			rec, _ := env.Store.Get("ir.ui.menu", id)
			if pid, _ := orm.ToInt(rec["parent_id"]); pid == root {
				found = true
			}
		}
		if !found {
			t.Fatalf("menu %q missing under CRM", child)
		}
	}
	config := recordID(t, env, "ir.ui.menu", "name", "Configuration")
	for _, child := range []string{"Sales Teams", "Stages", "Tags", "Lost Reasons"} {
		id := recordID(t, env, "ir.ui.menu", "name", child)
		rec, _ := env.Store.Get("ir.ui.menu", id)
		if pid, _ := orm.ToInt(rec["parent_id"]); pid != config {
			t.Fatalf("menu %q parent = %v, want Configuration %d", child, rec["parent_id"], config)
		}
		if act, _ := rec["action"].(string); !strings.HasPrefix(act, "ir.actions.act_window,") {
			t.Fatalf("menu %q action = %q", child, act)
		}
	}
	pipeline := recordID(t, env, "ir.ui.menu", "name", "Pipeline")
	prec, _ := env.Store.Get("ir.ui.menu", pipeline)
	actStr, _ := prec["action"].(string)
	if !strings.HasPrefix(actStr, "ir.actions.act_window,") {
		t.Fatalf("Pipeline menu action = %q", actStr)
	}
	actionID := recordID(t, env, "ir.actions.act_window", "name", "Pipeline")
	if got := env.Read("ir.actions.act_window", actionID, "res_model"); got != "crm.lead" {
		t.Fatalf("Pipeline action res_model = %v, want crm.lead", got)
	}
	if got := env.Read("ir.actions.act_window", actionID, "view_mode"); got != "kanban,list,form" {
		t.Fatalf("Pipeline action view_mode = %v", got)
	}

	// Field metadata expected by the web client.
	lead := env.Reg.Models["crm.lead"]
	for _, fn := range []string{
		"name", "type", "active", "priority", "stage_id", "team_id", "user_id",
		"contact_name", "partner_name", "function", "email_from", "phone", "mobile",
		"website", "street", "street2", "city", "zip", "tag_ids", "description",
		"expected_revenue", "probability", "prorated_revenue", "currency_id",
		"date_deadline", "date_closed", "won_status", "lost_reason_id",
	} {
		if lead.Fields[fn] == nil {
			t.Fatalf("crm.lead missing field %q", fn)
		}
	}
	for fn, want := range map[string]bool{
		"name": true, "type": true, "stage_id": true, "priority": true,
	} {
		if req, _ := lead.Fields[fn].Attrs["required"].(bool); req != want {
			t.Fatalf("crm.lead.%s required = %v, want %v", fn, req, want)
		}
	}

	// Re-seeding is idempotent: same record counts in every table.
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	for model, want := range counts {
		got := len(env.Store.All(model))
		if got != want {
			t.Fatalf("after re-seed %s count = %d, want %d", model, got, want)
		}
	}
}

// TestCRMSeedWritesOnlyOwnRecords guards the module seed boundary: crm.Seed
// must not create records owned by other addons (users/companies/partners).
func TestCRMSeedWritesOnlyOwnRecords(t *testing.T) {
	env := testEnv(t)
	if err := Seed(env); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"res.users", "res.company", "res.currency", "res.partner"} {
		if got := len(env.Store.All(model)); got != 0 {
			t.Fatalf("crm.Seed created %d %s records, want 0", got, model)
		}
	}
	if got := len(env.Store.All("crm.lead")); got != 0 {
		t.Fatalf("crm.Seed created %d demo leads, want 0", got)
	}
}

func TestCRMCreateDefaultsAndCompute(t *testing.T) {
	env := seededEnv(t)
	newStage := recordID(t, env, "crm.stage", "name", "New")
	salesTeam := recordID(t, env, "crm.team", "name", "Sales")

	lead, err := env.Create("crm.lead", Attrs{
		"name": "Acme deal", "partner_name": "Acme", "contact_name": "Jane",
		"email_from": "jane@acme.test", "phone": "+32-2-555-0100",
		"expected_revenue": 1000.0, "probability": 25.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]any{
		"type": "lead", "priority": "0", "active": true, "won_status": "pending",
	} {
		if got := env.Read("crm.lead", lead, field); got != want {
			t.Fatalf("default %s = %v, want %v", field, got, want)
		}
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", lead, "stage_id")); got != newStage {
		t.Fatalf("default stage_id = %d, want New %d", got, newStage)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", lead, "team_id")); got != salesTeam {
		t.Fatalf("default team_id = %d, want Sales %d", got, salesTeam)
	}
	if got := orm.ToFloat(env.Read("crm.lead", lead, "prorated_revenue")); !approx(got, 250.0) {
		t.Fatalf("prorated_revenue = %v, want 250", got)
	}
	if got := env.DisplayName("crm.lead", lead); got != "Acme deal" {
		t.Fatalf("DisplayName = %q", got)
	}

	// Omitting name falls back to "New"; no stage is forced when none fits.
	unnamed, err := env.Create("crm.lead", Attrs{})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", unnamed, "name"); got != "New" {
		t.Fatalf("default name = %v, want New", got)
	}

	// Explicit values override defaults; a lead on the won stage is won.
	wonStage := recordID(t, env, "crm.stage", "name", "Won")
	opp, err := env.Create("crm.lead", Attrs{
		"name": "Big opportunity", "type": "opportunity", "stage_id": wonStage,
		"expected_revenue": 2000.0, "probability": 50.0,
		"date_deadline": "2026-12-31",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", opp, "type"); got != "opportunity" {
		t.Fatalf("explicit type = %v", got)
	}
	if got := env.Read("crm.lead", opp, "won_status"); got != "won" {
		t.Fatalf("won-stage lead status = %v, want won", got)
	}
	if got := orm.ToFloat(env.Read("crm.lead", opp, "prorated_revenue")); !approx(got, 1000.0) {
		t.Fatalf("opp prorated_revenue = %v, want 1000", got)
	}
	if got := env.Read("crm.lead", opp, "date_deadline"); got != "2026-12-31" {
		t.Fatalf("date_deadline = %v", got)
	}

	// Editing revenue or probability recomputes prorated revenue.
	if err := env.Write("crm.lead", []int{lead}, Attrs{
		"expected_revenue": 1500.0, "probability": 80.0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := orm.ToFloat(env.Read("crm.lead", lead, "prorated_revenue")); !approx(got, 1200.0) {
		t.Fatalf("prorated_revenue after edit = %v, want 1200", got)
	}
}

func TestCRMLeadLifecycle(t *testing.T) {
	env := seededEnv(t)
	reason := recordID(t, env, "crm.lost.reason", "name", "Too expensive")
	wonStage := recordID(t, env, "crm.stage", "name", "Won")
	newStage := recordID(t, env, "crm.stage", "name", "New")

	lead, err := env.Create("crm.lead", Attrs{
		"name": "Lifecycle", "expected_revenue": 1000.0, "probability": 20.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}

	// Convert to opportunity.
	res, err := env.Invoke("crm.lead", []int{lead}, "action_convert_to_opportunity")
	if err != nil || res != true {
		t.Fatalf("action_convert_to_opportunity = %v, %v", res, err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", lead, "type"); got != "opportunity" {
		t.Fatalf("type after convert = %v", got)
	}

	// Mark won: moved to the won stage, 100% probability, closed stamp.
	if _, err := env.Invoke("crm.lead", []int{lead}, "action_set_won"); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", lead, "stage_id")); got != wonStage {
		t.Fatalf("stage after won = %d, want %d", got, wonStage)
	}
	if got := orm.ToFloat(env.Read("crm.lead", lead, "probability")); !approx(got, 100.0) {
		t.Fatalf("probability after won = %v, want 100", got)
	}
	if got := orm.ToFloat(env.Read("crm.lead", lead, "prorated_revenue")); !approx(got, 1000.0) {
		t.Fatalf("prorated after won = %v, want 1000", got)
	}
	if got := env.Read("crm.lead", lead, "won_status"); got != "won" {
		t.Fatalf("won_status after won = %v", got)
	}
	if got := env.Read("crm.lead", lead, "active"); got != true {
		t.Fatalf("active after won = %v", got)
	}
	if stamp, _ := env.Read("crm.lead", lead, "date_closed").(string); stamp == "" {
		t.Fatal("date_closed not set by action_set_won")
	}

	// Mark lost with a reason: archived, 0% probability, reason recorded.
	if _, err := env.Invoke("crm.lead", []int{lead}, "action_set_lost", reason); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", lead, "active"); got != false {
		t.Fatalf("active after lost = %v, want false", got)
	}
	if got := orm.ToFloat(env.Read("crm.lead", lead, "probability")); got != 0 {
		t.Fatalf("probability after lost = %v, want 0", got)
	}
	if got := orm.ToFloat(env.Read("crm.lead", lead, "prorated_revenue")); got != 0 {
		t.Fatalf("prorated after lost = %v, want 0", got)
	}
	if got := env.Read("crm.lead", lead, "won_status"); got != "lost" {
		t.Fatalf("won_status after lost = %v", got)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", lead, "lost_reason_id")); got != reason {
		t.Fatalf("lost_reason_id = %d, want %d", got, reason)
	}

	// Reopen: active again, loss fields cleared, probability reset, stage
	// moved off the won stage back to the default open stage.
	if _, err := env.Invoke("crm.lead", []int{lead}, "action_reopen"); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", lead, "active"); got != true {
		t.Fatalf("active after reopen = %v, want true", got)
	}
	if got := orm.ToFloat(env.Read("crm.lead", lead, "probability")); !approx(got, 10.0) {
		t.Fatalf("probability after reopen = %v, want 10", got)
	}
	if got := env.Read("crm.lead", lead, "won_status"); got != "pending" {
		t.Fatalf("won_status after reopen = %v", got)
	}
	if got := env.Read("crm.lead", lead, "date_closed"); got != nil {
		t.Fatalf("date_closed after reopen = %v, want nil", got)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", lead, "lost_reason_id")); got != 0 {
		t.Fatalf("lost_reason_id after reopen = %d, want 0", got)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", lead, "stage_id")); got != newStage {
		t.Fatalf("stage after reopen = %d, want New %d", got, newStage)
	}

	// Unknown lost reason is rejected and leaves the lead untouched.
	if _, err := env.Invoke("crm.lead", []int{lead}, "action_set_lost", 999999); err == nil ||
		!strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("action_set_lost(bad reason) err = %v", err)
	}
	if got := env.Read("crm.lead", lead, "active"); got != true {
		t.Fatal("lead must stay active after rejected lost action")
	}
}

func TestCRMActionSetWonRequiresWonStage(t *testing.T) {
	env := testEnv(t)
	stage, err := env.Create("crm.stage", Attrs{"name": "Open"})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := env.Create("crm.lead", Attrs{"name": "No won stage", "stage_id": stage})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Invoke("crm.lead", []int{lead}, "action_set_won"); err == nil ||
		!strings.Contains(err.Error(), "No won stage") {
		t.Fatalf("action_set_won without won stage err = %v", err)
	}
}

func TestCRMConstraints(t *testing.T) {
	env := seededEnv(t)
	lead, err := env.Create("crm.lead", Attrs{"name": "Bad probability"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Write("crm.lead", []int{lead}, Attrs{"probability": 150.0}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err == nil || !strings.Contains(err.Error(), "Probability") {
		t.Fatalf("probability > 100 err = %v", err)
	}

	env2 := seededEnv(t)
	lead2, err := env2.Create("crm.lead", Attrs{"name": "Negative revenue"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env2.Write("crm.lead", []int{lead2}, Attrs{"expected_revenue": -1.0}); err != nil {
		t.Fatal(err)
	}
	if err := env2.Flush(); err == nil || !strings.Contains(err.Error(), "Expected revenue") {
		t.Fatalf("negative revenue err = %v", err)
	}

	// A second is_won stage is rejected; the seeded Won stage is unique.
	env3 := seededEnv(t)
	if _, err := env3.Create("crm.stage", Attrs{"name": "Second Won", "is_won": true}); err != nil {
		t.Fatal(err)
	}
	if err := env3.Flush(); err == nil || !strings.Contains(err.Error(), "won stage") {
		t.Fatalf("second won stage err = %v", err)
	}

	// Boundary values are accepted.
	env4 := seededEnv(t)
	ok, err := env4.Create("crm.lead", Attrs{"name": "Edges", "probability": 0.0, "expected_revenue": 0.0})
	if err != nil {
		t.Fatal(err)
	}
	if err := env4.Write("crm.lead", []int{ok}, Attrs{"probability": 100.0}); err != nil {
		t.Fatal(err)
	}
	if err := env4.Flush(); err != nil {
		t.Fatalf("boundary probabilities must be valid: %v", err)
	}
}

func TestCRMLeadSearchTagsAndStageRecompute(t *testing.T) {
	env := seededEnv(t)
	wonStage := recordID(t, env, "crm.stage", "name", "Won")
	vip, err := env.Create("crm.tag", Attrs{"name": "VIP", "color": 1})
	if err != nil {
		t.Fatal(err)
	}
	partner, err := env.Create("crm.tag", Attrs{"name": "Partner", "color": 2})
	if err != nil {
		t.Fatal(err)
	}
	alpha, err := env.Create("crm.lead", Attrs{
		"name": "Alpha lead", "type": "lead", "priority": "2",
		"partner_name": "Alpha Corp", "email_from": "buyer@alpha.test",
		"city": "Paris", "expected_revenue": 500.0, "probability": 20.0,
		"tag_ids": []int{vip},
	})
	if err != nil {
		t.Fatal(err)
	}
	beta, err := env.Create("crm.lead", Attrs{
		"name": "Beta opportunity", "type": "opportunity", "stage_id": wonStage,
		"partner_name": "Beta Inc", "email_from": "cto@beta.test",
		"expected_revenue": 2000.0, "probability": 50.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	// Seed no longer has this lead's tags; link Partner after creation.
	if err := env.Write("crm.lead", []int{alpha}, Attrs{"tag_ids": []int{vip, partner}}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		domain []any
		want   []int
	}{
		{"type lead", []any{[]any{"type", "=", "lead"}}, []int{alpha}},
		{"type opportunity", []any{[]any{"type", "=", "opportunity"}}, []int{beta}},
		{"priority high", []any{[]any{"priority", "=", "2"}}, []int{alpha}},
		{"expected revenue >= 1000", []any{[]any{"expected_revenue", ">=", 1000.0}}, []int{beta}},
		{"email ilike alpha", []any{[]any{"email_from", "ilike", "%@alpha.test"}}, []int{alpha}},
		{"partner name ilike", []any{[]any{"partner_name", "ilike", "%beta%"}}, []int{beta}},
		{"won stage dotted", []any{[]any{"stage_id.is_won", "=", true}}, []int{beta}},
		{"won status", []any{[]any{"won_status", "=", "won"}}, []int{beta}},
		{"tag dotted", []any{[]any{"tag_ids.name", "ilike", "%vip%"}}, []int{alpha}},
		{"second tag dotted", []any{[]any{"tag_ids.name", "=", "Partner"}}, []int{alpha}},
		{"combined pending opportunity", []any{
			[]any{"type", "=", "opportunity"},
			[]any{"won_status", "=", "pending"},
		}, []int{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := env.SearchDomain("crm.lead", tc.domain)
			if err != nil {
				t.Fatal(err)
			}
			if got == nil {
				got = []int{}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("SearchDomain(%v) = %v, want %v", tc.domain, got, tc.want)
			}
		})
	}

	// Toggling is_won on the referenced stage recomputes won_status on the
	// leads already sitting in that stage.
	if err := env.Write("crm.stage", []int{wonStage}, Attrs{"is_won": false}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", beta, "won_status"); got != "pending" {
		t.Fatalf("won_status after clearing stage.is_won = %v, want pending", got)
	}
	if err := env.Write("crm.stage", []int{wonStage}, Attrs{"is_won": true}); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", beta, "won_status"); got != "won" {
		t.Fatalf("won_status after restoring stage.is_won = %v, want won", got)
	}

	// Archiving a lead marks it lost and active=False; closing it as lost
	// (via action_set_lost) is reflected by won_status/domain search.
	if _, err := env.Invoke("crm.lead", []int{alpha}, "action_set_lost"); err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.lead", alpha, "won_status"); got != "lost" {
		t.Fatalf("won_status after lost = %v", got)
	}
	ids, err := env.SearchDomain("crm.lead", []any{[]any{"won_status", "=", "lost"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []int{alpha}) {
		t.Fatalf("lost search = %v, want [%d]", ids, alpha)
	}
}

func TestCRMTeamsAndTags(t *testing.T) {
	env := seededEnv(t)
	user, err := env.Create("res.users", Attrs{"login": "sales@example.com", "name": "Sales Rep"})
	if err != nil {
		t.Fatal(err)
	}
	team, err := env.Create("crm.team", Attrs{
		"name": "Europe", "user_id": user, "member_ids": []int{user}, "sequence": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := env.Read("crm.team", team, "user_id"); orm.ToFloat(got) != float64(user) {
		t.Fatalf("team user_id = %v, want %d", got, user)
	}
	if ids, err := env.SearchDomain("crm.team", []any{[]any{"member_ids.login", "=", "sales@example.com"}}); err != nil ||
		!reflect.DeepEqual(ids, []int{team}) {
		t.Fatalf("teams by member login = %v, %v", ids, err)
	}
	if got := env.DisplayName("crm.team", team); got != "Europe" {
		t.Fatalf("team display name = %q", got)
	}
	// Default team still picks the seeded Sales team (sequence 1).
	lead, err := env.Create("crm.lead", Attrs{"name": "Uses default team"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Flush(); err != nil {
		t.Fatal(err)
	}
	sales := recordID(t, env, "crm.team", "name", "Sales")
	if got, _ := orm.ToInt(env.Read("crm.lead", lead, "team_id")); got != sales {
		t.Fatalf("default team = %d, want Sales %d", got, sales)
	}
}
