# Agent Instructions

Discord bot for OSRS clan competitions: weekly Boss of the Week (BOTW) and Skill of the Week (SOTW), and personal best (PB) leaderboards with proof moderation.

**Primary IDE: Cursor.** Agent context lives in [`.cursor/rules/osrs-events.mdc`](.cursor/rules/osrs-events.mdc). This file is the portable copy for compound-engineering skills and other tools that read `AGENTS.md`.

`project_tracker: github`

## Quick Start

```bash
make run          # run locally
make test         # go test ./...
go test ./internal/database/... -run PBCategor   # focused PB category tests
```

See [README.md](README.md) for env vars and [DEPLOY.md](DEPLOY.md) for production.

## Directory Layout

```
cmd/osrs-events/       Bot entrypoint
cmd/r2-check/          R2 connectivity check
internal/
  clock/               The bot's time; every rule asks clock.Now(), never time.Now()
  database/            SQLite store (schema, migrations, PB seeds); guarded by TestSchemaUnchanged
  competition/         Competition logic (accounts, events, snapshots, points); no Discord imports
  ranks/               The list of ranks and their pictures
  pb/                  PB submissions and review; no Discord imports
  splits/              Drop splits and their review; no Discord imports
  usererr/             Errors that are written for the reader; all others are only logged
  devplayers/          Test players for the dev bot, with a stand-in for the hiscores
  discord/             Slash commands, reactions, and everything posted to Discord
  scheduler/           Hourly updates, weekly rollover and weeks that start by themselves
  config/ firebase/ logging/ osrs/ proofstorage/   Config, Remote Config, logs, hiscores API, R2
docs/
  solutions/           Documented solutions — search here first
  adr/                 Architecture decision records
CONCEPTS.md            Domain vocabulary (PB, BOTW/SOTW, rollover)
.cursor/rules/         Cursor agent rules (always applied)
```

## Knowledge Store

Before implementing, debugging, or designing in a documented area, search **`docs/solutions/`** (YAML frontmatter: `module`, `tags`, `problem_type`).

After solving a non-trivial problem, run **`/ce-compound`**. To audit stale docs, run **`/ce-compound-refresh`** with a scope hint.

## Domain Vocabulary

Use **[CONCEPTS.md](CONCEPTS.md)** for PB Category, Leaderboard Group, Proof Queue, Rollover, etc. Do not invent synonyms.

## Working Agreement

- **Language:** Go. Match existing package layout and naming.
- **Tests:** `go test` on packages you change. New PB category seeds go in the `groups` table of `TestActivePBCategoriesGroupedOrder` (`sqlite_pb_test.go`).
- **PB categories:** seed in `sqlite_seed_pb.go` (`seedPBCategories`); no migration for new slugs (`ON CONFLICT DO UPDATE`). Then regenerate the schema guard file (see below).
- **Production database:** the bot runs on a live SQLite database. `TestSchemaUnchanged` compares a fresh schema and seed data with `internal/database/testdata/schema.golden`. Never change tables, columns or stored values (e.g. `"botw"`, `"pending"`) in a refactor; a real schema change must be an additive migration that works on the existing database. Regenerate with `go test ./internal/database -run TestSchemaUnchanged -update-schema` only for intended changes.
- **Time:** a rule asks `clock.Now()`, also for SQL (pass it as a parameter, no `datetime('now')`), so `/dev-jump` moves it. Convert a time that Discord reports with `clock.FromReal`. Only measuring a duration uses `time.Now()`; `TestOnlyTheClockAsksForTheRealTime` guards this.
- **Metrics:** BOTW/SOTW pools, with goals and pictures = Firebase Remote Config (README tells how to change them); PB categories = SQLite seeds.
- **Branching:** Feature branch for non-trivial work. Do not commit unless asked.

## Compound Engineering

| Skill | When |
|-------|------|
| `/ce-brainstorm` | Scope unclear |
| `/ce-plan` | Requirements ready |
| `/ce-work` | Implement |
| `/ce-compound` | Document a solved problem |
| `/ce-compound-refresh` | Audit stale solution docs |

## Key Code Paths

