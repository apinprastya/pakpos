package openapi

import (
	"regexp"
	"strconv"
	"strings"

	"pakpos/internal/core/model"
	"pakpos/internal/core/postman"
	"pakpos/internal/core/urlx"
)

// baseURLVar is the collection variable that holds the first server's URL.
const baseURLVar = "baseUrl"

type serverResult struct {
	count int
	envs  []postman.Environment
}

var serverVarRe = regexp.MustCompile(`\{([^{}]+)\}`)

// serverURL writes a server's URL with its {variables} as {{variables}}
// and returns the server's variables with their default values.
func (c *converter) serverURL(s *object) (string, []model.Variable) {
	raw := strings.TrimSpace(str(s.get("url")))
	raw = serverVarRe.ReplaceAllString(raw, "{{$1}}")
	raw = strings.TrimRight(raw, "/")
	vs := []model.Variable{}
	obj(s.get("variables")).each(func(name string, v any) {
		vo := obj(v)
		secret := c.opts.GuessSecrets && postman.LooksSecret(name)
		vs = append(vs, model.Variable{Key: name, Value: str(vo.get("default")), Enabled: true, Secret: secret})
	})
	return raw, vs
}

// servers sets baseUrl (and the first server's variables) as collection
// variables, and makes one environment per server when asked to and when
// there are several.
func (c *converter) servers(apiName string) serverResult {
	var servers []*object
	for _, s := range list(c.root.get("servers")) {
		if so := obj(s); so != nil && strings.TrimSpace(str(so.get("url"))) != "" {
			servers = append(servers, so)
		}
	}
	if len(servers) == 0 {
		c.addVar(baseURLVar, "", false)
		c.warn("", "The definition names no server. Set the %s collection variable to the API's address before sending.", baseURLVar)
		return serverResult{}
	}
	first, vs := c.serverURL(servers[0])
	c.addVar(baseURLVar, first, false)
	for _, v := range vs {
		c.addVar(v.Key, v.Value, v.Secret)
	}
	c.checkRelative("", first)
	obj(servers[0].get("variables")).each(func(name string, v any) {
		if enum := strs(obj(v).get("enum")); len(enum) > 1 {
			c.warn("", "The server variable %s can be %s; it's set to %q.", name, listSome(enum, 5), str(obj(v).get("default")))
		}
	})
	res := serverResult{count: len(servers)}
	if len(servers) == 1 {
		return res
	}
	if !c.opts.ServerEnvironments {
		others := []string{}
		for _, s := range servers[1:] {
			u, _ := c.serverURL(s)
			others = append(others, u)
		}
		c.warn("", "The definition lists %d servers; %s is set to the first (%s). The others: %s.",
			len(servers), baseURLVar, first, listSome(others, 5))
		return res
	}
	used := map[string]int{}
	for _, s := range servers {
		u, vs := c.serverURL(s)
		label := cleanName(str(s.get("description")))
		if label == "" {
			label = u
		}
		name := apiName + " · " + label
		if used[name]++; used[name] > 1 {
			name += " " + strconv.Itoa(used[name])
		}
		env := postman.Environment{Name: name, Variables: []model.Variable{{Key: baseURLVar, Value: u, Enabled: true}}}
		env.Variables = append(env.Variables, vs...)
		res.envs = append(res.envs, env)
	}
	return res
}

func (c *converter) checkRelative(where, u string) {
	if u == "" || urlx.HasScheme(u) || strings.HasPrefix(u, "{{") {
		return
	}
	c.warn(where, "The server URL %q is relative. Set %s to the API's full address before sending.", u, baseURLVar)
}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace", "query"}

// pending collects the requests of one tag.
type tagGroup struct {
	name     string
	label    string
	parent   string
	requests []postman.Item
}

