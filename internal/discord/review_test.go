package discord

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/proofstorage"
)

// react adds a reaction to a post in #pb-and-split-proofs and waits for what it does.
func (b *devBot) react(t *testing.T, user, emoji, messageID string) {
	t.Helper()
	b.messageReactionAdd(b.session, &discordgo.MessageReactionAdd{MessageReaction: &discordgo.MessageReaction{
		GuildID: "g1", ChannelID: b.guild(t).PBProofsChannelID, MessageID: messageID, UserID: user, Emoji: discordgo.Emoji{Name: emoji},
	}})
	b.wg.Wait()
}

// wantLogLines checks the messages without a title in the log channel.
func (b *devBot) wantLogLines(t *testing.T, lines ...string) {
	t.Helper()
	var want []string
	for _, line := range lines {
		want = append(want, " "+line)
	}
	b.wantAdminLog(t, want...)
}

// brokenStorage cannot store a screenshot as long as it is broken.
type brokenStorage struct {
	proofstorage.OriginalLinks
	broken bool
	tooBig bool
}

func (s *brokenStorage) Owns(string) bool { return false }

func (s *brokenStorage) PersistFromURL(ctx context.Context, name, url string) (string, error) {
	if s.tooBig {
		return "", fmt.Errorf("%w: %w", proofstorage.ErrUnavailableProof, proofstorage.ErrTooBig)
	}
	if s.broken {
		return "", proofstorage.ErrUnavailableProof
	}
	return s.OriginalLinks.PersistFromURL(ctx, name, url)
}

func (b *devBot) postLink(t *testing.T, messageID string) string {
	t.Helper()
	return "https://discord.com/channels/g1/" + b.guild(t).PBProofsChannelID + "/" + messageID
}

func TestReviewIsInTheAdminLog(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.skipRanksLine(t)
		b.mustInitialize(t)
		b.discord.takeAdminLog()
		own, rejected := b.addProofOf(t, "owner", time.Now()), b.addProof(t, time.Now())
		b.react(t, "user", pb.ApproveEmoji, *own.ProofMessageID) // not an admin
		b.wantLogLines(t)
		b.react(t, "owner", pb.ApproveEmoji, *own.ProofMessageID)
		b.wantLogLines(t, "✅ **PB approved: Vorkath** · 1:02.40\n<@owner>: no points, they have not started yet\nApproved by <@owner>")
		b.react(t, "owner", pb.RejectEmoji, *rejected.ProofMessageID)
		b.wantLogLines(t, "❌ **PB rejected: Vorkath** · 1:02.40\n<@user>\nRejected by <@owner>")
		for _, emoji := range []string{pb.ApproveEmoji, pb.RejectEmoji} {
			b.react(t, "owner", emoji, *own.ProofMessageID)
			b.react(t, "owner", emoji, *rejected.ProofMessageID)
		}
		b.wantLogLines(t)
		if got := b.discord.messages(t, proofsName); len(got) != 1 || got[0].waits() {
			t.Errorf("#pb-and-split-proofs = %+v, want one finished post", got)
		}
	})
}

func TestReviewThatDoesNotCountSaysWhy(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		storage := &brokenStorage{broken: true}
		b.proofStore = storage
		b.start(t)
		b.skipRanksLine(t)
		b.mustInitialize(t)
		b.discord.takeAdminLog()
		first, second := b.addProof(t, time.Now()), b.addProof(t, time.Now())
		isTakenOff := func(messageID string) {
			t.Helper()
			b.discord.mu.Lock()
			defer b.discord.mu.Unlock()
			if last := b.discord.changes[len(b.discord.changes)-1]; !strings.HasPrefix(last, http.MethodDelete) || !strings.HasSuffix(last, "/messages/"+messageID+"/reactions/✅/owner") {
				t.Errorf("last change = %q, want the reaction taken off", last)
			}
		}

		b.react(t, "owner", pb.ApproveEmoji, *first.ProofMessageID)
		isTakenOff(*first.ProofMessageID)
		b.wantLogLines(t, "⚠️ **Not approved: Vorkath** · 1:02.40\nThe screenshot could not be stored. Try again later, or reject it with ❌\n[Open the post]("+b.postLink(t, *first.ProofMessageID)+")")
		storage.broken = false
		b.react(t, "owner", pb.ApproveEmoji, *first.ProofMessageID)
		b.wantLogLines(t, "✅ **PB approved: Vorkath** · 1:02.40\n<@user>: no points, they have not started yet\nApproved by <@owner>")

		// The same time again is not faster.
		b.react(t, "owner", pb.ApproveEmoji, *second.ProofMessageID)
		isTakenOff(*second.ProofMessageID)
		b.wantLogLines(t, "⚠️ **Not approved: Vorkath** · 1:02.40\n<@user> has a faster PB already. Reject it with ❌\n[Open the post]("+b.postLink(t, *second.ProofMessageID)+")")
		if got := b.discord.messages(t, proofsName); len(got) != 2 || !got[1].waits() {
			t.Errorf("#pb-and-split-proofs = %+v, want the second proof to wait", got)
		}
		b.react(t, "owner", pb.RejectEmoji, *second.ProofMessageID)
		b.wantLogLines(t, "❌ **PB rejected: Vorkath** · 1:02.40\n<@user>\nRejected by <@owner>")
	})
}

