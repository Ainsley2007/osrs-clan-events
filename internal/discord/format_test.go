package discord

import (
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/scheduler"
)

func TestFormatNumber(t *testing.T) {
	tests := map[int64]string{
		0:          "0",
		999:        "999",
		1000:       "1,000",
		1234567:    "1,234,567",
		-5:         "-5",
		-123:       "-123", // was "-,123"
		-1234:      "-1,234",
		-123456789: "-123,456,789",
	}
	for n, want := range tests {
		if got := formatNumber(n); got != want {
			t.Errorf("formatNumber(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestFormatAmountM(t *testing.T) {
	tests := map[int64]string{
		0:           "0m",
		1_000_000:   "1m",
		1_500_000:   "1.5m",
		250_000_000: "250m",
		-2_000_000:  "-2m",
	}
	for gp, want := range tests {
		if got := formatAmountM(gp); got != want {
			t.Errorf("formatAmountM(%d) = %q, want %q", gp, got, want)
		}
	}
}

func TestFormatTimeUntil(t *testing.T) {
	now := time.Now().UTC()
	// The extra 30s keeps the expected minute stable while the test runs.
	tests := []struct {
		end  time.Time
		want string
	}{
		{now.Add(-time.Minute), "Ended"},
		{now.Add(2*24*time.Hour + 3*time.Hour + 4*time.Minute + 30*time.Second), "2d 3h 4m left"},
		{now.Add(24*time.Hour + 5*time.Minute + 30*time.Second), "1d 0h 5m left"},
		{now.Add(3*time.Hour + 30*time.Second), "3h 0m left"},
		{now.Add(42*time.Minute + 30*time.Second), "42m left"},
	}
	for _, tt := range tests {
		if got := formatTimeUntil(tt.end); got != tt.want {
			t.Errorf("formatTimeUntil(now%+v) = %q, want %q", tt.end.Sub(now).Round(time.Minute), got, tt.want)
		}
	}
}

func TestCategoryAndEventDisplayNames(t *testing.T) {
	tests := []struct{ got, want string }{
		{categoryDisplayName(database.EventTypeBOTW, ""), "╔═══BOTW═══╗"},
		{categoryDisplayName(database.EventTypeSOTW, "Mining"), "╔═══SOTW - Mining═══╗"},
		{eventDisplayName(database.EventTypeBOTW), "Boss of the Week"},
		{eventDisplayName(database.EventTypeSOTW), "Skill of the Week"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

func TestFormatUnresolvedMissingAccounts(t *testing.T) {
	got := formatUnresolvedMissingAccounts([]string{"Zed", "Abe", "Zed"})
	if want := "**Unresolved Missing Accounts:** 2\n\nAbe, Zed"; got != want {
		t.Errorf("formatUnresolvedMissingAccounts() = %q, want %q", got, want)
	}

	var many []string
	for i := range 200 {
		many = append(many, strings.Repeat(string(rune('a'+i%26)), 3)+string(rune('A'+i/26)))
	}
	got = formatUnresolvedMissingAccounts(many)
	if !strings.HasPrefix(got, "**Unresolved Missing Accounts:** 200\n\n") || !strings.HasSuffix(got, "...") {
		t.Errorf("formatUnresolvedMissingAccounts(200 names) = %q, want a count of 200 and a truncated list", got)
	}
	if preview := strings.SplitN(got, "\n\n", 2)[1]; len(preview) != 903 {
		t.Errorf("preview length = %d, want 900 characters plus \"...\"", len(preview))
	}
}

func TestRolloverCompleteEmbed(t *testing.T) {
	embed := rolloverCompleteEmbed(
		[]scheduler.RolloverEvent{{EventType: database.EventTypeBOTW, MetricName: "Vorkath", WeekNumber: 3}},
		[]scheduler.RolloverEvent{{EventType: database.EventTypeBOTW, MetricName: "Zulrah", WeekNumber: 4}},
		[]string{"Renamed"},
	)
	want := "**Completed Competitions:**\n- Boss of the Week: Vorkath (Week 3)\n\n" +
		"**New Competitions Started:**\n- Boss of the Week: Zulrah (Week 4)\n\n" +
		"Points have been calculated and awarded. Competitions rolled over automatically." +
		"\n\n**Unresolved Missing Accounts:** 1\n\nRenamed"
	if diff := cmp.Diff(want, embed.Description); diff != "" {
		t.Errorf("rolloverCompleteEmbed().Description mismatch (-want +got):\n%s", diff)
	}

	embed = rolloverCompleteEmbed(nil, nil, nil)
	if want := "Points have been calculated and awarded. Competitions rolled over automatically."; embed.Description != want {
		t.Errorf("rolloverCompleteEmbed(nothing).Description = %q, want %q", embed.Description, want)
	}
}

func TestGroupMessageIDsFromStates(t *testing.T) {
	got := groupMessageIDsFromStates([]*database.PBLeaderboardMessage{
		{GroupName: "Raids", MessageID: "m1"},
		{GroupName: pb.QuickLinksStateGroupName, MessageID: "links"},
		{GroupName: "Minigames", MessageID: ""},
		nil,
	})
	if diff := cmp.Diff(map[string]string{"Raids": "m1"}, got); diff != "" {
		t.Errorf("groupMessageIDsFromStates() mismatch (-want +got):\n%s", diff)
	}
}

func TestMarkStatsTruncated(t *testing.T) {
	const note = "…more history not shown (embed limit)"
	bare := &discordgo.MessageEmbed{}
	markStatsTruncated(bare)
	withFooter := &discordgo.MessageEmbed{Footer: &discordgo.MessageEmbedFooter{Text: "Stats"}}
	markStatsTruncated(withFooter)
	markStatsTruncated(nil) // must not panic

	if bare.Footer == nil || bare.Footer.Text != note {
		t.Errorf("footer without one before = %+v, want %q", bare.Footer, note)
	}
	if want := "Stats · " + note; withFooter.Footer.Text != want {
		t.Errorf("footer = %q, want %q", withFooter.Footer.Text, want)
	}
}

func TestGuildMemberDisplayName(t *testing.T) {
	tests := []struct {
		member *discordgo.Member
		want   string
	}{
		{nil, "Unknown"},
		{&discordgo.Member{Nick: "Nick", User: &discordgo.User{GlobalName: "Global", Username: "user"}}, "Nick"},
		{&discordgo.Member{Nick: " ", User: &discordgo.User{GlobalName: "Global", Username: "user"}}, "Global"},
		{&discordgo.Member{User: &discordgo.User{Username: "user"}}, "user"},
		{&discordgo.Member{}, "Unknown"},
	}
	for _, tt := range tests {
		if got := guildMemberDisplayName(tt.member); got != tt.want {
			t.Errorf("guildMemberDisplayName(%+v) = %q, want %q", tt.member, got, tt.want)
		}
	}
}

func TestInteractionActor(t *testing.T) {
	member := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		GuildID: "g1", Member: &discordgo.Member{User: &discordgo.User{ID: "m1"}},
	}}
	dm := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{User: &discordgo.User{ID: "d1"}}}
	nobody := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{}}

	for _, tt := range []struct {
		i      *discordgo.InteractionCreate
		want   string
		wantOK bool
	}{
		{member, "m1", true},
		{dm, "d1", true},
		{nobody, "", false},
		{nil, "", false},
	} {
		if got, ok := interactionActorID(tt.i); got != tt.want || ok != tt.wantOK {
			t.Errorf("interactionActorID() = %q, %t, want %q, %t", got, ok, tt.want, tt.wantOK)
		}
	}

	if got, want := interactionLabel(member.Interaction), "command=? guild=g1 user=m1"; got != want {
		t.Errorf("interactionLabel(member) = %q, want %q", got, want)
	}
	if got, want := interactionLabel(dm.Interaction), "command=? guild= user=d1"; got != want {
		t.Errorf("interactionLabel(dm) = %q, want %q", got, want)
	}
}

func TestDerefString(t *testing.T) {
	s := "x"
	if derefString(nil) != "" || derefString(&s) != "x" {
		t.Errorf("derefString(nil), derefString(&\"x\") = %q, %q, want \"\", \"x\"", derefString(nil), derefString(&s))
	}
}

func TestBuildSubmissionProofEmbed(t *testing.T) {
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	timeText := "1:02.40"
	sub := &database.PBSubmission{
		ID: 9, DisplayName: "Zezima", LeaderboardDisplayName: "Zezima",
		TimeText: &timeText, ProofURL: "https://cdn.example/9.png", CreatedAt: created,
	}
	embed := (&pbBoard{}).buildSubmissionProofEmbed(sub, &database.PBCategory{DisplayName: "Inferno"})

	for _, want := range []string{"**Category:** Inferno", "**Players:** Zezima", "**Time:** 1:02.40", "**Submission ID:** `9`", pb.ApproveEmoji, pb.RejectEmoji} {
		if !strings.Contains(embed.Description, want) {
			t.Errorf("description %q is missing %q", embed.Description, want)
		}
	}
	if embed.Image.URL != sub.ProofURL || embed.Timestamp != "2026-12-01T10:00:00Z" {
		t.Errorf("embed = {Image: %q, Timestamp: %q}, want the proof URL and creation time", embed.Image.URL, embed.Timestamp)
	}

	sub.TimeText = nil
	embed = (&pbBoard{}).buildSubmissionProofEmbed(sub, &database.PBCategory{DisplayName: "Inferno"})
	if !strings.Contains(embed.Description, "**Time:** Not provided") {
		t.Errorf("description without a time = %q, want \"Not provided\"", embed.Description)
	}
}

// TestCommandDefinitions checks rules Discord enforces when commands are
// registered, so a mistake fails here instead of at startup.
func TestCommandDefinitions(t *testing.T) {
	b := &Bot{}
	b.setupCommands()

	if got := len(b.handlers); got != 14 {
		t.Errorf("registered %d commands, want 14", got)
	}
	for name, cmd := range b.handlers {
		def := cmd.Definition
		if def.Name != name || name != strings.ToLower(name) || len(name) > 32 {
			t.Errorf("command %q: name must be lowercase, at most 32 characters and match its key", name)
		}
		if def.Description == "" || len(def.Description) > 100 {
			t.Errorf("command %q: description length %d, want 1-100", name, len(def.Description))
		}
		if cmd.Handler == nil {
			t.Errorf("command %q has no handler", name)
		}
		seenOptional := false
		for _, opt := range def.Options {
			if opt.Description == "" || len(opt.Description) > 100 {
				t.Errorf("command %q option %q: description length %d, want 1-100", name, opt.Name, len(opt.Description))
			}
			if opt.Required && seenOptional {
				t.Errorf("command %q: required option %q comes after an optional one", name, opt.Name)
			}
			seenOptional = seenOptional || !opt.Required
		}
	}
}