// paths converts every operation, grouping them in folders by first tag
// (3.2 tags with a parent nest). Folders come first, in the order of the
// top-level tags, then operations without tags.
func (c *converter) paths() []postman.Item {
	groups := map[string]*tagGroup{}
	order := []string{}
	group := func(name string) *tagGroup {
		if g, ok := groups[name]; ok {
			return g
		}
		g := &tagGroup{name: name, label: cleanName(name)}
		groups[name] = g
		order = append(order, name)
		return g
	}
	for _, t := range list(c.root.get("tags")) {
		to := obj(t)
		name := str(to.get("name"))
		if name == "" {
			continue
		}
		g := group(name)
		if s := cleanName(str(to.get("summary"))); s != "" {
			g.label = s
		}
		g.parent = str(to.get("parent"))
	}
	root := []postman.Item{}
	obj(c.root.get("paths")).each(func(path string, v any) {
		item := c.derefObj(v)
		if item == nil {
			return
		}
		for _, op := range c.operations(item) {
			tags := strs(op.op.get("tags"))
			var where string
			if len(tags) > 0 {
				where = groupPath(groups, tags[0])
			}
			req := c.operation(where, path, op.method, item, op.op)
			if len(tags) == 0 {
				root = append(root, req)
				continue
			}
			if len(tags) > 1 {
				c.multiTag++
			}
			g := group(tags[0])
			g.requests = append(g.requests, req)
		}
	})
	children := map[string][]string{}
	var tops []string
	for _, name := range order {
		g := groups[name]
		if g.parent != "" && groups[g.parent] != nil && !cyclic(groups, name) {
			children[g.parent] = append(children[g.parent], name)
			continue
		}
		tops = append(tops, name)
	}
	var build func(name string) (postman.Item, bool)
	build = func(name string) (postman.Item, bool) {
		g := groups[name]
		items := []postman.Item{}
		for _, child := range children[name] {
			if it, ok := build(child); ok {
				items = append(items, it)
			}
		}
		items = append(items, g.requests...)
		if len(items) == 0 {
			return postman.Item{}, false
		}
		label := g.label
		if label == "" {
			label = "Untitled"
		}
		return postman.Item{Folder: &postman.Folder{Name: label, Auth: model.Auth{Type: model.AuthInherit}, Items: items}}, true
	}
	out := []postman.Item{}
	for _, name := range tops {
		if it, ok := build(name); ok {
			out = append(out, it)
		}
	}
	return append(out, root...)
}

// groupPath is the folder path of a tag for warnings ("Store / Orders").
func groupPath(groups map[string]*tagGroup, name string) string {
	parts := []string{}
	seen := map[string]bool{}
	for name != "" && !seen[name] {
		seen[name] = true
		label := cleanName(name)
		g := groups[name]
		if g != nil && g.label != "" {
			label = g.label
		}
		parts = append([]string{label}, parts...)
		if g == nil {
			break
		}
		name = g.parent
	}
	return strings.Join(parts, " / ")
}

// cyclic reports whether following parents from name comes back to it.
func cyclic(groups map[string]*tagGroup, name string) bool {
	seen := map[string]bool{}
	for cur := name; cur != ""; {
		if seen[cur] {
			return true
		}
		seen[cur] = true
		g := groups[cur]
		if g == nil {
			return false
		}
		cur = g.parent
	}
	return false
}

type operationRef struct {
	method string
	op     *object
}

// operations lists a path item's operations in method order, then 3.2's
// additionalOperations.
func (c *converter) operations(item *object) []operationRef {
	out := []operationRef{}
	for _, m := range methods {
		if op := obj(item.get(m)); op != nil {
			out = append(out, operationRef{method: strings.ToUpper(m), op: op})
		}
	}
	obj(item.get("additionalOperations")).each(func(m string, v any) {
		if op := obj(v); op != nil {
			out = append(out, operationRef{method: strings.ToUpper(strings.TrimSpace(m)), op: op})
		}
	})
	return out
}

