package drivers

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "mongodb",
		Name:         "MongoDB",
		Category:     database.CategoryDocument,
		DefaultPort:  27017,
		Description:  "MongoDB documents (console: db.coll.find({...}))",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: false, Indexes: false, Transactions: false, DDL: false, TableEdit: false},
		Form: mongoForm,
		Connect:      connectMongo,
	})
}

type mongoSession struct {
	def     *database.EngineDef
	profile database.Profile
	client  *mongo.Client
}

var _ database.Session = (*mongoSession)(nil)

func connectMongo(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	opts := options.Client()
	if p.DSN != "" {
		opts.ApplyURI(p.DSN)
	} else {
		var hosts []string
		if hs := strings.TrimSpace(p.Params["hosts"]); hs != "" {
			for _, h := range strings.Split(hs, ",") {
				h = strings.TrimSpace(h)
				if h == "" {
					continue
				}
				if !strings.Contains(h, ":") {
					h += ":27017"
				}
				hosts = append(hosts, h)
			}
		}
		if len(hosts) == 0 {
			host := p.Host
			if host == "" {
				host = "localhost"
			}
			hosts = []string{fmt.Sprintf("%s:%d", host, portOr(p.Port, 27017))}
		}
		opts.SetHosts(hosts)
		if p.User != "" {
			auth := options.Credential{Username: p.User, Password: password}
			if src := p.Params["authSource"]; src != "" {
				auth.AuthSource = src
			}
			opts.SetAuth(auth)
		}
		if rs := p.Params["replicaSet"]; rs != "" {
			opts.SetReplicaSet(rs)
		}
		if p.Params["tls"] == "true" || p.SSLMode == "require" || p.SSLMode == "verify-full" {
			opts.SetTLSConfig(&tls.Config{InsecureSkipVerify: p.Params["tls-insecure"] == "true", MinVersion: tls.VersionTLS12})
		}
	}
	opts.SetConnectTimeout(10 * time.Second)
	opts.SetServerSelectionTimeout(10 * time.Second)
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, err
	}
	return &mongoSession{def: database.EngineByID("mongodb"), profile: p, client: client}, nil
}

func (s *mongoSession) Engine() *database.EngineDef { return s.def }
func (s *mongoSession) Close() error                { return s.client.Disconnect(context.Background()) }
func (s *mongoSession) Ping(ctx context.Context) error {
	return s.client.Ping(ctx, nil)
}

func (s *mongoSession) db() *mongo.Database {
	name := s.profile.Database
	if name == "" {
		name = "test"
	}
	return s.client.Database(name)
}

// parseMongoCall parses mongosh-style calls:
//
//	db.<collection>.find(<filter>[, <projection>])
//	db.<collection>.aggregate([<stage>, …])
//	db.<collection>.insertOne(<doc>) / updateOne / deleteOne / insertMany / drop()
func parseMongoCall(text string) (coll, method string, args []json.RawMessage, err error) {
	t := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), ";"))
	if !strings.HasPrefix(t, "db.") {
		return "", "", nil, fmt.Errorf("expected db.<collection>.<method>(...) syntax, e.g. db.users.find({\"active\": true})")
	}
	rest := t[3:]
	dot := strings.IndexByte(rest, '.')
	if dot < 0 {
		return "", "", nil, fmt.Errorf("expected db.<collection>.<method>(...)")
	}
	coll = rest[:dot]
	rest = rest[dot+1:]
	paren := strings.IndexByte(rest, '(')
	if paren < 0 {
		return "", "", nil, fmt.Errorf("expected db.%s.<method>(...)", coll)
	}
	method = rest[:paren]
	inner := strings.TrimSpace(rest[paren+1:])
	inner = strings.TrimSuffix(inner, ")")
	if strings.TrimSpace(inner) != "" {
		args = splitTopLevel(inner)
	}
	return coll, method, args, nil
}

// splitTopLevel splits on commas outside brackets/strings.
func splitTopLevel(s string) []json.RawMessage {
	var out []json.RawMessage
	depth := 0
	start := 0
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, json.RawMessage(strings.TrimSpace(s[start:i])))
				start = i + 1
			}
		}
	}
	out = append(out, json.RawMessage(strings.TrimSpace(s[start:])))
	return out
}

