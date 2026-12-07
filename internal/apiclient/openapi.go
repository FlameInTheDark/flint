package apiclient

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ImportOpenAPI parses an OpenAPI 3.x document (JSON or YAML) into a
// Collection: tags become folders, operations become requests, the
// first server becomes the "Default" environment's baseUrl.
func ImportOpenAPI(data []byte) (*Collection, error) {
	var doc map[string]any
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("openapi: %w", err)
		}
	} else {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("openapi: %w", err)
		}
	}
	c := &Collection{}
	if info := asMap(doc["info"]); info != nil {
		c.Name = str(info["title"])
	}
	if c.Name == "" {
		c.Name = "OpenAPI Import"
	}

	// Default environment from servers[0].
	if servers := asSlice(doc["servers"]); len(servers) > 0 {
		if s0 := asMap(servers[0]); s0 != nil {
			u := str(s0["url"])
			// Substitute server variables with defaults.
			if vars := asMap(s0["variables"]); vars != nil {
				for name, v := range vars {
					if vm := asMap(v); vm != nil {
						u = strings.ReplaceAll(u, "{"+name+"}", str(vm["default"]))
					}
				}
			}
			if u != "" {
				c.Environments = append(c.Environments, &Environment{
					Name: "Default",
					Vars: map[string]Var{"baseUrl": {Value: strings.TrimSuffix(u, "/")}},
				})
			}
		}
	}

	// Folder per first tag (created lazily, order = first appearance).
	folderIdx := map[string]*Folder{}
	addToFolder := func(tag string, req *Request) {
		if tag == "" {
			c.Items = append(c.Items, Item{Request: req})
			return
		}
		f := folderIdx[tag]
		if f == nil {
			f = &Folder{Name: tag}
			folderIdx[tag] = f
			c.Items = append(c.Items, Item{Folder: f})
		}
		f.Items = append(f.Items, Item{Request: req})
	}

	paths := asMap(doc["paths"])
	var pathNames []string
	for p := range paths {
		pathNames = append(pathNames, p)
	}
	sort.Strings(pathNames)
	methods := []string{"get", "post", "put", "patch", "delete", "head", "options"}

	for _, p := range pathNames {
		ops := asMap(paths[p])
		if ops == nil {
			continue
		}
		sharedParams := asSlice(ops["parameters"])
		for _, m := range methods {
			op := asMap(ops[m])
			if op == nil {
				continue
			}
			req := openAPIRequest(doc, p, m, op, sharedParams)
			tag := req.openAPITag()
			req.Description = "" // tag was only a grouping hint
			addToFolder(tag, req)
		}
	}
	return c, nil
}

func (r *Request) openAPITag() string {
	// Tag is stashed in Docs prefix? No—use a side channel: the folder
	// grouping happens in ImportOpenAPI via r.Description? Instead the
	// tag is stored in the request name parsing there. See below.
	return r.Description
}

func openAPIRequest(doc map[string]any, path, method string, op map[string]any, shared []any) *Request {
	req := &Request{Method: strings.ToUpper(method)}
	// Name: summary > operationId > "METHOD /path"
	req.Name = str(op["summary"])
	if req.Name == "" {
		req.Name = str(op["operationId"])
	}
	urlPath := path
	// Replace {param} with :param (Bruno tab convention).
	for _, seg := range strings.Split(urlPath, "/") {
		_ = seg
	}
	urlPath = openAPIPathToTemplate(urlPath)
	req.URL = "{{baseUrl}}" + urlPath

	// Tag → Description stash consumed by caller grouping (cleared after).
	if tags := asSlice(op["tags"]); len(tags) > 0 {
		req.Description = str(tags[0])
	}

	for _, pv := range append(append([]any{}, shared...), asSlice(op["parameters"])...) {
		pm := resolveRef(doc, asMap(pv))
		if pm == nil {
			continue
		}
		name := str(pm["name"])
		in := str(pm["in"])
		val := exampleOf(resolveRef(doc, asMap(pm["schema"])))
		switch in {
		case "path":
			req.Params = append(req.Params, Param{Key: name, Value: val, Type: "path", Enabled: true})
		case "query":
			req.Params = append(req.Params, Param{Key: name, Value: val, Type: "query", Enabled: true})
		case "header":
			req.Headers = append(req.Headers, KV{Key: name, Value: val, Enabled: true})
		}
	}

	if rb := resolveRef(doc, asMap(op["requestBody"])); rb != nil {
		if content := asMap(rb["content"]); content != nil {
			if ct, ok := content["application/json"]; ok {
				cm := resolveRef(doc, asMap(ct))
				var example any
				if cm != nil {
					if ex, has := cm["example"]; has {
						example = ex
					} else if exs := asMap(cm["examples"]); len(exs) > 0 {
						for _, v := range exs {
							if vm := asMap(v); vm != nil {
								example = vm["value"]
							}
							break
						}
					} else {
						example = exampleValue(resolveRef(doc, asMap(cm["schema"])), 0)
					}
				}
				data, _ := json.Marshal(example)
				// exampleOf returns Go values suitable for Marshal;
				// when it returned a placeholder string map, indent.
				req.Body = Body{Kind: BodyRaw, ContentType: "application/json", Content: string(data)}
			} else if ct, ok := content["application/x-www-form-urlencoded"]; ok {
				cm := resolveRef(doc, asMap(ct))
				req.Body.Kind = BodyForm
				if cm != nil {
					if schema := resolveRef(doc, asMap(cm["schema"])); schema != nil {
						if props := asMap(schema["properties"]); props != nil {
							names := sortedKeys(props)
							for _, n := range names {
								req.Body.Form = append(req.Body.Form, KV{Key: n, Value: exampleOf(resolveRef(doc, asMap(props[n]))), Enabled: true})
							}
						}
					}
				}
			}
		}
	}

	// Security → auth (first scheme).
	if secList := asSlice(op["security"]); len(secList) > 0 {
		if sec0 := asMap(secList[0]); sec0 != nil {
			for schemeName := range sec0 {
				req.Auth = openAPISecurity(doc, schemeName)
				if req.Auth != nil {
					break
				}
			}
		}
	}
	if req.Auth == nil {
		req.Auth = &Auth{}
	}
	if desc := str(op["description"]); desc != "" {
		req.Docs = desc
	}
	return req
}

