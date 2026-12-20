package openapi

import (
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"pakpos/internal/core/model"
	"pakpos/internal/core/postman"
)

// mediaKind groups media types by how a body of that type is written.
type mediaKind int

const (
	mediaOther mediaKind = iota
	mediaJSON
	mediaURLEncoded
	mediaMultipart
	mediaXML
	mediaText
	mediaBinary
)

func kindOf(mt string) mediaKind {
	base, _, err := mime.ParseMediaType(mt)
	if err != nil {
		base = strings.ToLower(strings.TrimSpace(strings.SplitN(mt, ";", 2)[0]))
	}
	switch {
	case base == "application/json" || strings.HasSuffix(base, "+json") || base == "*/*" || base == "application/*":
		return mediaJSON
	case base == "application/x-www-form-urlencoded":
		return mediaURLEncoded
	case strings.HasPrefix(base, "multipart/"):
		return mediaMultipart
	case strings.HasSuffix(base, "/xml") || strings.HasSuffix(base, "+xml"):
		return mediaXML
	case strings.HasPrefix(base, "text/"):
		return mediaText
	case base == "application/octet-stream" || strings.HasPrefix(base, "image/") || strings.HasPrefix(base, "audio/") ||
		strings.HasPrefix(base, "video/") || base == "application/pdf" || base == "application/zip":
		return mediaBinary
	}
	return mediaOther
}

// preferred orders media kinds when a body offers several.
var preferred = []mediaKind{mediaJSON, mediaURLEncoded, mediaMultipart, mediaXML, mediaText, mediaBinary, mediaOther}

// pickMedia chooses the media type of a content map: JSON first, then
// forms, XML, text, binary, anything else.
func pickMedia(content *object) (string, *object) {
	for _, want := range preferred {
		var name string
		var mt *object
		content.each(func(k string, v any) {
			if mt == nil && kindOf(k) == want {
				name, mt = k, obj(v)
				if mt == nil {
					mt = newObject()
				}
			}
		})
		if mt != nil {
			return name, mt
		}
	}
	return "", nil
}

// bodyValue is a media type's example, or a sample of its schema.
func (c *converter) bodyValue(where string, mt *object, dir direction) (any, bool) {
	if v, ok := c.mediaExample(mt); ok {
		return v, true
	}
	if ext := c.externalExample(mt); ext != "" {
		c.warn(where, "The example at %s is in another file and wasn't imported.", ext)
	}
	if sc := mt.get("schema"); sc != nil {
		return c.sample(sc, dir), true
	}
	return nil, false
}

func (c *converter) externalExample(mt *object) string {
	out := ""
	obj(mt.get("examples")).each(func(_ string, e any) {
		if ex := c.derefObj(e); out == "" && ex != nil {
			out = str(ex.get("externalValue"))
		}
	})
	return out
}

// requestBody sets the request's body from the operation's requestBody.
func (c *converter) requestBody(where string, op *object, req *model.Request) {
	rb := c.derefObj(op.get("requestBody"))
	if rb == nil {
		return
	}
	name, mt := pickMedia(obj(rb.get("content")))
	if mt == nil {
		return
	}
	v, ok := c.bodyValue(where, mt, forRequest)
	kind := kindOf(name)
	body := model.Body{Type: model.BodyRaw}
	switch kind {
	case mediaJSON:
		body.Language = model.LangJSON
		if ok {
			body.Raw = jsonText(v)
		}
	case mediaXML:
		body.Language = model.LangXML
		if ok {
			body.Raw = c.xmlText(v, mt.get("schema"))
		}
	case mediaURLEncoded:
		body = model.Body{Type: model.BodyURLEncoded, URLEncoded: []model.KeyValue{}}
		obj(v).each(func(k string, e any) {
			body.URLEncoded = append(body.URLEncoded, model.KeyValue{Key: k, Value: text(e), Enabled: true})
		})
	case mediaMultipart:
		body = model.Body{Type: model.BodyFormData, FormData: c.formFields(v, mt)}
	case mediaBinary, mediaOther:
		if kind == mediaOther && ok {
			if s, isText := v.(string); isText {
				body.Language, body.Raw = model.LangText, s
				break
			}
		}
		body = model.Body{Type: model.BodyBinary}
		c.warn(where, "The body is a file (%s). Choose the file before sending.", name)
	default: // text
		body.Language = model.LangText
		if ok {
			body.Raw = rawText(v)
		}
	}
	req.Body = body
	if base, _, err := mime.ParseMediaType(name); err == nil && base != "*/*" && base != "application/*" &&
		!strings.EqualFold(base, strings.SplitN(body.DefaultContentType(), ";", 2)[0]) {
		req.Headers = append(req.Headers, model.KeyValue{Key: "Content-Type", Value: name, Enabled: true})
	}
}

