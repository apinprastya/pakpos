// Package openapi reads API definitions written in OpenAPI 3.x (3.0, 3.1,
// 3.2) or Swagger 2.0, in JSON or YAML, and converts them to a collection:
// one request per operation, grouped in folders by tag, with parameters,
// bodies and saved responses filled from the definition's examples (or
// from samples built from its schemas), and auth from its security schemes.
//
// It does no I/O: callers pass the file's bytes and write the result
// (a postman.File, the importer's input) to a workspace themselves. Only
// references inside the file are followed; a $ref to another file or a URL
// is reported, never fetched. What Pakpos can't represent is reported as a
// warning.
package openapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"pakpos/internal/core/model"
	"pakpos/internal/core/postman"
)

// MaxFileSize is the largest file Parse accepts.
const MaxFileSize = postman.MaxFileSize

// Errors returned by Parse; Message turns them into sentences for the user.
var (
	ErrTooLarge           = errors.New("file too large")
	ErrUnreadable         = errors.New("not JSON or YAML")
	ErrNotOpenAPI         = errors.New("not an OpenAPI definition")
	ErrSwagger1           = errors.New("swagger 1.x definition")
	ErrUnsupportedVersion = errors.New("unsupported OpenAPI version")
)

// Message is the user-facing sentence for an error from Parse.
func Message(err error) string {
	switch {
	case errors.Is(err, ErrTooLarge):
		return fmt.Sprintf("This file is over %d MB, too large to import.", MaxFileSize>>20)
	case errors.Is(err, ErrUnreadable):
		return "This file isn't valid JSON or YAML. Check that it's an OpenAPI or Swagger definition and try again."
	case errors.Is(err, ErrSwagger1):
		return "This definition uses Swagger 1.x, which Pakpos can't read. Convert it to Swagger 2.0 or OpenAPI 3 (for example with the Swagger Editor) and import that file."
	case errors.Is(err, ErrUnsupportedVersion):
		return "This definition uses an OpenAPI version Pakpos can't read. Pakpos reads Swagger 2.0 and OpenAPI 3.x."
	case errors.Is(err, ErrNotOpenAPI):
		return "This file isn't an OpenAPI or Swagger definition: it has no openapi or swagger field."
	default:
		return "Couldn't read the file: " + err.Error()
	}
}

// Options control the conversion.
type Options struct {
	// GuessSecrets marks server variables whose names look like
	// credentials (token, password, apiKey...) as secret.
	GuessSecrets bool
	// ServerEnvironments creates one environment per server (with its
	// baseUrl and server variables) when the definition lists several.
	ServerEnvironments bool
}

var detectRe = regexp.MustCompile(`(?m)^["']?(openapi|swagger|swaggerVersion)["']?\s*:`)

// Detect reports whether data looks like an OpenAPI or Swagger definition
// (of any version): a top-level openapi, swagger or swaggerVersion field.
// It is cheap and doesn't validate anything.
func Detect(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var p struct {
			OpenAPI        json.RawMessage `json:"openapi"`
			Swagger        json.RawMessage `json:"swagger"`
			SwaggerVersion json.RawMessage `json:"swaggerVersion"`
		}
		if json.Unmarshal(data, &p) == nil {
			return p.OpenAPI != nil || p.Swagger != nil || p.SwaggerVersion != nil
		}
	}
	return detectRe.Match(data)
}

