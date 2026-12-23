// Package seed loads Odoo-style XML record files into an orm.Env: module
// seed data (<record> for business models and metadata, plus <menuitem>)
// with ref= resolution and a restricted eval= literal subset. Modules embed
// their own views/ and data/ XML files and call XML from their single
// seed.go. This mirrors Odoo's XML data loading while staying stateless.
package seed

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"godoo/internal/orm"
)

// --- minimal XML tree (arch re-serialization for arch_base storage) ---

type xmlAttr struct{ Name, Value string }

type xmlNode struct {
	Name     string
	Attrs    []xmlAttr
	Children []*xmlNode
	Text     string
}

func (n *xmlNode) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name == name {
			return a.Value
		}
	}
	return ""
}

func parseXML(content string) (*xmlNode, error) {
	dec := xml.NewDecoder(strings.NewReader(content))
	root := &xmlNode{Name: "#root"}
	stack := []*xmlNode{root}
	for {
		tok, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node := &xmlNode{Name: t.Name.Local}
			for _, a := range t.Attr {
				node.Attrs = append(node.Attrs, xmlAttr{a.Name.Local, a.Value})
			}
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, node)
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			stack[len(stack)-1].Text += string(t)
		}
	}
	return root, nil
}

func (n *xmlNode) serialize() string {
	var b strings.Builder
	b.WriteString("<" + n.Name)
	for _, a := range n.Attrs {
		var buf bytes.Buffer
		_ = xml.EscapeText(&buf, []byte(a.Value))
		b.WriteString(" " + a.Name + `="` + strings.ReplaceAll(buf.String(), `"`, "&quot;") + `"`)
	}
	text := strings.TrimSpace(n.Text)
	if len(n.Children) == 0 && text == "" {
		b.WriteString("/>")
		return b.String()
	}
	b.WriteString(">")
	if text != "" {
		var buf bytes.Buffer
		_ = xml.EscapeText(&buf, []byte(text))
		b.WriteString(buf.String())
	}
	for _, c := range n.Children {
		b.WriteString(c.serialize())
	}
	b.WriteString("</" + n.Name + ">")
	return b.String()
}

// --- record seeding ---

type xmlField struct {
	name  string
	ref   string
	eval  string
	typ   string
	text  string
	inner string // serialized children (arch/html fields)
}

type xmlRecord struct {
	id     string
	model  string
	fields []xmlField
}

type xmlMenu struct {
	id, name, parent, action string
	sequence                 int
}

func parseRecords(root *xmlNode) (records []xmlRecord, menus []xmlMenu) {
	var walk func(n *xmlNode)
	walk = func(n *xmlNode) {
		for _, c := range n.Children {
			switch c.Name {
			case "record":
				rec := xmlRecord{id: c.attr("id"), model: c.attr("model")}
				for _, f := range c.Children {
					if f.Name != "field" {
						continue
					}
					xf := xmlField{name: f.attr("name"), ref: f.attr("ref"), eval: f.attr("eval"), typ: f.attr("type"), text: strings.TrimSpace(f.Text)}
					var inner strings.Builder
					for _, ch := range f.Children {
						inner.WriteString(ch.serialize())
					}
					xf.inner = inner.String()
					rec.fields = append(rec.fields, xf)
				}
				records = append(records, rec)
			case "menuitem":
				seq, _ := strconv.Atoi(c.attr("sequence"))
				menus = append(menus, xmlMenu{
					id: c.attr("id"), name: c.attr("name"), parent: c.attr("parent"),
					action: c.attr("action"), sequence: seq,
				})
			default:
				walk(c)
			}
		}
	}
	walk(root)
	return records, menus
}

// XML loads one Odoo-style data document into env. Records are applied
// first (so <menuitem> action/parent refs resolve against them), then
// menus; records are matched by natural key to stay idempotent across
// boots. Pending writes are flushed before returning.
func XML(env *orm.Env, content string) error {
	root, err := parseXML(content)
	if err != nil {
		return err
	}
	records, menus := parseRecords(root)
	refs := map[string]int{}
	for _, rec := range records {
		id, err := seedRecord(env, rec, refs)
		if err != nil {
			return err
		}
		refs[rec.id] = id
	}
	for _, menu := range menus {
		id, err := seedMenu(env, menu, refs)
		if err != nil {
			return err
		}
		refs[menu.id] = id
	}
	return env.Flush()
}
func resolveRef(env *orm.Env, refs map[string]int, ref string) (int, error) {
	if ref == "base.user_admin" {
		if ids := env.Store.Search("res.users", "login", "admin"); len(ids) > 0 {
			return ids[0], nil
		}
		return 0, fmt.Errorf("ref %q: admin user not seeded yet", ref)
	}
	if id, ok := refs[ref]; ok {
		return id, nil
	}
	return 0, fmt.Errorf("unknown ref %q", ref)
}

