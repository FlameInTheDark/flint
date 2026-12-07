package drivers

import (
	"bytes"
	"context"
	"encoding/base64"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "elasticsearch",
		Name:         "Elasticsearch / OpenSearch",
		Category:     database.CategorySearch,
		DefaultPort:  9200,
		Description:  "Elasticsearch and OpenSearch over REST (Query DSL console)",
		Capabilities: database.Capabilities{Schemas: true, Views: false, Routines: false, Indexes: false, Transactions: false, DDL: false, TableEdit: false},
		Form: elasticForm,
		Connect:      connectElastic,
	})
}

type elasticSession struct {
	def     *database.EngineDef
	profile database.Profile
	base    string // scheme://host:port
	client  *http.Client
	user    string
	pass    string
	apiKey  string
}

var _ database.Session = (*elasticSession)(nil)

func connectElastic(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	apiKey := ""
	if ref := p.Params["api_key"]; ref != "" {
		apiKey, _ = secret(ref)
	}
	transport := &http.Transport{}
	if p.Params["tls-insecure"] == "true" {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	httpClient := &http.Client{Timeout: 60 * time.Second, Transport: transport}
	scheme := "http"
	if p.SSLMode == "require" || p.SSLMode == "verify-full" {
		scheme = "https"
	}
	host := p.Host
	if strings.Contains(host, "://") {
		// Full base URL in the host field.
		parts := strings.SplitN(host, "://", 2)
		scheme = parts[0]
		host = strings.TrimSuffix(parts[1], "/")
		return &elasticSession{def: database.EngineByID("elasticsearch"), profile: p, base: scheme + "://" + host, client: httpClient, user: p.User, pass: password, apiKey: apiKey}, nil
	}
	if host == "" {
		host = "localhost"
	}
	base := fmt.Sprintf("%s://%s:%d", scheme, host, portOr(p.Port, 9200))
	return &elasticSession{def: database.EngineByID("elasticsearch"), profile: p, base: base, client: httpClient, user: p.User, pass: password, apiKey: apiKey}, nil
}

func (s *elasticSession) Engine() *database.EngineDef { return s.def }
func (s *elasticSession) Close() error                { return nil }

func (s *elasticSession) do(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.apiKey != "" {
		// Elastic expects base64(id:api_key); accept a raw "id:key"
		// value and encode it, pass an already-encoded key through.
		key := s.apiKey
		if strings.Contains(key, ":") {
			key = base64.StdEncoding.EncodeToString([]byte(key))
		}
		req.Header.Set("Authorization", "ApiKey "+key)
	} else if s.user != "" {
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return data, resp.StatusCode, err
}

func (s *elasticSession) Ping(ctx context.Context) error {
	_, status, err := s.do(ctx, "GET", "/", nil)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("cluster responded HTTP %d", status)
	}
	return nil
}

// parseElasticCall accepts:
//   - "<METHOD> /<path>\n<body-json>" (first line)
//   - "/<path>\n<body-json>"
//   - bare JSON object → POST /<profile.Database>/_search
func parseElasticCall(text, defaultIndex string) (method, path string, body []byte, err error) {
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "{") {
		idx := defaultIndex
		if idx == "" {
			idx = "*"
		}
		return "POST", "/" + idx + "/_search", []byte(t), nil
	}
	lines := strings.SplitN(t, "\n", 2)
	first := strings.TrimSpace(lines[0])
	rest := ""
	if len(lines) == 2 {
		rest = strings.TrimSpace(lines[1])
	}
	if strings.HasPrefix(first, "/") {
		method = "GET"
		if rest != "" {
			method = "POST"
		}
		path = first
	} else {
		fields := strings.Fields(first)
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "/") {
			method = strings.ToUpper(fields[0])
			path = fields[1]
		} else {
			return "", "", nil, fmt.Errorf("expected a JSON Query DSL body or a request line like POST /my-index/_search")
		}
	}
	if rest != "" {
		body = []byte(rest)
	}
	return method, path, body, nil
}

func (s *elasticSession) Query(ctx context.Context, text string, maxRows int) (*database.Result, error) {
	if maxRows <= 0 {
		maxRows = 1000
	}
	method, path, body, err := parseElasticCall(text, s.profile.Database)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	data, status, err := s.do(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", status, firstLine(string(data)))
	}
	res, err := elasticResult(data, maxRows)
	if err != nil {
		return nil, err
	}
	res.Elapsed = time.Since(start)
	return res, nil
}

func (s *elasticSession) Exec(ctx context.Context, text string) (*database.Result, error) {
	method, path, body, err := parseElasticCall(text, s.profile.Database)
	if err != nil {
		return nil, err
	}
	if s.profile.ReadOnly && method != "GET" && method != "POST" {
		return nil, fmt.Errorf("profile %q is read-only: %s is rejected", s.profile.DisplayName(), method)
	}
	start := time.Now()
	data, status, err := s.do(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", status, firstLine(string(data)))
	}
	res, err := elasticResult(data, 1000)
	if err != nil {
		return nil, err
	}
	res.Elapsed = time.Since(start)
	res.IsQuery = false
	return res, nil
}