// operation converts one operation to a request with its saved responses.
func (c *converter) operation(folder, path, method string, item, op *object) postman.Item {
	name := cleanName(str(op.get("summary")))
	if name == "" {
		name = cleanName(str(op.get("operationId")))
	}
	if name == "" {
		name = method + " " + path
	}
	name = shorten(name, 120)
	where := join(folder, name)
	req := model.Request{
		Name:    name,
		Method:  method,
		Headers: []model.KeyValue{},
		Query:   []model.KeyValue{},
		Body:    model.Body{Type: model.BodyNone},
		Auth:    c.operationAuth(where, op),
	}
	prefix := "{{" + baseURLVar + "}}"
	if s := c.ownServer(op, item); s != nil {
		u, vs := c.serverURL(s)
		for _, v := range vs {
			c.addVar(v.Key, v.Value, v.Secret)
		}
		c.checkRelative(where, u)
		prefix = u
	}
	pathURL, names := c.pathTemplate(path)
	params := c.parameters(item, op)
	paramValues := map[string]string{}
	cookies := []string{}
	cookieNeeded := false
	for _, p := range params {
		pname := str(p.get("name"))
		v, hasValue := c.valueHint(p)
		required := truthy(p.get("required"))
		switch strings.ToLower(str(p.get("in"))) {
		case "path":
			if hasValue {
				paramValues[pname] = pathValue(p, v)
			}
		case "query":
			req.Query = append(req.Query, queryRows(p, pname, v, hasValue, required)...)
		case "querystring": // 3.2: the whole query string as one value
			if hasValue {
				req.Query = append(req.Query, urlx.ParseQuery(strings.TrimPrefix(text(v), "?"))...)
			}
		case "header":
			switch strings.ToLower(pname) {
			case "accept", "content-type", "authorization":
				continue // ignored by OpenAPI: set by the body, responses and auth
			}
			req.Headers = append(req.Headers, model.KeyValue{Key: pname, Value: headerValue(p, v), Enabled: required})
		case "cookie":
			cookies = append(cookies, pname+"="+headerValue(p, v))
			cookieNeeded = cookieNeeded || required
		}
	}
	if len(cookies) > 0 {
		req.Headers = append(req.Headers, model.KeyValue{Key: "Cookie", Value: strings.Join(cookies, "; "), Enabled: cookieNeeded})
	}
	req.URL = urlx.WithQuery(prefix+pathURL, req.Query)
	req.PathParams = []model.KeyValue{}
	for _, n := range names {
		req.PathParams = append(req.PathParams, model.KeyValue{Key: n.param, Value: paramValues[n.spec], Enabled: true})
	}
	c.requestBody(where, op, &req)
	if cb := obj(op.get("callbacks")); cb.len() > 0 {
		c.warn(where, "Callbacks aren't imported: %s.", listSome(cb.keys, 5))
	}
	r := &postman.Request{Request: req, Examples: c.examples(where, op, req)}
	return postman.Item{Request: r}
}

// ownServer returns the operation's or path's first server, if it names one.
func (c *converter) ownServer(op, item *object) *object {
	for _, holder := range []*object{op, item} {
		for _, s := range list(holder.get("servers")) {
			if so := obj(s); so != nil && strings.TrimSpace(str(so.get("url"))) != "" {
				return so
			}
		}
	}
	return nil
}

// parameters merges path-level and operation parameters (the operation's
// win for the same name and location), following $refs.
func (c *converter) parameters(item, op *object) []*object {
	out := []*object{}
	index := map[string]int{}
	for _, holder := range []*object{item, op} {
		for _, raw := range list(holder.get("parameters")) {
			p := c.derefObj(raw)
			if p == nil || str(p.get("name")) == "" {
				continue
			}
			key := strings.ToLower(str(p.get("in"))) + "\x00" + str(p.get("name"))
			if strings.EqualFold(str(p.get("in")), "header") {
				key = strings.ToLower(key)
			}
			if i, ok := index[key]; ok {
				out[i] = p
				continue
			}
			index[key] = len(out)
			out = append(out, p)
		}
	}
	return out
}

type pathName struct{ spec, param string }

var (
	templateRe     = regexp.MustCompile(`\{([^{}/]+)\}`)
	paramNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
	invalidParamRe = regexp.MustCompile(`[^A-Za-z0-9_-]`)
)