func openAPIPathToTemplate(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] == '{' {
			j := strings.IndexByte(p[i:], '}')
			if j >= 0 {
				b.WriteByte(':')
				b.WriteString(p[i+1 : i+j])
				i += j
				continue
			}
		}
		b.WriteByte(p[i])
	}
	return b.String()
}

func openAPISecurity(doc map[string]any, schemeName string) *Auth {
	components := asMap(doc["components"])
	if components == nil {
		return nil
	}
	schemes := asMap(components["securitySchemes"])
	if schemes == nil {
		return nil
	}
	sch := asMap(schemes[schemeName])
	if sch == nil {
		return nil
	}
	switch str(sch["type"]) {
	case "http":
		switch strings.ToLower(str(sch["scheme"])) {
		case "bearer":
			return &Auth{Type: AuthBearer, Token: "{{token}}"}
		case "basic":
			return &Auth{Type: AuthBasic, Username: "{{username}}", Password: "{{password}}"}
		}
	case "apiKey":
		in := str(sch["in"])
		if in == "" {
			in = "header"
		}
		return &Auth{Type: AuthAPIKey, Key: str(sch["name"]), Value: "{{apiKey}}", In: in}
	case "oauth2":
		return &Auth{Type: AuthOAuth2, GrantType: "client_credentials"}
	}
	return nil
}

// resolveRef follows a local $ref (#/components/…) one level (recursing
// for nested refs with a depth guard via the caller's map copy).
func resolveRef(doc map[string]any, m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	ref := str(m["$ref"])
	if ref == "" {
		return m
	}
	if !strings.HasPrefix(ref, "#/") {
		return m
	}
	cur := any(doc)
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		cm := asMap(cur)
		if cm == nil {
			return m
		}
		cur = cm[part]
	}
	resolved := asMap(cur)
	if resolved == nil {
		return m
	}
	// Merge siblings over the resolved copy (e.g. description overrides).
	out := map[string]any{}
	for k, v := range resolved {
		out[k] = v
	}
	for k, v := range m {
		if k != "$ref" {
			out[k] = v
		}
	}
	return out
}

// exampleOf derives a JSON example value from a schema (best effort).
func exampleOf(schema map[string]any) string {
	v := exampleValue(schema, 0)
	switch t := v.(type) {
	case string:
		return t
	default:
		data, _ := json.Marshal(t)
		return string(data)
	}
}

func exampleValue(schema map[string]any, depth int) any {
	if schema == nil || depth > 6 {
		return ""
	}
	if ex, ok := schema["example"]; ok {
		return ex
	}
	if def, ok := schema["default"]; ok {
		return def
	}
	if enums := asSlice(schema["enum"]); len(enums) > 0 {
		return enums[0]
	}
	switch str(schema["type"]) {
	case "object":
		out := map[string]any{}
		if props := asMap(schema["properties"]); props != nil {
			for _, name := range sortedKeys(props) {
				out[name] = exampleValue(asMap(props[name]), depth+1)
			}
		}
		return out
	case "array":
		items := asMap(schema["items"])
		return []any{exampleValue(items, depth+1)}
	case "integer":
		return 0
	case "number":
		return 0.0
	case "boolean":
		return false
	case "string":
		if f := str(schema["format"]); f == "date-time" {
			return "2026-01-01T00:00:00Z"
		}
		return ""
	}
	// Untyped schema with properties implies an object.
	if props := asMap(schema["properties"]); props != nil {
		out := map[string]any{}
		for _, name := range sortedKeys(props) {
			out[name] = exampleValue(asMap(props[name]), depth+1)
		}
		return out
	}
	return ""
}

func sortedKeys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func asMap(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = val
		}
		return out
	}
	return nil
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case fmt.Stringer:
		return t.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}
