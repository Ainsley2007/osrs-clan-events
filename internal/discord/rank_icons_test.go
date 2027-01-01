package discord

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
	"osrs-events/internal/ranks"
)

const emojiPath = "/applications/bot/emojis"

// answerEmojis keeps the emojis of the application, with Discord's rules.
func (d *fakeDiscord) answerEmojis(method string, body []byte) (int, string) {
	if method == http.MethodGet {
		return http.StatusOK, asJSON(map[string]any{"items": append([]*discordgo.Emoji{}, d.emojis...)})
	}
	var sent struct{ Name, Image string }
	_ = json.Unmarshal(body, &sent)
	png, isPNG := strings.CutPrefix(sent.Image, "data:image/png;base64,")
	picture, err := base64.StdEncoding.DecodeString(png)
	taken := slices.ContainsFunc(d.emojis, func(e *discordgo.Emoji) bool { return e.Name == sent.Name })
	if method != http.MethodPost || !isPNG || err != nil || taken || !regexp.MustCompile(`^\w{2,32}$`).MatchString(sent.Name) {
		return http.StatusBadRequest, `{"message":"Invalid Form Body","code":50035}`
	}
	emoji := &discordgo.Emoji{ID: d.newID(), Name: sent.Name, Available: true}
	d.emojis = append(d.emojis, emoji)
	d.emojiPictures[emoji.ID] = picture
	return http.StatusCreated, asJSON(emoji)
}

// startIcons makes the icons, as when Discord tells that the bot is connected.
func (b *devBot) startIcons() {
	b.ranks.icons.start()
	time.Sleep(5 * time.Second)
	synctest.Wait()
}

// icon returns how a message shows the newest emoji with the picture of a rank.
func (b *devBot) icon(t *testing.T, name string) string {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	rank := ranks.All[slices.IndexFunc(ranks.All, func(r ranks.Rank) bool { return r.Name == name })]
	png, err := rank.PNG()
	if err != nil {
		t.Fatal(err)
	}
	for _, emoji := range slices.Backward(b.discord.emojis) {
		if bytes.Equal(b.discord.emojiPictures[emoji.ID], png) {
			return "<:" + emoji.Name + ":" + emoji.ID + ">"
		}
	}
	t.Fatalf("no emoji has the picture of %s", name)
	return ""
}

func (b *devBot) wantEmojis(t *testing.T, want int) {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	if got := len(b.discord.emojis); got != want {
		t.Errorf("the bot has %d emojis, want %d", got, want)
	}
}

// twoNewRanks gives two members a new rank and returns the message about them.
func (b *devBot) twoNewRanks(t *testing.T) string {
	t.Helper()
	b.pay(t, "user", 40_000)
	b.pay(t, "cleo", 13_000)
	letSchedulerRun()
	posts := b.discord.rankPosts(t)
	if len(posts) == 0 {
		t.Fatal("no message about the new ranks")
	}
	return posts[len(posts)-1].embeds[0].Description
}

func twoRanksText(ruby, emerald string) string {
	return "Give them in the game:\n\n" + ruby + "**Ruby**\n`Zezima` <@user>\n\n" + emerald + "**Emerald**\n`Acc cleo` <@cleo>"
}

// captureLog collects the program log until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &out
}

func TestRankIconsInTheMessages(t *testing.T) {
	runPaying(t, func(t *testing.T, b *devBot) {
		b.member(t, "cleo", 0)
		b.startOfMinute(t)
		b.startIcons()
		b.wantEmojis(t, len(ranks.All))
		if got, want := b.twoNewRanks(t), twoRanksText(b.icon(t, "Ruby")+" ", b.icon(t, "Emerald")+" "); got != want {
			t.Errorf("message = %q\nwant %q", got, want)
		}

		title, text, _ := b.rank(t, "user")
		if want := "35,000 to go to " + b.icon(t, "Diamond") + " **Diamond**\n"; title != "Your rank: Ruby" || !strings.Contains(text, want) {
			t.Errorf("My rank = %q\n%s\nwant the line %q", title, text, want)
		}
		b.member(t, "top", 5_000_000)
		if _, text, _ := b.rank(t, "top"); !strings.HasPrefix(text, "**5,000,000 points**\nYou have the highest rank\n\n") || strings.Contains(text, "<:") {
			t.Errorf("My rank at the highest rank = %q, want no icon", text)
		}
	})
}

func TestRankIconsAreMadeOnce(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		if err := b.store.SaveGuild(t.Context(), &database.Guild{GuildID: "g2"}); err != nil {
			t.Fatal(err)
		}
		made := 0
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, emojiPath) {
				made++
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		b.startIcons()
		b.startIcons() // as after a new connection
		b.restart(t)
		b.startIcons()
		if made != len(ranks.All) {
			t.Errorf("the bot made %d emojis in two servers and two starts, want %d", made, len(ranks.All))
		}

		b.discord.mu.Lock()
		b.discord.emojis = slices.Delete(b.discord.emojis, 3, 4) // by hand, in the developer portal
		b.discord.mu.Unlock()
		b.restart(t)
		b.startIcons()
		b.wantEmojis(t, len(ranks.All))
		if made != len(ranks.All)+1 {
			t.Errorf("the bot made %d emojis after one was deleted, want only that one again", made-len(ranks.All))
		}
	})
}

