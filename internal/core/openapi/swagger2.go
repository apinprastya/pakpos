package openapi

import (
	"strings"
)

// fromSwagger2 rewrites a Swagger 2.0 document into the OpenAPI 3 shape the
// converter reads: host/basePath/schemes become servers, body and formData
// parameters a requestBody (one media type per consumes entry), response
// schemas and examples content per produces entry, securityDefinitions
// securitySchemes, and #/definitions, #/parameters and #/responses
// references point at their components.
func fromSwagger2(sw *object) *object {
	s := swagger2{root: sw, done: map[*object]bool{}}
	s.rewriteRefs(sw, 0)

	out := newObject()
	out.set("openapi", "3.0.0")
	out.set("info", sw.get("info"))
	if servers := s.servers(); servers != nil {
		out.set("servers", servers)
	}
	if tags := sw.get("tags"); tags != nil {
		out.set("tags", tags)
	}
	if sec := sw.get("security"); sec != nil {
		out.set("security", sec)
	}

	comps := newObject()
	if defs := obj(sw.get("definitions")); defs != nil {
		comps.set("schemas", defs)
	}
	params := newObject()
	obj(sw.get("parameters")).each(func(name string, p any) {
		params.set(name, s.parameter(obj(p)))
	})
	comps.set("parameters", params)
	responses := newObject()
	globalProduces := strs(sw.get("produces"))
	obj(sw.get("responses")).each(func(name string, r any) {
		responses.set(name, s.response(obj(r), globalProduces))
	})
	comps.set("responses", responses)
	schemes := newObject()
	obj(sw.get("securityDefinitions")).each(func(name string, d any) {
		schemes.set(name, securityScheme(obj(d)))
	})
	comps.set("securitySchemes", schemes)
	out.set("components", comps)

	paths := newObject()
	obj(sw.get("paths")).each(func(path string, item any) {
		paths.set(path, s.pathItem(obj(item)))
	})
	out.set("paths", paths)
	return out
}

type swagger2 struct {
	root *object
	done map[*object]bool
}

var swaggerRefs = []struct{ from, to string }{
	{"#/definitions/", "#/components/schemas/"},
	{"#/parameters/", "#/components/parameters/"},
	{"#/responses/", "#/components/responses/"},
}

// rewriteRefs points 2.0 references at the 3.x components, in place. Each
// object is visited once (YAML anchors share them).
func (s swagger2) rewriteRefs(v any, depth int) {
	if depth > maxDepth {
		return
	}
	switch t := v.(type) {
	case *object:
		if s.done[t] {
			return
		}
		s.done[t] = true
		if ref, ok := t.get("$ref").(string); ok {
			for _, r := range swaggerRefs {
				if rest, ok := strings.CutPrefix(ref, r.from); ok {
					t.set("$ref", r.to+rest)
					break
				}
			}
		}
		t.each(func(_ string, c any) { s.rewriteRefs(c, depth+1) })
	case []any:
		for _, c := range t {
			s.rewriteRefs(c, depth+1)
		}
	}
}

// servers builds one server per scheme from host and basePath. A
// definition without a host gets a relative server (just the basePath).
func (s swagger2) servers() []any {
	host := strings.TrimSpace(str(s.root.get("host")))
	base := strings.TrimSpace(str(s.root.get("basePath")))
	if base == "/" {
		base = ""
	}
	if host == "" {
		if base == "" {
			return nil
		}
		return []any{serverObj(base)}
	}
	schemes := strs(s.root.get("schemes"))
	if len(schemes) == 0 {
		schemes = []string{"https"}
	}
	out := []any{}
	for _, sc := range schemes {
		sc = strings.ToLower(sc)
		if sc != "http" && sc != "https" {
			continue // ws/wss
		}
		out = append(out, serverObj(sc+"://"+host+base))
	}
	if len(out) == 0 {
		out = append(out, serverObj("https://"+host+base))
	}
	return out
}

func serverObj(u string) *object {
	o := newObject()
	o.set("url", u)
	return o
}

func (s swagger2) pathItem(item *object) *object {
	out := newObject()
	if item == nil {
		return out
	}
	if ref := refOf(item); ref != "" {
		out.set("$ref", ref)
	}
	pathParams := list(item.get("parameters"))
	item.each(func(key string, v any) {
		switch key {
		case "get", "put", "post", "delete", "options", "head", "patch":
			out.set(key, s.operation(obj(v), pathParams))
		}
	})
	return out
}

