package database

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestNewSQLiteStoreClosesDBOnInitFailure checks that a failed open does not
// leak the database handle. On Windows an open handle blocks deleting the
// file, which makes the leak observable; elsewhere this only checks the error.
func TestNewSQLiteStoreClosesDBOnInitFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(path, []byte("this is not a sqlite database, just junk bytes"), 0o600); err != nil {
		t.Fatalf("write corrupt db: %v", err)
	}

	store, err := NewSQLiteStore(path)
	if err == nil {
		store.Close()
		t.Fatal("NewSQLiteStore succeeded on a corrupt file, want an error")
	}

	if err := os.Remove(path); err != nil {
		if runtime.GOOS == "windows" {
			t.Fatalf("database file still open after failed NewSQLiteStore (handle leaked): %v", err)
		}
		t.Fatalf("remove corrupt db: %v", err)
	}
}