// naturalKeyID finds an existing record by the model's natural key.
func naturalKeyID(env *orm.Env, model string, vals orm.Attrs) int {
	m := env.Reg.Models[model]
	if m == nil {
		return 0
	}
	keyFields := []string{"name", "login"}
	if model == "ir.actions.act_window" {
		keyFields = []string{"name"}
	}
	for _, kf := range keyFields {
		want, ok := vals[kf]
		if !ok {
			continue
		}
		for _, id := range env.Store.Search(model, kf, want) {
			rec, _ := env.Store.Get(model, id)
			match := true
			// act_window disambiguated by res_model too.
			if model == "ir.actions.act_window" {
				if rec["res_model"] != vals["res_model"] {
					match = false
				}
			}
			if model == "ir.ui.view" {
				if rec["model"] != vals["model"] {
					match = false
				}
			}
			if match {
				return id
			}
		}
	}
	return 0
}

func convertFieldValue(env *orm.Env, model string, fd *orm.Field, xf xmlField, refs map[string]int) (any, error) {
	if xf.ref != "" {
		return resolveRef(env, refs, xf.ref)
	}
	text := xf.text
	switch fd.Type {
	case "integer":
		n, err := strconv.Atoi(text)
		if err != nil {
			return nil, fmt.Errorf("field %s: bad integer %q", fd.Name, text)
		}
		return n, nil
	case "float", "monetary":
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("field %s: bad float %q", fd.Name, text)
		}
		return f, nil
	case "boolean":
		return text == "1" || strings.EqualFold(text, "true"), nil
	default:
		if xf.inner != "" && (fd.Type == "text" || fd.Type == "char") {
			return xf.inner, nil
		}
		return text, nil
	}
}

func seedRecord(env *orm.Env, rec xmlRecord, refs map[string]int) (int, error) {
	m := env.Reg.Models[rec.model]
	if m == nil {
		return 0, fmt.Errorf("seed %s: unknown model %q", rec.id, rec.model)
	}
	vals := orm.Attrs{}
	type evalField struct {
		fd  *orm.Field
		xf  xmlField
		cmd any
	}
	var evalFields []evalField
	for _, xf := range rec.fields {
		fieldName := xf.name
		if rec.model == "ir.ui.view" && fieldName == "arch" {
			vals["arch_base"] = xf.inner
			continue
		}
		fd := m.Fields[fieldName]
		if fd == nil {
			return 0, fmt.Errorf("seed %s: %s has no field %q", rec.id, rec.model, fieldName)
		}
		if xf.eval != "" {
			parsed, err := parseEvalLiteral(xf.eval, env, refs)
			if err != nil {
				return 0, fmt.Errorf("seed %s field %s: %w", rec.id, fieldName, err)
			}
			evalFields = append(evalFields, evalField{fd, xf, parsed})
			continue
		}
		v, err := convertFieldValue(env, rec.model, fd, xf, refs)
		if err != nil {
			return 0, fmt.Errorf("seed %s: %w", rec.id, err)
		}
		vals[fieldName] = v
	}
	if existing := naturalKeyID(env, rec.model, vals); existing != 0 {
		return existing, nil
	}
	id, err := env.Create(rec.model, vals)
	if err != nil {
		return 0, fmt.Errorf("seed %s (%s): %w", rec.id, rec.model, err)
	}
	for _, ef := range evalFields {
		if err := applyEvalCommands(env, rec.model, id, ef.fd, ef.cmd); err != nil {
			return 0, fmt.Errorf("seed %s field %s: %w", rec.id, ef.fd.Name, err)
		}
	}
	return id, nil
}