func TestAnotherPictureGivesANewIcon(t *testing.T) {
	realPictures, realRanks := ranks.Pictures, slices.Clone(ranks.All)
	t.Cleanup(func() { ranks.Pictures, ranks.All = realPictures, realRanks })
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "cleo", 0)
		b.member(t, "bram", 0)
		b.startOfMinute(t)
		b.startIcons()
		oldRuby := b.icon(t, "Ruby")
		first := b.twoNewRanks(t)

		b.stop()
		changed := fstest.MapFS{}
		for _, rank := range ranks.All {
			data, err := fs.ReadFile(realPictures, "pictures/"+rank.Picture)
			if err != nil {
				t.Fatal(err)
			}
			changed["pictures/"+rank.Picture] = &fstest.MapFile{Data: data}
		}
		changed["pictures/3.png"].Data = append(changed["pictures/3.png"].Data, 0)
		ranks.Pictures = changed
		ranks.All[1].Name = "Green Gem"
		b.start(t)
		b.startIcons()
		b.wantEmojis(t, len(ranks.All)+2) // another picture, and another name
		if icon := b.icon(t, "Green Gem"); !strings.HasPrefix(icon, "<:Green_Gem_") {
			t.Errorf("the icon of Green Gem = %s", icon)
		}
		if newRuby := b.icon(t, "Ruby"); newRuby == oldRuby {
			t.Error("the new picture has no emoji of its own")
		}
		b.pay(t, "cleo", 27_000)
		b.pay(t, "bram", 40_000)
		letSchedulerRun()
		posts := b.discord.rankPosts(t)
		if got := posts[len(posts)-1].embeds[0].Description; !strings.Contains(got, "\n\n"+b.icon(t, "Ruby")+" **Ruby**\n") {
			t.Errorf("new message = %q, want the new icon", got)
		}
		if got := posts[0].embeds[0].Description; got != first || !strings.Contains(got, oldRuby) {
			t.Errorf("old message = %q, want it with the old icon", got)
		}
	})
}

// Whatever goes wrong with the emojis, the messages come as always, the program
// log tells it once, and the icons come later without a restart.
func TestNoIconsYet(t *testing.T) {
	const slowDown = `{"message":"You are being rate limited.","retry_after":1800,"global":false}`
	isMake := func(r *http.Request) bool { return r.Method == http.MethodPost }
	for _, tt := range []struct {
		name    string
		fails   func(r *http.Request) bool // of the requests for emojis
		trouble func(r *http.Request) (*http.Response, error)
		log     string
	}{
		{"list refused", func(*http.Request) bool { return true }, func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusForbidden, missingAccess, nil), nil
		}, "load the emojis of the bot: Missing Access"},
		{"all refused", isMake, func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusBadRequest, `{"message":"Maximum number of emojis reached","code":30008}`, nil), nil
		}, "make the icon of Sapphire: Maximum number of emojis reached"},
		{"no answer", func(*http.Request) bool { return true }, func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}, "no answer from Discord"},
		{"rate limit", isMake, func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusTooManyRequests, slowDown, nil), nil
		}, "Discord asks the bot to slow down"},
		{"rate limit with headers", isMake, func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusTooManyRequests, slowDown, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset-After": "1800"}), nil
		}, "Discord asks the bot to slow down"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runPaying(t, func(t *testing.T, b *devBot) {
				b.member(t, "cleo", 0)
				b.startOfMinute(t)
				out := captureLog(t)
				var asked []time.Time
				var posted time.Time
				b.discord.mu.Lock()
				b.discord.intercept = func(r *http.Request) (*http.Response, error) {
					if strings.HasSuffix(r.URL.Path, "/channels/logs/messages") && r.Method == http.MethodPost {
						posted = time.Now()
					}
					if !strings.HasSuffix(r.URL.Path, emojiPath) || !tt.fails(r) {
						return nil, nil
					}
					asked = append(asked, time.Now())
					return tt.trouble(r)
				}
				b.discord.mu.Unlock()
				b.ranks.icons.start()
				synctest.Wait()

				began := time.Now()
				if _, text, _ := b.rank(t, "user"); !strings.Contains(text, "\n12,500 to go to **Emerald**\n") {
					t.Errorf("My rank = %q, want it without an icon", text)
				}
				if took := time.Since(began); took > time.Second {
					t.Errorf("/rank took %v", took)
				}
				b.addPoints("cleo", 13_000)
				waitSeconds()
				if late := posted.Sub(began); late < 0 || late > 3*time.Second {
					t.Errorf("the post came after %v, want no wait for the icons", late)
				}
				b.pay(t, "cleo", -13_000)
				b.exec(t, `UPDATE member_ranks SET rank = 1, told_rank = 1 WHERE discord_user_id = 'cleo'`)
				if got, want := b.twoNewRanks(t), twoRanksText("", ""); got != want {
					t.Errorf("message = %q\nwant %q", got, want)
				}

				time.Sleep(3 * time.Hour)
				synctest.Wait()
				if n := strings.Count(out.String(), "Not every rank has an icon"); n != 1 || !strings.Contains(out.String(), tt.log) {
					t.Errorf("the log has %d lines about the icons, want one with %q:\n%s", n, tt.log, out)
				}
				if len(asked) < 2 {
					t.Errorf("%d tries in 3 hours, want more", len(asked))
				}
				b.answerAgain()
				time.Sleep(time.Hour)
				synctest.Wait()
				b.wantEmojis(t, len(ranks.All))
				if _, text, _ := b.rank(t, "user"); !strings.Contains(text, b.icon(t, "Diamond")+" **Diamond**") {
					t.Errorf("My rank = %q, want the icon without a restart", text)
				}
			})
		})
	}
}

