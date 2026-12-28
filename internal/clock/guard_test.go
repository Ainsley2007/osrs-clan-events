package clock

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// durationOnly lists the functions that may ask for the real time, because
// they only measure how long something takes or wait for another service.
var durationOnly = []string{
	"internal/clock/clock.go Now",
	"internal/competition/snapshot.go CreateInitialSnapshotsWithResult",
	"internal/competition/snapshot.go UpdateSnapshotsForEventsWithResult",
	"internal/competition/vote.go ClosePolls",
	"internal/discord/guild_cleanup.go waitForGuildCache",
	"internal/osrs/client.go parseRetryAfter",
}

// sqlNow matches the ways SQLite tells the current time.
var sqlNow = regexp.MustCompile(`(?i)'now'|\bcurrent_(timestamp|date|time)\b|\b(date|time|datetime|julianday|unixepoch)\(\s*\)`)

// realTimeUses returns "function: use" for every place in a Go file that asks
// for the real time, in Go or in SQL.
func realTimeUses(path string, src any) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		return nil, err
	}
	timeName := ""
	for _, imp := range file.Imports {
		if imp.Path.Value == `"time"` {
			timeName = "time"
			if imp.Name != nil {
				timeName = imp.Name.Name
			}
		}
	}
	var uses []string
	if timeName == "." {
		uses = append(uses, `file: import . "time"`)
	}
	for _, decl := range file.Decls {
		where := "file"
		if fn, ok := decl.(*ast.FuncDecl); ok {
			where = fn.Name.Name
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				pkg, ok := n.X.(*ast.Ident)
				if ok && pkg.Name == timeName && slices.Contains([]string{"Now", "Since", "Until"}, n.Sel.Name) {
					uses = append(uses, fmt.Sprintf("%s: time.%s", where, n.Sel.Name))
				}
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					break
				}
				text, _ := strconv.Unquote(n.Value)
				if found := sqlNow.FindString(text); found != "" {
					uses = append(uses, fmt.Sprintf("%s: SQL %s", where, found))
				}
			}
			return true
		})
	}
	return uses, nil
}

func TestOnlyTheClockAsksForTheRealTime(t *testing.T) {
	root := filepath.Join("..", "..")
	used := make(map[string]bool)
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, _ fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			uses, err := realTimeUses(path, nil)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			for _, use := range uses {
				where, what, _ := strings.Cut(use, ": ")
				place := filepath.ToSlash(rel) + " " + where
				used[place] = true
				if !slices.Contains(durationOnly, place) {
					t.Errorf("%s uses %s; use clock.Now, or add it to durationOnly if it only measures a duration", place, what)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, place := range durationOnly {
		if !used[place] {
			t.Errorf("%s no longer asks for the real time; remove it from durationOnly", place)
		}
	}
}

func TestRealTimeUsesFindsEveryForm(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"call", `import "time"; func f() { _ = time.Now().UTC() }`, "f: time.Now"},
		{"value", `import "time"; var now = time.Now`, "file: time.Now"},
		{"since", `import "time"; func f(t time.Time) { _ = time.Since(t) }`, "f: time.Since"},
		{"until", `import "time"; func f(t time.Time) { _ = time.Until(t) }`, "f: time.Until"},
		{"renamed import", `import tm "time"; func f() { tm.Now() }`, "f: time.Now"},
		{"dot import", `import . "time"; func f() { Now() }`, `file: import . "time"`},
		{"SQL", "const q = `WHERE a <= datetime('now', '-1 day')`", "file: SQL 'now'"},
		{"SQL keyword", "func f() { g(`SET a = current_timestamp`) }", "f: SQL current_timestamp"},
		{"SQL without arguments", "const q = `SET a = unixepoch()`", "file: SQL unixepoch()"},
		{"this clock", `import "osrs-events/internal/clock"; func f() { clock.Now() }`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uses, err := realTimeUses("x.go", "package x; "+tt.src)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(uses, ", "); got != tt.want {
				t.Errorf("realTimeUses() = %q, want %q", got, tt.want)
			}
		})
	}
}
