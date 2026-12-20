package openapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// A document is decoded into plain values that keep the order of object
// keys (paths, tags, properties and examples come out in the order they
// were written): *object, []any, string, json.Number, bool or nil.

// object is a JSON/YAML mapping that remembers its key order.
type object struct {
	keys []string
	m    map[string]any
}

func newObject() *object { return &object{m: map[string]any{}} }

// get returns the value of key, or nil. It is safe on a nil object.
func (o *object) get(key string) any {
	if o == nil {
		return nil
	}
	return o.m[key]
}

// has reports whether key is present.
func (o *object) has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.m[key]
	return ok
}

// set adds or replaces key, keeping the position of an existing key.
func (o *object) set(key string, v any) {
	if _, ok := o.m[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.m[key] = v
}

// each calls fn for every key in order. It is safe on a nil object.
func (o *object) each(fn func(key string, v any)) {
	if o == nil {
		return
	}
	for _, k := range o.keys {
		fn(k, o.m[k])
	}
}

func (o *object) len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// obj returns v as an object, or nil.
func obj(v any) *object {
	o, _ := v.(*object)
	return o
}

// list returns v as a list, or nil.
func list(v any) []any {
	l, _ := v.([]any)
	return l
}

// str returns a string value (numbers and booleans as written), or "".
func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return string(t)
	case bool:
		return strconv.FormatBool(t)
	}
	return ""
}

// truthy reports whether v is the boolean true (or the string "true").
func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	}
	return false
}

// text writes a value as a parameter or header would carry it: scalars as
// written, objects and lists as compact JSON, nil as "".
func text(v any) string {
	switch v.(type) {
	case nil:
		return ""
	case *object, []any:
		return toJSON(v, false)
	}
	return str(v)
}

// maxDepth is the deepest nesting decode accepts, so a hostile file can't
// exhaust the stack.
const maxDepth = 512

var errTooDeep = errors.New("nested too deeply")

// decode reads JSON or YAML. JSON is read with encoding/json when the text
// looks like JSON (YAML parsers trip on some valid JSON, like tabs).
func decode(data []byte) (any, error) {
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		v, err := decodeJSON(data)
		if err == nil || errors.Is(err, errTooDeep) {
			return v, err
		}
	}
	return decodeYAML(data)
}

func decodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := jsonValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the document")
	}
	return v, nil
}

func jsonValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errTooDeep
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := newObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := kt.(string)
				v, err := jsonValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				o.set(key, v)
			}
			_, err := dec.Token() // }
			return o, err
		case '[':
			l := []any{}
			for dec.More() {
				v, err := jsonValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				l = append(l, v)
			}
			_, err := dec.Token() // ]
			return l, err
		}
		return nil, fmt.Errorf("unexpected %v", t)
	default:
		return t, nil
	}
}

func decodeYAML(data []byte) (any, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 {
		return nil, errors.New("empty document")
	}
	y := &yamlReader{done: map[*yaml.Node]any{}}
	return y.value(&doc, 0)
}

// yamlReader converts yaml.Node trees. Anchored nodes are converted once
// and shared by their aliases, so alias bombs stay small.
type yamlReader struct {
	done map[*yaml.Node]any
}

func (y *yamlReader) value(n *yaml.Node, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errTooDeep
	}
	if v, ok := y.done[n]; ok {
		return v, nil
	}
	var out any
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return y.value(n.Content[0], depth+1)
	case yaml.AliasNode:
		if n.Alias == nil {
			return nil, nil
		}
		return y.value(n.Alias, depth+1)
	case yaml.MappingNode:
		o := newObject()
		y.done[n] = o
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, vn := n.Content[i], n.Content[i+1]
			v, err := y.value(vn, depth+1)
			if err != nil {
				return nil, err
			}
			if k.ShortTag() == "!!merge" {
				merge(o, v)
				continue
			}
			o.set(k.Value, v)
		}
		return o, nil
	case yaml.SequenceNode:
		l := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := y.value(c, depth+1)
			if err != nil {
				return nil, err
			}
			l = append(l, v)
		}
		out = l
	case yaml.ScalarNode:
		out = scalar(n)
	}
	y.done[n] = out
	return out, nil
}

// merge applies a YAML merge key (<<: *anchor or a list of them): keys
// already set win.
func merge(o *object, v any) {
	sources := list(v)
	if sources == nil {
		sources = []any{v}
	}
	for _, s := range sources {
		obj(s).each(func(k string, val any) {
			if !o.has(k) {
				o.set(k, val)
			}
		})
	}
}

func scalar(n *yaml.Node) any {
	switch n.ShortTag() {
	case "!!null":
		return nil
	case "!!bool":
		var b bool
		if n.Decode(&b) == nil {
			return b
		}
	case "!!int":
		var i int64
		if n.Decode(&i) == nil {
			return json.Number(strconv.FormatInt(i, 10))
		}
		var u uint64
		if n.Decode(&u) == nil {
			return json.Number(strconv.FormatUint(u, 10))
		}
	case "!!float":
		var f float64
		if n.Decode(&f) == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			if strings.ContainsAny(n.Value, "eE.") && json.Valid([]byte(n.Value)) {
				return json.Number(n.Value)
			}
			return json.Number(strconv.FormatFloat(f, 'g', -1, 64))
		}
	}
	return n.Value
}

// maxText bounds toJSON's output: an example this large is dropped anyway
// (postman.MaxExampleBody), and the output is cut off past it.
const maxText = 2 << 20

// toJSON writes a decoded value as JSON, indented with two spaces when
// pretty. HTML characters aren't escaped.
func toJSON(v any, pretty bool) string {
	var b strings.Builder
	w := jsonWriter{b: &b, pretty: pretty}
	w.value(v, 0)
	return b.String()
}

type jsonWriter struct {
	b      *strings.Builder
	pretty bool
}

func (w jsonWriter) newline(depth int) {
	if w.pretty {
		w.b.WriteByte('\n')
		w.b.WriteString(strings.Repeat("  ", depth))
	}
}

func (w jsonWriter) value(v any, depth int) {
	if w.b.Len() > maxText {
		return // shared YAML anchors can make a small file expand without end
	}
	switch t := v.(type) {
	case nil:
		w.b.WriteString("null")
	case bool:
		w.b.WriteString(strconv.FormatBool(t))
	case json.Number:
		w.b.WriteString(string(t))
	case string:
		w.b.WriteString(quote(t))
	case []any:
		if len(t) == 0 {
			w.b.WriteString("[]")
			return
		}
		w.b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				w.b.WriteByte(',')
			}
			w.newline(depth + 1)
			w.value(e, depth+1)
		}
		w.newline(depth)
		w.b.WriteByte(']')
	case *object:
		if t.len() == 0 {
			w.b.WriteString("{}")
			return
		}
		w.b.WriteByte('{')
		for i, k := range t.keys {
			if i > 0 {
				w.b.WriteByte(',')
			}
			w.newline(depth + 1)
			w.b.WriteString(quote(k))
			w.b.WriteByte(':')
			if w.pretty {
				w.b.WriteByte(' ')
			}
			w.value(t.m[k], depth+1)
		}
		w.newline(depth)
		w.b.WriteByte('}')
	default:
		w.b.WriteString(quote(fmt.Sprint(t)))
	}
}

func quote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}
