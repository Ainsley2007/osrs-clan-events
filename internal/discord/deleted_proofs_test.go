package discord

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

// deletePost deletes a post in the proofs channel, as an admin does in Discord.
func (b *devBot) deletePost(t *testing.T, messageIDs ...string) {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	channel := b.discord.channelNamed(proofsName)
	before := len(channel.messages)
	channel.messages = slices.DeleteFunc(channel.messages, func(m *fakeMessage) bool { return slices.Contains(messageIDs, m.id) })
	if before-len(channel.messages) != len(messageIDs) {
		t.Fatalf("deleted %d posts, want %d", before-len(channel.messages), len(messageIDs))
	}
}

func (b *devBot) wantProof(t *testing.T, messageID string, status database.PBSubmissionStatus, reviewer string) {
	t.Helper()
	proof, err := b.findProof(t.Context(), "g1", messageID)
	if err != nil {
		t.Fatalf("findProof(%s): %v", messageID, err)
	}
	if proof.status() != status || proof.reviewer() != reviewer {
		t.Errorf("proof %s is %s by %q, want %s by %q", messageID, proof.status(), proof.reviewer(), status, reviewer)
	}
}

// pass waits until the hourly rounds of some time are over.
func pass(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestProofsWithDeletedPostsAreClosed(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		storage := &memoryStorage{map[string]bool{}}
		b.useStorage(t, storage)
		goneSplit := b.sendSplit(t, bram, "1.2b", "Twisted bow")
		gonePB := b.sendPB(t, ada, "vorkath", "01:00.00")
		kept := b.sendPB(t, ada, "vorkath", "01:00.00") // the same PB again
		b.deletePost(t, goneSplit, gonePB)
		private := len(b.discord.private)
		b.discord.takeAdminLog()

		pass(25 * time.Hour)
		b.wantLogLines(t,
			"🗑️ **2 proofs closed, because their posts were deleted**\n- **Drop split: Twisted bow** · 1.2B · <@12>\n- **Vorkath** · 01:00.00 · <@11>\n",
			"📋 **1 proof waits for an admin**\n- [Vorkath]("+b.postLink(t, kept)+")\n")
		b.wantProof(t, goneSplit, database.PBSubmissionRejected, database.SystemReviewerID)
		b.wantProof(t, gonePB, database.PBSubmissionRejected, database.SystemReviewerID)
		b.wantProof(t, kept, database.PBSubmissionPending, "")
		if got := slices.Sorted(maps.Keys(storage.stored)); !slices.Equal(got, []string{"2"}) {
			t.Errorf("stored screenshots = %q, want only that of the PB that waits", got)
		}
		if got := len(b.discord.private); got != private {
			t.Errorf("%d private messages, want none", got-private)
		}

		b.restart(t)
		pass(25 * time.Hour)
		b.wantLogLines(t, "📋 **1 proof waits for an admin**\n- [Vorkath]("+b.postLink(t, kept)+")\n")
		b.react(t, "owner", pb.ApproveEmoji, kept)
		b.wantTotals(t, map[string]int{ada: 3000, bram: 0})
	})
}

func TestOneProofWithADeletedPost(t *testing.T) {
	for want, send := range map[string]func(t *testing.T, b *devBot) string{
		"🗑️ **PB closed: Vorkath** · 01:00.00\n<@11>, <@12>\nIts post was deleted": func(t *testing.T, b *devBot) string {
			return b.sendPB(t, ada, "vorkath", "01:00.00", bram)
		},
		"🗑️ **Drop split closed** · 45M\n<@11>\nIts post was deleted": func(t *testing.T, b *devBot) string {
			return b.sendSplit(t, ada, "45m", "")
		},
	} {
		t.Run(want, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				b.deletePost(t, send(t, b))
				b.discord.takeAdminLog()
				pass(72 * time.Hour)
				b.wantLogLines(t, want)
			})
		})
	}
}

func TestOnlyAnUnknownMessageClosesAProof(t *testing.T) {
	for name, answer := range map[string]func(r *http.Request) (*http.Response, error){
		"no access":       func(r *http.Request) (*http.Response, error) { return fakeReply(r, 403, missingAccess, nil), nil },
		"unknown channel": func(r *http.Request) (*http.Response, error) { return fakeReply(r, 404, unknownChannel, nil), nil },
		"bare 404":        func(r *http.Request) (*http.Response, error) { return fakeReply(r, 404, "", nil), nil },
		"error":           func(r *http.Request) (*http.Response, error) { return fakeReply(r, 500, "", nil), nil },
		"rate limit": func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, 429, `{"message":"You are being rate limited.","retry_after":4,"global":false}`, nil), nil
		},
		"no answer": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				posts := []string{b.sendPB(t, ada, "vorkath", "01:00.00"), b.sendSplit(t, ada, "45m", "Bow")}
				b.deletePost(t, posts...)
				b.discord.takeAdminLog()
				channelID := b.guild(t).PBProofsChannelID
				b.setIntercept(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet || !isFor(r, channelID) {
						return nil, nil
					}
					return answer(r)
				})
				pass(25*time.Hour + 5*time.Minute)
				b.wantLogLines(t, "📋 **2 proofs wait for an admin**\n- [Vorkath]("+b.postLink(t, posts[0])+")\n- [Drop split: Bow]("+b.postLink(t, posts[1])+")\n")
				for _, post := range posts {
					b.wantProof(t, post, database.PBSubmissionPending, "")
				}
			})
		})
	}
}

