package discord

import (
	"testing"
)

func TestParseDiscordMentionIDs(t *testing.T) {
	raw := "Nice run <@123> and <@!456>"
	ids := parseDiscordMentionIDs(raw)
	if len(ids) != 2 || ids[0] != "123" || ids[1] != "456" {
		t.Fatalf("unexpected ids: %#v", ids)
	}
}

func TestParseDiscordMentionIDs_EmptyWhenNoMentions(t *testing.T) {
	if ids := parseDiscordMentionIDs("no mentions here"); len(ids) != 0 {
		t.Fatalf("expected no ids, got %#v", ids)
	}
}
