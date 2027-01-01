# Vala

Telegram bot that finds and downloads movies and TV shows in plain language, with approval, through [arr-mcp](https://github.com/bardesss/arr-mcp).

Ask for a film or show in Hebrew or English. Vala finds the exact title, checks whether you already have it, and if not, sends it to one approver, who picks a Deluge label and presses Approve. Only then is it added. You are told when it has been imported and is ready.

Named after Vala Mal Doran, Stargate's thief who can get her hands on anything.

> **Status:** there is no published release yet, so install from source (below). Vala has been tested against stand-ins for Telegram and Claude, and against a real arr-mcp with mock Radarr. It has not yet run against a real Radarr, Sonarr, Deluge or Telegram chat.

## Contents

- [What it does](#what-it-does)
- [Demo](#demo)
- [Requirements](#requirements)
- [Set up Telegram](#set-up-telegram)
- [Set up arr-mcp](#set-up-arr-mcp)
- [Set up Deluge labels](#set-up-deluge-labels)
- [Install](#install)
- [Settings](#settings)
- [Commands](#commands)
- [Privacy and security](#privacy-and-security)
- [Troubleshooting](#troubleshooting)
- [Development](#development)

## What it does

- Takes free text in Hebrew or English, or `/movie` and `/show`, which work without Claude.
- When a name matches several titles, lists up to ten of them to choose from.
- Shows a poster card saying whether the title is there, partly there, downloading, being looked for, or missing.
- Offers all seasons, the latest or only future episodes for a new series, and the missing seasons of one you partly have.
- Sends every download to one approver, who chooses the label. The approver's own requests need the same press.
- Shows the requester one progress message that updates in place, then says when the title is ready.
- Tells the approver about stuck imports, repeated failures, low disk space and arr-mcp outages.

Not supported: music, deleting or upgrading media, choosing a release, more than one approver.

```mermaid
flowchart LR
    P[People in Telegram] <--> V[Vala]
    V -- message text --> C[Claude]
    V <--> M[arr-mcp]
    M --> R[Radarr / Sonarr]
    R --> D[Deluge]
```

Claude only reads the message and says what is wanted. It cannot search, pick, approve or add; the code does that. Vala talks to arr-mcp only.

## Demo

Invented data:

> **Noa:** can you get the second Dune film?
>
> **Vala:** *(poster)* **Dune: Part Two (2024)** · Science Fiction · 166 min · Not there yet
> `Request this` `Not this one` `Cancel`
>
> **Noa:** *presses Request this*
> **Vala:** Sent for approval.
>
> *To the approver:* **Dune: Part Two (2024)** · Asked by Noa · Quality: HD-1080p · Folder: /movies · Free space: 812 GB
> `movies` `kids-movies` `Decline`
>
> **Approver:** *picks `movies`, then presses Approve*
>
> **Vala to Noa:** ⬇️ Dune: Part Two (2024) ▓▓▓▓▓▓░░░░ 62% · 3.1 of 5.0 GB · about 18 min left
>
> **Vala to Noa:** ✅ Dune: Part Two (2024) is ready.

## Requirements

- [arr-mcp](https://github.com/bardesss/arr-mcp) 2.12.0 or later, connected to Radarr (films) and/or Sonarr (shows). Deluge in arr-mcp is optional; it gives smoother progress and the label check.
- Deluge with the Label plugin.
- A Telegram bot token.
- An Anthropic API key, from the [Claude Console](https://console.anthropic.com/). Messages are read by Claude and billed to that account.

## Set up Telegram

1. In Telegram, open [@BotFather](https://t.me/BotFather), send `/newbot`, and follow the questions. Copy the token.
2. Start Vala once with any chat id in `ALLOWED_CHAT_IDS` and `APPROVER_CHAT_ID`, then send it `/id`. Anyone can ask for their chat id; groups have negative ids.
3. Put the real ids in `.env` and restart.
4. **The approver must open the bot and press Start.** A bot cannot message someone who never did.

In a group, Vala reacts only to commands, mentions and replies to it. If mentions do not arrive, turn privacy mode off with BotFather's `/setprivacy` and add the bot to the group again.

## Set up arr-mcp

- Create a token with the **write** tier.
- Set `permissions.safe_write: true` on Radarr and Sonarr. Vala does not need, and should not get, the destructive tier.
- If arr-mcp sets `auth.allowed_hosts`, include the host used in `ARR_MCP_URL`.

See arr-mcp's own documentation for where these go.

## Set up Deluge labels

Vala cannot set a Deluge label itself. The label you approve travels as a **tag**: Vala adds the title with the tag, Radarr or Sonarr picks the download client carrying that tag, and that client's category becomes the Deluge label.

For **each label**, in Radarr (film labels) or Sonarr (show labels):

1. Create a tag with the label's name. Use lowercase letters, digits and hyphens only.
2. Add a Deluge download client whose **Category** is the label and whose **Tags** holds that tag.
3. In Deluge, enable the Label plugin and set the label's "move completed" folder. Radarr or Sonarr must be able to read that folder at the same path, or have a remote path mapping.

### Several Radarr or Sonarr instances

arr-mcp may have more than one of each, for example `radarr/Kids` and `radarr/Parents`. **Each label picks its instance: the one that has the label's tag.** Approving `kids-movies` adds the film to the Radarr with the tag `kids-movies`. There is no setting for this.

- Put each label's tag and Deluge client in one instance only. A label tagged in two is disabled.
- Vala checks every instance before saying a title is missing.
- `QUALITY_PROFILE_*` is looked up by name in the label's instance. An instance with several root folders needs `LABEL_ROOT_FOLDERS` for each of its labels.
- A title one instance already has is not added to another; the approver is told where it is.
- Finish or cancel open requests before turning one instance into several, or renaming one. Requests remember the instance they were made with.

Also:

- Keep one Deluge client **without** tags, so titles added outside Vala still download. With only tagged clients, their grabs fail.
- Leave each indexer's download client on **Any**. An indexer pinned to another client breaks the label.
- Use these tags only for labels. Tags also tie titles to indexers and to delay and release profiles.
- The label decides where **Deluge** puts the download. The **root folder** decides where the library copy goes. If a label should change the library folder too, set `LABEL_ROOT_FOLDERS`.

`vala check` verifies that every label exists as a tag, in one instance only, and that profiles and folders resolve. It cannot see the download clients, so check steps 2 and 3 by hand. After a grab, Vala warns the approver if Deluge (when connected to arr-mcp) shows a different label.

## Install

First make a settings file:

```bash
git clone https://github.com/t0mer/Vala.git
cd Vala
cp .env.example .env
chmod 600 .env   # then fill it in
```

### Docker Compose

```bash
docker build -t techblog/vala:latest .
cp docker-compose.example.yml docker-compose.yml
docker compose run --rm vala check
docker compose up -d
docker compose logs -f
```

Vala and arr-mcp need a shared Docker network for `http://arr-mcp:6060` to resolve; see the commented lines in the compose file. Leave `DATA_DIR` unset. The image runs as a non-root user and opens no ports.

### Linux

Build with Go (the version in `go.mod`):

```bash
CGO_ENABLED=0 go build -trimpath -o vala ./cmd/vala
./vala check
./vala serve
```

As a systemd service:

```bash
sudo install -m 755 vala /usr/local/bin/vala
sudo install -d -m 700 /etc/vala
sudo install -m 600 .env /etc/vala/vala.env
sudo tee /etc/systemd/system/vala.service >/dev/null <<'UNIT'
[Unit]
Description=Vala Telegram bot
Wants=network-online.target
After=network-online.target

[Service]
DynamicUser=yes
StateDirectory=vala
LoadCredential=env:/etc/vala/vala.env
Environment=DATA_DIR=/var/lib/vala
ExecStart=/usr/local/bin/vala serve --env-file ${CREDENTIALS_DIRECTORY}/env
Restart=on-failure
RestartSec=10
CapabilityBoundingSet=
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
UMask=0077

[Install]
WantedBy=multi-user.target
UNIT
sudo systemctl daemon-reload
sudo systemctl enable --now vala
journalctl -u vala -f
```

### Windows

Build in PowerShell, with `.env` filled in:

```powershell
$env:CGO_ENABLED = "0"
go build -trimpath -o vala.exe ./cmd/vala
New-Item -ItemType Directory C:\vala
Copy-Item vala.exe, .env C:\vala
cd C:\vala
.\vala.exe check
.\vala.exe serve   # Ctrl+C stops it
```

Keep `C:\vala` readable only by the account that runs Vala. To start it with Windows, from an elevated PowerShell:

```powershell
$action = New-ScheduledTaskAction -Execute "C:\vala\vala.exe" -Argument "serve" -WorkingDirectory "C:\vala"
$trigger = New-ScheduledTaskTrigger -AtStartup
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit 0 -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)
$user = Get-Credential -UserName "$env:USERDOMAIN\$env:USERNAME" -Message "Account that runs Vala"
Register-ScheduledTask -TaskName "Vala" -Action $action -Trigger $trigger -Settings $settings `
  -User $user.UserName -Password $user.GetNetworkCredential().Password
Start-ScheduledTask -TaskName "Vala"
```

## Settings

Environment variables are the only configuration. Vala also reads `./.env` when present, or the file given with `--env-file`. A real environment variable wins over the file. All problems are reported at once at startup.

| Variable | Default | Meaning |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | required, secret | From BotFather |
| `ALLOWED_CHAT_IDS` | required | Comma-separated chat ids. Groups are negative |
| `APPROVER_CHAT_ID` | required | One private chat id. Always allowed |
| `ARR_MCP_URL` | required | Full URL, including `/mcp` |
| `ARR_MCP_TOKEN` | required, secret | arr-mcp token with the write tier |
| `ANTHROPIC_API_KEY` | required, secret | Claude API key |
| `ANTHROPIC_MODEL` | `claude-haiku-5-5` | Model that reads messages |
| `LABELS_MOVIES` | empty | Comma-separated film labels |
| `LABELS_SHOWS` | empty | Comma-separated show labels. At least one of the two lists must be set; an empty one turns that kind off |
| `LABEL_ROOT_FOLDERS` | empty | `label=/path` pairs, comma-separated |
| `QUALITY_PROFILE_MOVIES`, `QUALITY_PROFILE_SHOWS` | empty | Name or id. Needed when the service has more than one |
| `ROOT_FOLDER_MOVIES`, `ROOT_FOLDER_SHOWS` | empty | Needed when the service has more than one, unless every label sets its own |
| `BOT_NAME` | `Vala` | What the bot calls itself in its messages. The name and picture Telegram shows are set in BotFather |
| `DEFAULT_LANGUAGE` | `he` | `he` or `en`. Used when a message shows no language, such as a bare `/help`, and for alerts to the approver. Otherwise the reply follows the message's language |
| `MIN_FREE_GB` | `50` | Warn the approver below this |
| `REQUEST_EXPIRY_HOURS` | `72` | Unanswered requests expire |
| `PROGRESS_INTERVAL_SECONDS` | `15` | Progress updates. At least 10; `0` turns them off |
| `RATE_LIMIT_PER_HOUR` | `20` | Free-text messages per chat |
| `LLM_DAILY_LIMIT` | `500` | Claude calls a day, counted in UTC |
| `DATA_DIR` | `/data` in Docker, `./data` otherwise | SQLite database and heartbeat |
| `TZ` | `Asia/Jerusalem` | Time zone for dates |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

The three secrets also accept `<NAME>_FILE`, a path to a file holding the value. Setting both forms is an error.

Program commands: `vala serve`, `vala check` (settings, arr-mcp and labels), `vala healthcheck` (fails when Telegram was not polled for 3 minutes), `vala version`.

## Commands

| Command | Who | What it does |
|---|---|---|
| `/start`, `/help` | allowed chats | What Vala can do |
| `/movie title`, `/show title` | allowed chats | Search without Claude. A year helps: `/movie Dune 2021`. Without a title, Vala asks for it and opens a reply box |
| `/status` | allowed chats | Your active requests; the approver sees all |
| `/upcoming` | allowed chats | The next 14 days |
| `/cancel` | allowed chats | Withdraw your own request before it is approved |
| `/pending` | approver | Requests waiting for a decision |
| `/health` | approver | Services, labels and free space |
| `/id` | anyone | This chat's id |

To decline with a reason, press Decline and then reply to the card with the reason.

## Privacy and security

- **The text of free-text messages is sent to Anthropic**, together with up to three of that chat's messages from the last 10 minutes. No library contents, release names, chat ids or usernames are added. Commands are not sent.
- A chat that is not allowed gets only its chat id, at most three times a day. Everything else it sends is ignored.
- Approval buttons check who pressed them, not only the chat.
- Vala opens no listening ports and does not follow redirects from arr-mcp.
- Logs hold chat and request ids. Message text appears only at `LOG_LEVEL=debug`.
- The database holds requests, including what was asked, and keeps closed ones for 180 days. It holds no tokens.
- Keep `.env` private. On Linux, Vala warns when other users can read it.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| The bot stops, and the log says another copy is polling | Only one process may use a token. Stop the other one |
| The approver gets no cards | The approver has not pressed Start. Requests wait in `/pending` |
| A label is missing from the approval card | It has no tag of that name in Radarr or Sonarr. Run `vala check` |
| Approve does not appear | Choose a label first, and fix any ⚠️ line on the card |
| Adding fails with a permission message | Set `permissions.safe_write` in arr-mcp and use a write-tier token |
| `arr-mcp` does not answer | Check the URL ends in `/mcp`, the Docker network, and `auth.allowed_hosts` |
| "I could not complete the check" | A service did not answer arr-mcp. Vala never treats that as "not found" |
| A grab fails in Radarr or Sonarr | Keep one Deluge client without tags, and set indexers to Any |
| Free text is not answered | Claude is unreachable, the key is wrong, or `LLM_DAILY_LIMIT` was reached. `/movie` and `/show` still work |
| `DATA_DIR ... is not writable` | With a bind mount, give the folder to user 65532, or use the named volume |

## Development

```bash
go test -race ./...
golangci-lint run ./...
go test -tags contract ./test/contract/   # needs Docker; real arr-mcp, mock services
scripts/scan.sh                           # secrets, govulncheck, gosec, Trivy
ANTHROPIC_API_KEY=... go test -tags live -run Phrases -v ./internal/intent/   # costs money
```

Layout: `cmd/vala`, and under `internal/`: `config`, `intent` (Claude), `arr` (arr-mcp client and tool allowlist), `request` (states and approval), `tracker` (downloads), `telegram`, `store` (SQLite), `i18n`. Tests use the stand-ins under `test/`. See [`PROGRESS.md`](PROGRESS.md) for decisions and what is untested.

Releases are run by hand: **Actions → Release → Run workflow** on `main`, or `gh workflow run Release`. Leave the version blank for the next `YYYY.M.PATCH`. It publishes the image and the binaries, and creates the tag; pushing a tag yourself releases nothing.

## Contributing

Issues and pull requests are welcome. Run the tests and the scan before sending one.

## License

[Apache-2.0](LICENSE)