func seedMenu(env *orm.Env, menu xmlMenu, refs map[string]int) (int, error) {
	parentID := 0
	if menu.parent != "" {
		var ok bool
		parentID, ok = refs[menu.parent]
		if !ok {
			return 0, fmt.Errorf("menu %s: unknown parent ref %q", menu.id, menu.parent)
		}
	}
	actionStr := ""
	if menu.action != "" {
		if aid, ok := refs[menu.action]; ok {
			actionStr = fmt.Sprintf("ir.actions.act_window,%d", aid)
		} else {
			return 0, fmt.Errorf("menu %s: unknown action ref %q", menu.id, menu.action)
		}
	}
	for _, id := range env.Store.Search("ir.ui.menu", "name", menu.name) {
		rec, _ := env.Store.Get("ir.ui.menu", id)
		pid, _ := orm.ToInt(rec["parent_id"])
		if pid == parentID {
			return id, nil
		}
	}
	vals := orm.Attrs{"name": menu.name, "sequence": menu.sequence}
	if parentID != 0 {
		vals["parent_id"] = parentID
	}
	if actionStr != "" {
		vals["action"] = actionStr
	}
	id, err := env.Create("ir.ui.menu", vals)
	if err != nil {
		return 0, fmt.Errorf("seed menu %s: %w", menu.id, err)
	}
	return id, nil
}

// --- restricted eval literal parser for demo data ---
// Supports only: lists/tuples, dicts with string keys and scalar values,
// numbers, strings, and ref('xmlid') calls. Anything else is an error.
// This is NOT Python evaluation: no operators, calls (except ref), names.

type refID string

type evalParser struct {
	s   string
	pos int
}

func parseEvalLiteral(expr string, env *orm.Env, refs map[string]int) (any, error) {
	p := &evalParser{s: expr}
	v, err := p.parseValue(env, refs)
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.s) {
		return nil, fmt.Errorf("trailing characters in eval %q", expr)
	}
	return v, nil
}

func (p *evalParser) skipWS() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t' || p.s[p.pos] == '\n') {
		p.pos++
	}
}

func (p *evalParser) parseValue(env *orm.Env, refs map[string]int) (any, error) {
	p.skipWS()
	if p.pos >= len(p.s) {
		return nil, fmt.Errorf("unexpected end of eval")
	}
	switch c := p.s[p.pos]; {
	case c == '[' || c == '(':
		closeCh := byte(']')
		if c == '(' {
			closeCh = ')'
		}
		p.pos++
		var elems []any
		for {
			p.skipWS()
			if p.pos < len(p.s) && p.s[p.pos] == closeCh {
				p.pos++
				return elems, nil
			}
			v, err := p.parseValue(env, refs)
			if err != nil {
				return nil, err
			}
			elems = append(elems, v)
			p.skipWS()
			if p.pos < len(p.s) && p.s[p.pos] == ',' {
				p.pos++
				continue
			}
			if p.pos < len(p.s) && p.s[p.pos] == closeCh {
				p.pos++
				return elems, nil
			}
			return nil, fmt.Errorf("expected ',' or %q in eval at %d", closeCh, p.pos)
		}
	case c == '{':
		p.pos++
		out := map[string]any{}
		for {
			p.skipWS()
			if p.pos < len(p.s) && p.s[p.pos] == '}' {
				p.pos++
				return out, nil
			}
			kv, err := p.parseValue(env, refs)
			if err != nil {
				return nil, err
			}
			key, ok := kv.(string)
			if !ok {
				return nil, fmt.Errorf("dict key must be a string in eval")
			}
			p.skipWS()
			if p.pos >= len(p.s) || p.s[p.pos] != ':' {
				return nil, fmt.Errorf("expected ':' in eval dict")
			}
			p.pos++
			vv, err := p.parseValue(env, refs)
			if err != nil {
				return nil, err
			}
			out[key] = vv
			p.skipWS()
			if p.pos < len(p.s) && p.s[p.pos] == ',' {
				p.pos++
				continue
			}
			if p.pos < len(p.s) && p.s[p.pos] == '}' {
				p.pos++
				return out, nil
			}
			return nil, fmt.Errorf("expected ',' or '}' in eval dict")
		}
	case c == '\'' || c == '"':
		return p.parseString()
	case c == '-' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	default:
		// identifier: only ref('...') is supported
		start := p.pos
		for p.pos < len(p.s) && (p.s[p.pos] == '_' || p.s[p.pos] == '.' ||
			(p.s[p.pos] >= 'a' && p.s[p.pos] <= 'z') || (p.s[p.pos] >= 'A' && p.s[p.pos] <= 'Z')) {
			p.pos++
		}
		ident := p.s[start:p.pos]
		if ident != "ref" {
			return nil, fmt.Errorf("unsupported name %q in eval (only ref() is allowed)", ident)
		}
		p.skipWS()
		if p.pos >= len(p.s) || p.s[p.pos] != '(' {
			return nil, fmt.Errorf("expected '(' after ref in eval")
		}
		p.pos++
		sv, err := p.parseValue(env, refs)
		if err != nil {
			return nil, err
		}
		str, ok := sv.(string)
		if !ok {
			return nil, fmt.Errorf("ref() argument must be a string")
		}
		p.skipWS()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return nil, fmt.Errorf("expected ')' after ref() argument")
		}
		p.pos++
		id, err := resolveRef(env, refs, str)
		if err != nil {
			return nil, err
		}
		return refID(fmt.Sprint(id)), nil
	}
}