| Feature | Path |
|---------|------|
| PB submit / moderate | `internal/discord/cmd_submit_pb.go`, `internal/pb/pb.go` (rules, approval) |
| PB proof queue / leaderboards | `internal/discord/pb_board.go` (Discord publishing) |
| Drop split submit | `internal/discord/cmd_submit_split.go`, `internal/splits/splits.go`, `value.go` (how a value is read); only the sender gets points |
| ✅ and ❌ on a PB or split, admin log line | `internal/discord/message_reactions.go`, `split_review.go`, `proof_points.go` (texts about points); an approved post keeps its card and its picture |
| Points for PBs and splits | `internal/competition/proof_points.go` (table; they pay whatever `POINTS_START` is), `internal/database/sqlite_awards.go` (paid in the transaction of the approval) |
| Private message after a ✅ or ❌ | `internal/discord/private_result.go` (texts, who gets it, sent in the background without holding up a stop) |
| PB seeds | `internal/database/sqlite_seed_pb.go` |
| Rollover | `internal/scheduler/completion.go` |
| A week that starts by itself | `internal/scheduler/start.go` (when, tries again), `internal/competition/start.go` (fetch first, then save), `internal/discord/week_start.go` (messages to the admins) |
| Points table, payouts, quarters | `internal/competition/points.go`, `internal/competition/quarter.go` |
| Ranks: list and pictures | `internal/ranks/`; the database stores only the number of a rank |
| Who is in: everybody in the server except bots | `internal/discord/members.go` (full list, and one person sooner), `internal/database/sqlite_participants.go` |
| `/accounts`: the card, its buttons and windows | `internal/discord/cmd_accounts.go`, `accounts_card.go` (texts, custom IDs), `internal/competition/account.go` (rules), `internal/database/sqlite_account_names.go` (one owner per name) |
| Private message about a missing account and its button | `internal/discord/missing_account.go` |
| Rank of a member | `internal/database/sqlite_ranks.go` (never drops, except by a correction), `internal/scheduler/ranks.go` (when) |
| Rank roles, rank-up posts | `internal/discord/rank_keeper.go`, `rank_roles.go`, `rank_posts.go` (members who go up together share a post and its key); `rank_api.go` keeps their rate limits apart |
| Rank icons in the messages (emojis of the bot itself) | `internal/discord/rank_icons.go` (made in the background at a start; without them every message still comes) |
| `/rank` | `internal/discord/cmd_rank.go` |
| Metric pick | `internal/competition/event.go` |
| Dev mode (`/dev-jump`) | `internal/clock/clock.go`, `internal/discord/cmd_dev_jump.go` |
| Test players (`/dev-players`) | `internal/devplayers/`, `internal/discord/cmd_dev_players.go` |
| Weekly vote | `internal/competition/vote.go` (options, results, forced pick), `internal/discord/vote_board.go` (Discord polls) |
| Channel for the vote, hidden without polls | `internal/discord/vote_channel.go` |
| Channels of a guild | `internal/discord/guild_initializer.go` (names of the category and the four channels, and the old ones that it renames); `old_channels.go` removes the ones from before Clan Events |
| No threads in the four channels | `internal/discord/channel_threads.go` (requests of their own, because Discord may refuse them; `setEveryoneRights` is the only place that changes rights of @everyone) |
| Weekly post (live and finished) | `internal/discord/event_board.go`; its buttons My accounts and My rank in `weekly_post_buttons.go` |
| Post about the winners of a quarter | `internal/discord/quarter_winners.go`; `settled_quarters.winners_post` says whether it is due |
| Pictures of the bosses and skills | `internal/discord/pictures.go` (links from Firebase, asked at most every 5 minutes; never stops the weekly post) |
| Warning about a team PB without teammates | `internal/pb/teammates.go` |
| Errors that a member sees | `internal/usererr/`, `internal/discord/responses.go`; a plain error becomes a general sentence, and the bot's log gets the details |
| Messages to admins about problems | `internal/discord/problem_log.go`, `proof_reminder.go` (called after a round of ranks, `internal/scheduler/ranks.go`) |
| Discord calls that must not block | `internal/discord/api.go` (time limit, no retries); `insist.go` tries again for reviews, private results and lines in the log channel; the week change only collects work for `internal/scheduler/publish.go` |
| Proof storage | `internal/proofstorage/r2.go`; the screenshots of older PBs stay, only a rejection deletes |

## Notes for AI agents and ticket workers

These rules apply to every AI agent, including Orca ticket workers.

### Before you finish

Run the same checks as CI (`.github/workflows/build-and-push.yml`):

```bash
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@$(sed -n 's/^STATICCHECK_VERSION := //p' Makefile) ./...   # `make check` runs all three
go test ./...
```

If you changed the database package, `TestSchemaUnchanged` must pass without `-update-schema`, unless the ticket asks for a schema change.

### Branches and PRs

- PRs target `develop` (`gh pr create --base develop`). Use a feature branch, never commit to `develop` or `main` directly.
- The owner goes live by merging `develop` into `main` with a merge commit, not a squash. After a fix that went straight to `main`, `main` is merged back into `develop`.
- Commit message style: conventional commits, e.g. `feat: ...`, `fix: ...`, `test(scheduler): ...`, `refactor: ...`.
- "Do not commit unless asked" above: a ticket worker whose spec says to commit and open a PR counts as asked.

### Merging deploys

A push to either branch builds a Docker image, and Watchtower on the NUC deploys it automatically:

- `develop` publishes `:dev` and updates the dev bot in the private server of the owner.
- `main` publishes `:latest` and updates the live clan bot with its live SQLite database.

So:

- Never merge PRs, push to `develop` or `main`, or re-run deploy workflows. The owner merges.
- Never touch the NUC, compose deploys, `.env` or `firebase-credentials.json`.

### Running locally

`make run` needs a Discord token, Firebase credentials and, without `DEV_MODE=true`, R2 settings from `.env` (see README). Ticket workers do not have them. Rely on tests, not on running the bot.