// operation converts one operation. Path-level parameters are merged in
// first, so a body or formData parameter defined there becomes the body.
func (s swagger2) operation(op *object, pathParams []any) *object {
	out := newObject()
	if op == nil {
		return out
	}
	for _, k := range []string{"tags", "summary", "operationId", "deprecated", "security"} {
		if op.has(k) {
			out.set(k, op.get(k))
		}
	}
	consumes := strs(op.get("consumes"))
	if !op.has("consumes") {
		consumes = strs(s.root.get("consumes"))
	}
	produces := strs(op.get("produces"))
	if !op.has("produces") {
		produces = strs(s.root.get("produces"))
	}

	params := []any{}
	var body *object
	form := []*object{}
	all := append(append([]any{}, pathParams...), list(op.get("parameters"))...)
	for _, raw := range mergeParams(all, s.resolveParam) {
		p := s.resolveParam(raw)
		if p == nil {
			params = append(params, raw) // a broken $ref: reported later
			continue
		}
		switch str(p.get("in")) {
		case "body":
			body = p
		case "formData":
			form = append(form, p)
		default:
			if refOf(raw) != "" {
				params = append(params, raw)
			} else {
				params = append(params, s.parameter(p))
			}
		}
	}
	if len(params) > 0 {
		out.set("parameters", params)
	}
	switch {
	case body != nil:
		out.set("requestBody", bodyFrom(body, consumes))
	case len(form) > 0:
		out.set("requestBody", formBody(form, consumes))
	}

	responses := newObject()
	obj(op.get("responses")).each(func(code string, r any) {
		if ref := refOf(r); ref != "" {
			responses.set(code, r)
			return
		}
		responses.set(code, s.response(obj(r), produces))
	})
	out.set("responses", responses)
	return out
}

// resolveParam follows a parameter's $ref (already rewritten to
// #/components/parameters/x) back into the 2.0 document.
func (s swagger2) resolveParam(v any) *object {
	for range maxRefHops {
		ref := refOf(v)
		if ref == "" {
			return obj(v)
		}
		name, ok := strings.CutPrefix(ref, "#/components/parameters/")
		if !ok {
			return nil
		}
		v = obj(s.root.get("parameters")).get(name)
	}
	return nil
}

// mergeParams keeps the last parameter of each (in, name): an operation's
// own parameters override the path's.
func mergeParams(all []any, resolve func(any) *object) []any {
	index := map[string]int{}
	out := []any{}
	for _, raw := range all {
		p := resolve(raw)
		if p == nil {
			out = append(out, raw)
			continue
		}
		key := str(p.get("in")) + "\x00" + str(p.get("name"))
		if i, ok := index[key]; ok {
			out[i] = raw
			continue
		}
		index[key] = len(out)
		out = append(out, raw)
	}
	return out
}

// parameter converts a query, header or path parameter: its type fields
// move into a schema and collectionFormat becomes style/explode.
func (s swagger2) parameter(p *object) *object {
	if p == nil {
		return nil
	}
	in := str(p.get("in"))
	if in == "body" || in == "formData" {
		return p // only reachable through a component; handled per operation
	}
	out := newObject()
	for _, k := range []string{"name", "in", "required", "deprecated"} {
		if p.has(k) {
			out.set(k, p.get(k))
		}
	}
	if ex := p.get("x-example"); ex != nil {
		out.set("example", ex)
	}
	out.set("schema", typeSchema(p))
	switch str(p.get("collectionFormat")) {
	case "multi":
		out.set("style", "form")
		out.set("explode", true)
	case "ssv":
		out.set("style", "spaceDelimited")
		out.set("explode", false)
	case "pipes":
		out.set("style", "pipeDelimited")
		out.set("explode", false)
	case "tsv":
		out.set("style", "tabDelimited")
		out.set("explode", false)
	default: // csv
		if in == "query" || in == "cookie" {
			out.set("style", "form")
		}
		out.set("explode", false)
	}
	return out
}

// typeSchema builds a schema from a 2.0 parameter's or item's type fields.
func typeSchema(p *object) *object {
	sc := newObject()
	for _, k := range []string{"type", "format", "enum", "default", "minimum", "maximum", "pattern"} {
		if p.has(k) {
			sc.set(k, p.get(k))
		}
	}
	if str(p.get("type")) == "file" {
		sc.set("type", "string")
		sc.set("format", "binary")
	}
	if items := obj(p.get("items")); items != nil {
		if refOf(items) != "" {
			sc.set("items", items)
		} else {
			sc.set("items", typeSchema(items))
		}
	}
	return sc
}

