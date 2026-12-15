package logging

import (
	"strings"
	"testing"
)

func TestHighlight(t *testing.T) {
	plain := `[Guild 1] SOTW selection
  weights (total 9.750000):
    [ 7] Crafting  <- picked
  roll: 4.2 -> "Crafting" (week 23)`

	got := highlight(plain, false)
	if got != plain {
		t.Errorf("highlight(plain, false) = %q, want it unchanged", got)
	}

	got = highlight(plain, true)
	if got == plain {
		t.Error("highlight(plain, true) returned it unchanged, want ANSI codes")
	}
	if !strings.Contains(got, "\033[") {
		t.Errorf("highlight(plain, true) has no ANSI escape; got:\n%s", got)
	}
}
