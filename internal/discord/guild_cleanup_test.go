package discord

import (
	"bytes"
	"errors"
	"log"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"osrs-events/internal/database"
)

// receive handles an event of the gateway like discordgo: first its state, then
// the bot.
func (b *devBot) receive(t *testing.T, event any) {
	t.Helper()
	if err := b.session.State.OnInterface(b.session, event); err != nil {
		t.Fatalf("%T: %v", event, err)
	}
	switch event := event.(type) {
	case *discordgo.Ready:
		b.ready(b.session, event)
	case *discordgo.GuildDelete:
		b.guildDelete(b.session, event)
	case *discordgo.GuildCreate:
		b.guildCreate(b.session, event)
	}
}

func readyEvent(guildIDs ...string) *discordgo.Ready {
	ready := &discordgo.Ready{User: &discordgo.User{ID: "bot"}}
	for _, id := range guildIDs {
		ready.Guilds = append(ready.Guilds, &discordgo.Guild{ID: id, Unavailable: true})
	}
	return ready
}

func TestAnOutageAtTheStartDeletesNothing(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.addPoints(ada, 40)
		b.discord.mu.Lock()
		server := *b.discord.gateway.Guilds[0]
		b.discord.mu.Unlock()

		b.receive(t, readyEvent("g1"))
		b.receive(t, &discordgo.GuildDelete{Guild: &discordgo.Guild{ID: "g1", Unavailable: true}})
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		b.wantTotals(t, map[string]int{ada: 40})

		b.receive(t, &discordgo.GuildCreate{Guild: &server})
		time.Sleep(time.Minute)
		synctest.Wait()
		b.addPoints(ada, 2)
		b.wantTotals(t, map[string]int{ada: 42})
		wantContains(t, "weekly post", b.card(t, "🏆").Description, "<@11> · 42")
	})
}

func TestAServerThatTheBotLeftWhileItWasOffIsCleanedUp(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.addPoints(ada, 40)
		if err := b.store.SaveGuild(t.Context(), &database.Guild{GuildID: "left"}); err != nil {
			t.Fatal(err)
		}
		b.receive(t, readyEvent("g1"))
		time.Sleep(time.Minute)
		synctest.Wait()
		if _, err := b.store.Guild(t.Context(), "left"); !errors.Is(err, database.ErrNotFound) {
			t.Errorf("the server that the bot left: error = %v, want ErrNotFound", err)
		}
		b.wantTotals(t, map[string]int{ada: 40})
	})
}

func TestAnEmptyListOfServersDeletesNothing(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.addPoints(ada, 40)
		var output bytes.Buffer
		log.SetOutput(&output)
		defer log.SetOutput(os.Stderr)
		b.receive(t, readyEvent())
		time.Sleep(time.Minute)
		synctest.Wait()
		if _, err := b.store.Guild(t.Context(), "g1"); err != nil {
			t.Errorf("the server: %v", err)
		}
		b.wantTotals(t, map[string]int{ada: 40})
		wantContains(t, "log", output.String(), "lists no guilds")
	})
}
