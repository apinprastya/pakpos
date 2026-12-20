package openapi

import (
	"net/url"
	"strconv"
	"strings"
)

// maxRefHops bounds a chain of $refs that point at other $refs.
const maxRefHops = 32

// refOf returns v's $ref, or "".
func refOf(v any) string {
	o := obj(v)
	if o == nil {
		return ""
	}
	r, _ := o.get("$ref").(string)
	return r
}

// deref follows v's $ref (and the $refs it lands on) inside the document.
// It returns v itself when it isn't a reference, and nil when the
// reference points outside the file, at nothing, or round in a circle
// (each such reference is reported once).
func (c *converter) deref(v any) any {
	seen := map[string]bool{}
	for range maxRefHops {
		ref := refOf(v)
		if ref == "" {
			return v
		}
		if seen[ref] {
			c.badRef(ref, false)
			return nil
		}
		seen[ref] = true
		next, ok := c.lookup(ref)
		if !ok {
			return nil
		}
		v = next
	}
	return nil
}

// derefObj is deref for values that must be objects.
func (c *converter) derefObj(v any) *object { return obj(c.deref(v)) }

// lookup resolves a local JSON Pointer ("#/components/schemas/Pet").
func (c *converter) lookup(ref string) (any, bool) {
	frag, ok := strings.CutPrefix(ref, "#")
	if !ok {
		c.badRef(ref, true)
		return nil, false
	}
	if f, err := url.PathUnescape(frag); err == nil {
		frag = f
	}
	if frag == "" {
		return c.root, true
	}
	if !strings.HasPrefix(frag, "/") {
		c.badRef(ref, false) // a $anchor name, not a pointer
		return nil, false
	}
	var cur any = c.root
	for _, part := range strings.Split(frag[1:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch t := cur.(type) {
		case *object:
			if !t.has(part) {
				c.badRef(ref, false)
				return nil, false
			}
			cur = t.get(part)
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(t) {
				c.badRef(ref, false)
				return nil, false
			}
			cur = t[i]
		default:
			c.badRef(ref, false)
			return nil, false
		}
	}
	return cur, true
}

func (c *converter) badRef(ref string, external bool) {
	if c.refSeen[ref] {
		return
	}
	c.refSeen[ref] = true
	if external {
		c.external = append(c.external, ref)
	} else {
		c.broken = append(c.broken, ref)
	}
}

// refName is the last segment of a reference ("Pet" for
// "#/components/schemas/Pet"), or "".
func refName(ref string) string {
	if i := strings.LastIndexByte(ref, '/'); i >= 0 && strings.HasPrefix(ref, "#") {
		return strings.ReplaceAll(strings.ReplaceAll(ref[i+1:], "~1", "/"), "~0", "~")
	}
	return ""
}
