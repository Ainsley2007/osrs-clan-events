package database

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateSchemaGolden = flag.Bool("update-schema", false, "rewrite testdata/schema.golden from the current code")

// TestSchemaUnchanged guards the production database. It builds a fresh
// database and compares its full schema and seed data with
// testdata/schema.golden, so refactors cannot change tables, indexes or
// seeded rows by accident.
//
// If a schema change is intended, it must also work on the existing
// production database (additive, backwards-compatible migration). Only then
// regenerate the golden file:
//
//	go test ./internal/database -run TestSchemaUnchanged -update-schema
func TestSchemaUnchanged(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "guard.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	got := dumpSchema(t, store)
	golden := filepath.Join("testdata", "schema.golden")

	if *updateSchemaGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s: %v", golden, err)
	}
	// Git may check the file out with CRLF line endings on Windows.
	if strings.ReplaceAll(string(want), "\r\n", "\n") != got {
		t.Fatalf("database schema or seed data changed; see TestSchemaUnchanged's doc comment.\n--- got ---\n%s", got)
	}
}

// dumpSchema returns every schema object's SQL followed by every row of every
// table, in a stable order.
func dumpSchema(t *testing.T, store *SQLiteStore) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder

	rows, err := store.db.QueryContext(ctx, `
		SELECT type, name, COALESCE(sql, '') FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%'
		ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var typ, name, sql string
		if err := rows.Scan(&typ, &name, &sql); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "-- %s %s\n%s\n\n", typ, name, normalizeSQL(sql))
		if typ == "table" {
			tables = append(tables, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()

	for _, table := range tables {
		fmt.Fprintf(&b, "-- rows %s\n", table)
		dumpRows(t, store, table, &b)
		b.WriteString("\n")
	}
	return b.String()
}

func dumpRows(t *testing.T, store *SQLiteStore, table string, b *strings.Builder) {
	t.Helper()
	rows, err := store.db.Query(fmt.Sprintf("SELECT * FROM %q ORDER BY rowid", table))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(b, "%s\n", strings.Join(cols, " | "))
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			if bs, ok := v.([]byte); ok {
				v = string(bs)
			}
			parts[i] = fmt.Sprint(v)
		}
		fmt.Fprintf(b, "%s\n", strings.Join(parts, " | "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// normalizeSQL trims each line, so moving a CREATE statement to a file with
// different indentation does not count as a change. SQLite stores the
// statement text as written.
func normalizeSQL(sql string) string {
	lines := strings.Split(strings.ReplaceAll(sql, "\r\n", "\n"), "\n")
	out := lines[:0]
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
