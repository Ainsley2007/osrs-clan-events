package discord

import (
	"fmt"
	"testing"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"
)

func TestScreenshotOf(t *testing.T) {
	data := discordgo.ApplicationCommandInteractionData{
		Options: []*discordgo.ApplicationCommandInteractionDataOption{{Name: "attachment", Type: discordgo.ApplicationCommandOptionAttachment, Value: "att-1"}},
		Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
			Attachments: map[string]*discordgo.MessageAttachment{"att-1": {ID: "att-1", URL: "https://example.com/proof.png"}},
		},
	}
	screenshot, err := screenshotOf(data)
	if err != nil {
		t.Fatalf("screenshotOf() error = %v", err)
	}
	if want := "https://example.com/proof.png"; screenshot.URL != want {
		t.Errorf("screenshotOf().URL = %q, want %q", screenshot.URL, want)
	}
}

func TestInteractionUserAndDisplayName(t *testing.T) {
	i := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			Member: &discordgo.Member{
				Nick: "NickName",
				User: &discordgo.User{ID: "u1", Username: "username"},
			},
		},
	}

	userID, displayName := interactionUserAndDisplayName(i)
	if userID != "u1" || displayName != "NickName" {
		t.Errorf("interactionUserAndDisplayName() = %q, %q; want %q, %q", userID, displayName, "u1", "NickName")
	}
}

// choiceNames renders autocomplete choices as "name=value" for comparison.
func choiceNames(choices []*discordgo.ApplicationCommandOptionChoice) []string {
	var out []string
	for _, c := range choices {
		out = append(out, fmt.Sprintf("%s=%v", c.Name, c.Value))
	}
	return out
}

func TestPBCategoryAutocompleteChoices_AlphabeticalAndPrefixFilter(t *testing.T) {
	categories := []*database.PBCategory{
		{Slug: "yama", DisplayName: "Yama", IsActive: true},
		{Slug: "gauntlet", DisplayName: "Gauntlet", IsActive: true},
		{Slug: "inferno", DisplayName: "The Inferno", IsActive: true},
		{Slug: "inactive", DisplayName: "Inactive", IsActive: false},
	}

	got := choiceNames(pbCategoryAutocompleteChoices(categories, ""))
	want := []string{"Gauntlet=gauntlet", "The Inferno=inferno", "Yama=yama"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("pbCategoryAutocompleteChoices(\"\") mismatch (-want +got):\n%s", diff)
	}

	got = choiceNames(pbCategoryAutocompleteChoices(categories, "ga"))
	want = []string{"Gauntlet=gauntlet"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("pbCategoryAutocompleteChoices(\"ga\") mismatch (-want +got):\n%s", diff)
	}
}

func TestPBCategoryAutocompleteFindsAWordInTheMiddle(t *testing.T) {
	var categories []*database.PBCategory
	for _, name := range []string{"Theatre of Blood", "The Whisperer", "Alchemical Hydra", "Hydra Solo", "Corrupted Gauntlet", "Gauntlet"} {
		categories = append(categories, &database.PBCategory{Slug: "s", DisplayName: name, IsActive: true})
	}
	for query, want := range map[string][]string{
		"hydra":    {"Hydra Solo=s", "Alchemical Hydra=s"},
		" HYDRA ":  {"Hydra Solo=s", "Alchemical Hydra=s"},
		"the":      {"The Whisperer=s", "Theatre of Blood=s"},
		"gauntlet": {"Gauntlet=s", "Corrupted Gauntlet=s"},
		"l":        {"Alchemical Hydra=s", "Corrupted Gauntlet=s", "Gauntlet=s", "Hydra Solo=s", "Theatre of Blood=s"},
		"x":        nil,
	} {
		if diff := cmp.Diff(want, choiceNames(pbCategoryAutocompleteChoices(categories, query))); diff != "" {
			t.Errorf("choices for %q (-want +got):\n%s", query, diff)
		}
	}
	for i := range 30 {
		categories = append(categories, &database.PBCategory{Slug: "s", DisplayName: fmt.Sprintf("Boss %02d hydra", i), IsActive: true})
	}
	if got := choiceNames(pbCategoryAutocompleteChoices(categories, "hydra")); len(got) != 25 || got[0] != "Hydra Solo=s" {
		t.Errorf("%d choices, %q first, want 25 with Hydra Solo first", len(got), got[0])
	}
}

func TestABotCannotBeATeammate(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.discord.join("bot", "99")
		b.exec(t, `DELETE FROM participants WHERE discord_user_id = ?`, bram)
		b.wantAnswer(t, "❌ Not sent in: <@99> is a bot", ada, "submit-pb", textOption("category", "tfa_trio"), screenshotOption(), textOption("time", "01:00.00"), textOption("teammates", tags(bram, "99")))
		b.wantNothingSentIn(t)
		if waiting, err := b.store.PendingPBSubmissions(t.Context(), "g1"); err != nil || len(waiting) != 0 {
			t.Errorf("PendingPBSubmissions() = %v, %v, want none", waiting, err)
		}
		if _, err := b.store.Participant(t.Context(), bram, "g1"); err == nil {
			t.Error("the other teammate is stored")
		}
	})
}

func TestPBCategoryAutocompleteQuery_FocusedCategoryOption(t *testing.T) {
	options := []*discordgo.ApplicationCommandInteractionDataOption{
		{Name: "attachment", Type: discordgo.ApplicationCommandOptionAttachment, Focused: false},
		{Name: "category", Type: discordgo.ApplicationCommandOptionString, Focused: true, Value: "duke"},
	}
	if got := pbCategoryAutocompleteQuery(options); got != "duke" {
		t.Errorf("pbCategoryAutocompleteQuery() = %q, want %q", got, "duke")
	}
}