// The bot stopped after the decision and before the post changed.
func TestClickFinishesAReviewThatBrokeOff(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		approved, rejected := b.addProof(t, time.Now()), b.addProof(t, time.Now())
		if _, err := b.pbService.HandleApproval(t.Context(), "g1", *approved.ProofMessageID, "owner"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.pbService.HandleRejection(t.Context(), "g1", *rejected.ProofMessageID, "owner"); err != nil {
			t.Fatal(err)
		}
		b.restart(t)
		b.react(t, "owner", pb.ApproveEmoji, *approved.ProofMessageID)
		b.react(t, "owner", pb.RejectEmoji, *rejected.ProofMessageID)
		got := b.discord.messages(t, proofsName)
		if len(got) != 1 || got[0].waits() || got[0].embeds[0].Title != "✅ Vorkath · 1:02.40" || got[0].embeds[0].Description != "Zezima" {
			t.Errorf("#pb-and-split-proofs = %+v, want one finished post", got)
		}
	})
}

// Discord allows 5 changes in 5 seconds.
func TestManyApprovalsInARowAreAllFinished(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		var proofs []*database.PBSubmission
		for i := range 30 {
			proofs = append(proofs, b.addProofOf(t, fmt.Sprintf("m%d", i), time.Now()))
		}
		b.discord.takeAdminLog()
		channelID := b.guild(t).PBProofsChannelID
		var mu sync.Mutex
		var edits []time.Time
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPatch || !strings.Contains(r.URL.Path, "/channels/"+channelID+"/messages/") {
				return nil, nil
			}
			mu.Lock()
			defer mu.Unlock()
			edits = slices.DeleteFunc(edits, func(at time.Time) bool { return time.Since(at) >= 5*time.Second })
			if len(edits) >= 5 {
				return fakeReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":4,"global":false}`, nil), nil
			}
			edits = append(edits, time.Now())
			return nil, nil
		}
		b.discord.mu.Unlock()
		for _, proof := range proofs {
			b.wg.Go(func() { b.review("g1", channelID, *proof.ProofMessageID, "owner", pb.ApproveEmoji) })
		}
		b.wg.Wait()
		synctest.Wait()
		for _, message := range b.discord.messages(t, proofsName) {
			if message.waits() {
				t.Errorf("message %s still looks like it waits", message.id)
			}
		}
		if got := b.discord.takeAdminLog(); len(got) != len(proofs) {
			t.Errorf("%d lines in the admin log, want %d", len(got), len(proofs))
		}
	})
}

func TestScreenshotsStayWithTheirPosts(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		storage := &memoryStorage{map[string]bool{}}
		b.useStorage(t, storage)
		wantStored := func(want ...string) {
			t.Helper()
			if got := slices.Sorted(maps.Keys(storage.stored)); !slices.Equal(got, want) {
				t.Errorf("stored screenshots = %q, want %q", got, want)
			}
		}
		older := b.sendPB(t, ada, "vorkath", "01:00.00")
		b.react(t, "owner", pb.ApproveEmoji, older)
		b.react(t, "owner", pb.ApproveEmoji, b.sendPB(t, ada, "vorkath", "00:50.00"))
		wantStored("1", "2")
		b.wantApproved(t, older, "✅ Vorkath · 01:00.00\nAda · 🥇 +3,000 points")
		rejected := b.sendPB(t, ada, "vorkath", "00:40.00")
		wantStored("1", "2", "3")
		b.react(t, "owner", pb.RejectEmoji, rejected)
		wantStored("1", "2")
	})
}

