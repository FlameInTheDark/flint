package drivers

import (
	"context"
	"crypto/tls"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"

	"github.com/redis/go-redis/v9"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "redis",
		Name:         "Redis",
		Category:     database.CategoryKeyValue,
		DefaultPort:  6379,
		Description:  "Redis (and compatible: Valkey, Dragonfly) — keyspace browser + command console",
		Capabilities: database.Capabilities{Schemas: true, Views: false, Routines: false, Indexes: false, Transactions: false, DDL: false, TableEdit: false},
		Form: redisForm,
		Connect:      connectRedis,
	})
}

type redisSession struct {
	def     *database.EngineDef
	profile database.Profile
	client  *redis.Client
	opts    *redis.Options // template for per-DB clients (Schema sampling)
	dbIndex int
}

var _ database.Session = (*redisSession)(nil)

func connectRedis(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	dbIndex := 0
	if p.Database != "" {
		if n, perr := strconv.Atoi(p.Database); perr == nil {
			dbIndex = n
		}
	}
	if v := p.Params["db"]; v != "" {
		if n, perr := strconv.Atoi(v); perr == nil {
			dbIndex = n
		}
	}
	opts := &redis.Options{
		Addr:        fmt.Sprintf("%s:%d", p.Host, portOr(p.Port, 6379)),
		Password:    password,
		DB:          dbIndex,
		DialTimeout: 10 * time.Second,
	}
	if u := p.Params["username"]; u != "" {
		opts.Username = u
	}
	if p.Params["tls"] == "true" || p.SSLMode == "require" || p.SSLMode == "verify-full" {
		opts.TLSConfig = &tls.Config{InsecureSkipVerify: p.Params["tls-insecure"] == "true", MinVersion: tls.VersionTLS12}
	}
	if p.Params["protocol"] == "3" {
		opts.Protocol = 3
	}
	client := redis.NewClient(opts)
	return &redisSession{def: database.EngineByID("redis"), profile: p, client: client, opts: opts, dbIndex: dbIndex}, nil
}

func (s *redisSession) Engine() *database.EngineDef { return s.def }
func (s *redisSession) Close() error                { return s.client.Close() }
func (s *redisSession) Ping(ctx context.Context) error {
	return s.client.Ping(ctx).Err()
}