func bodyFrom(p *object, consumes []string) *object {
	if len(consumes) == 0 {
		consumes = []string{"application/json"}
	}
	content := newObject()
	examples := obj(p.get("x-examples"))
	for _, mt := range consumes {
		m := newObject()
		if sc := p.get("schema"); sc != nil {
			m.set("schema", sc)
		}
		if ex := examples.get(mt); ex != nil {
			m.set("example", ex)
		}
		content.set(mt, m)
	}
	rb := newObject()
	rb.set("content", content)
	if p.has("required") {
		rb.set("required", p.get("required"))
	}
	return rb
}

// formBody turns formData parameters into an urlencoded or multipart body
// (multipart when a parameter is a file or the operation consumes it).
func formBody(params []*object, consumes []string) *object {
	mt := "application/x-www-form-urlencoded"
	for _, c := range consumes {
		if strings.HasPrefix(strings.ToLower(c), "multipart/") {
			mt = "multipart/form-data"
		}
	}
	props := newObject()
	required := []any{}
	for _, p := range params {
		if str(p.get("type")) == "file" {
			mt = "multipart/form-data"
		}
		sc := typeSchema(p)
		if ex := p.get("x-example"); ex != nil {
			sc.set("example", ex)
		}
		name := str(p.get("name"))
		props.set(name, sc)
		if truthy(p.get("required")) {
			required = append(required, name)
		}
	}
	schema := newObject()
	schema.set("type", "object")
	schema.set("properties", props)
	if len(required) > 0 {
		schema.set("required", required)
	}
	m := newObject()
	m.set("schema", schema)
	content := newObject()
	content.set(mt, m)
	rb := newObject()
	rb.set("content", content)
	return rb
}

// response moves schema and examples into content, one media type per
// produces entry (plus any media type only the examples name).
func (s swagger2) response(r *object, produces []string) *object {
	out := newObject()
	if r == nil {
		return out
	}
	out.set("description", r.get("description"))
	if h := obj(r.get("headers")); h != nil {
		headers := newObject()
		h.each(func(name string, v any) {
			ho := newObject()
			if hv := obj(v); hv != nil {
				ho.set("schema", typeSchema(hv))
				if ex := hv.get("x-example"); ex != nil {
					ho.set("example", ex)
				}
			}
			headers.set(name, ho)
		})
		out.set("headers", headers)
	}
	schema := r.get("schema")
	examples := obj(r.get("examples"))
	if schema == nil && examples.len() == 0 {
		return out
	}
	types := append([]string{}, produces...)
	examples.each(func(mt string, _ any) {
		for _, t := range types {
			if strings.EqualFold(t, mt) {
				return
			}
		}
		types = append(types, mt)
	})
	if len(types) == 0 {
		types = []string{"application/json"}
	}
	content := newObject()
	for _, mt := range types {
		m := newObject()
		if schema != nil {
			m.set("schema", schema)
		}
		if ex := examples.get(mt); ex != nil {
			m.set("example", ex)
		}
		content.set(mt, m)
	}
	out.set("content", content)
	return out
}

// securityScheme converts a securityDefinitions entry.
func securityScheme(d *object) *object {
	out := newObject()
	if d == nil {
		return out
	}
	switch str(d.get("type")) {
	case "basic":
		out.set("type", "http")
		out.set("scheme", "basic")
	case "apiKey":
		out.set("type", "apiKey")
		out.set("name", d.get("name"))
		out.set("in", d.get("in"))
	case "oauth2":
		out.set("type", "oauth2")
		flow := newObject()
		for _, k := range []string{"authorizationUrl", "tokenUrl", "scopes"} {
			if d.has(k) {
				flow.set(k, d.get(k))
			}
		}
		name := map[string]string{
			"implicit": "implicit", "password": "password",
			"application": "clientCredentials", "accessCode": "authorizationCode",
		}[str(d.get("flow"))]
		if name == "" {
			name = "implicit"
		}
		flows := newObject()
		flows.set(name, flow)
		out.set("flows", flows)
	default:
		out.set("type", d.get("type"))
	}
	return out
}

// strs returns a list of strings (other values skipped).
func strs(v any) []string {
	out := []string{}
	for _, e := range list(v) {
		if s := strings.TrimSpace(str(e)); s != "" {
			out = append(out, s)
		}
	}
	return out
}
