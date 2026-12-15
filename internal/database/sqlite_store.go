package database

import (
	"database/sql"
	"fmt"
	"log"
	"strings"

	_ "modernc.org/sqlite"
)

// SQLiteStore is the bot's persistence layer, backed by a SQLite database.
// It is safe for concurrent use.
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLiteStore opens (creating if needed) the SQLite database at path and
// brings its schema up to date.
func NewSQLiteStore(path string) (*SQLiteStore, error) {
	dsn := sqliteDSN(path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(0)

	// From here on the caller never receives db, so it must be closed on
	// every error path or its connections and file handles leak.
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	store := &SQLiteStore{db: db}
	if err := store.init(); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize database: %w", err)
	}

	return store, nil
}

// dsnParams are connection-scoped settings. They must be in the DSN rather
// than set with db.Exec, because database/sql pools connections and an Exec'd
// PRAGMA only affects whichever single connection ran it.
//
//   - busy_timeout: wait up to 5s for a lock instead of failing with SQLITE_BUSY.
//   - foreign_keys: enforce ON DELETE CASCADE.
//   - _txlock=immediate: take the write lock at BEGIN, so read-then-write
//     transactions wait on busy_timeout instead of failing on lock upgrade.
var dsnParams = []struct{ key, value string }{
	{"_pragma=busy_timeout", "_pragma=busy_timeout(5000)"},
	{"_pragma=foreign_keys", "_pragma=foreign_keys(1)"},
	{"_txlock=", "_txlock=immediate"},
}

func sqliteDSN(path string) string {
	dsn := path
	if !strings.HasPrefix(dsn, "file:") {
		dsn = "file:" + dsn
	}
	for _, p := range dsnParams {
		if strings.Contains(dsn, p.key) {
			continue // caller supplied their own value
		}
		sep := "&"
		if !strings.Contains(dsn, "?") {
			sep = "?"
		}
		dsn += sep + p.value
	}
	return dsn
}

// Close closes the underlying database.
func (s *SQLiteStore) Close() error {
	log.Println("Closing database connection...")
	return s.db.Close()
}
