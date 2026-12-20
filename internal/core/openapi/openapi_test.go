package openapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"pakpos/internal/core/model"
	"pakpos/internal/core/postman"
)

func mustParse(t *testing.T, doc string, opts Options) postman.File {
	t.Helper()
	f, err := Parse([]byte(doc), opts)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return f
}

// requests lists every request of a file, depth first.
func requests(items []postman.Item) []*postman.Request {
	out := []*postman.Request{}
	for _, it := range items {
		if it.Folder != nil {
			out = append(out, requests(it.Folder.Items)...)
			continue
		}
		out = append(out, it.Request)
	}
	return out
}

func only(t *testing.T, f postman.File) *postman.Request {
	t.Helper()
	rs := requests(f.Collection.Items)
	if len(rs) != 1 {
		t.Fatalf("requests = %d, want 1", len(rs))
	}
	return rs[0]
}

func warned(f postman.File, part string) bool {
	for _, w := range f.Warnings {
		if strings.Contains(w.Message, part) {
			return true
		}
	}
	return false
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name, doc string
		want      error
	}{
		{"not json or yaml", "openapi: [unclosed", ErrUnreadable},
		{"empty", "", ErrUnreadable},
		{"scalar", `"just text"`, ErrNotOpenAPI},
		{"no version field", `{"info": {}}`, ErrNotOpenAPI},
		{"openapi 4", `{"openapi": "4.0.0"}`, ErrUnsupportedVersion},
		{"swagger 1.2", `{"swagger": "1.2"}`, ErrSwagger1},
		{"swagger 3", `{"swagger": "3.0"}`, ErrUnsupportedVersion},
		{"swaggerVersion", `{"swaggerVersion": "1.2"}`, ErrSwagger1},
		{"too deep", strings.Repeat("[", maxDepth+10), ErrUnreadable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.doc), Options{})
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if Message(err) == "" {
				t.Error("no message")
			}
		})
	}
	if _, err := Parse(make([]byte, MaxFileSize+1), Options{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("large err = %v", err)
	}
	for _, err := range []error{ErrTooLarge, ErrUnreadable, ErrSwagger1, ErrUnsupportedVersion, ErrNotOpenAPI, errors.New("x")} {
		if m := Message(err); !strings.HasSuffix(m, ".") && !strings.HasSuffix(m, "x") {
			t.Errorf("Message(%v) = %q", err, m)
		}
	}
}

func TestDetect(t *testing.T) {
	tests := []struct {
		doc  string
		want bool
	}{
		{`{"openapi": "3.1.0"}`, true},
		{"\xef\xbb\xbf{\"swagger\": \"2.0\"}", true},
		{`{"info": {"openapi": "x"}, "item": []}`, false},
		{"openapi: 3.0.0\ninfo: {}", true},
		{"# comment\n'swagger': '2.0'", true},
		{"info:\n  openapi: 3\n", false},
		{"{not json\nopenapi: 1", true},
		{"hello", false},
	}
	for _, tt := range tests {
		if got := Detect([]byte(tt.doc)); got != tt.want {
			t.Errorf("Detect(%q) = %v, want %v", tt.doc, got, tt.want)
		}
	}
}

