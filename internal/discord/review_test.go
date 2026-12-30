package discord

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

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
}

func (s *brokenStorage) Owns(string) bool { return false }

func (s *brokenStorage) PersistFromURL(ctx context.Context, name, url string) (string, error) {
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
		b.wantLogLines(t, "✅ <@owner> approved the PB **Vorkath** · 1:02.40 of <@owner>: no points, because points have not started yet.")
		b.react(t, "owner", pb.RejectEmoji, *rejected.ProofMessageID)
		b.wantLogLines(t, "❌ <@owner> rejected the PB **Vorkath** · 1:02.40 of <@user>.")
		for _, emoji := range []string{pb.ApproveEmoji, pb.RejectEmoji} {
			b.react(t, "owner", emoji, *own.ProofMessageID)
			b.react(t, "owner", emoji, *rejected.ProofMessageID)
		}
		b.wantLogLines(t)
		if got := b.discord.messages(t, proofsName); len(got) != 1 || !strings.HasPrefix(got[0].content, "✅ **Vorkath**") {
			t.Errorf("#pb-and-split-proofs = %+v, want one line", got)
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
		b.wantLogLines(t, "⚠️ The ✅ of <@owner> did not count for the PB **Vorkath** · 1:02.40 of <@user>: the screenshot could not be stored. "+
			"Try again later, or reject it with ❌. [Open the post]("+b.postLink(t, *first.ProofMessageID)+")")
		storage.broken = false
		b.react(t, "owner", pb.ApproveEmoji, *first.ProofMessageID)
		b.wantLogLines(t, "✅ <@owner> approved the PB **Vorkath** · 1:02.40 of <@user>: no points, because points have not started yet.")

		// The same time again is not faster.
		b.react(t, "owner", pb.ApproveEmoji, *second.ProofMessageID)
		isTakenOff(*second.ProofMessageID)
		b.wantLogLines(t, "⚠️ The ✅ of <@owner> did not count for the PB **Vorkath** · 1:02.40 of <@user>: the time is not faster any more than the PB they have now. "+
			"Reject it with ❌. [Open the post]("+b.postLink(t, *second.ProofMessageID)+")")
		if got := b.discord.messages(t, proofsName); len(got) != 2 || len(got[1].embeds) != 1 {
			t.Errorf("#pb-and-split-proofs = %+v, want the second proof to wait", got)
		}
		b.react(t, "owner", pb.RejectEmoji, *second.ProofMessageID)
		b.wantLogLines(t, "❌ <@owner> rejected the PB **Vorkath** · 1:02.40 of <@user>.")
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
		if len(got) != 1 || got[0].content != "✅ **Vorkath** · Zezima · 1:02.40 · [screenshot](<https://proofs.example/1.png>)" || len(got[0].embeds) != 0 {
			t.Errorf("#pb-and-split-proofs = %+v, want one line", got)
		}
	})
}

// Discord allows 5 changes in 5 seconds.
func TestManyApprovalsInARowAllShrink(t *testing.T) {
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
			if len(message.embeds) != 0 {
				t.Errorf("message %s still looks like it waits", message.id)
			}
		}
		if got := b.discord.takeAdminLog(); len(got) != len(proofs) {
			t.Errorf("%d lines in the admin log, want %d", len(got), len(proofs))
		}
	})
}
