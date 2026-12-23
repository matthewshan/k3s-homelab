# minecraft-console

A small web page for running commands on Minecraft servers, with autocomplete. Built for phones.
It talks to servers through the SSH remote console of [itzg's images](https://github.com/itzg/docker-minecraft-bedrock-server) (`ENABLE_SSH=true`), so it doesn't need to run in the server's pod and updating it never restarts a server.

- **Autocomplete** for every command and argument: items, blocks, entities, effects, gamerules, `execute … run …` chains, coordinates and online players. Add-on items and blocks can be added per server.
- **Several servers**, picked from a menu.
- **Output** of each command, plus a live console log tab.
- **Guard rails:** blocks `save` (it would break live backups), `stop`, `transfer`, `wsserver`/`connect`, `reloadconfig`, including after `execute … run`. Rejects line breaks and control characters, so one request is always exactly one console line.
- **Login** with one password and a 30-day session cookie. Logins are throttled after 5 failures in 5 minutes.
- **Audit log:** every login and command (with client address, result and the first output lines) is logged as JSON to stdout.
- **Small:** about 10 MB of RAM (18 MB peak while loading the catalog), 11 MB image, no volume.

Bedrock only for now. The console connection already works for Java servers on itzg's image; Java needs its own autocomplete catalog.

## How it works

- One SSH session per server stays open. itzg's console sends every server output line to every session and feeds input one line at a time, so this app can share the console with other sessions, such as [Bedrockifier](https://github.com/Kaiede/Bedrockifier) backups. This was tested with a simulated backup running alongside 25 commands.
- The console has no request IDs, so a command's output is whatever the server printed until it went quiet (0.5 s after the last line, at most 8 s). A line printed by something else at that moment, like a player joining or a backup, can show up in the reply.
- The console's host key is trusted the first time it connects and pinned until the app restarts.
- The command catalog comes from Mojang's [bedrock-samples](https://github.com/Mojang/bedrock-samples) (`metadata/command_modules/mojang-commands.json`). It is downloaded at startup and again every 24 hours, so it follows new Bedrock releases. Commands still run if the download fails; only autocomplete is missing.

## Configuration

Environment:

| Variable | Default | |
|---|---|---|
| `APP_PASSWORD` | (required) | Login password. Changing it logs everyone out. |
| `CONFIG_FILE` | `/config/servers.json` | Server list, below. |
| `LISTEN_ADDR` | `:8080` | |
| `AUTH_DISABLED` | `false` | `true` runs without a login. Only for testing. |
| `COOKIE_INSECURE` | `false` | `true` allows the session cookie over plain HTTP. Only for local testing. |
| `COMMANDS_URL`, `VERSION_URL` | bedrock-samples on GitHub | Override the catalog source (`file://` works). |

`servers.json`:

```json
{
  "servers": [
    {
      "id": "survival",
      "name": "Survival",
      "edition": "bedrock",
      "console": "minecraft-bedrock-console.minecraft-bedrock:2222",
      "passwordEnv": "SURVIVAL_CONSOLE_PASSWORD",
      "extraIdsFile": "/config/survival-extra-ids.txt",
      "allowlistFromEnv": true
    }
  ]
}
```

- `console`: host:port of the itzg SSH console. To reach it from another pod, set `REMOTE_CONSOLE_BIND_ADDRESS=0.0.0.0:2222` on the server and restrict the port with a network policy.
- `passwordEnv` or `passwordFile`: the console password, which is itzg's `RCON_PASSWORD`. Set it to a fixed secret on the server, or point `passwordFile` at itzg's `.remote-console.yaml`. It is re-read on every reconnect.
- `extraIdsFile` (optional): add-on identifiers for autocomplete, one per line as `item <id>` or `block <id>`. Generate it from the packs:

  ```sh
  minecraft-console pack-ids path/to/pack-dir some.mcaddon other.mcpack > extra-ids.txt
  ```

  It prints identifiers only, never pack content.
- `allowlistFromEnv`: set it when the allow-list is rewritten on every start (itzg `ALLOW_LIST_USERS`). After `allowlist add` or `remove`, the page then reminds you that the change is temporary.

## Development

```sh
go test ./...
CONFIG_FILE=servers.json APP_PASSWORD=dev COOKIE_INSECURE=true LISTEN_ADDR=127.0.0.1:8099 go run .
```

Releases: push a tag `vX.Y.Z`. CI builds `ghcr.io/matthewshan/minecraft-console:X.Y.Z` for amd64 and arm64.

## Try it locally with Docker

```sh
docker compose up --build
```

This starts a throwaway Bedrock server and the console. Open http://localhost:8099 and log in with `test`. The first start downloads the server (about 100 MB), so autocomplete and the console can take a minute. `docker compose down -v` stops everything and deletes the test world.
