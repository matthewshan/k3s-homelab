#!/bin/sh
# Offsite copy of the backups volume, run by cronjob-offsite.yaml in the
# rclone image (BusyBox sh). Copies new backups with `rclone copy` (never
# `sync`), then thins the offsite copies:
#   younger than 3 days    keep all (one every 6h)
#   3 to 7 days            keep the newest of each day
#   7 to 28 days           keep the newest of each week (Monday to Sunday)
#   older than 28 days     delete
# .mcworld files and pre-start snapshots are thinned separately.
#
# Env: DEST (rclone remote:path), DISCORD_WEBHOOK_URL (optional),
#      SRC (default /backups), RCLONE_CONF_SRC (default /secret/rclone.conf),
#      MIN_RECENT (default 4).
set -u
SRC=${SRC:-/backups}
RCLONE_CONF_SRC=${RCLONE_CONF_SRC:-/secret/rclone.conf}
MIN_RECENT=${MIN_RECENT:-4}
WORK=$(mktemp -d)

fail() {
  echo "FAILED: $1"
  if [ -z "${DISCORD_WEBHOOK_URL:-}" ]; then
    echo "no Discord webhook configured (Secret minecraft-bedrock-alerts), failure only logged"
    exit 1
  fi
  wget -q -T 20 -O /dev/null --header 'Content-Type: application/json' \
    --post-data "{\"content\":\"Minecraft offsite backup failed: $1\"}" \
    "$DISCORD_WEBHOOK_URL" || echo "posting to Discord failed"
  exit 1
}

[ -n "${DEST:-}" ] || fail "Secret minecraft-offsite has no destination"
# rclone rewrites its config when it refreshes the OAuth token, and the
# Secret mount is read-only.
cp "$RCLONE_CONF_SRC" "$WORK/rclone.conf" || fail "Secret minecraft-offsite has no rclone.conf"
export RCLONE_CONFIG="$WORK/rclone.conf"

# 1. Copy. Finished files only: Bedrockifier writes *.part and the pre-start
# snapshot *.partial before renaming, and --min-age skips anything still being
# written. --max-age 3d stops files that were thinned offsite from being
# uploaded again (the server keeps them up to 7 days). --immutable never
# overwrites a file that is already offsite.
rclone copy "$SRC" "$DEST" --immutable --min-age 10m --max-age 3d \
  --filter '- *.part' --filter '- *.partial' \
  --filter '+ /*.mcworld' --filter '+ /prestart/prestart-*' --filter '- *' -v \
  || fail "rclone copy to the offsite remote failed, see the job log"

# 2. Thin.
rclone lsf "$DEST" -R --files-only --format tp --separator ';' --time-format unix \
  --filter '+ /*.mcworld' --filter '+ /prestart/prestart-*.tar.gz' --filter '- *' \
  > "$WORK/list" || fail "listing the offsite remote failed"

now=$(date +%s)
# Local UTC offset in seconds, so days and weeks follow the server's clock.
z=$(date +%z)
off=$(( (${z:1:2} * 3600 + ${z:3:2} * 60) ))
[ "${z:0:1}" = "-" ] && off=$(( -off ))

# Safety: if backups stopped (no recent copies offsite), don't thin, so
# the last good copies are never aged out.
recent=$(awk -F';' -v now="$now" '$2 ~ /\.mcworld$/ && now - $1 < 3*86400' "$WORK/list" | wc -l)
if [ "$recent" -lt "$MIN_RECENT" ]; then
  echo "only ${recent} .mcworld offsite from the last 3 days, not thinning"
else
  sort -t';' -k1,1nr "$WORK/list" | awk -F';' -v now="$now" -v off="$off" '
    {
      t = $1; path = $2; age = now - t
      group = (path ~ /^prestart\//) ? "p" : "w"
      day = int((t + off) / 86400)
      if (age < 3 * 86400) next
      if (age < 7 * 86400) key = group "d" day
      else if (age < 28 * 86400) key = group "w" int((day - 4) / 7)
      else { print path; next }
      if (key in seen) print path; else seen[key] = 1
    }' > "$WORK/delete"
  # Each pre-start snapshot has a version file next to it.
  sed -n 's/\.tar\.gz$/.server-version.txt/p' "$WORK/delete" >> "$WORK/delete"
  if [ -s "$WORK/delete" ]; then
    rclone delete "$DEST" --files-from-raw "$WORK/delete" -v \
      || fail "deleting old offsite backups failed"
  else
    echo "nothing to thin"
  fi
fi

echo "offsite now holds:"
rclone size "$DEST" || true
rm -rf "$WORK"