func mongoDoc(raw json.RawMessage) (bson.M, error) {
	var m bson.M
	if err := bson.UnmarshalExtJSON(raw, false, &m); err != nil {
		// Extended-JSON $oid/$date forms need canonical handling; fall
		// back to plain JSON into a generic map via encoding/json then
		// re-marshal through bson's JSON path.
		var generic map[string]any
		if jerr := json.Unmarshal(raw, &generic); jerr != nil {
			return nil, err
		}
		out := bson.M{}
		for k, v := range generic {
			out[k] = v
		}
		return out, nil
	}
	if m == nil {
		m = bson.M{}
	}
	return m, nil
}

func (s *mongoSession) Query(ctx context.Context, text string, maxRows int) (*database.Result, error) {
	if maxRows <= 0 {
		maxRows = 1000
	}
	coll, method, args, err := parseMongoCall(text)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	Muse := s.db().Collection(coll)
	switch method {
	case "find":
		filter := bson.M{}
		if len(args) > 0 {
			filter, err = mongoDoc(args[0])
			if err != nil {
				return nil, err
			}
		}
		opts := options.Find().SetLimit(int64(maxRows))
		if len(args) > 1 {
			// Projection object may carry paging hints $skip/$limit.
			var probe map[string]any
			if json.Unmarshal(args[1], &probe) == nil {
				if v, ok := probe["$limit"]; ok {
					if f, ok := v.(float64); ok {
						opts.SetLimit(int64(f))
					}
					delete(probe, "$limit")
				}
				if v, ok := probe["$skip"]; ok {
					if f, ok := v.(float64); ok {
						opts.SetSkip(int64(f))
					}
					delete(probe, "$skip")
				}
				if len(probe) > 0 {
					proj, perr := mongoDoc(args[1])
					if perr == nil {
						opts.SetProjection(proj)
					}
				}
			}
		}
		cur, err := Muse.Find(ctx, filter, opts)
		if err != nil {
			return nil, err
		}
		defer cur.Close(ctx)
		return s.scanDocs(ctx, cur, start)
	case "aggregate":
		if len(args) == 0 {
			return nil, fmt.Errorf("aggregate needs a pipeline array")
		}
		var pipeline []bson.M
		if err := bson.UnmarshalExtJSON(args[0], false, &pipeline); err != nil {
			return nil, err
		}
		cur, err := Muse.Aggregate(ctx, pipeline)
		if err != nil {
			return nil, err
		}
		defer cur.Close(ctx)
		return s.scanDocs(ctx, cur, start)
	default:
		return nil, fmt.Errorf("db.%s.%s is a write operation — run it as a statement (Exec), find/aggregate are read operations", coll, method)
	}
}

func (s *mongoSession) scanDocs(ctx context.Context, cur *mongo.Cursor, start time.Time) (*database.Result, error) {
	res := &database.Result{Affected: -1, Elapsed: time.Since(start), IsQuery: true, Statement: "select"}
	colIndex := map[string]int{}
	for cur.Next(ctx) {
		var doc bson.M
		if err := cur.Decode(&doc); err != nil {
			return nil, err
		}
		// Stable order: _id first, then sorted keys (docs vary).
		keys := make([]string, 0, len(doc))
		for k := range doc {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i] == "_id" {
				return true
			}
			if keys[j] == "_id" {
				return false
			}
			return keys[i] < keys[j]
		})
		row := make([]database.Value, len(res.Columns))
		for _, k := range keys {
			idx := colIndex[k]
			if _, ok := colIndex[k]; !ok {
				idx = len(res.Columns)
				colIndex[k] = idx
				res.Columns = append(res.Columns, database.Column{Name: k})
				// Grow prior rows.
				for r := range res.Rows {
					res.Rows[r] = append(res.Rows[r], nil)
				}
				row = append(row, nil)
			}
			for len(row) <= idx {
				row = append(row, nil)
			}
			row[idx] = mongoCellJSON(doc[k])
		}
		res.Rows = append(res.Rows, row)
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

