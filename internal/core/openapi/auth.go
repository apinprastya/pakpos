package openapi

import (
	"net/url"
	"regexp"
	"sort"
	"strings"

	"pakpos/internal/core/model"
	"pakpos/internal/core/urlx"
)

// requirement is the security requirement a level uses: one scheme (the
// first of the first non-empty alternative) and its scopes.
type requirement struct {
	scheme string
	scopes []string
	// others are further schemes the same alternative needs as well.
	others []string
}

func (r requirement) key() string {
	s := append([]string{}, r.scopes...)
	sort.Strings(s)
	return r.scheme + "\x00" + strings.Join(s, " ")
}

// pickRequirement reads a security list. ok is false when the list is
// empty or only has the empty (anonymous) alternative.
func pickRequirement(v any) (requirement, bool) {
	for _, alt := range list(v) {
		o := obj(alt)
		if o.len() == 0 {
			continue
		}
		r := requirement{scheme: o.keys[0], scopes: strs(o.get(o.keys[0]))}
		r.others = append(r.others, o.keys[1:]...)
		return r, true
	}
	return requirement{}, false
}

// collectionAuth is the auth of the top-level security requirement.
func (c *converter) collectionAuth() model.Auth {
	c.colAuth = model.Auth{Type: model.AuthNone}
	r, ok := pickRequirement(c.root.get("security"))
	if !ok {
		return c.colAuth
	}
	c.colAuth = c.schemeAuth("", r)
	c.colKey = r.key()
	return c.colAuth
}

// operationAuth inherits unless the operation sets its own security: an
// empty list (or only the anonymous alternative) means none, the same
// requirement as the top level means inherit.
func (c *converter) operationAuth(where string, op *object) model.Auth {
	if !op.has("security") {
		return model.Auth{Type: model.AuthInherit}
	}
	r, ok := pickRequirement(op.get("security"))
	if !ok {
		if c.colAuth.Type == model.AuthNone {
			return model.Auth{Type: model.AuthInherit}
		}
		return model.Auth{Type: model.AuthNone}
	}
	if r.key() == c.colKey {
		return model.Auth{Type: model.AuthInherit}
	}
	return c.schemeAuth(where, r)
}

var varNameRe = regexp.MustCompile(`[^A-Za-z0-9_]+`)

// varBase turns a scheme name into a variable name prefix.
func varBase(name string) string {
	base := strings.Trim(varNameRe.ReplaceAllString(name, "_"), "_")
	if base == "" {
		return "auth"
	}
	return base
}

func ref(name string) string { return "{{" + name + "}}" }