// splitRedisCommand splits a RESP command line honoring single/double
// quotes and backslash escapes inside double quotes.
func splitRedisCommand(text string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inTok := false
	i := 0
	for i < len(text) {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
			i++
		case c == '"' || c == '\'':
			q := c
			inTok = true
			i++
			closed := false
			for i < len(text) {
				if text[i] == '\\' && q == '"' && i+1 < len(text) {
					switch text[i+1] {
					case 'n':
						cur.WriteByte('\n')
					case 't':
						cur.WriteByte('\t')
					case 'r':
						cur.WriteByte('\r')
					default:
						cur.WriteByte(text[i+1])
					}
					i += 2
					continue
				}
				if text[i] == q {
					closed = true
					i++
					break
				}
				cur.WriteByte(text[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated quote in command")
			}
		default:
			inTok = true
			cur.WriteByte(c)
			i++
		}
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out, nil
}

func (s *redisSession) run(ctx context.Context, text string, maxRows int) (*database.Result, error) {
	if maxRows <= 0 {
		maxRows = 1000
	}
	args, err := splitRedisCommand(text)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	if s.profile.ReadOnly && !redisReadOnly(args[0]) {
		return nil, fmt.Errorf("profile %q is read-only: %s is rejected", s.profile.DisplayName(), strings.ToUpper(args[0]))
	}
	// SELECT switches the session's DB (go-redis client is pool-wide;
	// honor it by re-selecting rather than mutating shared state).
	if strings.EqualFold(args[0], "SELECT") && len(args) == 2 {
		if n, perr := strconv.Atoi(args[1]); perr == nil {
			s.dbIndex = n
		}
	}
	start := time.Now()
	anyArgs := make([]any, len(args))
	for i, a := range args {
		anyArgs[i] = a
	}
	cmd := s.client.Do(ctx, anyArgs...)
	v, err := cmd.Result()
	if err != nil {
		// Redis errors (WRONGTYPE etc.) surface as Go errors here.
		if err == redis.Nil {
			return &database.Result{Columns: []database.Column{{Name: "(nil)"}}, Elapsed: time.Since(start), IsQuery: true}, nil
		}
		return nil, err
	}
	res := &database.Result{Elapsed: time.Since(start), IsQuery: true, Affected: -1}
	switch val := v.(type) {
	case []any:
		res.Columns = []database.Column{{Name: "value"}}
		// Flatten nested replies (stream entries, XREAD groups) into
		// scalar rows instead of Go-syntax strings.
		var walk func(v any) bool
		walk = func(v any) bool {
			if arr, ok := v.([]any); ok {
				for _, item := range arr {
					if !walk(item) {
						return false
					}
				}
				return true
			}
			if len(res.Rows) >= maxRows {
				res.Truncated = true
				return false
			}
			res.Rows = append(res.Rows, []database.Value{redisValue(v)})
			return true
		}
		_ = walk(val)
	default:
		res.Columns = []database.Column{{Name: "result"}}
		res.Rows = [][]database.Value{{redisValue(val)}}
	}
	return res, nil
}

func redisValue(v any) database.Value {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		return t
	case bool:
		return t
	case []byte:
		return string(t)
	case nil:
		return nil
	default:
		return fmt.Sprint(t)
	}
}

func redisReadOnly(cmd string) bool {
	switch strings.ToUpper(cmd) {
	case "GET", "MGET", "HGET", "HGETALL", "HKEYS", "HVALS", "HLEN", "HEXISTS", "LRANGE", "LINDEX", "LLEN", "SMEMBERS", "SISMEMBER", "SCARD", "ZRANGE", "ZREVRANGE", "ZSCORE", "ZCARD", "TYPE", "TTL", "PTTL", "EXISTS", "KEYS", "SCAN", "HSCAN", "SSCAN", "ZSCAN", "STRLEN", "GETRANGE", "PING", "INFO", "DBSIZE", "MEMORY", "OBJECT", "XRANGE", "XREVRANGE", "XLEN", "XREAD", "DUMP", "SELECT", "ECHO", "TIME", "COMMAND":
		return true
	}
	return false
}

func (s *redisSession) Query(ctx context.Context, text string, maxRows int) (*database.Result, error) {
	return s.run(ctx, text, maxRows)
}

func (s *redisSession) Exec(ctx context.Context, text string) (*database.Result, error) {
	res, err := s.run(ctx, text, 1000)
	if err != nil {
		return nil, err
	}
	res.IsQuery = false
	return res, nil
}

func (s *redisSession) Schemas(ctx context.Context) ([]string, error) {
	// Cluster deployments report a single logical keyspace.
	res, err := s.run(ctx, "INFO server", 10000)
	if err == nil {
		for _, r := range res.Rows {
			if len(r) > 0 {
				text := database.FormatValue(r[0])
				if strings.Contains(text, "redis_mode:cluster") {
					return []string{"0"}, nil
				}
			}
		}
	}
	// Only databases that hold keys are listed (DataGrip-style); a
	// completely empty server still exposes "0" so the profile works.
	var out []string
	for i := 0; i < 16; i++ {
		optsCopy := *s.opts
		optsCopy.DB = i
		c := redis.NewClient(&optsCopy)
		n, err := c.DBSize(ctx).Result()
		_ = c.Close()
		if err == nil && n > 0 {
			out = append(out, strconv.Itoa(i))
		}
	}
	if len(out) == 0 {
		return []string{"0"}, nil
	}
	return out, nil
}

func (s *redisSession) Schema(ctx context.Context, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	dbIndex := s.dbIndex
	if n, err := strconv.Atoi(schema); err == nil {
		dbIndex = n
	}
	optsCopy := *s.opts
	optsCopy.DB = dbIndex
	client := redis.NewClient(&optsCopy)
	defer client.Close()

	// Sample the keyspace so expanding a DB in the tree lists real keys
	// (capped; deep keyspaces refresh via the console's SCAN).
	var cursor uint64
	count := 0
	for count < 200 {
		keys, next, err := client.Scan(ctx, cursor, "*", 100).Result()
		if err != nil {
			return nil, err
		}
		if len(keys) > 200-count {
			keys = keys[:200-count]
		}
		count += len(keys)
		// Types and TTLs pipelined per scan batch (the explorer tree
		// shows both without a round trip per key).
		pipe := client.Pipeline()
		typeCmds := make([]*redis.StatusCmd, len(keys))
		ttlCmds := make([]*redis.DurationCmd, len(keys))
		for i, k := range keys {
			typeCmds[i] = pipe.Type(ctx, k)
			ttlCmds[i] = pipe.TTL(ctx, k)
		}
		_, _ = pipe.Exec(ctx)
		for i, k := range keys {
			typ, _ := typeCmds[i].Result()
			ti := database.TableInfo{Schema: schema, Name: k, Kind: typ}
			if d, err := ttlCmds[i].Result(); err == nil {
				ti.TTL = redisTTLSeconds(d)
			}
			info.Tables = append(info.Tables, ti)
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	sortTables(info.Tables)
	return info, nil
}


// redisTTLSeconds converts a go-redis TTL duration to plain seconds.
// go-redis stores the -1 (no expiry) and -2 (missing) replies as raw
// nanosecond sentinels (time.Duration(-1)), so d.Seconds() would
// collapse "no expiry" to 0 — the "expires in <1s" display bug.
func redisTTLSeconds(d time.Duration) int64 {
	switch d {
	case -1:
		return -1
	case -2:
		return -2
	default:
		return int64(d.Seconds())
	}
}

func (s *redisSession) KeyDetail(ctx context.Context, schema, key string) (*database.KeyDetail, error) {
	dbIndex := s.dbIndex
	if n, err := strconv.Atoi(schema); err == nil {
		dbIndex = n
	}
	optsCopy := *s.opts
	optsCopy.DB = dbIndex
	client := redis.NewClient(&optsCopy)
	defer client.Close()

	typ, err := client.Type(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	d := &database.KeyDetail{Type: typ, TTL: -1, Size: -1, Count: -1}
	if typ == "none" {
		d.TTL = -2
		return d, nil
	}
	if ttl, err := client.TTL(ctx, key).Result(); err == nil {
		d.TTL = redisTTLSeconds(ttl)
	}
	if mem, err := client.MemoryUsage(ctx, key).Result(); err == nil {
		d.Size = mem
	}
	switch typ {
	case "string":
		v, err := client.Get(ctx, key).Result()
		if err == nil {
			d.Str = v
		} else if err != redis.Nil {
			return nil, err
		}
		if n, err := client.StrLen(ctx, key).Result(); err == nil {
			d.Count = n
		}
	case "hash":
		if n, err := client.HLen(ctx, key).Result(); err == nil {
			d.Count = n
		}
		m, err := client.HGetAll(ctx, key).Result()
		if err != nil {
			return nil, err
		}
		fields := make([]string, 0, len(m))
		for f := range m {
			fields = append(fields, f)
		}
		sort.Strings(fields)
		for _, f := range fields {
			d.Pairs = append(d.Pairs, [2]string{f, m[f]})
		}
	case "list":
		if n, err := client.LLen(ctx, key).Result(); err == nil {
			d.Count = n
		}
		elems, err := client.LRange(ctx, key, 0, 9999).Result()
		if err != nil {
			return nil, err
		}
		d.Elems = elems
	case "set":
		if n, err := client.SCard(ctx, key).Result(); err == nil {
			d.Count = n
		}
		members, err := client.SMembers(ctx, key).Result()
		if err != nil {
			return nil, err
		}
		sort.Strings(members)
		d.Elems = members
	case "zset":
		if n, err := client.ZCard(ctx, key).Result(); err == nil {
			d.Count = n
		}
		zs, err := client.ZRangeWithScores(ctx, key, 0, 9999).Result()
		if err != nil {
			return nil, err
		}
		for _, z := range zs {
			d.Pairs = append(d.Pairs, [2]string{database.FormatValue(z.Member), strconv.FormatFloat(z.Score, 'f', -1, 64)})
		}
	case "stream":
		if n, err := client.XLen(ctx, key).Result(); err == nil {
			d.Count = n
		}
		entries, err := client.XRange(ctx, key, "-", "+").Result()
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			ent := database.StreamEntry{ID: e.ID}
			fields := make([]string, 0, len(e.Values))
			for f := range e.Values {
				fields = append(fields, f)
			}
			sort.Strings(fields)
			for _, f := range fields {
				ent.Fields = append(ent.Fields, [2]string{f, database.FormatValue(redisValue(e.Values[f]))})
			}
			d.Stream = append(d.Stream, ent)
		}
	}
	return d, nil
}

func sortTables(tables []database.TableInfo) {
	for i := 1; i < len(tables); i++ {
		for j := i; j > 0 && tables[j].Name < tables[j-1].Name; j-- {
			tables[j], tables[j-1] = tables[j-1], tables[j]
		}
	}
}

func (s *redisSession) TableDDL(ctx context.Context, schema, table string) (string, error) {
	res, err := s.run(ctx, fmt.Sprintf("MEMORY USAGE %s", redisQuote(table)), 10)
	_ = res
	_ = err
	// A compact KEYSPACE summary the DDL viewer can show.
	typ, _ := s.run(ctx, fmt.Sprintf("TYPE %s", redisQuote(table)), 10)
	ttl, _ := s.run(ctx, fmt.Sprintf("TTL %s", redisQuote(table)), 10)
	var out strings.Builder
	fmt.Fprintf(&out, "// key %q\n", table)
	if typ != nil && len(typ.Rows) > 0 {
		fmt.Fprintf(&out, "type: %s\n", database.FormatValue(typ.Rows[0][0]))
	}
	if ttl != nil && len(ttl.Rows) > 0 {
		fmt.Fprintf(&out, "ttl: %s seconds\n", database.FormatValue(ttl.Rows[0][0]))
	}
	return out.String(), nil
}

func redisQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'") {
		return s
	}
	return strconv.Quote(s)
}

var redisForm = []database.FieldSpec{
	{Key: "host", Label: "Host", Kind: database.FieldText, Target: "host", Placeholder: "localhost", Required: true},
	{Key: "port", Label: "Port", Kind: database.FieldNumber, Target: "port", Default: "6379"},
	{Key: "dbindex", Label: "DB index", Kind: database.FieldNumber, Target: "database", Default: "0"},
	{Key: "user", Label: "Username", Kind: database.FieldText, Target: "param:username", Placeholder: "(default user)", Help: "Leave empty unless using ACL users"},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "tls", Label: "TLS", Kind: database.FieldSelect, Target: "param:tls", Section: "advanced", Options: []database.FieldOption{
		{Value: "", Label: "off"},
		{Value: "true", Label: "true (rediss)"},
	}},
	{Key: "tlsinsecure", Label: "Skip TLS verification", Kind: database.FieldBool, Target: "param:tls-insecure", Section: "advanced"},
	{Key: "protocol", Label: "Protocol", Kind: database.FieldSelect, Target: "param:protocol", Section: "advanced", Options: []database.FieldOption{
		{Value: "2", Label: "RESP2"},
		{Value: "3", Label: "RESP3"},
	}},
}

