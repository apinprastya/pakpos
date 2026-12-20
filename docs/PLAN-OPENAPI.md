# Pakpos — OpenAPI Import Plan

Reference: [ARCHITECTURE.md](./ARCHITECTURE.md), [ROADMAP.md](./ROADMAP.md), [PLAN-POSTMAN.md](./PLAN-POSTMAN.md)

API teams publish their APIs as OpenAPI (formerly Swagger) definitions. Importing one turns
it into a collection: one request per operation, ready to send, with examples to compare
responses against. Like the Postman import, it is a one-way copy into plain workspace
files.

## Scope

**In:**
- Swagger 2.0 and OpenAPI 3.0, 3.1 and 3.2, in JSON or YAML, one file per import (64 MB at most). The format comes from the content, never from the file extension.
- Operations (the eight HTTP methods, 3.2's `query` and `additionalOperations`), parameters (path, query, header, cookie, 3.2 `querystring`), request bodies, responses (as saved examples), servers and server variables, security schemes, tags (3.2 nested tags with `parent` too).
- References inside the file (`$ref` JSON Pointers, YAML anchors and merge keys).
- A preview before anything is written, with a list of what didn't import as described.
- Optional: one environment per server.

**Out:**
- Swagger 1.x (refused with a sentence that says to convert it to 2.0 or 3.x)
- Loading a definition from a URL or a registry; references to other files or URLs (reported, never fetched)
- Keeping a collection in sync with a changed definition (a re-import adds a new collection)
- Callbacks, webhooks and links (reported); mock servers; validating responses against the definition (ROADMAP Tier 4)

## Decisions

| Topic | Decision |
|---|---|
| Where | `internal/core/openapi` (pure: bytes in, `postman.File` + warnings out). It produces the importer's existing input type, so `importer.Write`/`Summarize`, rollback and secret handling are shared with the Postman import. `postman.File` gained `Source`, `Version`, `Servers` and `Environments` for that. |
| Dependencies | None new: our own reader over `yaml.v3` (already used) and `encoding/json`. kin-openapi covers 3.1 only partly; libopenapi is heavy; both would need locking down so they don't fetch external refs. |
| Reading | JSON (when the text starts with `{`/`[`) through `encoding/json` tokens, YAML through `yaml.Node`; both into ordered values (`*object` keeps key order, so paths, tags, properties and examples keep the file's order). YAML numbers become JSON numbers as written; anchors are converted once and shared, merge keys (`<<`) apply. Nesting is capped at 512 levels; JSON output of a value at 2 MB (alias bombs). |
| Detection | `openapi.Detect`: a top-level `openapi`, `swagger` or `swaggerVersion` key (JSON probe, or a line-start regex for YAML). `ImportService` reads OpenAPI when it matches, otherwise a JSON file as a Postman export, otherwise refuses with `MsgNotImportable`. |
| Swagger 2.0 | Rewritten into the 3.x shape first (`fromSwagger2`): `host`/`basePath`/`schemes` → servers (no host → a relative server), `consumes`/`produces` → one media type each, `in: body` → requestBody, `formData` → urlencoded or multipart (multipart when a parameter is a file or the operation consumes it), `collectionFormat` → style/explode, `securityDefinitions` → securitySchemes (`application` → clientCredentials, `accessCode` → authorizationCode), `x-example`/`x-examples` kept, `#/definitions`, `#/parameters`, `#/responses` refs repointed. One mapper converts both. |
| References | Local JSON Pointers only (`~0`/`~1` and %-escapes). Chains are followed up to 32 hops; a cycle, a pointer to nothing, an anchor name (`#foo`) and a ref to another file are skipped and each listed once in a warning. A 3.1 schema's `example` next to its `$ref` wins. |
| Collection | Name = `info.title (vVersion)`. Folders = each operation's first tag, in the order of the top-level `tags` (3.2 `summary` is the folder name; `parent` nests, cycles flatten), then untagged operations at the root. Several tags → one summary warning. |
| Servers | The first server is the collection variable `baseUrl` (`{var}` → `{{var}}`, server variables → collection variables with their defaults; an `enum` is listed in a warning). With several servers, "Create an environment per server" makes `<collection> · <description or URL>` environments with their `baseUrl` and variables; otherwise a warning lists the others. A relative or missing server gets a warning to set `baseUrl`. A path's or operation's own `servers` replaces `{{baseUrl}}` in its URL. |
| Requests | Name = `summary`, else `operationId`, else `METHOD /path` (120 characters at most). URL `{{baseUrl}}/users/:id`; a parameter that is only part of a segment (`{name}.png`) becomes `{{name}}` (warning); names Pakpos path params can't hold are adjusted (`product.id` → `product_id`). Path-level and operation parameters merge (header names case-insensitively). Values come from `example`, `examples`, or the schema's `example`/`examples`/`default`/`const`/first `enum`, never type placeholders; optional parameters are added disabled. Query styles: form (explode → repeated rows), space/pipe/tab delimited, deepObject (`key[prop]` rows), object form (props as rows, or `k,v` lists); a `content` parameter is compact JSON. `Accept`, `Content-Type` and `Authorization` header parameters are ignored (as OpenAPI says); cookies become one `Cookie` header. |
| Bodies | One media type, preferring JSON (`*/*` and `+json` count), urlencoded, multipart, XML, text, binary. The value is the media type's example, its first `examples` value, or a sample of the schema. Samples: explicit values first; `allOf` merged; first non-null branch of `oneOf`/`anyOf`; 3.1 type lists; readOnly properties left out of requests, writeOnly out of responses; formats get fixed values (`date-time` → `2024-01-01T00:00:00Z`, `uuid`, `email`...); recursion stops (null), 12 levels and 5000 nodes at most. A JSON string that already holds an object/array stays as written. XML is built from the sample (root from `xml.name` or the schema's name). Multipart binary parts are file parts without a file; binary bodies get a warning to choose the file. A media type other than the body's default Content-Type adds a `Content-Type` header. |
| Examples | From `responses`: one per named example, otherwise one per status code with an example or schema (binary responses without an example are skipped). Status `2XX` → 200, `default` → 200 if it is the only response, else 500. Headers from the response's header examples, plus `Content-Type`. Bodies over 1 MB are dropped with a warning. |
| Auth | From the first non-empty alternative of `security` (top level → collection; an operation's own → request auth, `[]` or `[{}]` → none, the same requirement → inherit). apiKey header/query (cookie → a `Cookie` header, warning), http basic/bearer/digest, OAuth 2.0 (authorizationCode with PKCE, then clientCredentials, password, implicit; requirement scopes; relative URLs resolved against the first server, else a warning). Credentials are `{{<scheme><Suffix>}}` collection variables with empty values, secret for passwords, tokens, keys and client secrets. Several schemes in one alternative → the first, with a warning. openIdConnect, mutualTLS, deviceAuthorization, other http schemes and unknown types → none with a warning. |
| Secrets | Imported values are never secrets except server variables named like credentials when "Keep credentials in the secret store" is on (the Postman option; the dialog hides it for OpenAPI files, where it rarely matters). Credential variables are created empty. |
| Failure | Environments are written after the collection; if any write fails the collection and the environments already made are deleted (`importer.rollback`). |
| UI | The Postman dialog became `ImportDialog` ("Import"), store `stores/importDialog.ts`, service `ImportService.PickFile/Preview/Import`. The preview shows "From OpenAPI 3.1.0", the environments it will create, and "Create an environment per server" when there are several servers. Entry points: the Collections header and empty state ("Import from Postman or OpenAPI"), palette `import-postman` and `import-openapi`. |
| Plan changes | No warning for `x-` extensions (almost every definition has them; nothing breaks without them) or links (documentation only). Digest maps to Digest auth instead of none. |

## Progress

- [x] `core/openapi`: reader, refs, Swagger 2.0 rewrite, conversion, samples, auth; golden files (`testdata/*.golden.json`, `go test ./internal/core/openapi -update`), unit tests, `FuzzParse`
- [x] `importer`: summary fields, environments with rollback
- [x] `ImportService` (format detection) and e2e (`TestEndToEndImportOpenAPI`: 3.1 YAML, per-server environment, inherited bearer token from a secret variable, path/query params, JSON body)
- [x] Frontend: `ImportDialog`, `importModel` fields, store option, entry points, palette action
- [ ] Smoke test with real definitions (see [SMOKE-TEST.md](./SMOKE-TEST.md) "OpenAPI import")
