package discord

import (
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/pb"
)

// Every category of the bot is in one of these two, so that whoever adds one
// has to say whether it is for a team.
var (
	teamCategories = []string{"cox_trio", "cox_cm_trio", "toa_expert_400_4man", "tfa_duo", "tfa_trio", "tfa_4man", "tfa_5man"}
	soloCategories = []string{
		"inferno", "fortis_colosseum", "fight_caves",
		"duke_sucellus", "duke_sucellus_awakened", "the_leviathan", "the_leviathan_awakened", "vardorvis", "vardorvis_awakened", "the_whisperer", "the_whisperer_awakened",
		"corrupted_gauntlet", "demonic_brutus", "doom_of_mokhaiotl", "gauntlet", "maggot_king", "phosanis_nightmare", "yama",
		"alchemical_hydra", "araxxor", "grotesque_guardians", "phantom_muspah", "vorkath", "zulrah",
		"cox_solo", "cox_cm_solo", "toa_expert_300_solo", "toa_expert_500_solo",
	}
)

func TestTeamPBWithoutTeammatesGivesAWarning(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		categories, err := b.store.ActivePBCategories(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(categories) != len(teamCategories)+len(soloCategories) {
			t.Errorf("the bot has %d categories and this test %d", len(categories), len(teamCategories)+len(soloCategories))
		}
		timeText := "01:00.00"
		send := func(slug string, teammates ...string) (post, card string, answer string) {
			t.Helper()
			options := []*discordgo.ApplicationCommandInteractionDataOption{textOption("category", slug), screenshotOption(), textOption("time", timeText)}
			if len(teammates) > 0 {
				options = append(options, textOption("teammates", tags(teammates...)))
			}
			answer = b.command(ada, "submit-pb", options...)
			posts := b.discord.messages(t, proofsName)
			last := posts[len(posts)-1]
			return last.id, last.embeds[0].Description, answer
		}
		const toSender = "\n⚠️ No teammates tagged, so only you get points. Forgot them? Send it in again"
		for _, category := range categories {
			isTeam := slices.Contains(teamCategories, category.Slug)
			if !isTeam && !slices.Contains(soloCategories, category.Slug) {
				t.Errorf("is %s a category for a team? Add it to this test", category.Slug)
			}
			post, card, answer := send(category.Slug)
			want := "Ada"
			if isTeam {
				want = "Ada\n⚠️ No teammates tagged"
			}
			if card != want || strings.HasSuffix(answer, toSender) != isTeam || strings.Contains(answer, "⚠️") != isTeam {
				t.Errorf("%s without teammates: post %q and answer %q", category.Slug, card, answer)
			}
			if isTeam {
				b.react(t, "owner", pb.ApproveEmoji, post)
				if got := b.discord.messages(t, proofsName); got[len(got)-1].waits() || strings.Contains(got[len(got)-1].embeds[0].Description, "⚠️") {
					t.Errorf("%s after the approval: %+v", category.Slug, got[len(got)-1].embeds[0])
				}
			}
		}
		timeText = "00:59.00"
		if _, card, answer := send("tfa_duo", bram); card != "Ada, Bram" || strings.Contains(answer, "⚠️") {
			t.Errorf("with a teammate: post %q and answer %q", card, answer)
		}
	})
}

func TestATeammateThatIsNotReallyTagged(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		submit := func(teammates string) string {
			return b.command(ada, "submit-pb", textOption("category", "tfa_4man"), screenshotOption(), textOption("time", "01:00.00"), textOption("teammates", teammates))
		}
		for _, teammates := range []string{
			"<@12> @Cleo", "Cleo <@12>", "<@12>, 77", "<@12> <@&99>", "<@12> @", "<@12>Élise", "<@12> and Andy", "Cleo",
		} {
			if got := submit(teammates); got != "❌ Not sent in: tag your teammates with @" {
				t.Errorf("answer to %q = %q, want a refusal", teammates, got)
			}
		}
		if posts := b.discord.messages(t, proofsName); len(posts) != 0 {
			t.Errorf("%d posts, want none", len(posts))
		}
		for _, teammates := range []string{"<@12> and <@13>, <@14>", "With <@12>,<@!13> EN <@14>", "<@12>and<@13> & <@14>.", "<@12> + <@13> / <@14> 🎉"} {
			wantContains(t, "answer to "+teammates, submit(teammates), "Your PB awaits admin approval", "Ada, Bram, Cleo, Dirk")
		}
	})
}
