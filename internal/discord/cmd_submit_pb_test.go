package discord

import (
	"fmt"
	"testing"

	"osrs-events/internal/database"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"
)

func TestGetAttachmentOptionValue(t *testing.T) {
	data := discordgo.ApplicationCommandInteractionData{
		Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
			Attachments: map[string]*discordgo.MessageAttachment{
				"att-1": {ID: "att-1", URL: "https://example.com/proof.png"},
			},
		},
	}
	opt := &discordgo.ApplicationCommandInteractionDataOption{
		Name:  "attachment",
		Type:  discordgo.ApplicationCommandOptionAttachment,
		Value: "att-1",
	}

	attachment, err := getAttachmentOptionValue(data, opt)
	if err != nil {
		t.Fatalf("getAttachmentOptionValue() error = %v", err)
	}
	if want := "https://example.com/proof.png"; attachment.URL != want {
		t.Errorf("getAttachmentOptionValue().URL = %q, want %q", attachment.URL, want)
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

func TestPBCategoryAutocompleteQuery_FocusedCategoryOption(t *testing.T) {
	options := []*discordgo.ApplicationCommandInteractionDataOption{
		{Name: "attachment", Type: discordgo.ApplicationCommandOptionAttachment, Focused: false},
		{Name: "category", Type: discordgo.ApplicationCommandOptionString, Focused: true, Value: "duke"},
	}
	if got := pbCategoryAutocompleteQuery(options); got != "duke" {
		t.Errorf("pbCategoryAutocompleteQuery() = %q, want %q", got, "duke")
	}
}
