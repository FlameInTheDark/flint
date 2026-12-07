package database_test

import (
	"testing"

	"github.com/FlameInTheDark/flint/internal/database"
	_ "github.com/FlameInTheDark/flint/internal/database/all"
)

func fieldByTarget(fields []database.FieldSpec, target string) *database.FieldSpec {
	for i := range fields {
		if fields[i].Target == target {
			return &fields[i]
		}
	}
	return nil
}

// TestEveryEngineDeclaresItsForm guards the per-engine connection
// dialogs: SQLite must not ask for a host/port/user, Mongo must offer
// hosts/authSource, Elastic a base URL + API key, and so on.
func TestEveryEngineDeclaresItsForm(t *testing.T) {
	engines := database.Engines()
	if len(engines) < 10 {
		t.Fatalf("expected >=10 engines, got %d", len(engines))
	}
	for _, e := range engines {
		fields := e.FormFields()
		if len(fields) == 0 {
			t.Errorf("%s: no form fields", e.ID)
		}
		hasPassword := false
		for _, f := range fields {
			if f.Kind == database.FieldPassword {
				hasPassword = true
			}
			if f.Label == "" || f.Target == "" {
				t.Errorf("%s: field %+v missing label/target", e.ID, f)
			}
		}
		// File-based engines legitimately have no password.
		if e.ID != "sqlite" && e.ID != "duckdb" && !hasPassword {
			t.Errorf("%s: no password field", e.ID)
		}
	}

	sqlite := database.EngineByID("sqlite").FormFields()
	if fieldByTarget(sqlite, "host") != nil || fieldByTarget(sqlite, "user") != nil {
		t.Errorf("sqlite form must not have host/user fields: %+v", sqlite)
	}
	path := fieldByTarget(sqlite, "database")
	if path == nil || path.Kind != database.FieldPath || !path.Required {
		t.Errorf("sqlite path field wrong: %+v", path)
	}

	mongo := database.EngineByID("mongodb").FormFields()
	if fieldByTarget(mongo, "param:hosts") == nil || fieldByTarget(mongo, "param:authSource") == nil {
		t.Errorf("mongo form missing hosts/authSource: %+v", mongo)
	}

	elastic := database.EngineByID("elasticsearch").FormFields()
	apiKey := fieldByTarget(elastic, "param:api_key")
	if apiKey == nil || apiKey.Kind != database.FieldPassword {
		t.Errorf("elastic api_key must be a password param field: %+v", apiKey)
	}
	if fieldByTarget(elastic, "host") == nil {
		t.Error("elastic form missing base URL (host) field")
	}

	redis := database.EngineByID("redis").FormFields()
	if fieldByTarget(redis, "param:username") == nil {
		t.Errorf("redis form missing ACL username: %+v", redis)
	}

	cassandra := database.EngineByID("cassandra").FormFields()
	if fieldByTarget(cassandra, "param:consistency") == nil {
		t.Errorf("cassandra form missing consistency: %+v", cassandra)
	}
	if ks := fieldByTarget(cassandra, "database"); ks == nil || !ks.Required {
		t.Errorf("cassandra keyspace must be required: %+v", ks)
	}

	pg := database.EngineByID("postgres").FormFields()
	if f := fieldByTarget(pg, "port"); f == nil || f.Default != "5432" {
		t.Errorf("postgres port default wrong: %+v", f)
	}
	if fieldByTarget(pg, "dsn") == nil {
		t.Error("postgres form missing advanced DSN override")
	}
}
