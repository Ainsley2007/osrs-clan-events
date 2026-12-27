# osrs-events

Discord bot for OSRS clan competitions: weekly Boss of the Week (BOTW) and Skill of the Week (SOTW), and personal best (PB) leaderboards with proof moderation.

## Features

### Weekly competitions (BOTW & SOTW)

- **BOTW** tracks boss kill count for a randomly selected boss each week.
- **SOTW** tracks XP gained in a randomly selected skill each week.
- Competitions run from Sunday 00:00 UTC to the next Sunday 00:00 UTC. A week started with `/start` ends at the next Sunday 00:00 UTC, so it can be shorter. BOTW and SOTW for a guild share the same start and end time.
- **Weekly vote** — two Discord polls in `botw-weekly`, one for the next boss and one for the next skill, open from Friday to Sunday 00:00 UTC:
  - **Crowd favourite**: the highest score, which is votes in past polls plus members who reached the minimum in past weeks. Never this week's boss or skill.
  - **Run it back**: this week's boss or skill again.
  - **Mystery pick**: a random one, revealed when the week starts. It also wins a tie or a poll without votes.
- **Metric selection** uses the pick an admin made with `/force-next`, else the poll result, else a random draw from Firebase Remote Config. Draws down-weight recently used bosses/skills so the pool rotates naturally.
- The bot needs the **Send Polls** and **Read Message History** permissions in `botw-weekly`. Without a poll result the next week starts with a random draw, and the log channel says so.
- **Leaderboards** are posted as embeds in dedicated channels (weekly and overall, per competition type).
- **Points** are awarded at week end based on progress and configured thresholds.

### Personal bests (PB)

- Players submit proofs with `/submit-pb` (screenshot + declared time).
- Only **improving** submissions are accepted (faster than the player's current record, or no record yet).
- Submissions land in the **proof queue** (`pb-proofs` channel) for moderator review.
- Admins approve with ✅ or reject with ❌ on the proof post.
- Approved proofs are stored in **Cloudflare R2** with a durable public URL on the leaderboard.
- Optional **teammates** (up to 4) can be tagged on group PBs.
- Leaderboards are grouped by activity (e.g. minigames, raids) with quick-link navigation at the bottom of the channel.

### Automation

On a schedule the bot:

- **Rollover** — completes expired weeks, awards points, and starts the next BOTW/SOTW together (Sunday 00:00 UTC).
- **Weekly polls** — posts the polls on Friday, ends them on Sunday 00:00 UTC and reads the final votes.
- **Hourly snapshots** — refreshes hiscore data for active competitions and updates leaderboards.
- **Pending starts** — creates initial snapshots when a competition's start time arrives.
- **Missing accounts** — DMs players whose RSN is not on the hiscores and logs unresolved cases at rollover.

When the bot joins a server it **auto-creates** categories, channels, and leaderboard messages. When removed from a server it **purges** that guild's data.

## Discord channels

The bot creates and maintains these channels (names are fixed; categories show the current metric when a week is active):

| Channel | Purpose |
|---------|---------|
| `botw-weekly` | Current week BOTW standings |
| `botw-overall` | All-time BOTW points |
| `sotw-weekly` | Current week SOTW standings |
| `sotw-overall` | All-time SOTW points |
| `pb-leaderboard` | PB category boards and quick links |
| `pb-proofs` | Moderation queue for pending submissions |

Categories: `╔═══BOTW═══╗`, `╔═══SOTW═══╗`, and a PB category (renamed to include the metric when active).

## Commands

### Everyone

| Command | Description |
|---------|-------------|
| `/add` `rsn` | Link an OSRS account to yourself for competitions. |
| `/remove` `rsn` | Stop tracking an account. |
| `/rename` `current-rsn` `new-rsn` | Update a tracked RSN (e.g. after a name change). |
| `/exit` | Leave all competitions and remove your tracked accounts. |
| `/tracked` | List tracked accounts (your own, or another user if admin). |
| `/submit-pb` `category` `attachment` `time` `teammates?` | Submit a PB proof. Time format: `MM:SS.xx` or `H:MM:SS.xx`. |

### Administrators

| Command | Description |
|---------|-------------|
| `/start` | Start BOTW and SOTW for the current week. |
| `/force-next` `boss?` `skill?` | Choose next week's boss and/or skill. Beats the poll. |
| `/stop` | End active competitions early and award points. |
| `/addpoints` `user` `type` `amount` | Adjust BOTW or SOTW points (negative to subtract). |
| `/setup-logging-channel` `channel` | Channel for competition and rollover logs. |

Admin-only commands also accept an optional `user` argument on `/add`, `/remove`, `/rename`, `/exit`, and `/tracked` to act on behalf of another member.

PB moderation uses **message reactions** (not slash commands): ✅ to approve, ❌ to reject, only on posts in `pb-proofs` and only by server administrators.

## Configuration

Environment variables (typically via `.env` on the host — see [DEPLOY.md](DEPLOY.md)):

| Variable | Required | Description |
|----------|----------|-------------|
| `DISCORD_TOKEN` | Yes | Discord bot token |
| `GOOGLE_APPLICATION_CREDENTIALS` | Yes | Path to Firebase service account JSON (Remote Config for boss/skill/PB definitions) |
| `R2_ACCOUNT_ID` | Yes | Cloudflare account ID for PB proof storage |
| `R2_ACCESS_KEY_ID` | Yes | R2 access key |
| `R2_SECRET_ACCESS_KEY` | Yes | R2 secret key |
| `R2_PUBLIC_BASE_URL` | Yes | Public base URL for proof images |
| `R2_BUCKET` | No | Bucket name (default: `pb-challenge`) |
| `DATABASE_PATH` | No | SQLite path (default: `osrs_events.db`) |
| `LOG_FILE` | No | Rotating log file path (default: `logs/app.log`) |

Verify R2 connectivity: `go run cmd/r2-check/main.go`

## Development

```bash
# Run locally
make run

# Build binary
make build

# Run tests
go test ./...

# Optional: Firebase Remote Config integration test (needs valid credentials)
go test ./internal/firebase/...
```

CI runs `make check` (`go vet`, `staticcheck` and `go test`) on every pull request and every push to `main`. After the checks pass, it also builds the Docker image; pull requests only build it, and it is pushed to GHCR only on push to `main`. The Firebase integration test skips automatically when credentials are not configured.

## Deployment

Production deployment uses Docker on a Linux host with Watchtower for auto-updates. See [DEPLOY.md](DEPLOY.md).

## Further reading

- [.cursor/rules/osrs-events.mdc](.cursor/rules/osrs-events.mdc) — Cursor agent context (always applied)
- [AGENTS.md](AGENTS.md) — agent orientation for compound-engineering skills
- [CONCEPTS.md](CONCEPTS.md) — domain terminology
- [docs/solutions/](docs/solutions/) — documented solutions to past problems
- [docs/adr/0001-durable-pb-proof-storage.md](docs/adr/0001-durable-pb-proof-storage.md) — why PB proofs use R2