// setPost makes a post look like the version before made it.
func (b *devBot) setPost(messageID, content string, embeds ...*discordgo.MessageEmbed) {
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	for _, message := range b.discord.channelNamed(proofsName).messages {
		if message.id == messageID {
			message.content, message.embeds = content, embeds
			if len(embeds) == 0 {
				message.reactions = 0
			}
		}
	}
}

func TestPostsOfTheVersionBefore(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		approvedPB, rejectedPB := b.sendPB(t, ada, "vorkath", "01:00.00"), b.sendPB(t, bram, "vorkath", "01:10.00")
		approvedSplit, rejectedSplit := b.sendSplit(t, ada, "45m", "Bow"), b.sendSplit(t, bram, "45m", "Bow")
		finishedPB, finishedSplit := b.sendPB(t, cleo, "vorkath", "01:20.00"), b.sendSplit(t, cleo, "45m", "Bow")
		for _, post := range []string{approvedPB, rejectedPB} {
			b.setPost(post, "", &discordgo.MessageEmbed{Title: "PB Submission Review", Description: "**Submission ID:** `1`", Image: &discordgo.MessageEmbedImage{URL: screenshot}})
		}
		for _, post := range []string{approvedSplit, rejectedSplit} {
			b.setPost(post, "", &discordgo.MessageEmbed{Title: "Drop Split Review", Image: &discordgo.MessageEmbedImage{URL: screenshot}})
		}
		b.react(t, "owner", pb.ApproveEmoji, finishedPB)
		b.react(t, "owner", pb.ApproveEmoji, finishedSplit)
		b.setPost(finishedPB, "✅ old line of a PB")
		b.setPost(finishedSplit, "✅ old line of a split")

		b.react(t, "owner", pb.ApproveEmoji, approvedPB)
		b.react(t, "owner", pb.ApproveEmoji, approvedSplit)
		b.react(t, "owner", pb.RejectEmoji, rejectedPB)
		b.react(t, "owner", pb.RejectEmoji, rejectedSplit)
		b.wantApproved(t, approvedPB, "✅ Vorkath · 01:00.00\nAda · 🥇 +3,000 points")
		b.wantApproved(t, approvedSplit, "✅ Drop split: Bow · 45M\nAda · +1,000 points")

		b.discord.takeAdminLog()
		for _, emoji := range []string{pb.ApproveEmoji, pb.RejectEmoji} {
			b.react(t, "owner", emoji, finishedPB)
			b.react(t, "owner", emoji, finishedSplit)
		}
		b.wantLogLines(t)
		var old []string
		for _, post := range b.discord.messages(t, proofsName) {
			if len(post.embeds) == 0 {
				old = append(old, post.content)
			}
		}
		if want := []string{"✅ old line of a PB", "✅ old line of a split"}; len(b.discord.messages(t, proofsName)) != 4 || !slices.Equal(old, want) {
			t.Errorf("finished posts of the version before = %q, want %q", old, want)
		}
		b.wantTotals(t, map[string]int{ada: 4000, bram: 0, cleo: 4000})
	})
}

func TestColorsOfReviews(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		approved, rejected, slower := b.sendPB(t, ada, "vorkath", "01:00.00"), b.sendSplit(t, ada, "45m", ""), b.sendPB(t, ada, "vorkath", "01:10.00")
		b.discord.takeAdminLog()
		b.react(t, "owner", pb.ApproveEmoji, approved)
		b.react(t, "owner", pb.RejectEmoji, rejected)
		b.react(t, "owner", pb.ApproveEmoji, slower)
		b.discord.mu.Lock()
		defer b.discord.mu.Unlock()
		if want := []int{0x57F287, 0xED4245, 0xED4245}; !slices.Equal(b.discord.colors, want) {
			t.Errorf("colors = %#x, want %#x", b.discord.colors, want)
		}
	})
}

