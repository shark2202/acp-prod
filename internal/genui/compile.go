package genui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var identRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]*$`)

// decodeStrict parses JSON while rejecting duplicate object keys, which the
// standard decoder silently overwrites.
func decodeStrict(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after JSON value")
	}
	if tok, err := dec.Token(); err == nil {
		return nil, fmt.Errorf("unexpected trailing token %v", tok)
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); ok {
		switch d {
		case '{':
			m := map[string]any{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("object key must be a string")
				}
				if _, dup := m[k]; dup {
					return nil, fmt.Errorf("duplicate key %q", k)
				}
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				m[k] = v
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return m, nil
		case '[':
			arr := []any{}
			for dec.More() {
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return arr, nil
		}
		return nil, fmt.Errorf("unexpected delimiter %v", tok)
	}
	return tok, nil
}

func unsafeString(s string) string {
	low := strings.ToLower(s)
	for _, pat := range []string{"<script", "</", "<!--", "javascript:", "vbscript:", "data:", "file:", "expression(", "url(", "http://", "https://"} {
		if strings.Contains(low, pat) {
			return pat
		}
	}
	return ""
}

// Compile validates a workbench definition against the trusted registry and
// returns the compiled plan or field-level diagnostics.
func Compile(raw []byte, reg *Registry, limits Limits) (*Plan, []FieldError) {
	if reg == nil {
		reg = NewRegistry()
	}
	if limits.MaxBytes == 0 {
		limits = reg.Limits
	}
	var errs []FieldError
	add := func(code, ptr, msg string) {
		errs = append(errs, FieldError{Code: code, Pointer: ptr, Message: msg})
	}
	if len(raw) > limits.MaxBytes {
		add("limit_exceeded", "/", fmt.Sprintf("definition exceeds %d bytes", limits.MaxBytes))
		return nil, errs
	}
	doc, err := decodeStrict(raw)
	if err != nil {
		add("invalid_json", "/", err.Error())
		return nil, errs
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		add("invalid_schema", "/", "definition must be a JSON object")
		return nil, errs
	}
	allowedTop := map[string]bool{"schema": true, "base": true, "theme": true, "home": true, "navigation": true, "pages": true, "nodes": true, "queries": true, "actions": true}
	for k := range obj {
		if !allowedTop[k] {
			add("unknown_field", "/"+k, "unknown definition field")
		}
	}
	schema, ok := asInt(obj["schema"])
	if !ok {
		add("invalid_schema", "/schema", "schema must be an integer")
	} else if !containsInt(reg.SchemaVersions, int(schema)) {
		add("unsupported_schema", "/schema", fmt.Sprintf("schema %d is not supported", schema))
	}
	if b, present := obj["base"]; present {
		if n, ok := asInt(b); !ok || n < 0 {
			add("invalid_schema", "/base", "base must be a non-negative integer")
		}
	}
	theme, _ := obj["theme"].(string)
	if !containsStr(reg.Themes, theme) {
		add("unknown_theme", "/theme", fmt.Sprintf("theme %q is not registered", theme))
	}
	pages, pagesOK := obj["pages"].(map[string]any)
	if !pagesOK || len(pages) == 0 {
		add("invalid_schema", "/pages", "pages must be a non-empty object")
		pages = map[string]any{}
	}
	nodes, nodesOK := obj["nodes"].(map[string]any)
	if !nodesOK || len(nodes) == 0 {
		add("invalid_schema", "/nodes", "nodes must be a non-empty object")
		nodes = map[string]any{}
	}
	if len(nodes) > limits.MaxNodes {
		add("limit_exceeded", "/nodes", fmt.Sprintf("more than %d nodes", limits.MaxNodes))
	}
	queries, _ := obj["queries"].(map[string]any)
	if queries == nil {
		queries = map[string]any{}
	}
	if len(queries) > limits.MaxSubscriptions {
		add("limit_exceeded", "/queries", fmt.Sprintf("more than %d query bindings", limits.MaxSubscriptions))
	}
	actions, _ := obj["actions"].(map[string]any)
	if actions == nil {
		actions = map[string]any{}
	}
	home, _ := obj["home"].(string)
	if _, ok := pages[home]; !ok {
		add("unknown_route", "/home", fmt.Sprintf("home page %q is not declared", home))
	}
	nav, navOK := obj["navigation"].(map[string]any)
	if !navOK {
		add("invalid_schema", "/navigation", "navigation must be an object")
	}
	var navItems []string
	if navOK {
		placement, _ := nav["placement"].(string)
		if placement != "top" && placement != "side" {
			add("invalid_placement", "/navigation/placement", "placement must be top or side")
		}
		rawItems, _ := nav["items"].([]any)
		if len(rawItems) == 0 {
			add("invalid_schema", "/navigation/items", "navigation items must not be empty")
		}
		seen := map[string]bool{}
		for i, it := range rawItems {
			s, ok := it.(string)
			ptr := fmt.Sprintf("/navigation/items/%d", i)
			if !ok {
				add("invalid_schema", ptr, "navigation item must be a string")
				continue
			}
			if seen[s] {
				add("duplicate_route", ptr, fmt.Sprintf("duplicate navigation item %q", s))
			}
			seen[s] = true
			if _, ok := pages[s]; !ok {
				add("unknown_route", ptr, fmt.Sprintf("navigation item %q is not a page", s))
			}
			navItems = append(navItems, s)
		}
	}
	pageRoots := map[string]string{}
	rootOwner := map[string]string{}
	for _, name := range SortedKeys(pages) {
		rawPage, ok := pages[name].(map[string]any)
		ptr := "/pages/" + name
		if !ok {
			add("invalid_schema", ptr, "page must be an object")
			continue
		}
		root, _ := rawPage["root"].(string)
		if root == "" {
			add("invalid_schema", ptr+"/root", "page root is required")
			continue
		}
		if _, ok := nodes[root]; !ok {
			add("dangling_reference", ptr+"/root", fmt.Sprintf("root node %q does not exist", root))
			continue
		}
		if prev, dup := rootOwner[root]; dup {
			add("shared_subtree", ptr+"/root", fmt.Sprintf("node %q is already the root of page %q", root, prev))
			continue
		}
		rootOwner[root] = name
		pageRoots[name] = root
	}
	queryBinding := map[string]string{}
	for _, name := range SortedKeys(queries) {
		q, ok := queries[name].(string)
		ptr := "/queries/" + name
		if !identRe.MatchString(name) {
			add("invalid_schema", ptr, "query binding name is invalid")
		}
		if !ok {
			add("invalid_schema", ptr, "query binding must be a string")
			continue
		}
		if _, ok := reg.Queries[q]; !ok {
			add("unknown_query", ptr, fmt.Sprintf("query %q is not registered", q))
			continue
		}
		queryBinding[name] = q
	}
	actionKind := map[string]ActionDef{}
	for _, name := range SortedKeys(actions) {
		rawAct, ok := actions[name].(map[string]any)
		ptr := "/actions/" + name
		if !ok {
			add("invalid_schema", ptr, "action must be an object")
			continue
		}
		if !identRe.MatchString(name) {
			add("invalid_schema", ptr, "action name is invalid")
		}
		kind, _ := rawAct["kind"].(string)
		spec, ok := reg.Action(kind)
		if !ok {
			add("unknown_action", ptr+"/kind", fmt.Sprintf("action kind %q is not registered", kind))
			continue
		}
		for k := range rawAct {
			if k != "kind" && k != "page" && k != "params" {
				add("unknown_field", ptr+"/"+k, "unknown action field")
			}
		}
		def := ActionDef{Kind: kind}
		if kind == "navigate" {
			page, _ := rawAct["page"].(string)
			if _, ok := pages[page]; !ok {
				add("unknown_route", ptr+"/page", fmt.Sprintf("navigate page %q is not declared", page))
			}
			def.Page = page
			if _, has := rawAct["params"]; has {
				add("invalid_schema", ptr+"/params", "navigate does not take params")
			}
		} else if _, has := rawAct["page"]; has {
			add("invalid_schema", ptr+"/page", "only navigate actions take a page")
		} else {
			params, _ := rawAct["params"].(map[string]any)
			perrs := validateFields(params, spec.BindArgs, ptr+"/params")
			errs = append(errs, perrs...)
			if params != nil {
				def.Params = params
			}
		}
		actionKind[name] = def
	}
	nodeDefs := map[string]Node{}
	for _, name := range SortedKeys(nodes) {
		rawNode, ok := nodes[name].(map[string]any)
		ptr := "/nodes/" + name
		if !ok {
			add("invalid_schema", ptr, "node must be an object")
			continue
		}
		kind, _ := rawNode["kind"].(string)
		spec, ok := reg.Kinds[kind]
		if !ok {
			add("unknown_component", ptr+"/kind", fmt.Sprintf("component kind %q is not registered", kind))
			continue
		}
		for k := range rawNode {
			if _, ok := spec.Fields[k]; !ok {
				add("unknown_field", ptr+"/"+k, fmt.Sprintf("field %q is not allowed on %s", k, kind))
			}
		}
		for fname, fspec := range spec.Fields {
			raw, present := rawNode[fname]
			if fspec.Required && !present {
				add("missing_field", ptr+"/"+fname, fmt.Sprintf("%s requires %q", kind, fname))
				continue
			}
			if !present {
				continue
			}
			if msg := checkFieldValue(fname, raw, fspec); msg != "" {
				add("invalid_field", ptr+"/"+fname, msg)
			}
		}
		if spec.NeedsQuery {
			q, _ := rawNode["query"].(string)
			if _, ok := queryBinding[q]; !ok {
				add("dangling_reference", ptr+"/query", fmt.Sprintf("query binding %q is not declared", q))
			}
		}
		if spec.NeedsAction {
			a, _ := rawNode["action"].(string)
			if _, ok := actionKind[a]; !ok {
				add("dangling_reference", ptr+"/action", fmt.Sprintf("action %q is not declared", a))
			}
		}
		if spec.Container {
			children, _ := rawNode["children"].([]any)
			if len(children) == 0 {
				add("missing_field", ptr+"/children", fmt.Sprintf("%s requires at least one child", kind))
			}
			for i, ch := range children {
				cs, _ := ch.(string)
				if _, ok := nodes[cs]; !ok {
					add("dangling_reference", fmt.Sprintf("%s/children/%d", ptr, i), fmt.Sprintf("child node %q does not exist", cs))
				}
			}
		} else if _, has := rawNode["children"]; has {
			add("invalid_field", ptr+"/children", fmt.Sprintf("%s does not take children", kind))
		}
		if kind == "Grid" {
			if cols, ok := rawNode["columns"].(map[string]any); ok {
				if err := checkGridColumns(cols); err != "" {
					add("invalid_field", ptr+"/columns", err)
				}
			}
		}
		if kind == "Table" {
			if cols, ok := rawNode["columns"]; ok {
				if err := checkTableColumns(cols); err != "" {
					add("invalid_field", ptr+"/columns", err)
				}
			}
		}
		if kind == "OpenUI" {
			content, _ := rawNode["content"].(string)
			if _, perr := ParseOpenUI(content, reg.OpenUIKinds, queryBinding); perr != nil {
				add("invalid_openui", ptr+"/content", perr.Error())
			}
		}
		for k, v := range rawNode {
			if s, ok := v.(string); ok && k != "kind" {
				if pat := unsafeString(s); pat != "" {
					add("unsafe_content", ptr+"/"+k, fmt.Sprintf("string contains forbidden pattern %q", pat))
				}
			}
		}
		nd := Node{Kind: kind}
		_ = nd
		nodeDefs[name] = Node{}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	var def Definition
	remarshaled, err := json.Marshal(doc)
	if err != nil {
		add("invalid_json", "/", err.Error())
		return nil, errs
	}
	if err := json.Unmarshal(remarshaled, &def); err != nil {
		add("invalid_json", "/", err.Error())
		return nil, errs
	}
	if errs = validateForest(&def, limits); len(errs) > 0 {
		return nil, errs
	}
	if errs = validateReachability(&def); len(errs) > 0 {
		return nil, errs
	}
	plan := &Plan{
		Schema: def.Schema, Theme: def.Theme, Home: def.Home, Navigation: def.Navigation,
		Pages: def.Pages, Nodes: def.Nodes, Queries: def.Queries, Actions: def.Actions,
	}
	canon, _ := json.Marshal(def)
	sum := sha256.Sum256(canon)
	plan.Digest = hex.EncodeToString(sum[:])
	return plan, nil
}

func validateFields(got map[string]any, spec map[string]FieldSpec, ptr string) []FieldError {
	var errs []FieldError
	for k := range got {
		if _, ok := spec[k]; !ok {
			errs = append(errs, FieldError{Code: "unknown_field", Pointer: ptr + "/" + k, Message: "unknown argument"})
		}
	}
	for k, fs := range spec {
		raw, present := got[k]
		if fs.Required && !present {
			errs = append(errs, FieldError{Code: "missing_field", Pointer: ptr + "/" + k, Message: "required argument missing"})
			continue
		}
		if !present {
			continue
		}
		if msg := checkFieldValue(k, raw, fs); msg != "" {
			errs = append(errs, FieldError{Code: "invalid_field", Pointer: ptr + "/" + k, Message: msg})
		}
	}
	return errs
}

func checkFieldValue(name string, raw any, fs FieldSpec) string {
	switch fs.Type {
	case "string", "enum":
		s, ok := raw.(string)
		if !ok {
			return name + " must be a string"
		}
		if fs.MaxLen > 0 && len(s) > fs.MaxLen {
			return fmt.Sprintf("%s exceeds %d bytes", name, fs.MaxLen)
		}
		if fs.Type == "enum" && len(fs.Enum) > 0 && !containsStr(fs.Enum, s) {
			return fmt.Sprintf("%s must be one of %s", name, strings.Join(fs.Enum, ", "))
		}
		if pat := unsafeString(s); pat != "" {
			return fmt.Sprintf("%s contains forbidden pattern %q", name, pat)
		}
	case "int":
		n, ok := asInt(raw)
		if !ok {
			return name + " must be an integer"
		}
		if fs.Min != 0 && n < int64(fs.Min) {
			return fmt.Sprintf("%s must be >= %d", name, fs.Min)
		}
		if fs.Max != 0 && n > int64(fs.Max) {
			return fmt.Sprintf("%s must be <= %d", name, fs.Max)
		}
	case "bool":
		if _, ok := raw.(bool); !ok {
			return name + " must be a boolean"
		}
	case "children":
		arr, ok := raw.([]any)
		if !ok {
			return name + " must be an array of node ids"
		}
		for _, it := range arr {
			if _, ok := it.(string); !ok {
				return name + " entries must be strings"
			}
		}
	}
	return ""
}

func checkGridColumns(cols map[string]any) string {
	for k, v := range cols {
		if k != "wide" && k != "narrow" {
			return "grid columns only accepts wide and narrow"
		}
		n, ok := asInt(v)
		if !ok || n < 1 || n > 4 {
			return "grid column count must be 1..4"
		}
	}
	if _, ok := cols["wide"]; !ok {
		return "grid columns requires wide"
	}
	return ""
}

func checkTableColumns(raw any) string {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return "table columns must be a non-empty array"
	}
	for i, it := range arr {
		m, ok := it.(map[string]any)
		if !ok {
			return fmt.Sprintf("column %d must be an object", i)
		}
		for k := range m {
			if k != "key" && k != "label" && k != "unit" {
				return fmt.Sprintf("column %d has unknown field %q", i, k)
			}
		}
		key, _ := m["key"].(string)
		label, _ := m["label"].(string)
		if key == "" || label == "" {
			return fmt.Sprintf("column %d requires key and label", i)
		}
	}
	return ""
}

func validateForest(def *Definition, limits Limits) []FieldError {
	var errs []FieldError
	parent := map[string]string{}
	for _, page := range SortedKeys(def.Pages) {
		root := def.Pages[page].Root
		if prev, dup := parent[root]; dup {
			errs = append(errs, FieldError{"shared_subtree", "/pages/" + page + "/root", fmt.Sprintf("node %q already child of %q", root, prev)})
			continue
		}
		parent[root] = "page:" + page
	}
	for _, name := range SortedKeys(def.Nodes) {
		n := def.Nodes[name]
		for _, ch := range n.Children {
			if prev, dup := parent[ch]; dup {
				errs = append(errs, FieldError{"shared_subtree", "/nodes/" + name + "/children", fmt.Sprintf("node %q already child of %q", ch, prev)})
				continue
			}
			parent[ch] = name
		}
	}
	state := map[string]int{}
	var walk func(name string, depth int) bool
	walk = func(name string, depth int) bool {
		if state[name] == 1 {
			errs = append(errs, FieldError{"cycle", "/nodes/" + name, "component graph contains a cycle"})
			return false
		}
		if state[name] == 2 {
			return true
		}
		if depth > limits.MaxDepth {
			errs = append(errs, FieldError{"limit_exceeded", "/nodes/" + name, fmt.Sprintf("depth exceeds %d", limits.MaxDepth)})
			return false
		}
		state[name] = 1
		n := def.Nodes[name]
		for _, ch := range n.Children {
			if _, ok := def.Nodes[ch]; ok {
				if !walk(ch, depth+1) {
					return false
				}
			}
		}
		state[name] = 2
		return true
	}
	roots := []string{}
	for _, page := range SortedKeys(def.Pages) {
		roots = append(roots, def.Pages[page].Root)
	}
	for _, r := range roots {
		walk(r, 0)
	}
	visited := map[string]bool{}
	var count func(name string)
	count = func(name string) {
		if visited[name] {
			return
		}
		visited[name] = true
		for _, ch := range def.Nodes[name].Children {
			count(ch)
		}
	}
	for _, r := range roots {
		count(r)
	}
	if len(visited) > limits.MaxInstances {
		errs = append(errs, FieldError{"limit_exceeded", "/nodes", fmt.Sprintf("expanded instances exceed %d", limits.MaxInstances)})
	}
	for _, name := range SortedKeys(def.Nodes) {
		if !visited[name] {
			errs = append(errs, FieldError{"dangling_reference", "/nodes/" + name, "node is not reachable from any page root"})
		}
	}
	return errs
}

func validateReachability(def *Definition) []FieldError {
	reach := map[string]bool{def.Home: true}
	for _, it := range def.Navigation.Items {
		reach[it] = true
	}
	changed := true
	for changed {
		changed = false
		for page := range reach {
			root := def.Pages[page].Root
			var walk func(name string)
			walk = func(name string) {
				n, ok := def.Nodes[name]
				if !ok {
					return
				}
				if n.Kind == "Button" {
					if a, ok := def.Actions[n.Action]; ok && a.Kind == "navigate" && !reach[a.Page] {
						reach[a.Page] = true
						changed = true
					}
				}
				for _, ch := range n.Children {
					walk(ch)
				}
			}
			walk(root)
		}
	}
	var errs []FieldError
	for _, page := range SortedKeys(def.Pages) {
		if !reach[page] {
			errs = append(errs, FieldError{"unreachable_page", "/pages/" + page, "page is not reachable from navigation"})
		}
	}
	return errs
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return i, true
	case float64:
		if n != float64(int64(n)) {
			return 0, false
		}
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

func containsInt(xs []int, v int) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

func containsStr(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
