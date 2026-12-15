package discord

import (
	"strings"
	"testing"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

func TestBuildQuickLinksEmbed_ClickableGroupTitlesAndBullets(t *testing.T) {
	groups := []*pbCategoryGroup{
		submissionRulesGroup(),
		{
			Name:  "Minigames",
			Order: 1,
			Categories: []*database.PBCategory{
				{DisplayName: "The Inferno"},
				{DisplayName: "Fight Caves"},
			},
		},
	}
	messageIDs := map[string]string{
		pb.SubmissionRulesGroupName: "msg-rules",
		"Minigames":                 "msg-minigames",
	}

	embed := buildQuickLinksEmbed("g1", "ch1", groups, messageIDs)
	if embed.Title != QuickLinksEmbedTitle {
		t.Errorf("buildQuickLinksEmbed().Title = %q, want %q", embed.Title, QuickLinksEmbedTitle)
	}
	if len(embed.Fields) != 2 {
		t.Fatalf("buildQuickLinksEmbed() has %d fields, want 2", len(embed.Fields))
	}

	rules := embed.Fields[0]
	if rules.Name != quickLinksHiddenFieldName {
		t.Errorf("buildQuickLinksEmbed().Fields[0].Name = %q, want %q", rules.Name, quickLinksHiddenFieldName)
	}
	rulesLink := "[Submission Rules](https://discord.com/channels/g1/ch1/msg-rules)"
	if rules.Value != rulesLink {
		t.Errorf("buildQuickLinksEmbed().Fields[0].Value = %q, want %q", rules.Value, rulesLink)
	}
	if strings.Contains(rules.Value, "View section") {
		t.Errorf("buildQuickLinksEmbed().Fields[0].Value = %q, want no \"View section\" label", rules.Value)
	}

	minigames := embed.Fields[1]
	if !strings.HasPrefix(minigames.Value, "[Minigames](https://discord.com/channels/g1/ch1/msg-minigames)") {
		t.Errorf("buildQuickLinksEmbed().Fields[1].Value = %q, want it to start with a link to the Minigames message", minigames.Value)
	}
	if !strings.Contains(minigames.Value, "• The Inferno") || !strings.Contains(minigames.Value, "• Fight Caves") {
		t.Errorf("buildQuickLinksEmbed().Fields[1].Value = %q, want bullets for The Inferno and Fight Caves", minigames.Value)
	}
}
