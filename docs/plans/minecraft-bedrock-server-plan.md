# Handoff: Minecraft Bedrock server on k3s (with add-ons and backups)

## Goal

Run a free, self-hosted Minecraft **Bedrock** server in this k3s cluster. It should:

- Run free community **add-ons** (furniture and farming), as a replacement for paid Marketplace packs.
- Let **Switch, Xbox and PlayStation** players join, plus phone and PC players.
- Have **reliable, tested backups**, including an offsite copy.

The user plays on **Nintendo Switch**, so console joining is a hard requirement, not a nice-to-have.

## Locked decisions (2026-12-22)

These supersede the brainstorm below where they differ. Test results are in "Phase 0 findings" at the end.

| Topic | Decision |
|---|---|
| World | Survival, easy, max 10 players, `VIEW_DISTANCE=10`. Allow-list off while LAN-only, on (with gamertags) before any outside access. |
| Versions | `VERSION=LATEST` plus a 05:00 nightly restart. A `prestart-snapshot` init container tars the world (server stopped) before every start; keeps 7. |
| Live backups | Bedrockifier sidecar over itzg's SSH console, every 3h, trim 2/14 days, min 4. In-cluster volume only for now. |
| Alerting | `minecraft-backup-watch` CronJob, Discord webhook (optional Secret `minecraft-bedrock-alerts`), alerts on backups older than 8h. |
| Offsite | Deferred. A suspended rclone CronJob ships later. Backend (Google Drive, R2 or B2) chosen when enabled. |
| Networking | NetherNet: TCP 19132 signaling and UDP 19132 gameplay. LoadBalancer `192.168.1.196`; switch to `hostNetwork` if WebRTC fails through the LB. |
| Console joining | MCXboxBroadcast standalone (build ≥167, 26.70 support) on a separate Microsoft account. |
| Remote access | Router port forward of TCP+UDP 19132 with `SERVER_PUBLIC_IP`. **playit is no longer the plan:** its free Bedrock tunnel needs external signaling, which BDS lacks. If you're behind CGNAT, fallbacks in order: BDS 27.0 `stun-server`, playit custom UDP with `server-udp-ports public:local`, playit + WaterdogPE, a VPS. |
| Add-ons | Modern Furniture 14.6 (author's site) and Farmer's Delight 5.0.5 (author's GPLv3 GitHub repo). Pinned by sha256, fetched at install time. Never committed, never fetched from CurseForge. No experimental toggles needed. |
| Rollout | PR A: server and backups. PR B: add-ons, allow-list, MCXboxBroadcast. PR C: remote access, offsite plumbing, runbook. Each is merged by you and tested before the next. |

## Decisions already made (original brainstorm)

| Topic | Decision | Reason |
|---|---|---|
| Hosting | Self-host in this k3s cluster | Free. Free hosts like Aternos are limited, and the Oracle free tier is ARM while BDS is x86-only. |
| Server software | Official Bedrock Dedicated Server (BDS) via `itzg/minecraft-bedrock-server` | Vanilla behavior. Official add-ons work. The image manages BDS versions. |
| Mods | Bedrock **add-ons** (behavior and resource packs), not plugin loaders | Endstone and LeviLamina break on every Mojang update, and LeviLamina is mostly Windows-only. |
| Paid Marketplace add-ons | **Not usable.** The user's wishlist had FURNITURE (XP Games) and Crops & Farms 1.5. | Marketplace content is encrypted, tied to the buyer's account, and its license doesn't allow it on a dedicated server. |
| Console joining | **MCXboxBroadcast** | Consoles can't add servers by IP. MCXboxBroadcast advertises the server as a joinable Xbox Live friend session, which works the same on all three consoles. |
| Add-ons | **Modern Furniture and Farmer's Delight Bedrock** (confirmed by the user) | Free, popular and still maintained |
| Remote access | **playit.gg** (confirmed by the user) | Free UDP tunnel. No router port forward needed. |

## Chosen add-ons (free, CurseForge only)

Bedrock now uses year-based versions. The newest version listed on CurseForge is **26.70** as of 2026-12-22.

1. **Modern Furniture**: https://www.curseforge.com/minecraft-bedrock/addons/modern-furniture-minecraft-bedrock
   - The pack title advertises 750+ blocks, with about 3.2M downloads. Updated 2026-12-14 for 26.70.
   - Ships as a separate behavior pack (BP) and resource pack (RP). **Install both.**
2. **Farmer's Delight Bedrock (unofficial port)**: https://www.curseforge.com/minecraft-bedrock/addons/farmer-s-delight-bedrock-unofficial
   - Version 5.0.4, about 955K downloads, last updated 2026-07-25 for 26.30. **Test it on the current BDS version before relying on it.**
   - Not compatible with worlds that used Farmer's Delight versions older than 4.0.0. That doesn't matter for a new world.
- Fallback: **Furniture Craft** (https://www.curseforge.com/minecraft-bedrock/addons/furniture-craft). It explicitly needs no experimental toggles, but its last update was for 26.30.
- **Download only from CurseForge or the real MCPEDL (mcpedl.com).** Avoid reupload sites like 9minecraft, mc-mod.net and mcpedl.org.
- Check each pack's `manifest.json` for whether it needs experimental toggles. Neither CurseForge page above says.

## Cluster facts (verified in this repo)

- **GitOps:** Argo CD ApplicationSet `services/services-appset.yaml` picks up every directory matching `services/*`. A new `services/minecraft-bedrock/` folder becomes an app with **namespace `minecraft-bedrock`**, auto-sync and prune turned on, and the `kustomize-build-with-helm` plugin. Raw manifests, as in `services/n8n/`, or `helmCharts:` in kustomization both work.
- **LoadBalancer:** a Cilium LB-IPAM pool provides 192.168.1.193 to 192.168.1.198 (`infrastructure/networking/cilium/ip-pool.yaml`). Pin a stable IP for the router port forward. The annotation should be `lbipam.cilium.io/ips`; check it against the installed Cilium version.
- **Storage:** Longhorn with `persistence.defaultClassReplicaCount: 1` (`infrastructure/storage/longhorn/values.yaml`). **There is only one replica and no Longhorn backup target is configured.** Today a single disk or node failure means the data is lost. The backup work below has to fix that.
- **Secrets:** External Secrets with the `ClusterSecretStore` named `infisical`. See `services/paseo/external-secret.yaml` for the pattern. Put backup credentials in Infisical, never in git.
- **Cloudflare Tunnel and Twingate can't carry public Bedrock traffic.** Bedrock uses UDP, Cloudflare Tunnel doesn't proxy public UDP, and Twingate would require every player to install a client.
- Repo rules (from memory): agents may push branches to k3s-homelab, but **never push to main and never merge**. Open a PR and stop there.

## Proposed layout

```
services/minecraft-bedrock/
  kustomization.yaml
  ns.yaml
  pvc.yaml                 # Longhorn RWO, /data (world, packs, configs). Start at ~5Gi.
  deployment.yaml          # BDS, plus MCXboxBroadcast and playit sidecars; strategy: Recreate
  service.yaml             # type LoadBalancer, UDP 19132 (and 19133 for IPv6 if wanted), pinned IP
  external-secret.yaml     # backup credentials and playit secret key
  backup-cronjob.yaml      # see Backups
  README.md                # ops runbook: add packs, update version, restore
```

### BDS container (`itzg/minecraft-bedrock-server`)
- Environment variables: `EULA=TRUE`, `VERSION` (see the version policy), `SERVER_NAME`, `GAMEMODE`, `DIFFICULTY`, `ALLOW_LIST=true` with `ALLOW_LIST_USERS=<gamertags>`, `ONLINE_MODE=true`, and `TEXTUREPACK_REQUIRED=true` so resource packs are forced onto clients.
- Use `stdin: true` and `tty: true`, so the image's `send-command` helper can send console commands. Backups need this.
- Resources: start with requests of about 1 CPU and 1.5Gi memory, and a memory limit of about 3Gi. Tune after testing with add-ons.
- Run only one replica, with `strategy: Recreate`. The volume is ReadWriteOnce, and two copies of the server must never share a world.

### Installing add-ons
- Copy the BP into `/data/behavior_packs/<name>/` and the RP into `/data/resource_packs/<name>/`. Each `.mcpack` or `.mcaddon` file is a zip.
- Register them in `/data/worlds/<level-name>/world_behavior_packs.json` and `world_resource_packs.json` using each manifest's `header.uuid` and `header.version`.
- **Experimental toggles:** BDS has no menu for them. If a pack needs them, create the world on a phone or PC with the toggles turned on and upload that world, or edit the `experiments` entries in `level.dat` with an NBT editor.
- A good way to put the packs in place reproducibly is an init container or a one-time Job that downloads pinned file versions. Writing them into the PVC by hand also works.
- Switch, Xbox and PlayStation players get the packs automatically when they join. Consoles can't import add-on files themselves.

### MCXboxBroadcast (console access)
- Run the standalone build as a sidecar or a separate Deployment, and point it at the BDS IP and port.
- It needs a **spare Microsoft account**. The first login uses a device code, so read it from the logs. It keeps its auth cache in a directory, so give it a small PVC or a subPath on the main one.
- Players add that account as a friend once, then join from the Friends tab.
- Verify the current image or jar distribution and the config format from the project's GitHub. **This hasn't been checked yet.**

### Version policy
- Consoles update Minecraft automatically, and the server version must match what the clients run.
- `VERSION=LATEST` keeps up, but an update can upgrade the world on restart and might break an add-on.
- **Recommendation:** take a backup before every BDS version change, so a bad upgrade can always be rolled back. Whether to automate this with a pre-update backup or use `LATEST` plus scheduled backups is open question 4 below.

## Backups (requirement: tested and offsite)

### Why a plain disk snapshot isn't enough
BDS writes world data (LevelDB) continuously. Copying files while the server is running can capture a corrupted world. BDS has a built-in procedure for safe live backups:

1. `save hold`: pause writes and flush to disk.
2. `save query`: repeat until it reports the data is ready. The output lists the files and the **byte length to copy** for each.
3. Copy the world. Truncate each file to the byte length that `save query` reported. This step matters.
4. `save resume`: start writing again.

### Recommended layered design

| Layer | What | Frequency and retention | Protects against |
|---|---|---|---|
| 1. World backups | A script inside the pod runs the save hold/query/resume steps above, then writes a `tar.zst` of `worlds/` plus packs and configs into a `/data/backups` or `/backups` volume | Hourly while players are online, or every few hours. Keep the last 24. | Griefing, a bad add-on, a bad version upgrade |
| 2. Offsite copy | **restic** pushes the backup archives to S3-compatible storage. **Cloudflare R2's free tier (10 GB)** suits a user already on Cloudflare; Backblaze B2's free 10 GB is an alternative. Credentials and the restic password come from Infisical via ExternalSecret. | Daily. `forget --keep-daily 14 --keep-weekly 8 --keep-monthly 6`, then `prune`. | Node, disk or cluster loss |
| 3. Longhorn (cluster-wide improvement) | Configure a Longhorn **backup target** (the same R2 or B2 bucket under a separate prefix) and a `RecurringJob` for snapshots and backups | Daily | Volume loss for this and every other PVC. Replica count is 1 today. |

Layer 1 and 2 are the real Minecraft backups. Layer 3 is a good cluster improvement, but by itself it only gives crash-consistent copies.

#### Implementation options for layer 1, to check before building
- **A (simplest):** a sidecar container in the BDS pod that runs the backup on a loop. Because it's in the same pod, it can reach the server console. Use `shareProcessNamespace` or the shared stdin and `send-command`.
- **B:** a Kubernetes CronJob that runs `kubectl exec` into the pod to run `send-command save hold` and so on, then copies the files out. This needs a ServiceAccount with `pods/exec` in the namespace. It's more moving parts.
- **C:** an existing community tool. Evaluate **kaiede/minecraft-bedrock-backup**, which is designed for BDS `save hold` and Docker. `itzg/mc-backup` targets Java servers through RCON, so confirm whether it supports Bedrock before choosing it.
- Whichever you pick, the script must **always run `save resume`**, even when the copy fails (use a trap). If it doesn't, the world stops saving.

### Restore runbook (write it into the README)
1. Scale the Deployment to 0.
2. Get the archive back: `restic restore <snapshot> --target /tmp/r`, or use the latest local tarball.
3. Mount the PVC in a temporary pod, move the current `worlds/<level>` aside, and extract the backup.
4. Scale the Deployment back to 1, then join and check the world and add-ons.

### Definition of done for backups
- [ ] A backup taken while a player is online restores to a world that loads without errors, and the add-on blocks are still present.
- [ ] restic snapshots appear in the bucket, and `restic check` passes.
- [ ] A **full restore drill** has been done once, from offsite storage into a fresh PVC, and documented.
- [ ] Alerting (Grafana is available in `infrastructure/monitoring/grafana`) or at least a visible log line when a backup fails or is older than 26 hours.

## Open questions for the user
1. ~~Remote access~~: **decided, use playit.gg.** Run the playit agent as a sidecar or separate Deployment, with its secret key in Infisical via ExternalSecret. Create a Bedrock (UDP) tunnel to BDS on 19132. Point MCXboxBroadcast at the **playit public address** so remote console players can reach it. Keep the LoadBalancer Service for LAN play. Check the current playit agent image and config on its site.
2. **Spare Microsoft account** for MCXboxBroadcast: does the user have one, or should they create one?
3. **Offsite storage:** Cloudflare R2 or Backblaze B2? Free tiers on both are about 10 GB.
4. **Version policy:** `VERSION=LATEST` with automatic pre-update backups, or pin the version and bump it by hand?
5. **Players:** expected count, gamertags for the allow-list, and game mode (survival or creative).
6. Any add-ons beyond Modern Furniture and Farmer's Delight?

## Player-side notes (for the user's friends)
- Every player needs a Microsoft account. Switch players also need Nintendo Switch Online. Each console's online subscription rules apply.
- Xbox privacy settings and child-account settings must allow "join multiplayer games" and cross-network play. This is the most common reason someone can't join.
- To join: add the broadcast account as a friend, then open Minecraft, go to Play, then Friends, and join the session.

## Suggested order of work
1. Create a branch, deploy BDS, the PVC and the LB Service. Join from a phone or PC over the LAN.
2. Add the two add-ons and confirm they load (check the experimental toggles).
3. Add MCXboxBroadcast and join from the Switch.
4. Add remote access with playit.gg, and switch MCXboxBroadcast to the playit address.
5. Set up backups for layers 1 and 2, then **do a restore drill**. Add layer 3 separately, since it affects the whole cluster.
6. Write the README runbook, then open a PR. Don't merge it.

## Phase 0 findings (2026-12-22, BDS 1.26.71.1, run headless in the agent pod)

See "Locked decisions" at the top for what changed because of these results.

- **Version:** `1.26.71.1`, branch `r/26_u7`. Linux x86_64 build runs with no missing libraries.
- **Memory:** a vanilla world with no players idles at **about 350 MB RSS**. The node has about 1.5 GB free, so requests are set at 768Mi with a 2Gi limit.
- **Transport:** there's **no `transport` key** any more; NetherNet is the only transport. At startup the server logs `Signed in to signaling service successfully` (Mojang's signaling service).
- **Network keys** (from the default `server.properties`):
  - `server-ip`: the TCP signaling bind address.
  - `server-public-ip`: must be set when behind NAT or a port forward.
  - `server-udp-ports`: a single port or a range, and either can take a **`public:local` mapping** (e.g. `29489:19132`). Public and local ports don't have to match.
  - `enable-lan-visibility` (default true): answers LAN discovery on UDP 7551.
  - `view-distance` defaults to 32. Use 10–12 for Switch 1 and the node's RAM.
- **itzg env vars exist** for all of these: `SERVER_IP`, `SERVER_PUBLIC_IP`, `SERVER_UDP_PORTS`, `ENABLE_LAN_VISIBILITY`, `VIEW_DISTANCE` (from `property-definitions.json`).
- **Safe live backup still works the same way.** `save hold`, then `save query`, prints `Data saved. Files are now ready to be copied.` and then `path:length, …`. Copying each file truncated to its length, then `save resume`, gave a world that **booted as the existing world** (no "CREATING VANILLA WORLD", no errors). That's the protocol Bedrockifier implements.
- **Add-ons tested on 1.26.71.1 (fresh world, content log on):**
  - **Modern Furniture WE 14.6** (BP uuid `3372f9e4-e31e-440a-bf8e-ea45c1f1d9a5` v1.0.1, RP `74bd31f3-4b66-446c-b8b2-65d01ac591a9` v1.0.1). Source: the author's site trmc-addons.com, which CurseForge links to, same 2026-12-14 release for 26.70. License "All Rights Reserved". **Loads with no errors.**
  - **Farmer's Delight 5.0.5** (BP `d0131071-9ec1-edcd-6871-857c700703d8`, RP `98836a6c-fe16-60f4-87a4-5afb6439bd9f`). Built `.mcaddon` from the author's GPLv3 repo ShangguanXi/FarmersDelightBedrock, last changed in commit `76485e4`. Newer than CurseForge 5.0.4. **Loads, with one JSON error:** `entities/lightning_bolt.json` overrides the vanilla `minecraft:item` (dropped item) entity using the old `deals_damage: false`, and 26.70 expects a string. The override is probably ignored, leaving vanilla behavior. **Check in game that dropped items fall and despawn normally**, and if they don't, remove that file at install time. Four harmless "custom component not used" scripting warnings.
  - **Neither pack needs experimental toggles.** They use only stable script modules: `@minecraft/server` 2.8.0 / 2.4.0 and `server-ui` 2.0.0.
  - Memory with both packs: about 470 MB RSS at idle.
- **Still open:**
  - Bedrockifier itself is tested in PR A.
  - Client joins, LoadBalancer vs hostNetwork, and MCXboxBroadcast are tested at home.