// Parse reads an OpenAPI 3.x or Swagger 2.0 definition and converts it to
// a collection.
func Parse(data []byte, opts Options) (postman.File, error) {
	if len(data) > MaxFileSize {
		return postman.File{}, ErrTooLarge
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	doc, err := decode(data)
	if err != nil {
		return postman.File{}, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	root := obj(doc)
	if root == nil {
		return postman.File{}, ErrNotOpenAPI
	}
	c := newConverter(opts)
	switch {
	case root.has("openapi"):
		v := strings.TrimSpace(str(root.get("openapi")))
		if !strings.HasPrefix(v, "3.") && v != "3" {
			return postman.File{}, fmt.Errorf("%w: %q", ErrUnsupportedVersion, v)
		}
		c.version = "OpenAPI " + v
		c.v31 = !strings.HasPrefix(v, "3.0")
	case root.has("swagger"):
		v := strings.TrimSpace(str(root.get("swagger")))
		switch {
		case strings.HasPrefix(v, "1."):
			return postman.File{}, ErrSwagger1
		case v != "2.0" && v != "2":
			return postman.File{}, fmt.Errorf("%w: swagger %q", ErrUnsupportedVersion, v)
		}
		c.version = "Swagger 2.0"
		root = fromSwagger2(root)
	case root.has("swaggerVersion"):
		return postman.File{}, ErrSwagger1
	default:
		return postman.File{}, ErrNotOpenAPI
	}
	return c.convert(root), nil
}

// converter turns a 3.x-shaped document (Swagger 2.0 is rewritten first)
// into a collection.
type converter struct {
	opts    Options
	root    *object
	version string
	// v31 is set for OpenAPI 3.1 and later (JSON Schema 2020-12 schemas).
	v31      bool
	warnings []postman.Warning
	// vars are the collection variables, in the order they were added.
	vars    []model.Variable
	varSeen map[string]bool
	// external and broken list $refs that couldn't be followed.
	external, broken []string
	refSeen          map[string]bool
	// multiTag counts operations with more than one tag.
	multiTag int
	// partial lists path params that aren't a whole path segment.
	partial []string
	// colAuth is the collection's auth and colKey its requirement key.
	colAuth model.Auth
	colKey  string
	// schemeVars remembers the variables made for each security scheme.
	schemeVars map[string]bool
}

func newConverter(opts Options) *converter {
	return &converter{
		opts:       opts,
		warnings:   []postman.Warning{},
		vars:       []model.Variable{},
		varSeen:    map[string]bool{},
		refSeen:    map[string]bool{},
		schemeVars: map[string]bool{},
	}
}

func (c *converter) warn(where, format string, args ...any) {
	c.warnings = append(c.warnings, postman.Warning{Where: where, Message: fmt.Sprintf(format, args...)})
}

// addVar adds a collection variable unless one with that key exists.
func (c *converter) addVar(key, value string, secret bool) {
	if key == "" || c.varSeen[key] {
		return
	}
	c.varSeen[key] = true
	c.vars = append(c.vars, model.Variable{Key: key, Value: value, Enabled: true, Secret: secret})
}

func (c *converter) convert(root *object) postman.File {
	c.root = root
	info := obj(root.get("info"))
	name := cleanName(str(info.get("title")))
	if name == "" {
		name = "Imported API"
	}
	if v := cleanName(str(info.get("version"))); v != "" {
		if !strings.HasPrefix(strings.ToLower(v), "v") {
			v = "v" + v
		}
		name += " (" + v + ")"
	}
	servers := c.servers(name)
	col := &postman.Collection{Headers: []model.KeyValue{}}
	col.Auth = c.collectionAuth()
	col.Items = c.paths()
	if hooks := obj(root.get("webhooks")); hooks.len() > 0 {
		c.warn("", "The definition describes %s the API sends (%s). Webhooks aren't imported; the Webhooks view can receive them.",
			plural(hooks.len(), "webhook", "webhooks"), listSome(hooks.keys, 5))
	}
	c.finish()
	col.Variables = c.vars
	return postman.File{
		Kind:         postman.KindCollection,
		Name:         name,
		Source:       postman.SourceOpenAPI,
		Version:      c.version,
		Servers:      servers.count,
		Environments: servers.envs,
		Collection:   col,
		Warnings:     c.warnings,
	}
}

// finish adds the warnings collected over the whole file.
func (c *converter) finish() {
	if c.multiTag > 0 {
		c.warn("", "%s several tags. Each is in the folder of its first tag.",
			plural(c.multiTag, "operation has", "operations have"))
	}
	if len(c.partial) > 0 {
		c.warn("", "Path parameters that are only part of a path segment are written as {{variables}}: %s. Define them before sending.",
			listSome(c.partial, 5))
	}
	if len(c.external) > 0 {
		c.warn("", "References to other files or URLs weren't followed (Pakpos never fetches them): %s. What they describe is left out.",
			listSome(c.external, 5))
	}
	if len(c.broken) > 0 {
		c.warn("", "References that point at nothing in the file were skipped: %s.", listSome(c.broken, 5))
	}
}

func cleanName(s string) string { return strings.Join(strings.Fields(s), " ") }

func join(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + " / " + name
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// listSome joins up to n names, adding "and N more".
func listSome(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:n], ", "), len(names)-n)
}
