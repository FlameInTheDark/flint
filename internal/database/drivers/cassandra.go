package drivers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"

	"github.com/apache/cassandra-gocql-driver/v2"
)

func init() {
	database.RegisterEngine(database.EngineDef{
		ID:           "cassandra",
		Name:         "Cassandra / ScyllaDB",
		Category:     database.CategoryWideColumn,
		DefaultPort:  9042,
		Description:  "Apache Cassandra and ScyllaDB (CQL console)",
		Capabilities: database.Capabilities{Schemas: true, Views: true, Routines: false, Indexes: false, Transactions: false, DDL: true, TableEdit: false},
		Form: cassandraForm,
		Connect:      connectCassandra,
	})
}

type cassandraSession struct {
	def     *database.EngineDef
	profile database.Profile
	session *gocql.Session
}

var _ database.Session = (*cassandraSession)(nil)

func connectCassandra(ctx context.Context, p database.Profile, secret database.SecretFunc) (database.Session, error) {
	password, err := secret(p.PasswordRef)
	if err != nil {
		return nil, err
	}
	hosts := []string{p.Host}
	if strings.Contains(p.Host, ",") {
		hosts = hosts[:0]
		for _, h := range strings.Split(p.Host, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hosts = append(hosts, h)
			}
		}
	}
	cluster := gocql.NewCluster(hosts...)
	cluster.Port = portOr(p.Port, 9042)
	cluster.Timeout = 10 * time.Second
	cluster.Consistency = gocql.One
	if cname := p.Params["consistency"]; cname != "" {
		if c, ok := cassandraConsistency[cname]; ok {
			cluster.Consistency = c
		}
	}
	if p.Database != "" {
		cluster.Keyspace = p.Database
	}
	if p.User != "" {
		cluster.Authenticator = gocql.PasswordAuthenticator{Username: p.User, Password: password}
	}
	sess, err := cluster.CreateSession()
	if err != nil {
		return nil, err
	}
	return &cassandraSession{def: database.EngineByID("cassandra"), profile: p, session: sess}, nil
}

func (s *cassandraSession) Engine() *database.EngineDef { return s.def }
func (s *cassandraSession) Close() error                { s.session.Close(); return nil }
func (s *cassandraSession) Ping(ctx context.Context) error {
	return s.session.Query("SELECT release_version FROM system.local").Exec()
}

func (s *cassandraSession) Query(ctx context.Context, text string, maxRows int) (*database.Result, error) {
	if maxRows <= 0 {
		maxRows = 1000
	}
	kind := database.Classify(text)
	if s.profile.ReadOnly && !database.IsReadOnlyStatement(kind) {
		return nil, fmt.Errorf("profile %q is read-only: %s statements are rejected", s.profile.DisplayName(), kind)
	}
	start := time.Now()
	iter := s.session.Query(text).WithContext(ctx).Iter()
	cols := iter.Columns()
	res := &database.Result{Affected: -1, Elapsed: time.Since(start), IsQuery: true, Statement: string(kind)}
	for _, c := range cols {
		res.Columns = append(res.Columns, database.Column{Name: c.Name})
	}
	holders := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range holders {
		ptrs[i] = &holders[i]
	}
	for iter.Scan(ptrs...) {
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		row := make([]database.Value, len(cols))
		for i, h := range holders {
			switch v := h.(type) {
			case []byte:
				row[i] = append([]byte(nil), v...)
			default:
				row[i] = v
			}
		}
		res.Rows = append(res.Rows, row)
	}
	if err := iter.Close(); err != nil {
		return nil, err
	}
	res.Elapsed = time.Since(start)
	return res, nil
}

func (s *cassandraSession) Exec(ctx context.Context, text string) (*database.Result, error) {
	kind := database.Classify(text)
	if s.profile.ReadOnly && !database.IsReadOnlyStatement(kind) && kind != database.StmtSelect {
		return nil, fmt.Errorf("profile %q is read-only: %s statements are rejected", s.profile.DisplayName(), kind)
	}
	start := time.Now()
	if kind == database.StmtSelect {
		return s.Query(ctx, text, 1000)
	}
	if err := s.session.Query(text).WithContext(ctx).Exec(); err != nil {
		return nil, err
	}
	return &database.Result{Affected: -1, Elapsed: time.Since(start), Statement: string(kind)}, nil
}

func (s *cassandraSession) Schemas(ctx context.Context) ([]string, error) {
	iter := s.session.Query(`SELECT keyspace_name FROM system_schema.keyspaces`).WithContext(ctx).Iter()
	defer iter.Close()
	var out []string
	var name string
	for iter.Scan(&name) {
		out = append(out, name)
	}
	return out, nil
}

