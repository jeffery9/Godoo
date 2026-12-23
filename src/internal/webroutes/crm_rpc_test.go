package webroutes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"godoo/addons/crm"
	"godoo/internal/addons/base"
	"godoo/internal/config"
	"godoo/internal/orm"
	"godoo/internal/session"
)

func crmTestServer(t *testing.T) (*Server, func() *orm.Env) {
	t.Helper()
	reg, err := orm.LoadRegistry(map[string]*orm.Module{
		"base": base.Module(), "crm": crm.Module(),
	}, []string{"crm"})
	if err != nil {
		t.Fatal(err)
	}
	mem := orm.NewMemoryStore()
	newEnv := func() *orm.Env { return orm.NewEnvironmentWithStore(reg, mem) }
	if err := SeedAdmin(newEnv()); err != nil {
		t.Fatal(err)
	}
	if err := SeedMetadata(newEnv()); err != nil {
		t.Fatal(err)
	}
	for _, name := range reg.Loaded {
		seed := orm.SeedFor(name)
		if seed == nil {
			continue
		}
		if err := seed(newEnv()); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{DBName: "godoo_backend", HTTPPort: 8070}
	srv, err := New(cfg, reg, session.NewMemoryStore(session.DefaultTTL), newEnv)
	if err != nil {
		t.Fatal(err)
	}
	return srv, newEnv
}

func TestCRMWebRPC(t *testing.T) {
	srv, newEnv := crmTestServer(t)
	mux := http.NewServeMux()
	srv.Register(mux)
	cookie := loginCookie(t, mux)
	env := newEnv()
	adminID := env.Store.Search("res.users", "login", "admin")[0]

	// The seeded Pipeline action opens crm.lead in kanban/list/form.
	actionIDs := env.Store.Search("ir.actions.act_window", "name", "Pipeline")
	if len(actionIDs) != 1 {
		t.Fatalf("Pipeline action ids = %v", actionIDs)
	}
	rec := rpc(mux, "/web/action/load", "call",
		fmt.Sprintf(`{"action_id":%d,"context":{}}`, actionIDs[0]), []*http.Cookie{cookie})
	body := rec.Body.String()
	for _, want := range []string{`"res_model":"crm.lead"`, `"kanban"`, `"list"`, `"form"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("Pipeline action/load missing %s: %s", want, body)
		}
	}

	// load_menus exposes the CRM app, Pipeline and Configuration menus.
	menus, _ := callKW(t, mux, cookie, "ir.ui.menu", "load_menus", "[]", "{}")
	menuJSON, _ := json.Marshal(menus)
	for _, want := range []string{"CRM", "Pipeline", "Configuration", "Sales Teams", "Lost Reasons"} {
		if !strings.Contains(string(menuJSON), want) {
			t.Fatalf("load_menus missing %q: %s", want, menuJSON)
		}
	}

	// get_views on the lead form resolves every relational comodel used by
	// embedded fields (stage, team, tags, user, currency, lost reason).
	result, _ := callKW(t, mux, cookie, "crm.lead", "get_views",
		`[[[null,"form"]]]`, "{}")
	models, ok := result.(map[string]any)["models"].(map[string]any)
	if !ok {
		t.Fatalf("get_views result = %v", result)
	}
	for _, model := range []string{
		"crm.lead", "crm.stage", "crm.team", "crm.tag", "crm.lost.reason",
		"res.users", "res.currency",
	} {
		entry, ok := models[model].(map[string]any)
		if !ok {
			t.Fatalf("get_views models missing %s: %v", model, models)
		}
		if _, ok := entry["fields"].(map[string]any); !ok {
			t.Fatalf("get_views model %s missing fields", model)
		}
	}
	result, _ = callKW(t, mux, cookie, "crm.lead", "get_views",
		`[[[null,"kanban"]]]`, "{}")
	models, _ = result.(map[string]any)["models"].(map[string]any)
	for _, model := range []string{"crm.lead", "crm.stage", "crm.team", "crm.tag", "res.users"} {
		if _, ok := models[model]; !ok {
			t.Fatalf("kanban get_views models missing %s: %v", model, models)
		}
	}

	// create through call_kw: defaults fill stage New, team Sales, type lead,
	// priority 0, active true, user_id = current user; prorated_revenue and
	// won_status are computed.
	created, _ := callKW(t, mux, cookie, "crm.lead", "create",
		`[{"name":"RPC Deal","partner_name":"RPC Corp","contact_name":"Rita",`+
			`"email_from":"rita@rpc.test","expected_revenue":1200.0,"probability":50.0}]`, "{}")
	leadID := int(orm.ToFloat(created))
	if leadID == 0 {
		t.Fatalf("create crm.lead returned %v", created)
	}
	newStage := env.Store.Search("crm.stage", "name", "New")[0]
	salesTeam := env.Store.Search("crm.team", "name", "Sales")[0]
	if got, _ := orm.ToInt(env.Read("crm.lead", leadID, "stage_id")); got != newStage {
		t.Fatalf("default stage_id = %d, want New %d", got, newStage)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", leadID, "team_id")); got != salesTeam {
		t.Fatalf("default team_id = %d, want Sales %d", got, salesTeam)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", leadID, "user_id")); got != adminID {
		t.Fatalf("default user_id = %d, want current user %d", got, adminID)
	}
	for field, want := range map[string]any{
		"type": "lead", "priority": "0", "active": true, "won_status": "pending",
	} {
		if got := env.Read("crm.lead", leadID, field); got != want {
			t.Fatalf("lead %s = %v, want %v", field, got, want)
		}
	}

	// web_read returns computed and relational values as the OWL client expects.
	result, _ = callKW(t, mux, cookie, "crm.lead", "web_read",
		fmt.Sprintf(`[[%d],{"name":{},"partner_name":{},"expected_revenue":{},"probability":{},`+
			`"prorated_revenue":{},"won_status":{},"stage_id":{"fields":{"name":{}}},`+
			`"team_id":{"fields":{"name":{}}},"user_id":{"fields":{"name":{}}}}]`, leadID), "{}")
	rows, ok := result.([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("web_read crm.lead = %v", result)
	}
	row := rows[0].(map[string]any)
	if row["name"] != "RPC Deal" || row["partner_name"] != "RPC Corp" ||
		row["won_status"] != "pending" {
		t.Fatalf("web_read row = %v", row)
	}
	if got := orm.ToFloat(row["prorated_revenue"]); got != 600.0 {
		t.Fatalf("prorated_revenue = %v, want 600", got)
	}
	stageRel, _ := row["stage_id"].(map[string]any)
	if int(orm.ToFloat(stageRel["id"])) != newStage || stageRel["name"] != "New" {
		t.Fatalf("stage_id = %v, want {id:%d name:New}", row["stage_id"], newStage)
	}
	teamRel, _ := row["team_id"].(map[string]any)
	if int(orm.ToFloat(teamRel["id"])) != salesTeam || teamRel["name"] != "Sales" {
		t.Fatalf("team_id = %v, want {id:%d name:Sales}", row["team_id"], salesTeam)
	}

	// action_set_won over call_kw: stage Won, probability 100, won_status won.
	// The call returns True (a non-dict result, which call_button closes).
	result, _ = callKW(t, mux, cookie, "crm.lead", "action_set_won",
		fmt.Sprintf(`[[%d]]`, leadID), "{}")
	if result != true {
		t.Fatalf("action_set_won result = %v", result)
	}
	wonStage := env.Store.Search("crm.stage", "name", "Won")[0]
	if got, _ := orm.ToInt(env.Read("crm.lead", leadID, "stage_id")); got != wonStage {
		t.Fatalf("stage after RPC won = %d, want %d", got, wonStage)
	}
	if got := env.Read("crm.lead", leadID, "won_status"); got != "won" {
		t.Fatalf("won_status after RPC won = %v", got)
	}
	if got := orm.ToFloat(env.Read("crm.lead", leadID, "probability")); got != 100.0 {
		t.Fatalf("probability after RPC won = %v, want 100", got)
	}
	if got := orm.ToFloat(env.Read("crm.lead", leadID, "prorated_revenue")); got != 1200.0 {
		t.Fatalf("prorated after RPC won = %v, want 1200", got)
	}

	// action_set_lost with a reason id archives the lead and records why.
	reasonID := env.Store.Search("crm.lost.reason", "name", "Too expensive")[0]
	result, _ = callKW(t, mux, cookie, "crm.lead", "action_set_lost",
		fmt.Sprintf(`[[%d],%d]`, leadID, reasonID), "{}")
	if result != true {
		t.Fatalf("action_set_lost result = %v", result)
	}
	if got := env.Read("crm.lead", leadID, "active"); got != false {
		t.Fatalf("active after RPC lost = %v", got)
	}
	if got := env.Read("crm.lead", leadID, "won_status"); got != "lost" {
		t.Fatalf("won_status after RPC lost = %v", got)
	}
	if got, _ := orm.ToInt(env.Read("crm.lead", leadID, "lost_reason_id")); got != reasonID {
		t.Fatalf("lost_reason_id after RPC lost = %d, want %d", got, reasonID)
	}

	// action_reopen restores it; search_read with a domain finds it pending.
	result, _ = callKW(t, mux, cookie, "crm.lead", "action_reopen",
		fmt.Sprintf(`[[%d]]`, leadID), "{}")
	if result != true {
		t.Fatalf("action_reopen result = %v", result)
	}
	result, _ = callKW(t, mux, cookie, "crm.lead", "search_read",
		`[[["won_status","=","pending"]]]`, `{"fields":["name","won_status","stage_id"]}`)
	rows, ok = result.([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("search_read pending = %v", result)
	}
	row = rows[0].(map[string]any)
	if row["name"] != "RPC Deal" || row["won_status"] != "pending" {
		t.Fatalf("search_read row = %v", row)
	}

	// Invalid lost reason through RPC surfaces a user-facing error.
	rec = rpc(mux, "/web/dataset/call_kw", "call",
		fmt.Sprintf(`{"model":"crm.lead","method":"action_set_lost","args":[[%d],999999],"kwargs":{}}`, leadID),
		[]*http.Cookie{cookie})
	if !strings.Contains(rec.Body.String(), "does not exist") {
		t.Fatalf("bad lost reason response = %s", rec.Body.String())
	}
}