func TestDecodeYAML(t *testing.T) {
	doc := `
base: &base
  a: 1
  b: two
list: [&x 1.50, 0x1F, 1e3, .inf, ~, true, 2024-01-01]
merged:
  <<: *base
  b: own
multi:
  <<: [*base]
  c: 3
alias: *x
`
	v, err := decode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	got := toJSON(v, false)
	want := `{"base":{"a":1,"b":"two"},"list":[1.50,31,1e3,".inf",null,true,"2024-01-01"],"merged":{"a":1,"b":"own"},"multi":{"a":1,"b":"two","c":3},"alias":1.50}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// JSON with tabs (which YAML refuses) is read as JSON, in order.
	v, err = decode([]byte("{\n\t\"z\": 1,\n\t\"a\": [true, null, \"<b>\"]\n}"))
	if err != nil {
		t.Fatal(err)
	}
	if got := toJSON(v, true); got != "{\n  \"z\": 1,\n  \"a\": [\n    true,\n    null,\n    \"<b>\"\n  ]\n}" {
		t.Errorf("pretty = %s", got)
	}
	if _, err := decodeJSON([]byte(`{} {}`)); err == nil {
		t.Error("trailing data: no error")
	}
	if _, err := decode([]byte("[" + strings.Repeat("{\"a\":", maxDepth+5))); !errors.Is(err, errTooDeep) {
		t.Errorf("deep json err = %v", err)
	}
	if _, err := decode([]byte(strings.Repeat("- ", maxDepth+5) + "x")); err == nil {
		t.Error("deep yaml: no error")
	}
}

func TestValueHelpers(t *testing.T) {
	o := newObject()
	o.set("a", 1)
	o.set("b", 2)
	o.set("a", 3)
	if strings.Join(o.keys, ",") != "a,b" || o.get("a") != 3 {
		t.Errorf("object = %v %v", o.keys, o.m)
	}
	var nilObj *object
	if nilObj.has("a") || nilObj.get("a") != nil || nilObj.len() != 0 {
		t.Error("nil object")
	}
	if !truthy("TRUE") || truthy(json.Number("1")) || truthy(nil) {
		t.Error("truthy")
	}
	if text(nil) != "" || text([]any{"a", json.Number("1")}) != `["a",1]` || text(false) != "false" {
		t.Error("text")
	}
	if toJSON(struct{}{}, false) != `"{}"` || toJSON([]any{}, true) != "[]" || toJSON(newObject(), true) != "{}" {
		t.Error("toJSON odd values")
	}
}

func TestRefs(t *testing.T) {
	f := mustParse(t, `{
		"openapi": "3.0.0",
		"servers": [{"url": "https://x.example"}],
		"paths": {
			"/a": {"get": {"summary": "A", "parameters": [
				{"$ref": "#/components/parameters/Loop"},
				{"$ref": "#/components/parameters/Missing"},
				{"$ref": "other.yaml#/P"},
				{"$ref": "#anchor"},
				{"$ref": "#/components/parameters/list/0"},
				{"$ref": "#/components/parameters/list/9"},
				{"$ref": "#/components/parameters/a~1b"},
				{"$ref": "#/components/parameters/Chain"},
				{"$ref": "#/info/title/x"}
			], "responses": {}}},
			"/b": {"$ref": "#/paths/~1a"}
		},
		"info": {"title": "T"},
		"components": {"parameters": {
			"Loop": {"$ref": "#/components/parameters/Loop"},
			"list": [{"name": "fromList", "in": "query", "required": true}],
			"a/b": {"name": "escaped", "in": "header", "required": true, "example": "e"},
			"Chain": {"$ref": "#/components/parameters/a~1b"}
		}}
	}`, Options{})
	rs := requests(f.Collection.Items)
	if len(rs) != 2 {
		t.Fatalf("requests = %d", len(rs))
	}
	r := rs[0].Request
	if len(r.Query) != 1 || r.Query[0].Key != "fromList" {
		t.Errorf("query = %+v", r.Query)
	}
	if len(r.Headers) != 1 || r.Headers[0] != (model.KeyValue{Key: "escaped", Value: "e", Enabled: true}) {
		t.Errorf("headers = %+v", r.Headers)
	}
	if !warned(f, "other.yaml#/P") {
		t.Error("external ref not reported")
	}
	for _, ref := range []string{"#/components/parameters/Loop", "#/components/parameters/Missing", "#anchor", "#/components/parameters/list/9", "#/info/title/x"} {
		if !warned(f, ref) {
			t.Errorf("%s not reported: %+v", ref, f.Warnings)
		}
	}
	if refName("other.yaml#/a") != "" || refName("x") != "" || refName("#/a/b~1c") != "b/c" {
		t.Error("refName")
	}
}

func TestSamples(t *testing.T) {
	doc := `
openapi: 3.1.0
paths:
  /s:
    post:
      requestBody:
        content:
          application/json:
            schema: {$ref: '#/components/schemas/All'}
      responses:
        '200':
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/All'}
components:
  schemas:
    Base:
      type: object
      properties:
        id: {type: integer, minimum: 5, readOnly: true}
        secret: {type: string, writeOnly: true}
    All:
      allOf:
        - $ref: '#/components/schemas/Base'
        - {type: string}
      properties:
        anything: true
        nothing: false
        nullable: {type: [null]}
        onlyNull: {oneOf: [{type: "null"}]}
        firstNonNull: {anyOf: [{type: "null"}, {type: number}]}
        guessedObject: {properties: {x: {type: boolean}}}
        guessedArray: {items: {type: string, format: date-time}}
        emptyArray: {type: array}
        constant: {const: fixed}
        listExample: {type: string, examples: [first, second]}
        def: {type: integer, default: 7}
        unknown: {format: nothing}
        self: {$ref: '#/components/schemas/All'}
        formats:
          type: object
          properties:
            email: {type: string, format: email}
            uuid: {type: string, format: UUID}
            plain: {type: string}
`
	f := mustParse(t, doc, Options{})
	r := only(t, f)
	want := `{
  "secret": "string",
  "anything": "string",
  "nothing": null,
  "nullable": null,
  "onlyNull": null,
  "firstNonNull": 0,
  "guessedObject": {
    "x": true
  },
  "guessedArray": [
    "2024-01-01T00:00:00Z"
  ],
  "emptyArray": [],
  "constant": "fixed",
  "listExample": "first",
  "def": 7,
  "unknown": null,
  "self": null,
  "formats": {
    "email": "user@example.com",
    "uuid": "3fa85f64-5717-4562-b3fc-2c963f66afa6",
    "plain": "string"
  }
}`
	if r.Request.Body.Raw != want {
		t.Errorf("request body:\n%s", r.Request.Body.Raw)
	}
	if len(r.Examples) != 1 || !strings.Contains(r.Examples[0].Body, `"id": 5`) || strings.Contains(r.Examples[0].Body, "secret") {
		t.Errorf("response example: %+v", r.Examples)
	}
	// allOf without objects keeps the first plain value.
	c := newConverter(Options{})
	c.root = newObject()
	sc, _ := decode([]byte(`{"allOf": [{"type": "integer"}, {"type": "string"}]}`))
	if got := c.sample(sc, forRequest); got != json.Number("0") {
		t.Errorf("allOf scalar = %v", got)
	}
	big, _ := decode([]byte(`{"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "array", "items": {"type": "string"}}}}}}}}}}}}}}`))
	if got := toJSON(c.sample(big, forRequest), false); strings.Contains(got, "string") {
		t.Errorf("depth limit not applied: %s", got)
	}
	if schemaType(newObject()) != "" {
		t.Error("schemaType of empty schema")
	}
}

func TestParameters(t *testing.T) {
	doc := `
openapi: 3.0.0
servers: [{url: "https://api.example/"}]
paths:
  /items/{item-id}/{1st}:
    parameters:
      - {name: item-id, in: path, required: true, schema: {type: array, items: {type: integer}}, example: [1, 2]}
      - {name: 1st, in: path, required: true, schema: {type: object}, example: {a: 1}, explode: true}
      - {name: shared, in: query, schema: {type: string}, example: path}
    get:
      parameters:
        - {name: shared, in: query, required: true, schema: {type: string}, example: op}
        - {name: tags, in: query, schema: {type: array}, example: [x, y]}
        - {name: emptyList, in: query, required: true, schema: {type: array}, example: []}
        - {name: spaced, in: query, style: spaceDelimited, schema: {type: array}, example: [a, b]}
        - {name: piped, in: query, style: pipeDelimited, schema: {type: array}, example: [a, b]}
        - {name: point, in: query, schema: {type: object}, example: {x: 1, y: 2}}
        - {name: flat, in: query, explode: false, schema: {type: object}, example: {x: 1}}
        - {name: deep, in: query, style: deepObject, schema: {type: object}, example: {}}
        - {name: json, in: query, content: {application/json: {example: {q: 1}}}}
        - {name: fromExamples, in: query, examples: {one: {value: ex1}, two: {value: ex2}}}
        - {name: fromContentSchema, in: query, content: {application/json: {schema: {type: integer, default: 3}}}}
        - {name: noContent, in: query, content: {}}
        - {name: listItems, in: query, schema: {type: array, items: {enum: [red]}}}
        - {name: X-List, in: header, schema: {type: array}, example: [1, 2]}
        - {name: X-Obj, in: header, schema: {type: object}, example: {a: 1, b: 2}}
        - {name: X-Exploded, in: header, required: true, explode: true, schema: {type: object}, example: {a: 1}}
        - {name: x-list, in: header, required: true, schema: {type: array}, example: [3]}
        - {name: Content-Type, in: header, schema: {type: string}}
        - {name: a, in: cookie, schema: {type: string}, example: "1"}
        - {name: b, in: cookie, schema: {type: string}, example: "2"}
        - {name: nameless, in: query}
        - {in: query}
      responses: {}
`
	r := only(t, mustParse(t, doc, Options{})).Request
	wantURL := "{{baseUrl}}/items/:item-id/:_1st?shared=op&emptyList"
	if r.URL != wantURL {
		t.Errorf("url = %q, want %q", r.URL, wantURL)
	}
	wantPath := []model.KeyValue{{Key: "item-id", Value: "1,2", Enabled: true}, {Key: "_1st", Value: "a=1", Enabled: true}}
	if !equalRows(r.PathParams, wantPath) {
		t.Errorf("path params = %+v", r.PathParams)
	}
	q := map[string][]string{}
	for _, row := range r.Query {
		q[row.Key] = append(q[row.Key], row.Value)
	}
	checks := map[string]string{
		"shared": "op", "tags": "x|y", "emptyList": "", "spaced": "a b", "piped": "a|b",
		"x": "1", "y": "2", "flat": "x,1", "deep": "", "json": `{"q":1}`, "fromExamples": "ex1",
		"fromContentSchema": "3", "noContent": "", "listItems": "red", "nameless": "",
	}
	for k, want := range checks {
		if got := strings.Join(q[k], "|"); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}
	h := map[string]string{}
	for _, row := range r.Headers {
		h[row.Key] = row.Value
	}
	if h["x-list"] != "3" || h["X-List"] != "" || h["X-Obj"] != "a,1,b,2" || h["X-Exploded"] != "a=1" || h["Cookie"] != "a=1; b=2" || h["Content-Type"] != "" {
		t.Errorf("headers = %+v", r.Headers)
	}
}

func equalRows(a, b []model.KeyValue) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestBodies(t *testing.T) {
	doc := `
openapi: 3.0.0
paths:
  /json-string: {post: {summary: js, requestBody: {content: {application/json: {example: '{"a": 1}'}}}, responses: {}}}
  /json-quoted: {post: {summary: jq, requestBody: {content: {application/json: {example: plain}}}, responses: {}}}
  /form: {post: {summary: form, requestBody: {content: {application/x-www-form-urlencoded: {schema: {type: object, properties: {a: {type: integer}}}}}}, responses: {}}}
  /xml-string: {post: {summary: xs, requestBody: {content: {text/xml: {example: "<a/>"}}}, responses: {}}}
  /xml-named:
    post:
      summary: xn
      requestBody:
        content:
          application/xml:
            schema: {type: object, xml: {name: Thing}, properties: {"bad name": {type: string, example: "a<b"}, list: {type: array, items: {type: integer}}}}
      responses: {}
  /xml-anon: {post: {summary: xa, requestBody: {content: {application/xml: {schema: {type: object, properties: {"": {type: integer}}}}}}, responses: {}}}
  /text: {post: {summary: text, requestBody: {content: {text/plain: {schema: {type: object, properties: {a: {type: integer}}}}}}, responses: {}}}
  /other-text: {post: {summary: ot, requestBody: {content: {application/x-custom: {example: hello}}}, responses: {}}}
  /other-bin: {post: {summary: ob, requestBody: {content: {application/x-custom: {schema: {type: object}}}}, responses: {}}}
  /pdf: {post: {summary: pdf, requestBody: {content: {application/pdf: {}}}, responses: {}}}
  /wild: {post: {summary: wild, requestBody: {content: {"*/*": {schema: {type: integer}}}}, responses: {}}}
  /none: {post: {summary: none, requestBody: {content: {}}, responses: {}}}
  /multi:
    post:
      summary: multi
      requestBody:
        content:
          multipart/mixed:
            schema:
              type: object
              properties:
                files: {type: array, items: {type: string, contentMediaType: image/png}}
                meta: {type: object, properties: {a: {type: integer}}}
            encoding:
              meta: {contentType: "application/json, text/plain"}
      responses: {}
`
	f := mustParse(t, doc, Options{})
	got := map[string]model.Request{}
	for _, r := range requests(f.Collection.Items) {
		got[r.Request.Name] = r.Request
	}
	if b := got["js"].Body; b.Raw != `{"a": 1}` || b.Language != model.LangJSON {
		t.Errorf("json string = %+v", b)
	}
	if b := got["jq"].Body; b.Raw != `"plain"` {
		t.Errorf("json quoted = %+v", b)
	}
	if b := got["form"].Body; b.Type != model.BodyURLEncoded || !equalRows(b.URLEncoded, []model.KeyValue{{Key: "a", Value: "0", Enabled: true}}) {
		t.Errorf("form = %+v", b)
	}
	if b := got["xs"].Body; b.Raw != "<a/>" || b.Language != model.LangXML {
		t.Errorf("xml string = %+v", b)
	}
	if hs := got["xs"].Headers; len(hs) != 1 || hs[0].Value != "text/xml" {
		t.Errorf("xml content type = %+v", hs)
	}
	wantXML := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<Thing>\n  <bad_name>a&lt;b</bad_name>\n  <list>0</list>\n</Thing>"
	if b := got["xn"].Body; b.Raw != wantXML {
		t.Errorf("xml named = %q", b.Raw)
	}
	if b := got["xa"].Body; !strings.Contains(b.Raw, "<root>\n  <item>0</item>") {
		t.Errorf("xml anon = %q", b.Raw)
	}
	if b := got["text"].Body; b.Language != model.LangText || !strings.Contains(b.Raw, `"a": 0`) {
		t.Errorf("text = %+v", b)
	}
	if b := got["ot"].Body; b.Type != model.BodyRaw || b.Raw != "hello" {
		t.Errorf("other text = %+v", b)
	}
	if b := got["ob"].Body; b.Type != model.BodyBinary {
		t.Errorf("other binary = %+v", b)
	}
	if b := got["pdf"].Body; b.Type != model.BodyBinary || got["pdf"].Headers[0].Value != "application/pdf" {
		t.Errorf("pdf = %+v %+v", b, got["pdf"].Headers)
	}
	if r := got["wild"]; r.Body.Raw != "0" || len(r.Headers) != 0 {
		t.Errorf("wildcard = %+v", r)
	}
	if b := got["none"].Body; b.Type != model.BodyNone {
		t.Errorf("no content = %+v", b)
	}
	m := got["multi"]
	if len(m.Body.FormData) != 2 || m.Body.FormData[0].Kind != model.FormFile || m.Body.FormData[1].Value != `{"a":0}` || m.Body.FormData[1].ContentType != "" {
		t.Errorf("multipart = %+v", m.Body.FormData)
	}
	if hs := m.Headers; len(hs) != 1 || hs[0].Value != "multipart/mixed" {
		t.Errorf("multipart content type = %+v", hs)
	}
	if !warned(f, "Choose the file") {
		t.Error("no file warning")
	}
}

func TestResponses(t *testing.T) {
	big := strings.Repeat("x", postman.MaxExampleBody+1)
	doc := `{
		"openapi": "3.0.0",
		"paths": {"/r": {"get": {"summary": "R", "responses": {
			"4XX": {"description": "", "content": {"text/html": {"example": "<p>bad</p>"}}},
			"299": {"description": "Big", "content": {"text/plain": {"example": "` + big + `"}}},
			"300": {"description": "Huge named", "content": {"text/plain": {"examples": {"a": {"value": "` + big + `"}, "b": {"summary": "skip"}, "c": {"$ref": "#/nowhere"}}}}},
			"200": {"description": "Headers", "headers": {
				"X-Sample": {"schema": {"type": "integer"}},
				"Content-Type": {"schema": {"type": "string"}},
				"X-Missing": {"$ref": "#/nope"}
			}, "content": {"application/json": {"example": ""}}},
			"201": {"description": "No example", "content": {"application/json": {}}},
			"202": {"$ref": "#/missing"},
			"default": {"description": "Fallback", "content": {"application/json": {"example": {"e": 1}}}}
		}}}}
	}`
	f := mustParse(t, doc, Options{})
	exs := only(t, f).Examples
	if len(exs) != 3 {
		t.Fatalf("examples = %+v", exs)
	}
	if exs[0].StatusCode != 400 || exs[0].Name != "4XX Bad Request" || exs[0].Kind != model.KindHTML {
		t.Errorf("4XX = %+v", exs[0])
	}
	if exs[1].Headers[0] != (model.KeyValue{Key: "X-Sample", Value: "0", Enabled: true}) || exs[1].Kind != model.KindJSON || exs[1].Body != `""` {
		t.Errorf("200 = %+v", exs[1])
	}
	if exs[2].StatusCode != 500 {
		t.Errorf("default = %+v", exs[2])
	}
	if !warned(f, "over 1 MB") {
		t.Error("no big body warning")
	}
	if statusCode("default", 1) != 200 || statusCode("9xx", 2) != 500 || statusCode("1xx", 2) != 100 {
		t.Error("statusCode")
	}
	if bodyKind("", "application/json") != model.KindEmpty || bodyKind("x", "text/plain") != model.KindText || bodyKind("<a/>", "application/xml") != model.KindXML {
		t.Error("bodyKind")
	}
	if shorten("ééé", 2) != "é…" || shorten("ab", 5) != "ab" {
		t.Error("shorten")
	}
}

func TestServers(t *testing.T) {
	t.Run("none", func(t *testing.T) {
		f := mustParse(t, `{"openapi": "3.0.0", "info": {"title": "  My   API ", "version": "v2"}, "paths": {}}`, Options{})
		if f.Name != "My API (v2)" || f.Collection.Variables[0] != (model.Variable{Key: "baseUrl", Enabled: true}) || !warned(f, "names no server") {
			t.Errorf("file = %+v", f)
		}
	})
	t.Run("untitled with secrets", func(t *testing.T) {
		f := mustParse(t, `{"openapi": "3.0.0", "servers": [{"url": "https://{tenant}.x/{apiToken}", "variables": {"tenant": {"default": "t"}, "apiToken": {"default": "s"}}}], "paths": {}}`, Options{GuessSecrets: true})
		if f.Name != "Imported API" {
			t.Errorf("name = %q", f.Name)
		}
		vs := f.Collection.Variables
		if len(vs) != 3 || vs[0].Value != "https://{{tenant}}.x/{{apiToken}}" || vs[1].Secret || !vs[2].Secret {
			t.Errorf("vars = %+v", vs)
		}
	})
	t.Run("duplicate environment names", func(t *testing.T) {
		f := mustParse(t, `{"openapi": "3.0.0", "info": {"title": "A"}, "servers": [{"url": "https://a", "description": "Same"}, {"url": "https://b", "description": "Same"}, {"url": ""}], "paths": {}}`, Options{ServerEnvironments: true})
		if len(f.Environments) != 2 || f.Environments[1].Name != "A · Same 2" || f.Servers != 2 {
			t.Errorf("envs = %+v", f.Environments)
		}
	})
	t.Run("operation server", func(t *testing.T) {
		f := mustParse(t, `{"openapi": "3.0.0", "servers": [{"url": "https://a"}], "paths": {"/p": {
			"servers": [{"url": "/relative"}],
			"get": {"summary": "G", "responses": {}}
		}}}`, Options{})
		if r := only(t, f).Request; r.URL != "/relative/p" || !warned(f, `"/relative" is relative`) {
			t.Errorf("url = %q warnings = %+v", r.URL, f.Warnings)
		}
	})
}

func TestSwagger2Edges(t *testing.T) {
	doc := `{
		"swagger": "2.0",
		"info": {"title": "S"},
		"basePath": "/base",
		"parameters": {"Body": {"name": "b", "in": "body", "schema": {"type": "string"}}},
		"paths": {
			"/a": {
				"parameters": [{"name": "q", "in": "query", "type": "string", "x-example": "path"}],
				"get": {"summary": "A", "parameters": [
					{"name": "q", "in": "query", "type": "string", "x-example": "op"},
					{"name": "s", "in": "query", "type": "array", "items": {"type": "string"}, "collectionFormat": "ssv", "default": ["a", "b"]},
					{"name": "t", "in": "query", "type": "array", "items": {"type": "string"}, "collectionFormat": "tsv", "default": ["a", "b"]},
					{"name": "c", "in": "query", "type": "array", "items": {"$ref": "#/definitions/X"}},
					{"$ref": "#/parameters/Missing"},
					{"$ref": "external.json#/p"}
				], "responses": {"200": {"description": "ok", "examples": {"text/csv": "a,b"}}}},
				"put": {"summary": "B", "consumes": [], "parameters": [{"$ref": "#/parameters/Body"}], "responses": {"default": {"description": "d", "schema": {"type": "integer"}}}},
				"x-ext": {}
			},
			"/form": {"post": {"summary": "F", "consumes": ["multipart/form-data"], "parameters": [{"name": "n", "in": "formData", "type": "string", "required": true}], "responses": {}}}
		},
		"securityDefinitions": {"o": {"type": "oauth2", "flow": "weird", "authorizationUrl": "https://a/auth", "scopes": {}}, "x": {"type": "custom"}},
		"security": [{"o": []}]
	}`
	f := mustParse(t, doc, Options{})
	if f.Version != "Swagger 2.0" || f.Collection.Variables[0].Value != "/base" {
		t.Errorf("file = %+v", f.Collection.Variables)
	}
	if a := f.Collection.Auth; a.Type != model.AuthOAuth2 || a.OAuth2.Grant != model.GrantImplicit {
		t.Errorf("auth = %+v", a)
	}
	rs := requests(f.Collection.Items)
	if len(rs) != 3 {
		t.Fatalf("requests = %d", len(rs))
	}
	a := rs[0].Request
	if a.URL != "{{baseUrl}}/a" || len(a.Query) != 4 || a.Query[0].Value != "op" || a.Query[1].Value != "a b" || a.Query[2].Value != "a\tb" {
		t.Errorf("A = %+v", a)
	}
	if len(rs[0].Examples) != 1 || rs[0].Examples[0].Body != "a,b" {
		t.Errorf("A examples = %+v", rs[0].Examples)
	}
	if b := rs[1].Request.Body; b.Language != model.LangJSON || b.Raw != `"string"` {
		t.Errorf("B body = %+v", b)
	}
	if ex := rs[1].Examples; len(ex) != 1 || ex[0].StatusCode != 200 || ex[0].Body != "0" {
		t.Errorf("B examples = %+v", ex)
	}
	if b := rs[2].Request.Body; b.Type != model.BodyFormData || len(b.FormData) != 1 {
		t.Errorf("F body = %+v", b)
	}
	if !warned(f, "external.json#/p") {
		t.Errorf("warnings = %+v", f.Warnings)
	}
	// Servers: no host and no basePath = no server; a host with only ws
	// schemes falls back to https.
	c := swagger2{root: obj(must(decode([]byte(`{"host": "h", "schemes": ["wss"]}`))))}
	if s := c.servers(); len(s) != 1 || str(obj(s[0]).get("url")) != "https://h" {
		t.Errorf("servers = %v", toJSON(s, false))
	}
	c = swagger2{root: obj(must(decode([]byte(`{"basePath": "/"}`))))}
	if s := c.servers(); s != nil {
		t.Errorf("servers = %v", s)
	}
	if securityScheme(nil).len() != 0 || len(c.pathItem(nil).keys) != 0 || c.operation(nil, nil).len() != 0 || c.response(nil, nil).len() != 0 || c.parameter(nil) != nil {
		t.Error("nil inputs")
	}
}

func must(v any, err error) any {
	if err != nil {
		panic(err)
	}
	return v
}

func TestAuth(t *testing.T) {
	doc := `
openapi: 3.0.0
servers: [{url: "https://api.example/v1"}]
security: [{}, {key: []}]
paths:
  /query: {get: {summary: query, security: [{qkey: []}], responses: {}}}
  /same: {get: {summary: same, security: [{key: []}], responses: {}}}
  /anon: {get: {summary: anon, security: [{}], responses: {}}}
  /neg: {get: {summary: neg, security: [{negotiate: []}], responses: {}}}
  /pw: {get: {summary: pw, security: [{pw: [a, b]}], responses: {}}}
  /imp: {get: {summary: imp, security: [{imp: []}], responses: {}}}
  /noflow: {get: {summary: noflow, security: [{noflow: []}], responses: {}}}
  /odd: {get: {summary: odd, security: [{odd: []}], responses: {}}}
  /rel: {get: {summary: rel, security: [{rel: []}], responses: {}}}
components:
  securitySchemes:
    key: {type: apiKey, in: header, name: X-Key}
    qkey: {type: apiKey, in: query, name: k}
    negotiate: {type: http, scheme: negotiate}
    pw: {type: oauth2, flows: {password: {tokenUrl: /token, scopes: {}}}}
    imp: {type: oauth2, flows: {implicit: {authorizationUrl: "https://a/auth", scopes: {}}}}
    noflow: {type: oauth2, flows: {}}
    odd: {type: magic}
    "rel ": {type: oauth2}
    rel: {type: oauth2, flows: {clientCredentials: {tokenUrl: "token", scopes: {}}}}
`
	f := mustParse(t, doc, Options{})
	if a := f.Collection.Auth; a.Type != model.AuthAPIKey || a.APIKey != "X-Key" || a.APIValue != "{{key}}" {
		t.Errorf("collection auth = %+v", a)
	}
	got := map[string]model.Auth{}
	for _, r := range requests(f.Collection.Items) {
		got[r.Request.Name] = r.Request.Auth
	}
	if a := got["query"]; a.APIIn != model.APIKeyInQuery || a.APIValue != "{{qkey}}" {
		t.Errorf("query = %+v", a)
	}
	if got["same"].Type != model.AuthInherit || got["anon"].Type != model.AuthNone || got["neg"].Type != model.AuthNone {
		t.Errorf("same/anon/neg = %v %v %v", got["same"].Type, got["anon"].Type, got["neg"].Type)
	}
	pw := got["pw"].OAuth2
	if pw == nil || pw.Grant != model.GrantPassword || pw.TokenURL != "https://api.example/token" || pw.Scope != "a b" || pw.Username != "{{pwUsername}}" || pw.AuthURL != "" {
		t.Errorf("pw = %+v", pw)
	}
	imp := got["imp"].OAuth2
	if imp == nil || imp.Grant != model.GrantImplicit || imp.TokenURL != "" || imp.ClientSecret != "" {
		t.Errorf("imp = %+v", imp)
	}
	if rel := got["rel"].OAuth2; rel == nil || rel.TokenURL != "https://api.example/token" {
		t.Errorf("rel = %+v", rel)
	}
	if got["noflow"].Type != model.AuthNone || got["odd"].Type != model.AuthNone {
		t.Error("noflow/odd should be none")
	}
	for _, part := range []string{"negotiate", "no flow Pakpos supports", `doesn't know ("magic")`} {
		if !warned(f, part) {
			t.Errorf("no warning with %q: %+v", part, f.Warnings)
		}
	}
	// Relative OAuth URLs without an absolute server are kept with a warning.
	f = mustParse(t, `{"openapi": "3.0.0", "security": [{"o": []}], "paths": {}, "components": {"securitySchemes": {"o": {"type": "oauth2", "flows": {"clientCredentials": {"tokenUrl": "/t"}}}}}}`, Options{})
	if f.Collection.Auth.OAuth2.TokenURL != "/t" || !warned(f, `"/t" is relative`) {
		t.Errorf("relative = %+v %+v", f.Collection.Auth.OAuth2, f.Warnings)
	}
	if varBase("--") != "auth" || varBase("my scheme!") != "my_scheme" {
		t.Error("varBase")
	}
}

func TestNamesAndFolders(t *testing.T) {
	long := strings.Repeat("word ", 40)
	doc := `{
		"openapi": "3.0.0",
		"tags": [{"name": "a", "parent": "missing"}, {"name": ""}, {"summary": "no name"}],
		"paths": {
			"/x": {"get": {"summary": "` + long + `", "tags": ["a"], "responses": {}}},
			"/y": {"get": {"operationId": "op", "tags": ["new tag"], "responses": {}}, "post": "not an operation"},
			"/z": "not a path item"
		}
	}`
	f := mustParse(t, doc, Options{})
	items := f.Collection.Items
	if len(items) != 2 || items[0].Folder.Name != "a" || items[1].Folder.Name != "new tag" {
		t.Fatalf("items = %+v", items)
	}
	if n := items[0].Folder.Items[0].Request.Request.Name; len([]rune(n)) != 120 || !strings.HasSuffix(n, "…") {
		t.Errorf("long name = %q", n)
	}
	if listSome([]string{"a", "b", "c"}, 2) != "a, b and 1 more" || plural(1, "x", "xs") != "1 x" {
		t.Error("helpers")
	}
	if join("", "a") != "a" || join("p", "a") != "p / a" {
		t.Error("join")
	}
	if got := appendOnce(appendOnce(nil, "a"), "a"); len(got) != 1 {
		t.Error("appendOnce")
	}
}