// schemeAuth converts a security scheme. Credentials are {{variables}}
// (collection variables with empty values; secrets for passwords, tokens,
// keys and client secrets).
func (c *converter) schemeAuth(where string, r requirement) model.Auth {
	none := model.Auth{Type: model.AuthNone}
	at := where
	sc := c.derefObj(obj(obj(c.root.get("components")).get("securitySchemes")).get(r.scheme))
	if sc == nil {
		c.warn(at, "The security scheme %q isn't defined, so no auth was set.", r.scheme)
		return none
	}
	if len(r.others) > 0 {
		c.warn(at, "Needs several security schemes together (%s and %s); only %s is set up.",
			r.scheme, strings.Join(r.others, ", "), r.scheme)
	}
	base := varBase(r.scheme)
	v := func(suffix string, secret bool) string {
		name := base + suffix
		c.addVar(name, "", secret)
		return ref(name)
	}
	switch strings.ToLower(str(sc.get("type"))) {
	case "apikey":
		name := str(sc.get("name"))
		switch strings.ToLower(str(sc.get("in"))) {
		case "query":
			return model.Auth{Type: model.AuthAPIKey, APIKey: name, APIValue: v("", true), APIIn: model.APIKeyInQuery}
		case "cookie":
			c.warn(at, "The API key %q goes in a cookie; it's sent as a Cookie header.", name)
			return model.Auth{Type: model.AuthAPIKey, APIKey: "Cookie", APIValue: name + "=" + v("", true), APIIn: model.APIKeyInHeader}
		default:
			return model.Auth{Type: model.AuthAPIKey, APIKey: name, APIValue: v("", true), APIIn: model.APIKeyInHeader}
		}
	case "http":
		switch strings.ToLower(str(sc.get("scheme"))) {
		case "basic":
			return model.Auth{Type: model.AuthBasic, Username: v("Username", false), Password: v("Password", true)}
		case "bearer":
			return model.Auth{Type: model.AuthBearer, Token: v("Token", true)}
		case "digest":
			return model.Auth{Type: model.AuthDigest, Digest: &model.Digest{Username: v("Username", false), Password: v("Password", true)}}
		default:
			c.warn(at, "The HTTP auth scheme %q isn't supported, so no auth was set.", str(sc.get("scheme")))
			return none
		}
	case "oauth2":
		return c.oauth2(at, r, sc, v)
	case "openidconnect":
		c.warn(at, "OpenID Connect isn't set up automatically. Choose OAuth 2.0 in the Auth tab and copy the URLs from %s.",
			str(sc.get("openIdConnectUrl")))
		return none
	case "mutualtls":
		c.warn(at, "The API uses client certificates (mutual TLS). Add yours in Settings → Network.")
		return none
	}
	c.warn(at, "The security scheme %q has a type Pakpos doesn't know (%q), so no auth was set.", r.scheme, str(sc.get("type")))
	return none
}

var grants = []struct {
	flow  string
	grant model.OAuth2Grant
}{
	{"authorizationCode", model.GrantAuthorizationCode},
	{"clientCredentials", model.GrantClientCredentials},
	{"password", model.GrantPassword},
	{"implicit", model.GrantImplicit},
}

func (c *converter) oauth2(at string, r requirement, sc *object, v func(string, bool) string) model.Auth {
	flows := obj(sc.get("flows"))
	for _, g := range grants {
		flow := obj(flows.get(g.flow))
		if flow == nil {
			continue
		}
		o := &model.OAuth2{
			Grant:    g.grant,
			AuthURL:  c.oauthURL(at, str(flow.get("authorizationUrl"))),
			TokenURL: c.oauthURL(at, str(flow.get("tokenUrl"))),
			ClientID: v("ClientId", false),
			Scope:    strings.Join(r.scopes, " "),
		}
		if g.grant != model.GrantImplicit {
			o.ClientSecret = v("ClientSecret", true)
		}
		if g.grant == model.GrantPassword {
			o.Username = v("Username", false)
			o.Password = v("Password", true)
		}
		if g.grant != model.GrantAuthorizationCode {
			o.AuthURL = ""
		}
		if g.grant == model.GrantImplicit {
			o.TokenURL = ""
		}
		return model.Auth{Type: model.AuthOAuth2, OAuth2: o}
	}
	if flows.has("deviceAuthorization") {
		c.warn(at, "The OAuth 2.0 device authorization flow isn't supported, so no auth was set.")
	} else {
		c.warn(at, "The OAuth 2.0 scheme %q has no flow Pakpos supports, so no auth was set.", r.scheme)
	}
	return model.Auth{Type: model.AuthNone}
}

// oauthURL resolves a relative authorization or token URL against the
// first server, as OpenAPI specifies; without an absolute server it's kept
// with a warning.
func (c *converter) oauthURL(at, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || urlx.HasScheme(raw) {
		return raw
	}
	var server string
	for _, s := range list(c.root.get("servers")) {
		if u := strings.TrimSpace(str(obj(s).get("url"))); u != "" {
			server = u
			break
		}
	}
	if base, err := url.Parse(server); err == nil && base.IsAbs() && !strings.Contains(server, "{") {
		if rel, err := url.Parse(raw); err == nil {
			return base.ResolveReference(rel).String()
		}
	}
	c.warn(at, "The OAuth 2.0 URL %q is relative. Write the full address in the Auth tab.", raw)
	return raw
}
