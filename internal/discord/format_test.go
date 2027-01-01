package discord

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/competition"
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

func TestEventDisplayName(t *testing.T) {
	tests := []struct{ got, want string }{
		{eventDisplayName(database.EventTypeBOTW), "Boss of the Week"},
		{eventDisplayName(database.EventTypeSOTW), "Skill of the Week"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

func TestAccountList(t *testing.T) {
	if got, want := accountList([]string{"Zed", "Abe", "Zed", "test:Jaap 2"}), "`Abe`, `Zed`, `Jaap 2`"; got != want {
		t.Errorf("accountList() = %q, want %q", got, want)
	}
	var many []string
	for i := range 300 {
		many = append(many, fmt.Sprintf("Name %03d", i))
	}
	got := accountList(many)
	if !strings.HasPrefix(got, "`Name 000`, `Name 001`, ") || !strings.HasSuffix(got, "`...") || len(got) < 2900 || len(got) > 3003 {
		t.Errorf("accountList(300 names) = %q, want whole names in almost 3003 bytes", got)
	}
}

func TestRolloverCompleteEmbed(t *testing.T) {
	embed := rolloverCompleteEmbed(
		[]scheduler.RolloverEvent{
			{EventType: database.EventTypeBOTW, MetricName: "Hespori", Payout: competition.WeekPayout{Members: 8}},
			{EventType: database.EventTypeSOTW, MetricName: "Fishing", Payout: competition.WeekPayout{Members: 9}},
		},
		[]scheduler.RolloverEvent{
			{EventType: database.EventTypeBOTW, MetricName: "Zulrah", PickedBy: database.PickedByFavourite},
			{EventType: database.EventTypeSOTW, MetricName: "Slayer", PickedBy: database.PickedByMystery},
		},
		[]string{"Zezima", "Durial"},
	)
	want := &discordgo.MessageEmbed{Title: "🔄 A new week started", Color: 0x00AA00, Description: `🎯 **Zulrah** · Crowd favourite
📚 **Slayer** · Mystery pick

**Last week**
🎯 Hespori · 8 members got points
📚 Fishing · 9 members got points

⚠️ Not on the hiscores: ` + "`Durial`, `Zezima`"}
	if diff := cmp.Diff(want, embed); diff != "" {
		t.Errorf("card (-want +got):\n%s", diff)
	}

	embed = rolloverCompleteEmbed(nil, []scheduler.RolloverEvent{
		{EventType: database.EventTypeBOTW, MetricName: "Zulrah", PickedBy: database.PickedByRandom, PickNotes: []string{"No poll was posted"}},
		{EventType: database.EventTypeSOTW, MetricName: "Slayer"},
	}, nil)
	if want := "🎯 **Zulrah** · Picked at random\n⚠️ No poll was posted\n📚 **Slayer**"; embed.Description != want {
		t.Errorf("text = %q, want %q", embed.Description, want)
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
	timeText := "1:02.40"
	sub := &database.PBSubmission{
		ID: 9, DisplayName: "Zez_ima", LeaderboardDisplayName: "Zez_ima, *Bram*, `Cleo`",
		TimeText: &timeText, ProofURL: "https://cdn.example/9.png",
	}
	want := &discordgo.MessageEmbed{Title: "⏳ Inferno · 1:02.40", Description: "Zez\\_ima, \\*Bram\\*, \\`Cleo\\`", Color: 0xF97316,
		Image: &discordgo.MessageEmbedImage{URL: sub.ProofURL}, Footer: &discordgo.MessageEmbedFooter{Text: "Admins: ✅ approves, ❌ rejects"}}
	if diff := cmp.Diff(want, (&pbBoard{}).buildSubmissionProofEmbed(sub, &database.PBCategory{DisplayName: "Inferno"})); diff != "" {
		t.Errorf("card (-want +got):\n%s", diff)
	}
	sub.TimeText = nil
	if got := (&pbBoard{}).buildSubmissionProofEmbed(sub, &database.PBCategory{DisplayName: "Inferno"}).Title; got != "⏳ Inferno" {
		t.Errorf("title without a time = %q", got)
	}
}

// TestCommandDefinitions checks rules Discord enforces when commands are
// registered, so a mistake fails here instead of at startup.
func TestCommandDefinitions(t *testing.T) {
	b := &Bot{}
	b.setupCommands()

	if got := len(b.handlers); got != 7 {
		t.Errorf("registered %d commands, want 7", got)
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
