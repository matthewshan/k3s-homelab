# Minecraft Bedrock server on k3s: decisions and findings

**Status (2026-12-23): live.** Players join from the Friends tab with no VPN and no router port forward. Joins work from a phone, an Xbox and a Switch 2.

To run or change the server, use [`services/minecraft-bedrock/README.md`](../../services/minecraft-bedrock/README.md). This doc records what was decided, why, and what testing showed. The original brainstorm is in this file's git history.

## Goal

Run a free, self-hosted Minecraft **Bedrock** server in this k3s cluster. It should:

- Run free community **add-ons** (furniture and farming).
- Let **Switch, Xbox and PlayStation** players join, plus phone and PC players, including friends outside the home network.
- Have **reliable, tested backups**, including an offsite copy.

## Decisions

| Topic | Decision |
|---|---|
| World | Survival, easy, max 10 players, allow-list on. Cheats and coordinates on, keepInventory on, mob griefing off. |
| Performance | `VIEW_DISTANCE=12`, `TICK_DISTANCE=6`, 1.5 cores and 1.5Gi reserved, no CPU limit. If slow server warnings appear, lower `TICK_DISTANCE` to 4 first, then `VIEW_DISTANCE` to 10. |
| Versions | `VERSION=LATEST` plus a 03:00 nightly restart (was 05:00; moved 2026-12-23 to anchor the 6h backups). A `prestart-snapshot` init container tars the world (server stopped) before every start; keeps 7. |
| Live backups | Bedrockifier sidecar over itzg's SSH console, every 6h from the 03:00 restart, trim 3/7 days, min 4 (was 3h, 2/14; changed 2026-12-23 per the user's retention). |
| Alerting | `minecraft-backup-watch` CronJob, Discord webhook (optional Secret `minecraft-bedrock-alerts`), alerts on backups 13h old or more (was 8h with 3h backups). |
| Offsite | Google Drive, with an rclone CronJob 30 min after each backup. Keeps all for 3 days, daily up to 7 days, weekly up to 4 weeks. |
| Networking | NetherNet: a TCP 19132 join request, then UDP 19132 gameplay. LoadBalancer `192.168.1.196`. `hostNetwork` wasn't needed. |
| Console joining | MCXboxBroadcast standalone on a separate Microsoft account, as its own Deployment. |
| Remote access | playit.gg custom **UDP** tunnel. `SERVER_PUBLIC_IP` and `SERVER_UDP_PORTS=<public port>:19132` point players at it. |
| Add-ons | Modern Furniture 14.6 (author's site) and Farmer's Delight 5.0.5 (author's GitHub repo). Pinned by sha256, fetched at install time, never committed. No experimental toggles needed. |

## Why

- **Self-hosted here:** free. Hosts like Aternos are limited, and Oracle's free tier is ARM while BDS is x86-only.
- **Official BDS with add-ons, not plugin loaders:** Endstone and LeviLamina break on every Mojang update, and LeviLamina is mostly Windows-only.
- **`VERSION=LATEST`:** consoles update themselves and must match the server's version. The snapshot before every start is the way back from a bad update.
- **MCXboxBroadcast:** consoles can't add servers by IP. It shows the server as a joinable friend session, the same way on all three consoles. It needs its own account because you can't friend or join yourself.
- **playit with a plain UDP tunnel:**
  - Cloudflare Tunnel doesn't carry public UDP, Twingate would need a client on every device, and a port forward needs router access.
  - The broadcaster passes the TCP join request to BDS inside the cluster, so only UDP gameplay has to cross the internet.
  - playit's own Bedrock (NetherNet) tunnel needs external signaling, which BDS lacks. Its guide adds a WaterdogPE proxy. The plain UDP tunnel avoids that.
  - The cost: everyone's gameplay goes through playit, including players at home.
- **Bedrockifier for live backups:** BDS writes its world all the time, so copying files from a running server can capture a corrupted world. Bedrockifier uses the server's own `save hold`, `save query`, `save resume` steps.

## Findings

### Going live (2026-12-23)

- A phone, an Xbox and a Switch 2 joined through the Friends tab, the broadcaster and playit.
- The Switch 2 took about 2 minutes to join the first time and 12 seconds the next, probably because it had already downloaded the add-ons.
- **Add Server** can't use the playit address, because the tunnel has no TCP.
- The broadcaster image runs as UID 1001 and fails under any other.

### Headless tests (2026-12-22, BDS 1.26.71.1)

- **Memory:** about 350 MB idle with no players, about 470 MB with both add-ons.
- **Transport:** NetherNet is the only one; there's no `transport` setting any more.
- **Network settings** (all have itzg env vars):
  - `server-public-ip` must be set behind NAT, as an IP and not a hostname.
  - `server-udp-ports` takes a port or a range, and a `public:local` mapping.
  - `view-distance` defaults to 32, which is heavy for Switch 1 and this node.
- **Live backup:** a copy taken with `save hold` and `save query`, with each file cut to the reported length, started as the existing world with no errors.
- **Modern Furniture 14.6:** loads with no errors.
- **Farmer's Delight 5.0.5:** loads with one error. `entities/lightning_bolt.json` overrides the dropped-item entity (`minecraft:item`) in an old format that 26.70 rejects. The override is probably ignored. If dropped items misbehave in the game, remove that file at install time.

## Still open

- Test Switch 1 (the weakest device) and PlayStation.
- Check in the game that dropped items fall and can be picked up.
- Play a longer session with several people, to see how much lag playit adds.
- Run the restore drill in the cluster (see the README). The first Google Drive copy worked on 2026-12-23.
- Check that day/night stops when the last player leaves. The pause pack has only passed a local test.
- BDS 27.0 (in preview on 2026-12-22) adds `stun-server`, which finds the public address by itself. Once it's stable, test whether it can replace playit.
- Longhorn keeps one replica and has no backup target. That affects every volume in the cluster, not only this one.