// pathTemplate turns /users/{id} into /users/:id. A parameter that isn't a
// whole segment (/files/{name}.json) becomes a {{variable}}, since Pakpos
// path params are whole segments. Names Pakpos can't use are adjusted.
func (c *converter) pathTemplate(path string) (string, []pathName) {
	segs := strings.Split(path, "/")
	names := []pathName{}
	seen := map[string]bool{}
	for i, seg := range segs {
		if m := templateRe.FindStringSubmatch(seg); m != nil && m[0] == seg {
			spec := m[1]
			param := spec
			if !paramNameRe.MatchString(param) {
				param = invalidParamRe.ReplaceAllString(param, "_")
				if !paramNameRe.MatchString(param) {
					param = "_" + param
				}
			}
			segs[i] = ":" + param
			if !seen[param] {
				seen[param] = true
				names = append(names, pathName{spec: spec, param: param})
			}
			continue
		}
		segs[i] = templateRe.ReplaceAllStringFunc(seg, func(t string) string {
			name := t[1 : len(t)-1]
			c.partial = appendOnce(c.partial, name)
			return "{{" + name + "}}"
		})
	}
	return strings.Join(segs, "/"), names
}

func appendOnce(list []string, s string) []string {
	for _, e := range list {
		if e == s {
			return list
		}
	}
	return append(list, s)
}

func style(p *object, def string) string {
	if s := str(p.get("style")); s != "" {
		return s
	}
	return def
}

func explode(p *object, st string) bool {
	if p.has("explode") {
		return truthy(p.get("explode"))
	}
	return st == "form" || st == "cookie"
}

// queryRows writes a query parameter's value in its style: arrays as
// repeated rows (form, explode) or joined (comma, space, pipe), objects as
// their properties (form explode), key[prop] rows (deepObject) or a
// comma list. Optional parameters are added disabled.
func queryRows(p *object, name string, v any, hasValue, required bool) []model.KeyValue {
	row := func(k, val string) model.KeyValue { return model.KeyValue{Key: k, Value: val, Enabled: required} }
	if !hasValue {
		return []model.KeyValue{row(name, "")}
	}
	if p.get("schema") == nil && p.has("content") {
		return []model.KeyValue{row(name, text(v))}
	}
	st := style(p, "form")
	ex := explode(p, st)
	switch t := v.(type) {
	case []any:
		items := make([]string, 0, len(t))
		for _, e := range t {
			items = append(items, text(e))
		}
		if st == "form" && ex {
			rows := []model.KeyValue{}
			for _, it := range items {
				rows = append(rows, row(name, it))
			}
			if len(rows) == 0 {
				rows = append(rows, row(name, ""))
			}
			return rows
		}
		sep := map[string]string{"spaceDelimited": " ", "pipeDelimited": "|", "tabDelimited": "\t"}[st]
		if sep == "" {
			sep = ","
		}
		return []model.KeyValue{row(name, strings.Join(items, sep))}
	case *object:
		rows := []model.KeyValue{}
		switch {
		case st == "deepObject":
			t.each(func(k string, e any) { rows = append(rows, row(name+"["+k+"]", text(e))) })
		case ex:
			t.each(func(k string, e any) { rows = append(rows, row(k, text(e))) })
		default:
			parts := []string{}
			t.each(func(k string, e any) { parts = append(parts, k, text(e)) })
			rows = append(rows, row(name, strings.Join(parts, ",")))
		}
		if len(rows) == 0 {
			rows = append(rows, row(name, ""))
		}
		return rows
	}
	return []model.KeyValue{row(name, text(v))}
}

// headerValue writes a header or cookie value (simple style): arrays
// comma-joined, objects as k,v pairs (k=v with explode).
func headerValue(p *object, v any) string {
	switch t := v.(type) {
	case []any:
		items := make([]string, 0, len(t))
		for _, e := range t {
			items = append(items, text(e))
		}
		return strings.Join(items, ",")
	case *object:
		parts := []string{}
		ex := truthy(p.get("explode"))
		t.each(func(k string, e any) {
			if ex {
				parts = append(parts, k+"="+text(e))
			} else {
				parts = append(parts, k, text(e))
			}
		})
		return strings.Join(parts, ",")
	}
	return text(v)
}

// pathValue writes a path parameter's value (simple style).
func pathValue(p *object, v any) string {
	if p.get("schema") == nil && p.has("content") {
		return text(v)
	}
	return headerValue(p, v)
}
