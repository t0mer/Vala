# Progress

Written for someone who was not watching. Newest milestone last.

## Before you use it

- `t0mer/Vala` was already **public** when work started. Visibility was not changed.
- Releases are run by hand, never by pushing a tag.
- Nothing has been run against a real Telegram bot, arr-mcp, Radarr, Sonarr, Deluge or Claude. That is yours to do.

## Several Radarr and Sonarr instances (2026-12-30)

The owner's arr-mcp has `radarr/Kids`, `radarr/Parents`, `sonarr/Kids` and `sonarr/Parents`, so the spec's "one instance of each" no longer held. The owner chose: each label picks its instance.

- A label belongs to the instance that has its tag. No new setting. A tag in two instances disables the label.
- A request keeps its service type (`radarr`), so one title cannot be requested once per instance, and records the instance beside it (migration 0002).
- A title is "managed" where a discover hit carries a library id instead of the TMDB or TVDB id. With several, the one furthest along is shown.
- arr-mcp's merged record names one instance. For a series held by two, the other instance's seasons are counted from its episode list (at most 500 episodes; beyond that the check reports that it could not be completed).
- Before every add, all instances are searched, so a title is not downloaded twice.
- Open requests made with one instance do not carry over if it is later split or renamed.
- Checked against the owner's arr-mcp with reads only: `vala check`, and a lookup of two films and one series. **Not tested:** any write to a real instance.

## M0: skeleton

**Built:** settings with all errors reported together and `<NAME>_FILE` secrets; `serve`, `check`, `healthcheck`, `version`; long polling with access control, `/id`, `/help`; heartbeat healthcheck; `FROM scratch` image; goreleaser for the five platforms; CI and release workflows.

**Decisions**
- `.env` is parsed with `compose-go/dotenv`, the parser Docker Compose itself uses, so both routes read a file the same way. A test compares the two.
- Added `compose-go` for that reason; it is Apache-2.0.
- The redacting logger strips every secret from every string and strips URLs from errors.
- A stranger's three replies a day are counted in memory: nothing about strangers is stored.
- Go 1.27.5: 1.27.1 had standard library vulnerabilities that `govulncheck` reported.
- `.gitleaksignore` holds one false positive (an empty token in `.env.example` followed by the next variable name). It was pushed before I noticed the finding; there was no value in it.

**Not tested:** a real Telegram bot. The image was built and run locally, but not connected to anything. The arm images and binaries were built, not run. Windows runs the unit and flow tests in CI, not the packaged binary. Task Scheduler and systemd are not covered yet.

## M1: lookup and cards

**Built:** arr-mcp client with a tool allowlist and unfencing; title lookup and existence check; `/movie` and `/show`; choice buttons; poster cards. A contract test runs the client against a real `arr-mcp:2.12.0` container with mock *arr services. An in-process fake arr-mcp drives the other tests.

**Surprises in arr-mcp 2.12.0** (these differ from the build contract; the code follows what was observed)
- Deluge queue rows have no `downloadId`. Their `id` is the infohash, matched to the *arr row's `downloadId` without case.
- A live write without permission is an error result, not `permission.allowed: false`.
- A no-op add has no `result.id`.
- A bad confirm token is not an error: the answer has `confirm_error` and a new token.
- `set_monitoring` for a season does not search, whatever its effect text says. It must be followed by `trigger_search`.
- A title that is not yet in Radarr or Sonarr has **no synopsis**: arr-mcp sends overviews only for managed titles. Its card shows year, genres, runtime, ratings, poster and links.
- `get_media_details` by service and id has no season counts; only the query form does.

**Not tested:** real *arr services; multiple Radarr or Sonarr instances (not supported); arr-mcp newer than 2.12.0 (2.13 and 2.14 exist and were not studied).

## M2: requests, approval, labels

**Built:** the request state machine with every change guarded in one SQLite transaction; requester buttons; the approver card with labels, profile, folder, free space and decline reason; the merged card for the approver's own requests; watchers; `/pending`, `/cancel`; retry after a failed add; expiry; recovery after a crash; the outbox sender; label, profile and folder checks in `vala check` and at startup.

**Proven by tests:** a film is added with the chosen label's tag exactly once, including a double tap, a lost answer and a restart on either side of the add. A non-approver's press does nothing. The real arr-mcp contract test shows the tag id reaching Radarr's `POST`.

**Decisions**
- A request is created as a draft when its card is shown; only submitted requests block a second one for the same title.
- A restart in the middle of adding never adds by itself: a title found in the *arr continues, anything else goes back to the approver.
- "Decline" asks once: decline now, or reply to the card with a reason.
- Nothing needs a label for "search again": the title keeps the one it has.
- Series can be requested already, always with all seasons, until M5 adds the choice.

**Not tested:** real Telegram clients, so the look of the cards and keyboards has not been seen. The Deluge label check after a grab comes with M3.

## M3: tracking, live progress, notifications, /status

