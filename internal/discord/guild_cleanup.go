package discord

import (
	"context"
	"log"
	"time"

	"github.com/bwmarrin/discordgo"
)

// guildsIn returns the IDs of all servers that the bot is in, also of those that
// have an outage.
func (b *Bot) guildsIn(ready *discordgo.Ready) map[string]bool {
	b.session.State.RLock() // the state shares and changes this list
	defer b.session.State.RUnlock()
	in := make(map[string]bool, len(ready.Guilds))
	for _, g := range ready.Guilds {
		in[g.ID] = true
	}
	return in
}

// cleanupRemovedGuilds deletes the data of the servers that the bot left while it
// was off. in comes from the Ready event and not from the state, which leaves out
// a server with an outage.
func (b *Bot) cleanupRemovedGuilds(in map[string]bool) {
	if len(in) == 0 {
		log.Printf("Startup guild cleanup: the ready event lists no guilds, so nothing is deleted")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dbGuildIDs, err := b.guildService.ListGuildIDs(ctx)
	if err != nil {
		log.Printf("Startup guild cleanup: failed to list DB guilds: %v", err)
		return
	}

	log.Printf("Startup guild cleanup: comparing %d DB guild(s) against %d guild(s) in the ready event", len(dbGuildIDs), len(in))

	purgedRemoved := 0
	for _, guildID := range dbGuildIDs {
		if in[guildID] {
			continue
		}
		log.Printf("Startup guild cleanup: purging guild %s (bot no longer in server)", guildID)
		if err := b.guildService.DeleteGuild(ctx, guildID); err != nil {
			log.Printf("Startup guild cleanup: failed to purge guild %s: %v", guildID, err)
			continue
		}
		purgedRemoved++
	}

	purgedOrphans := 0
	if n, err := b.guildService.PurgeOrphanedEvents(ctx); err != nil {
		log.Printf("Startup guild cleanup: failed to purge orphaned events: %v", err)
	} else {
		purgedOrphans = n
	}

	if purgedRemoved == 0 && purgedOrphans == 0 {
		log.Printf("Startup guild cleanup: complete — no stale data found")
	} else {
		log.Printf("Startup guild cleanup: complete — purged %d removed guild(s), %d orphan guild(s)", purgedRemoved, purgedOrphans)
	}
}
