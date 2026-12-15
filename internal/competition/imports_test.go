package competition

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoDiscordImports keeps business logic independent of Discord. Anything
// that builds embeds or calls the Discord API belongs in package discord,
// reached from here through a small interface (see pb.ProofQueue).
func TestNoDiscordImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if strings.Contains(path, "discordgo") || path == "osrs-events/internal/discord" {
				t.Errorf("%s imports %s; move the Discord code to package discord", name, path)
			}
		}
	}
}