func (p *evalParser) parseString() (any, error) {
	quote := p.s[p.pos]
	p.pos++
	var sb strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == '\\' && p.pos+1 < len(p.s) {
			p.pos++
			sb.WriteByte(p.s[p.pos])
			p.pos++
			continue
		}
		if c == quote {
			p.pos++
			return sb.String(), nil
		}
		sb.WriteByte(c)
		p.pos++
	}
	return nil, fmt.Errorf("unterminated string in eval")
}

func (p *evalParser) parseNumber() (any, error) {
	start := p.pos
	for p.pos < len(p.s) && (p.s[p.pos] == '-' || p.s[p.pos] == '.' ||
		(p.s[p.pos] >= '0' && p.s[p.pos] <= '9')) {
		p.pos++
	}
	text := p.s[start:p.pos]
	if strings.Contains(text, ".") {
		f, err := strconv.ParseFloat(text, 64)
		return f, err
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return nil, fmt.Errorf("bad number %q in eval", text)
	}
	return n, nil
}

func applyEvalCommands(env *orm.Env, model string, id int, fd *orm.Field, cmd any) error {
	cmds, ok := cmd.([]any)
	if !ok {
		return fmt.Errorf("eval for field %s must be a command list", fd.Name)
	}
	comodel, _ := fd.Attrs["comodel"].(string)
	resolveVal := func(v any) any {
		if r, ok := v.(refID); ok {
			rid, _ := strconv.Atoi(string(r))
			return rid
		}
		return v
	}
	switch fd.Type {
	case "many2many":
		list := []int{}
		for _, c := range cmds {
			tuple, ok := c.([]any)
			if !ok || len(tuple) < 1 {
				return fmt.Errorf("bad many2many command %v", c)
			}
			switch int(orm.ToFloat(tuple[0])) {
			case 4:
				if len(tuple) < 2 {
					return fmt.Errorf("link command needs a record id")
				}
				rid, _ := strconv.Atoi(string(tuple[1].(refID)))
				list = append(list, rid)
			case 6:
				if len(tuple) < 3 {
					return fmt.Errorf("set command needs an id list")
				}
				list = []int{}
				if arr, ok := tuple[2].([]any); ok {
					for _, x := range arr {
						rid, _ := strconv.Atoi(string(x.(refID)))
						list = append(list, rid)
					}
				}
			default:
				return fmt.Errorf("unsupported many2many eval command %v (only 4 and 6)", tuple[0])
			}
		}
		sort.Ints(list)
		return env.Write(model, []int{id}, orm.Attrs{fd.Name: list})
	case "one2many":
		inverse, _ := fd.Attrs["inverse"].(string)
		for _, c := range cmds {
			tuple, ok := c.([]any)
			if !ok || len(tuple) < 3 {
				return fmt.Errorf("bad one2many command %v", c)
			}
			if int(orm.ToFloat(tuple[0])) != 0 {
				return fmt.Errorf("unsupported one2many eval command %v (only create=0)", tuple[0])
			}
			dict, ok := tuple[2].(map[string]any)
			if !ok {
				return fmt.Errorf("one2many create command needs a dict")
			}
			vals := orm.Attrs{inverse: id}
			for k, v := range dict {
				vals[k] = resolveVal(v)
			}
			if _, err := env.Create(comodel, vals); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("eval not supported for field type %q", fd.Type)
	}
}