// finishedLooks are what the posts of approved proofs look like in every version
// that ran on a server. Whoever changes the look adds the one before to this list.
var finishedLooks = map[string]struct {
	content string
	card    *discordgo.MessageEmbed
}{
	"first version, a card": {card: &discordgo.MessageEmbed{
		Title: "PB Submission Reviewed",
		Description: "**Status:** Reviewed (Accepted)\n**Result:** Accepted and applied as fastest PB.\n\n**Category:** Vorkath\n**Players:** Ada\n" +
			"**Time:** 01:00.00\n**Submission ID:** `1`\n**Reviewed by:** admin",
		Color:  0x22C55E,
		Footer: &discordgo.MessageEmbedFooter{Text: "Review finalized"},
		Image:  &discordgo.MessageEmbedImage{URL: screenshot},
	}},
	"one line without a card": {content: "✅ **Vorkath** · 01:00.00 · Ada · 🥇 +3,000 points"},
	"this version":            {card: approvedCard("Vorkath · 01:00.00", "Ada", "🥇 +3,000 points", screenshot)},
}

func TestClickOnAFinishedPostOfEveryVersion(t *testing.T) {
	for name, look := range finishedLooks {
		for _, emoji := range []string{pb.ApproveEmoji, pb.RejectEmoji} {
			t.Run(name+" "+emoji, func(t *testing.T) {
				runProofs(t, func(t *testing.T, b *devBot) {
					post := b.sendPB(t, ada, "vorkath", "01:00.00")
					if _, err := b.pbService.HandleApproval(t.Context(), "g1", post, "owner"); err != nil {
						t.Fatal(err)
					}
					var cards []*discordgo.MessageEmbed
					if look.card != nil {
						cards = append(cards, look.card)
					}
					b.setPost(post, look.content, cards...)
					b.discord.mu.Lock()
					b.discord.channelNamed(proofsName).messages[0].reactions = 0
					changes := len(b.discord.changes)
					b.discord.mu.Unlock()
					b.discord.takeAdminLog()

					b.react(t, "owner", emoji, post)
					b.wantLogLines(t)
					b.wantTotals(t, map[string]int{ada: 3000})
					got := b.discord.messages(t, proofsName)
					if len(got) != 1 || got[0].content != look.content {
						t.Fatalf("posts = %+v, want the finished one as it was", got)
					}
					if diff := cmp.Diff(cards, got[0].embeds); diff != "" {
						t.Errorf("card (-want +got):\n%s", diff)
					}
					b.discord.mu.Lock()
					defer b.discord.mu.Unlock()
					if changed := b.discord.changes[changes:]; len(changed) != 0 {
						t.Errorf("changes on Discord = %q, want none", changed)
					}
				})
			})
		}
	}
}

func TestReviewTexts(t *testing.T) {
	split := proofLabels{kind: "Drop split", value: "45M", names: "<@11>", owner: "<@11>"}
	named := split
	named.name = "Bow_*"
	for _, tt := range []struct{ got, want string }{
		{approvedText(split, "<@11>: +1,000 points", "", false), "✅ **Drop split approved** · 45M\n<@11>: +1,000 points\nApproved by the bot"},
		{rejectedText(named, "13", false), "❌ **Drop split rejected: Bow\\_\\*** · 45M\n<@11>\nRejected by <@13>"},
		{notCountedText(pb.RejectEmoji, split, database.ErrPBSubmissionNotPending, "link"), "⚠️ **Not rejected: Drop split** · 45M\nIt was reviewed already\n[Open the post](link)"},
		{notCountedText(pb.ApproveEmoji, proofLabels{}, errors.New("disk full"), "link"), "⚠️ **Not approved**\nSomething went wrong in the bot. Try again\n[Open the post](link)"},
		{earlierPoints([]database.MemberAward{{ProofMember: database.ProofMember{DiscordUserID: "11"}}, {ProofMember: database.ProofMember{DiscordUserID: "12"}}}), "<@11>, <@12>: no points"},
		{proofReminderText(&database.Guild{GuildID: "g1", PBProofsChannelID: "c"}, []waitingProof{{title: "COX Trio", messageID: "m"}}), "📋 **1 proof waits for an admin**\n- [COX Trio](https://discord.com/channels/g1/c/m)\n"},
	} {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}
