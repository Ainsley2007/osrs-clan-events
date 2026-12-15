package discord

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseDiscordMentionIDs(t *testing.T) {
	raw := "Nice run <@123> and <@!456>"
	ids := parseDiscordMentionIDs(raw)
	if diff := cmp.Diff([]string{"123", "456"}, ids); diff != "" {
		t.Errorf("parseDiscordMentionIDs(%q) mismatch (-want +got):\n%s", raw, diff)
	}
}

func TestParseDiscordMentionIDs_EmptyWhenNoMentions(t *testing.T) {
	if ids := parseDiscordMentionIDs("no mentions here"); len(ids) != 0 {
		t.Errorf("parseDiscordMentionIDs(no mentions) = %q, want none", ids)
	}
}
