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
  database/            SQLite store (schema, migrations, PB seeds); guarded by TestSchemaUnchanged
  competition/         Competition logic (accounts, events, snapshots, points); no Discord imports
  pb/                  PB submissions and review; no Discord imports
  discord/             Slash commands, reactions, and everything posted to Discord
  scheduler/           Hourly updates and weekly rollover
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
- **Metrics:** BOTW/SOTW pools = Firebase Remote Config; PB categories = SQLite seeds.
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
| PB seeds | `internal/database/sqlite_seed_pb.go` |
| Rollover | `internal/scheduler/completion.go` |
| Metric pick | `internal/competition/event.go` |
| Weekly vote | `internal/competition/vote.go` (options, results, forced pick), `internal/discord/vote_board.go` (Discord polls) |
| Guild setup | `internal/discord/guild_initializer.go` |
| BOTW/SOTW leaderboards | `internal/discord/event_board.go` |
| Proof storage | `internal/proofstorage/r2.go` |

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

- PRs target `main`. Use a feature branch, never commit to `main` directly.
- Commit message style: conventional commits, e.g. `feat: ...`, `fix: ...`, `test(scheduler): ...`, `refactor: ...`.
- "Do not commit unless asked" above: a ticket worker whose spec says to commit and open a PR counts as asked.

### Merging to main deploys to production

A push to `main` builds a Docker image, and Watchtower on the NUC deploys it automatically to the live bot with its live SQLite database. So:

- Never merge PRs, push to `main` or re-run deploy workflows. The owner merges.
- Never touch the NUC, `docker-compose.prod.yml` deploys, `.env` or `firebase-credentials.json`.

### Running locally

`make run` needs a Discord token, Firebase credentials and R2 settings from `.env` (see README). Ticket workers do not have them. Rely on tests, not on running the bot.