// mongoCellJSON renders a BSON value as compact JSON text for cells.
func mongoCellJSON(v any) database.Value {
	if v == nil {
		return nil
	}
	b, err := bson.MarshalExtJSON(bson.M{"v": v}, false, false)
	if err != nil {
		return fmt.Sprint(v)
	}
	var wrap map[string]json.RawMessage
	if err := json.Unmarshal(b, &wrap); err != nil {
		return string(b)
	}
	return string(wrap["v"])
}

func (s *mongoSession) Exec(ctx context.Context, text string) (*database.Result, error) {
	coll, method, args, err := parseMongoCall(text)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	Muse := s.db().Collection(coll)
	res := &database.Result{Affected: -1, Elapsed: time.Since(start), Statement: "other"}
	switch method {
	case "insertOne":
		if len(args) == 0 {
			return nil, fmt.Errorf("insertOne needs a document")
		}
		doc, err := mongoDoc(args[0])
		if err != nil {
			return nil, err
		}
		r, err := Muse.InsertOne(ctx, doc)
		if err != nil {
			return nil, err
		}
		res.Affected = 1
		res.Tag = fmt.Sprintf("inserted _id=%v", r.InsertedID)
	case "insertMany":
		if len(args) == 0 {
			return nil, fmt.Errorf("insertMany needs an array")
		}
		var docs []bson.M
		if err := bson.UnmarshalExtJSON(args[0], false, &docs); err != nil {
			return nil, err
		}
		var anyDocs []any
		for _, d := range docs {
			anyDocs = append(anyDocs, d)
		}
		r, err := Muse.InsertMany(ctx, anyDocs)
		if err != nil {
			return nil, err
		}
		res.Affected = int64(len(r.InsertedIDs))
	case "updateOne", "updateMany":
		if len(args) < 2 {
			return nil, fmt.Errorf("update needs (filter, update)")
		}
		filter, err := mongoDoc(args[0])
		if err != nil {
			return nil, err
		}
		upd, err := mongoDoc(args[1])
		if err != nil {
			return nil, err
		}
		upsert := false
		if len(args) > 2 {
			var probe map[string]any
			if json.Unmarshal(args[2], &probe) == nil {
				if b, ok := probe["upsert"].(bool); ok {
					upsert = b
				}
			}
		}
		if method == "updateOne" {
			var callOpts []options.Lister[options.UpdateOneOptions]
			if upsert {
				callOpts = append(callOpts, options.UpdateOne().SetUpsert(true))
			}
			r, err := Muse.UpdateOne(ctx, filter, upd, callOpts...)
			if err != nil {
				return nil, err
			}
			res.Affected = r.ModifiedCount
			res.Tag = fmt.Sprintf("matched %d", r.MatchedCount)
		} else {
			var callOpts []options.Lister[options.UpdateManyOptions]
			if upsert {
				callOpts = append(callOpts, options.UpdateMany().SetUpsert(true))
			}
			r, err := Muse.UpdateMany(ctx, filter, upd, callOpts...)
			if err != nil {
				return nil, err
			}
			res.Affected = r.ModifiedCount
			res.Tag = fmt.Sprintf("matched %d", r.MatchedCount)
		}
	case "deleteOne", "deleteMany":
		if len(args) == 0 {
			return nil, fmt.Errorf("delete needs a filter")
		}
		filter, err := mongoDoc(args[0])
		if err != nil {
			return nil, err
		}
		if method == "deleteOne" {
			r, err := Muse.DeleteOne(ctx, filter)
			if err != nil {
				return nil, err
			}
			res.Affected = r.DeletedCount
		} else {
			r, err := Muse.DeleteMany(ctx, filter)
			if err != nil {
				return nil, err
			}
			res.Affected = r.DeletedCount
		}
	case "drop":
		if err := Muse.Drop(ctx); err != nil {
			return nil, err
		}
		res.Tag = "collection dropped"
	case "find", "aggregate":
		return s.Query(ctx, text, 1000)
	default:
		return nil, fmt.Errorf("unsupported method db.%s.%s", coll, method)
	}
	return res, nil
}