// elasticResult shapes a search response into grid rows: hits flatten
// to columns over _source; anything else becomes a pretty JSON row.
func elasticResult(data []byte, maxRows int) (*database.Result, error) {
	res := &database.Result{Affected: -1, IsQuery: true, Statement: "select"}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		res.Columns = []database.Column{{Name: "body"}}
		res.Rows = [][]database.Value{{string(data)}}
		return res, nil
	}
	if hitsRaw, ok := root["hits"]; ok {
		var hits struct {
			Hits []struct {
				Index  string          `json:"_index"`
				ID     string          `json:"_id"`
				Score  json.RawMessage `json:"_score"`
				Source json.RawMessage `json:"_source"`
			} `json:"hits"`
		}
		if err := json.Unmarshal(hitsRaw, &hits); err == nil && len(hits.Hits) > 0 {
			res.Columns = []database.Column{{Name: "_index"}, {Name: "_id"}, {Name: "_score"}}
			colIndex := map[string]int{"_index": 0, "_id": 1, "_score": 2}
			for _, h := range hits.Hits {
				if len(res.Rows) >= maxRows {
					res.Truncated = true
					break
				}
				row := []database.Value{h.Index, h.ID, string(h.Score)}
				var src map[string]json.RawMessage
				_ = json.Unmarshal(h.Source, &src)
				keys := make([]string, 0, len(src))
				for k := range src {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					idx, ok := colIndex[k]
					if !ok {
						idx = len(res.Columns)
						colIndex[k] = idx
						res.Columns = append(res.Columns, database.Column{Name: k})
						for r := range res.Rows {
							res.Rows[r] = append(res.Rows[r], nil)
						}
						row = append(row, nil)
					}
					for len(row) <= idx {
						row = append(row, nil)
					}
					row[idx] = string(src[k])
				}
				for len(row) < len(res.Columns) {
					row = append(row, nil)
				}
				res.Rows = append(res.Rows, row)
			}
			return res, nil
		}
	}
	// Generic JSON: one pretty row.
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, data, "", "  "); err == nil {
		data = pretty.Bytes()
	}
	res.Columns = []database.Column{{Name: "body"}}
	res.Rows = [][]database.Value{{string(data)}}
	return res, nil
}

func (s *elasticSession) Schemas(ctx context.Context) ([]string, error) {
	data, status, err := s.do(ctx, "GET", "/_cat/indices?format=json&h=index", nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", status, firstLine(string(data)))
	}
	var entries []struct {
		Index string `json:"index"`
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Index)
	}
	sort.Strings(out)
	return out, nil
}

func (s *elasticSession) Schema(ctx context.Context, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	ti := database.TableInfo{Schema: schema, Name: schema, Kind: "index"}
	data, status, err := s.do(ctx, "GET", "/"+schema+"/_mapping", nil)
	if err == nil && status < 400 {
		var mapping map[string]struct {
			Mappings struct {
				Properties map[string]struct {
					Type string `json:"type"`
				} `json:"properties"`
			} `json:"mappings"`
		}
		if json.Unmarshal(data, &mapping) == nil {
			for idx, m := range mapping {
				properties := m.Mappings.Properties
				if properties == nil && idx != schema {
					continue
				}
				names := make([]string, 0, len(properties))
				for k := range properties {
					names = append(names, k)
				}
				sort.Strings(names)
				for _, n := range names {
					ti.Columns = append(ti.Columns, database.ColumnInfo{Name: n, Type: properties[n].Type, Nullable: true})
				}
			}
		}
	}
	info.Tables = append(info.Tables, ti)
	return info, nil
}

func (s *elasticSession) TableDDL(ctx context.Context, schema, table string) (string, error) {
	data, status, err := s.do(ctx, "GET", "/"+table, nil)
	if err != nil {
		return "", err
	}
	if status >= 400 {
		return "", fmt.Errorf("HTTP %d: %s", status, firstLine(string(data)))
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, data, "", "  "); err == nil {
		return pretty.String(), nil
	}
	return string(data), nil
}

var elasticForm = []database.FieldSpec{
	{Key: "url", Label: "Base URL", Kind: database.FieldText, Target: "host", Placeholder: "http://localhost:9200", Required: true, Help: "Include the scheme; https enables TLS"},
	{Key: "user", Label: "User", Kind: database.FieldText, Target: "user", Placeholder: "elastic"},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "index", Label: "Default index", Kind: database.FieldText, Target: "database", Placeholder: "my-index-*", Help: "Index pattern for bare Query DSL searches"},
	{Key: "apikey", Label: "API key", Kind: database.FieldPassword, Target: "param:api_key", Section: "advanced", Placeholder: "id:secret (stored in vault)", Help: "Elastic API key — overrides user/password when set"},
	{Key: "tlsinsecure", Label: "Skip TLS verification", Kind: database.FieldBool, Target: "param:tls-insecure", Section: "advanced"},
}