func TestClosedProofsAreToldLaterIfTheLogChannelFails(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		gone, kept := b.sendPB(t, ada, "vorkath", "01:00.00"), b.sendSplit(t, ada, "45m", "Bow")
		b.deletePost(t, gone)
		b.discord.takeAdminLog()
		b.failLines(http.StatusInternalServerError, "", 1)
		pass(25 * time.Hour)
		b.wantLogLines(t)
		b.restart(t)
		pass(time.Hour)
		b.wantLogLines(t, "🗑️ **PB closed: Vorkath** · 01:00.00\n<@11>\nIts post was deleted",
			"📋 **1 proof waits for an admin**\n- [Drop split: Bow]("+b.postLink(t, kept)+")\n")
		b.wantProof(t, gone, database.PBSubmissionRejected, database.SystemReviewerID)
	})
}

func TestReviewAtTheMomentOfClosingStays(t *testing.T) {
	for _, emoji := range []string{pb.ApproveEmoji, pb.RejectEmoji} {
		t.Run(emoji, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				post := b.sendPB(t, ada, "vorkath", "01:00.00")
				channelID := b.guild(t).PBProofsChannelID
				b.deletePost(t, post)
				clicked := false
				b.setIntercept(func(r *http.Request) (*http.Response, error) {
					if r.Method == http.MethodGet && isFor(r, channelID) && !clicked {
						clicked = true // the bot has found the proof waiting and now looks for its post
						b.review("g1", channelID, post, "owner", emoji)
					}
					return nil, nil
				})
				pass(25 * time.Hour)
				if !clicked {
					t.Fatal("the bot did not look for the post")
				}
				status, points := database.PBSubmissionAccepted, 3000
				if emoji == pb.RejectEmoji {
					status, points = database.PBSubmissionRejected, 0
				}
				b.wantProof(t, post, status, "owner")
				b.wantTotals(t, map[string]int{ada: points})
				if got := strings.Join(b.discord.takeAdminLog(), "\n"); strings.Contains(got, "🗑️") || strings.Contains(got, "📋") {
					t.Errorf("admin log = %q, want only the review", got)
				}
			})
		})
	}
}

// The click comes while the bot tells the admins that it closes the proof.
func TestClickWhileAProofIsClosedPaysNothing(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "vorkath", "01:00.00")
		b.deletePost(t, post)
		b.discord.takeAdminLog()
		clicked := false
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost && isFor(r, "logs") && !clicked {
				clicked = true
				b.clickAll(t, pb.ApproveEmoji, post)
				time.Sleep(time.Second)
			}
			return nil, nil
		})
		pass(25 * time.Hour)
		b.wg.Wait()
		b.wantLogLines(t, "🗑️ **PB closed: Vorkath** · 01:00.00\n<@11>\nIts post was deleted")
		b.wantProof(t, post, database.PBSubmissionRejected, database.SystemReviewerID)
		b.wantTotals(t, map[string]int{ada: 0})
	})
}

// If Discord is slow, the bot cannot look at all posts in its time.
func TestManyDeletedPostsGiveOneMessage(t *testing.T) {
	for _, slow := range []bool{false, true} {
		t.Run(fmt.Sprintf("slow %v", slow), func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				var posts []string
				for range 30 {
					posts = append(posts, *b.addProofOf(t, ada, time.Now()).ProofMessageID)
				}
				b.deletePost(t, posts...)
				b.discord.takeAdminLog()
				channelID := b.guild(t).PBProofsChannelID
				b.setIntercept(func(r *http.Request) (*http.Response, error) {
					if slow && r.Method == http.MethodGet && isFor(r, channelID) {
						time.Sleep(7 * time.Second)
					}
					return nil, r.Context().Err()
				})
				b.stop() // the test calls Remind itself
				pass(25 * time.Hour)
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				began := time.Now()
				b.proofReminder.Remind(ctx, "g1")
				if took := time.Since(began); took > 70*time.Second {
					t.Errorf("the reminder took %s", took)
				}
				closed := 0
				for _, post := range posts {
					proof, err := b.findProof(t.Context(), "g1", post)
					if err != nil {
						t.Fatal(err)
					}
					if proof.status() == database.PBSubmissionRejected {
						closed++
					}
				}
				got := b.discord.takeAdminLog()
				want := []string{fmt.Sprintf("🗑️ **%d proofs closed", closed)}
				if slow {
					want = append(want, fmt.Sprintf("📋 **%d proofs wait for an admin**", len(posts)-closed))
				}
				if closed == 0 || slow == (closed == len(posts)) || len(got) != len(want) {
					t.Fatalf("%d closed, admin log = %q, want %q", closed, got, want)
				}
				for i := range want {
					wantContains(t, "admin log", got[i], want[i])
				}
			})
		})
	}
}

func TestProofsOfADeletedChannelAreClosed(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "vorkath", "01:00.00")
		old := b.guild(t).PBProofsChannelID
		b.discord.mu.Lock()
		b.discord.delete(old)
		b.discord.mu.Unlock()
		b.mustInitialize(t)
		if b.guild(t).PBProofsChannelID == old {
			t.Fatal("the bot made no new channel")
		}
		b.discord.takeAdminLog()
		pass(25 * time.Hour)
		b.wantLogLines(t, "🗑️ **PB closed: Vorkath** · 01:00.00\n<@11>\nIts post was deleted")
		b.wantProof(t, post, database.PBSubmissionRejected, database.SystemReviewerID)
	})
}
