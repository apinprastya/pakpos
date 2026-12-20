package openapi

import (
	"encoding/json"
	"strings"
)

// Sample limits: deeper levels and nodes past the budget are left out, so
// a large or recursive schema still gives a small sample.
const (
	maxSampleDepth = 12
	maxSampleNodes = 5000
)

// direction says which properties a sample keeps: readOnly ones are left
// out of request bodies and writeOnly ones out of responses.
type direction int

const (
	forRequest direction = iota
	forResponse
)

type sampler struct {
	c     *converter
	dir   direction
	nodes int
	// stack holds the schemas being expanded, to stop at recursion.
	stack map[*object]bool
}

// sample builds an example value for a schema: its own example, default,
// const or first enum value when it has one, otherwise a placeholder of
// its type, recursing into properties and items.
func (c *converter) sample(schema any, dir direction) any {
	s := &sampler{c: c, dir: dir, stack: map[*object]bool{}}
	return s.value(schema, 0)
}

func (s *sampler) value(v any, depth int) any {
	if depth > maxSampleDepth || s.nodes > maxSampleNodes {
		return nil
	}
	s.nodes++
	// A 3.1 schema may set an example next to its $ref; it wins.
	if ex, ok := explicitValue(obj(v)); ok {
		return ex
	}
	sc := s.c.derefObj(v)
	if sc == nil {
		if b, ok := v.(bool); ok && b {
			return "string" // `true` accepts anything
		}
		return nil
	}
	if s.stack[sc] {
		return nil // recursive schema: stop here
	}
	s.stack[sc] = true
	defer delete(s.stack, sc)
	if ex, ok := explicitValue(sc); ok {
		return ex
	}
	if all := list(sc.get("allOf")); len(all) > 0 {
		return s.allOf(sc, all, depth)
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		if alts := list(sc.get(k)); len(alts) > 0 {
			for _, a := range alts {
				if !isNullSchema(s.c.derefObj(a)) {
					return s.value(a, depth+1)
				}
			}
			return nil
		}
	}
	switch schemaType(sc) {
	case "object":
		return s.object(sc, depth)
	case "array":
		return s.array(sc, depth)
	case "string":
		return stringSample(sc)
	case "integer":
		return numberSample(sc, "0")
	case "number":
		return numberSample(sc, "0")
	case "boolean":
		return true
	case "null":
		return nil
	}
	return nil
}

// explicitValue returns a schema's example, first examples entry,
// default, const or first enum value.
func explicitValue(sc *object) (any, bool) {
	if sc == nil {
		return nil, false
	}
	if sc.has("example") {
		return sc.get("example"), true
	}
	if ex := list(sc.get("examples")); len(ex) > 0 {
		return ex[0], true
	}
	if sc.has("default") {
		return sc.get("default"), true
	}
	if sc.has("const") {
		return sc.get("const"), true
	}
	if enum := list(sc.get("enum")); len(enum) > 0 {
		return enum[0], true
	}
	return nil, false
}

// schemaType is the schema's type: the first non-null entry of a 3.1 type
// list, or guessed from properties/items when there is no type.
func schemaType(sc *object) string {
	switch t := sc.get("type").(type) {
	case string:
		return t
	case []any:
		for _, e := range t {
			if s := str(e); s != "null" && s != "" {
				return s
			}
		}
		if len(t) > 0 {
			return "null"
		}
	}
	switch {
	case sc.has("properties") || sc.has("additionalProperties"):
		return "object"
	case sc.has("items") || sc.has("prefixItems"):
		return "array"
	}
	return ""
}

func isNullSchema(sc *object) bool { return sc != nil && schemaType(sc) == "null" }

func (s *sampler) allOf(sc *object, all []any, depth int) any {
	merged := newObject()
	var other any
	isObject := false
	for _, part := range all {
		v := s.value(part, depth+1)
		if o := obj(v); o != nil {
			isObject = true
			o.each(merged.set)
			continue
		}
		if v != nil && other == nil {
			other = v
		}
	}
	// Properties next to allOf belong to the same object.
	if own := obj(s.object(sc, depth)); own.len() > 0 {
		isObject = true
		own.each(merged.set)
	}
	if isObject {
		return merged
	}
	return other
}