// jsonText writes a JSON body value. A string that already holds a JSON
// object or array (examples are often written that way) stays as it is;
// any other string is quoted.
func jsonText(v any) string {
	if s, ok := v.(string); ok {
		t := strings.TrimSpace(s)
		if (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) && json.Valid([]byte(t)) {
			return s
		}
	}
	return toJSON(v, true)
}

// rawText writes a body value: strings as they are, anything else as JSON.
func rawText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return toJSON(v, true)
}

// formFields writes a multipart body: one part per property; binary
// properties are file parts without a file.
func (c *converter) formFields(v any, mt *object) []model.FormField {
	fields := []model.FormField{}
	props := obj(c.derefObj(mt.get("schema")).get("properties"))
	enc := obj(mt.get("encoding"))
	obj(v).each(func(k string, e any) {
		ps := c.derefObj(props.get(k))
		if ps != nil && schemaType(ps) == "array" {
			ps = c.derefObj(ps.get("items"))
		}
		f := model.FormField{Key: k, Kind: model.FormText, Value: text(e), Enabled: true}
		if isFileSchema(ps) {
			f = model.FormField{Key: k, Kind: model.FormFile, Enabled: true}
		}
		if ct := str(obj(enc.get(k)).get("contentType")); ct != "" && !strings.Contains(ct, ",") {
			f.ContentType = ct
		}
		fields = append(fields, f)
	})
	return fields
}

func isFileSchema(sc *object) bool {
	if sc == nil {
		return false
	}
	switch strings.ToLower(str(sc.get("format"))) {
	case "binary", "base64":
		return true
	}
	return sc.has("contentMediaType") || sc.has("contentEncoding")
}

// xmlText writes an XML body: a string example as is, anything else as
// elements named after the schema (xml.name, or the referenced schema).
func (c *converter) xmlText(v any, schema any) string {
	if s, ok := v.(string); ok {
		return s
	}
	name := str(obj(c.derefObj(schema).get("xml")).get("name"))
	if name == "" {
		name = refName(refOf(schema))
	}
	if name == "" {
		name = "root"
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	writeXML(&b, name, v, 0)
	return strings.TrimRight(b.String(), "\n")
}

func writeXML(b *strings.Builder, name string, v any, depth int) {
	if b.Len() > maxText || depth > maxSampleDepth {
		return
	}
	indent := strings.Repeat("  ", depth)
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			writeXML(b, name, e, depth)
		}
	case *object:
		b.WriteString(indent + "<" + name + ">\n")
		t.each(func(k string, e any) { writeXML(b, xmlName(k), e, depth+1) })
		b.WriteString(indent + "</" + name + ">\n")
	default:
		b.WriteString(indent + "<" + name + ">" + xmlEscape(text(v)) + "</" + name + ">\n")
	}
}

func xmlName(s string) string {
	if s == "" {
		return "item"
	}
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r > 127 {
			return r
		}
		return '_'
	}, s)
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func xmlEscape(s string) string { return xmlEscaper.Replace(s) }