**Built:** the polling loop; one progress message per downloading request, edited in place; ready, first-episode, not-found, stuck, repeated-failure, wrong-label and outage messages; stop after 30 days; `/status`.

**Proven by tests:** progress moves in one message and the requester is told after import, not after download; a season pack is counted once; Deluge's row is preferred; no edit without a change; a deleted message ends updates; 429 pauses and drops missed updates; a restart edits the same message; a degraded service concludes nothing.

**Decisions**
- arr-mcp's calendar has no ids, so "not out yet" is decided by the film's title appearing there with a future date, or a year in the future.
- For "future episodes only" there is one message, at the first imported episode, and the request closes: there is no set of aired episodes to wait for.
- Queue aggregation lives in `internal/arr` (the spec's layout puts downloads in `tracker`), to avoid an import cycle with the existence check.
- After an approval the first progress message can take up to 60 seconds to appear.

**Not tested:** real download timing; whether real Sonarr puts a season pack's whole size on every row (the code assumes so, and counts one row); arr-mcp's library cache can make episode counts up to 5 minutes old.

## M4: Claude, free text, limits

**Intent set passed** on 2026-12-30: all 42 phrases, half in Hebrew, against `claude-haiku-5-5`. To run it again (it costs a little): `ANTHROPIC_API_KEY=... go test -tags live -run Phrases -v ./internal/intent/`.

**Built:** one structured-output call per free-text message (15 s, one retry); validation in Go; the last 3 messages of 10 minutes as context, kept in memory only; hourly per-chat and daily limits; music refusal.

**Proven by tests** (against a stand-in for the API): no tools and no ids or names are sent; refusal, cut-off and invalid answers are "not understood"; with Claude failing or over the limit the commands still work; music makes no arr-mcp call; an injection message cannot approve or add.

**Decisions**
- The reply language is detected from the script of the message, not taken from the model's `language` field.
- `effort: low` is sent, except to Claude Haiku 4.x models, which reject it.
- The daily limit counts UTC days.
- SDK: `anthropic-sdk-go/v2` (the current major version).

**Note on history:** commit `cf6653f` does not build on its own; the commit after it does. History was not rewritten.

## M5: season choice, more seasons, partly available

**Built:** a series that is not there offers all seasons, latest only or future only (the approver too); a partly available one offers each missing season and "everything missing"; a season named in free text is the only one offered when it is missing; each step of monitor-then-search is saved, and Retry continues from it.

**Proven by tests:** asking for one missing season monitors and searches only that season and adds nothing; a failed search is reported with what was done, and Retry does only the rest; a restart in the middle waits for Retry.

**Decisions**
- A season named for a series that Sonarr does not have still offers the three spec choices; `add_media` cannot add one particular season.
- At most the 8 latest missing seasons get their own button; "everything missing" covers all.
- "Partly there" series that are downloading show progress and offer nothing until the download ends.

**Not tested:** real Sonarr. The contract tests cover `add_media`, not `set_monitoring` or a season search.

## M6: /upcoming, /health, README, release (NOT COMPLETE)

**Built:** `/upcoming` (also from free text), `/health`, the full README.

**Proven:** `vala check` from the README's steps passes for the Docker image (read-only, no capabilities, named volume) and for the standalone binary, against a stand-in arr-mcp with `movies` and `shows` labels; the compose file parses; the systemd unit passes `systemd-analyze verify`.

**Not proven:** a clean install running the bot, because that needs a real Telegram chat; the systemd service actually starting; anything on Windows beyond the CI tests and the build.

**Not released.** The spec allows the first release only when M6 is done, and M6 is unproven. The Docker Hub secrets exist (added 2026-12-30). Releases are run by hand (owner, 2026-12-31): `gh workflow run Release`. The workflow itself has never been run.

## Independent review, 2026-12-30

A separate agent with no knowledge of how the code was written found no path that adds without the approver's press, and eight defects, all now fixed:

1. A second tap on "Request this" cancelled the request.
2. Approving a second scope of a series did nothing, because the add was a no-op. It now monitors and searches the approved seasons.
3. A failed request did not hold its title, so it could be duplicated and Retry then failed silently. Failed requests now block duplicates and expire.
4. "Latest season" never became ready once a later season was announced.
5. Asking for a title that was already downloading did not add a watcher.
6. "Future episodes only" reported "still searching" instead of "not out yet".
7. The tracker ignored one form of a degraded service.
8. A double-tapped Retry could drop the guard against recovery acting on a running add.

## 2026-12-31: the flow of /movie and /show

- `/movie` or `/show` without a title asks for it with Telegram's reply box. Nothing is stored: the question replied to says which kind was asked.
- Several results are always listed, up to 10, with an exact title first (owner's decision; it replaces "show a single exact match"). A card comes at once only for one result, or when a year was given and one result matches title and year.
- Not tested in a real Telegram client. Known limits: "Not this one" can end at a card without buttons when the next title is already there; with several instances some listed titles may come without a poster.