func (s *sampler) object(sc *object, depth int) any {
	out := newObject()
	obj(sc.get("properties")).each(func(name string, p any) {
		ps := s.c.derefObj(p)
		if s.dir == forRequest && truthy(ps.get("readOnly")) {
			return
		}
		if s.dir == forResponse && truthy(ps.get("writeOnly")) {
			return
		}
		out.set(name, s.value(p, depth+1))
	})
	return out
}

func (s *sampler) array(sc *object, depth int) any {
	if prefix := list(sc.get("prefixItems")); len(prefix) > 0 {
		out := []any{}
		for _, p := range prefix {
			out = append(out, s.value(p, depth+1))
		}
		return out
	}
	items := sc.get("items")
	if items == nil {
		return []any{}
	}
	v := s.value(items, depth+1)
	if v == nil {
		return []any{}
	}
	return []any{v}
}

var formatSamples = map[string]string{
	"date":          "2024-01-01",
	"date-time":     "2024-01-01T00:00:00Z",
	"time":          "00:00:00Z",
	"email":         "user@example.com",
	"idn-email":     "user@example.com",
	"uuid":          "3fa85f64-5717-4562-b3fc-2c963f66afa6",
	"uri":           "https://example.com",
	"url":           "https://example.com",
	"iri":           "https://example.com",
	"uri-reference": "/path",
	"hostname":      "example.com",
	"idn-hostname":  "example.com",
	"ipv4":          "192.0.2.1",
	"ipv6":          "2001:db8::1",
	"byte":          "U3dhZ2dlciByb2Nrcw==",
	"binary":        "",
	"password":      "",
	"duration":      "P1D",
}

func stringSample(sc *object) any {
	if s, ok := formatSamples[strings.ToLower(str(sc.get("format")))]; ok {
		return s
	}
	return "string"
}

func numberSample(sc *object, zero string) any {
	if m := str(sc.get("minimum")); m != "" {
		return json.Number(m)
	}
	return json.Number(zero)
}

// valueHint returns a parameter's or header's value as the definition
// gives it (example, examples, or its schema's example, default, const or
// first enum value), never a type placeholder.
func (c *converter) valueHint(p *object) (any, bool) {
	if p.has("example") {
		return p.get("example"), true
	}
	var first any
	found := false
	obj(p.get("examples")).each(func(_ string, e any) {
		if found {
			return
		}
		if ex := c.derefObj(e); ex != nil && ex.has("value") {
			first, found = ex.get("value"), true
		}
	})
	if found {
		return first, true
	}
	sc := p.get("schema")
	if sc == nil {
		// A parameter with content: the first media type's example.
		var mt *object
		obj(p.get("content")).each(func(_ string, m any) {
			if mt == nil {
				mt = obj(m)
			}
		})
		if mt == nil {
			return nil, false
		}
		if v, ok := c.mediaExample(mt); ok {
			return v, true
		}
		sc = mt.get("schema")
	}
	return c.schemaHint(sc, 0)
}

func (c *converter) schemaHint(v any, depth int) (any, bool) {
	if depth > 4 {
		return nil, false
	}
	if ex, ok := explicitValue(obj(v)); ok {
		return ex, true
	}
	sc := c.derefObj(v)
	if ex, ok := explicitValue(sc); ok {
		return ex, true
	}
	if sc != nil && schemaType(sc) == "array" {
		if item, ok := c.schemaHint(sc.get("items"), depth+1); ok {
			return []any{item}, true
		}
	}
	return nil, false
}

// mediaExample returns a media type object's example, or the value of its
// first examples entry (externalValue examples are reported).
func (c *converter) mediaExample(mt *object) (any, bool) {
	if mt.has("example") {
		return mt.get("example"), true
	}
	var out any
	found := false
	obj(mt.get("examples")).each(func(_ string, e any) {
		if found {
			return
		}
		if ex := c.derefObj(e); ex != nil && ex.has("value") {
			out, found = ex.get("value"), true
		}
	})
	return out, found
}