func (s *cassandraSession) Schema(ctx context.Context, schema string) (*database.SchemaInfo, error) {
	info := &database.SchemaInfo{Name: schema}
	iter := s.session.Query(`SELECT table_name FROM system_schema.tables WHERE keyspace_name = ?`, schema).WithContext(ctx).Iter()
	var tables []string
	var name string
	for iter.Scan(&name) {
		tables = append(tables, name)
	}
	iter.Close()
	for _, t := range tables {
		ti, err := s.tableInfo(ctx, schema, t, "table")
		if err != nil {
			return nil, err
		}
		info.Tables = append(info.Tables, ti)
	}
	// Materialized views.
	viter := s.session.Query(`SELECT view_name, root_table FROM system_schema.views WHERE keyspace_name = ?`, schema).WithContext(ctx).Iter()
	var views []string
	var vname, root string
	for viter.Scan(&vname, &root) {
		views = append(views, vname)
	}
	viter.Close()
	for _, v := range views {
		ti, err := s.tableInfo(ctx, schema, v, "materialized view")
		if err == nil {
			info.Tables = append(info.Tables, ti)
		}
	}
	return info, nil
}

func (s *cassandraSession) tableInfo(ctx context.Context, ks, table, kind string) (database.TableInfo, error) {
	ti := database.TableInfo{Schema: ks, Name: table, Kind: kind}
	iter2 := s.session.Query(`SELECT column_name, kind, type FROM system_schema.columns WHERE keyspace_name = ? AND table_name = ?`, ks, table).WithContext(ctx).Iter()
	defer iter2.Close()
	var partKey, clusterKey, regular []database.ColumnInfo
	for {
		var cname, ckind, ctype string
		if !iter2.Scan(&cname, &ckind, &ctype) {
			break
		}
		ci := database.ColumnInfo{Name: cname, Type: ctype, Nullable: true, PK: ckind == "partition_key" || ckind == "clustering"}
		switch ckind {
		case "partition_key":
			partKey = append(partKey, ci)
		case "clustering":
			clusterKey = append(clusterKey, ci)
		default:
			regular = append(regular, ci)
		}
	}
	ti.Columns = append(ti.Columns, partKey...)
	ti.Columns = append(ti.Columns, clusterKey...)
	ti.Columns = append(ti.Columns, regular...)
	return ti, nil
}

func (s *cassandraSession) TableDDL(ctx context.Context, schema, table string) (string, error) {
	ti, err := s.tableInfo(ctx, schema, table, "table")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE %s.%s (\n", schema, table)
	var lines []string
	var pkParts []string
	for _, c := range ti.Columns {
		lines = append(lines, "    "+c.Name+" "+c.Type)
		if c.PK {
			pkParts = append(pkParts, c.Name)
		}
	}
	if len(pkParts) > 0 {
		// CQL composite PK: first partition-key columns grouped; simple
		// single-column form covers the common case, multi-partition
		// renders a parenthesized group.
		lines = append(lines, "    PRIMARY KEY ("+strings.Join(pkParts, ", ")+")")
	}
	b.WriteString(strings.Join(lines, ",\n"))
	b.WriteString("\n)")
	return b.String(), nil
}

var cassandraForm = []database.FieldSpec{
	{Key: "host", Label: "Contact points", Kind: database.FieldText, Target: "host", Placeholder: "cass1, cass2", Required: true, Help: "Comma-separated cluster hosts"},
	{Key: "port", Label: "Port", Kind: database.FieldNumber, Target: "port", Default: "9042"},
	{Key: "keyspace", Label: "Keyspace", Kind: database.FieldText, Target: "database", Placeholder: "app", Required: true},
	{Key: "user", Label: "User", Kind: database.FieldText, Target: "user", Placeholder: "cassandra"},
	{Key: "password", Label: "Password", Kind: database.FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
	{Key: "consistency", Label: "Consistency", Kind: database.FieldSelect, Target: "param:consistency", Section: "advanced", Options: []database.FieldOption{
		{Value: "", Label: "(One)"},
		{Value: "One", Label: "One"},
		{Value: "LocalQuorum", Label: "LocalQuorum"},
		{Value: "Quorum", Label: "Quorum"},
		{Value: "All", Label: "All"},
		{Value: "EachQuorum", Label: "EachQuorum"},
		{Value: "Two", Label: "Two"},
		{Value: "Three", Label: "Three"},
	}},
}


var cassandraConsistency = map[string]gocql.Consistency{
	"Any":         gocql.Any,
	"One":         gocql.One,
	"Two":         gocql.Two,
	"Three":       gocql.Three,
	"Quorum":      gocql.Quorum,
	"All":         gocql.All,
	"LocalQuorum": gocql.LocalQuorum,
	"EachQuorum":  gocql.EachQuorum,
}