// examples turns the operation's responses into saved examples: one per
// named example, else one per status code with an example or a schema.
func (c *converter) examples(where string, op *object, req model.Request) []postman.Example {
	out := []postman.Example{}
	responses := obj(op.get("responses"))
	responses.each(func(code string, rv any) {
		r := c.derefObj(rv)
		if r == nil {
			return
		}
		name, mt := pickMedia(obj(r.get("content")))
		if mt == nil {
			return
		}
		if _, explicit := c.mediaExample(mt); kindOf(name) == mediaBinary && !explicit {
			return // a file: nothing to show
		}
		status := statusCode(code, responses.len())
		desc := cleanName(str(r.get("description")))
		headers := c.responseHeaders(r)
		headers = append(headers, model.KeyValue{Key: "Content-Type", Value: name, Enabled: true})
		add := func(label string, v any) {
			body := c.exampleText(v, name, mt)
			if len(body) > postman.MaxExampleBody {
				c.warn(where, "The %s example has a body over 1 MB and wasn't imported.", label)
				return
			}
			out = append(out, postman.Example{
				Name:        label,
				Request:     req,
				StatusCode:  status,
				StatusText:  http.StatusText(status),
				Headers:     headers,
				ContentType: name,
				Kind:        bodyKind(body, name),
				Body:        body,
			})
		}
		named := obj(mt.get("examples"))
		if !mt.has("example") && named.len() > 0 {
			named.each(func(key string, e any) {
				ex := c.derefObj(e)
				if ex == nil || !ex.has("value") {
					return
				}
				label := cleanName(str(ex.get("summary")))
				if label == "" {
					label = key
				}
				add(shorten(code+" "+label, 80), ex.get("value"))
			})
			return
		}
		v, ok := c.bodyValue(where, mt, forResponse)
		if !ok {
			return
		}
		label := desc
		if label == "" {
			label = http.StatusText(status)
		}
		add(shorten(code+" "+label, 80), v)
	})
	return out
}

func (c *converter) exampleText(v any, mediaType string, mt *object) string {
	switch kindOf(mediaType) {
	case mediaXML:
		return c.xmlText(v, mt.get("schema"))
	case mediaJSON:
		return jsonText(v)
	}
	return rawText(v)
}

// responseHeaders lists a response's headers with their example values.
func (c *converter) responseHeaders(r *object) []model.KeyValue {
	out := []model.KeyValue{}
	obj(r.get("headers")).each(func(name string, hv any) {
		if strings.EqualFold(name, "Content-Type") {
			return
		}
		h := c.derefObj(hv)
		if h == nil {
			return
		}
		v, ok := c.valueHint(h)
		if !ok {
			v = c.sample(h.get("schema"), forResponse)
		}
		out = append(out, model.KeyValue{Key: name, Value: headerValue(h, v), Enabled: true})
	})
	return out
}

// statusCode maps a response key to a status: "2XX" → 200, "default" → 200
// when it is the only response, else 500.
func statusCode(code string, responses int) int {
	if n, err := strconv.Atoi(code); err == nil && n >= 100 && n <= 599 {
		return n
	}
	if len(code) == 3 && code[0] >= '1' && code[0] <= '5' && strings.EqualFold(code[1:], "xx") {
		return int(code[0]-'0') * 100
	}
	if responses == 1 {
		return http.StatusOK
	}
	return http.StatusInternalServerError
}

// shorten cuts s to n characters, ending it with "…" when cut.
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

func bodyKind(body, contentType string) model.BodyKind {
	if body == "" {
		return model.KindEmpty
	}
	switch kindOf(contentType) {
	case mediaJSON:
		return model.KindJSON
	case mediaXML:
		return model.KindXML
	}
	if strings.Contains(strings.ToLower(contentType), "html") {
		return model.KindHTML
	}
	return model.KindText
}