func (s *mongoSession) Schemas(ctx context.Context) ([]string, error) {
	names, err := s.client.ListDatabaseNames(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	// Hide driver bookkeeping databases from the explorer.
	var out []string
	for _, n := range names {
		switch n {
		case "admin", "local", "config":
			continue
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		out = names
	}
	return out, nil
}

func (s *mongoSession) Schema(ctx context.Context, schema string) (*database.SchemaInfo, error) {
	db := s.client.Database(schema)
	info := &database.SchemaInfo{Name: schema}
	names, err := db.ListCollectionNames(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	for _, name := range names {
		ti := database.TableInfo{Schema: schema, Name: name, Kind: "table"}
		// Column union from a small sample (schemaless: best effort).
		cur, err := db.Collection(name).Find(ctx, bson.M{}, options.Find().SetLimit(20))
		if err == nil {
			seen := map[string]bool{}
			for cur.Next(ctx) {
				var doc bson.M
				if err := cur.Decode(&doc); err != nil {
					break
				}
				for k := range doc {
					if !seen[k] {
						seen[k] = true
						ti.Columns = append(ti.Columns, database.ColumnInfo{Name: k, Type: "mixed", Nullable: true})
					}
				}
			}
			cur.Close(ctx)
		}
		info.Tables = append(info.Tables, ti)
	}
	return info, nil
}

func (s *mongoSession) TableDDL(ctx context.Context, schema, table string) (string, error) {
	// Mongo has no DDL; show collection options/validator info.
	var out struct {
		Cursor struct {
			FirstBatch []struct {
				Name    string `bson:"name"`
				Type    string `bson:"type"`
				Options any    `bson:"options"`
			} `bson:"firstBatch"`
		} `bson:"cursor"`
	}
	err := s.client.Database(schema).RunCommand(ctx, bson.D{
		{Key: "listCollections", Value: 1},
		{Key: "filter", Value: bson.M{"name": table}},
	}).Decode(&out)
	if err == nil && len(out.Cursor.FirstBatch) > 0 {
		b, _ := json.MarshalIndent(out.Cursor.FirstBatch[0], "", "  ")
		return string(b), nil
	}
	return fmt.Sprintf("// collection %s.%s\ndb.getCollection(%q)", schema, table, table), nil
}

var mongoForm = []database.FieldSpec{
	{Key: "host", Label: "Host", Kind: database.FieldText, Target: "host", Placeholder: "mongo1", Required: true, Help: "Single host (see Extra hosts for replica sets)"},
	{Key: "port", Label: "Port", Kind: database.FieldNumber, Target: "port", Default: "27017"},
	{Key: "database", Label: "Database", Kind: database.FieldText, Target: "database", Placeholder: "app", Help: "Default database for console tabs"},
	{Key: "user", Label: "User", Kind: database.FieldText, Target: "user", Placeholder: ""},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "hosts", Label: "Extra hosts", Kind: database.FieldText, Target: "param:hosts", Section: "advanced", Placeholder: "mongo2:27017, mongo3:27017", Help: "Comma-separated host:port — overrides Host/Port"},
	{Key: "authdb", Label: "Authentication database", Kind: database.FieldText, Target: "param:authSource", Section: "advanced", Placeholder: "admin"},
	{Key: "replicaset", Label: "Replica set", Kind: database.FieldText, Target: "param:replicaSet", Section: "advanced"},
	{Key: "tls", Label: "TLS", Kind: database.FieldSelect, Target: "param:tls", Section: "advanced", Options: []database.FieldOption{
		{Value: "", Label: "off"},
		{Value: "true", Label: "true"},
	}},
	{Key: "tlsinsecure", Label: "Skip TLS verification", Kind: database.FieldBool, Target: "param:tls-insecure", Section: "advanced"},
	{Key: "dsn", Label: "Connection string (URI)", Kind: database.FieldText, Target: "dsn", Section: "advanced", Placeholder: "mongodb://user:pass@hosts/db?replicaSet=rs0", Help: "Overrides fields above (kept out of project files)"},
}