// Discord refuses one picture: the other ranks have their icon.
func TestOneRefusedIcon(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "cleo", 0)
		b.startOfMinute(t)
		b.discord.setFail(func(_, path, name string) (int, string) {
			if path == emojiPath && strings.HasPrefix(name, "Emerald_") {
				return http.StatusBadRequest, `{"message":"Invalid Form Body","code":50035}`
			}
			return 0, ""
		})
		b.startIcons()
		b.wantEmojis(t, len(ranks.All)-1)
		if got, want := b.twoNewRanks(t), twoRanksText(b.icon(t, "Ruby")+" ", ""); got != want {
			t.Errorf("message = %q\nwant %q", got, want)
		}
	})
}

// Discord made an emoji, but the bot did not hear it: with and without a stop.
func TestAnIconWhoseAnswerGotLost(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart %v", restart), func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.loseAnswer(http.MethodPost, emojiPath, true)
				b.startIcons()
				b.wantEmojis(t, 1)
				if restart {
					b.restart(t)
					b.startIcons()
				} else {
					time.Sleep(rankIconsInterval)
					synctest.Wait()
				}
				b.wantEmojis(t, len(ranks.All)) // the fake refuses a second one with the same name
				for i := range ranks.All {
					if b.ranks.icons.before(i+1) == "" {
						t.Errorf("rank %d has no icon", i+1)
					}
				}
			})
		})
	}
}

func TestStopWhileTheIconsAreMade(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.giveNoAnswer(func(_, path, _ string) bool { return strings.HasSuffix(path, emojiPath) })
		b.ranks.icons.start()
		synctest.Wait()
		began := time.Now()
		b.ranks.icons.stop()
		if took := time.Since(began); took > time.Second {
			t.Errorf("the stop took %v", took)
		}
	})
}

func TestEmojiName(t *testing.T) {
	const pictureID = "0123456789abcdef"
	for rankName, want := range map[string]string{
		"Ruby":                          "Ruby_0123456789ab",
		"Green Gem":                     "Green_Gem_0123456789ab",
		"Zaros' Élite":                  "Zaros___lite_0123456789ab",
		"Grandmaster of all the Realms": "Grandmaster_of_all__0123456789ab",
	} {
		if got := emojiName(rankName, pictureID); got != want || len(got) > 32 {
			t.Errorf("emojiName(%q) = %q, want %q", rankName, got, want)
		}
	}
}

// The text of the icons counts for the limit of a message.
func TestALongListWithIconsFits(t *testing.T) {
	icons := newRankIcons(api{})
	for i := range ranks.All {
		icons.texts[i+1] = fmt.Sprintf("<:%019d_0123456789ab:12345678901234567890> ", i+1)
	}
	var up []rankChange
	for i := range 400 {
		rank := len(ranks.All) - i*len(ranks.All)/400
		up = append(up, rankChange{MemberRank: &database.MemberRank{DiscordUserID: fmt.Sprintf("%018d", i), Rank: rank, ToldRank: 0},
			icon: icons.before(rank), accounts: []string{"Twelve chars"}})
	}
	members := 0
	for _, part := range splitRankChanges(up) {
		members += len(part)
		text := newRanksCard(part).Description
		if n := utf8.RuneCountInString(text); n > maxRankText {
			t.Errorf("a message of %d characters, want at most %d", n, maxRankText)
		}
		for i, rank := range ranks.All {
			if n, withIcon := strings.Count(text, "**"+rank.Name+"**"), strings.Count(text, "\n"+icons.before(i+1)+"**"+rank.Name+"**\n"); n != withIcon {
				t.Errorf("%s is %d times in a message, and %d times with its icon", rank.Name, n, withIcon)
			}
		}
	}
	if members != len(up) {
		t.Errorf("%d members in the messages, want %d", members, len(up))
	}
}
