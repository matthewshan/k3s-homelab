#!/bin/sh
# Restores a backup into the world folder, if one was requested. Runs as an
# init container (Alpine/BusyBox) while BDS is stopped: after
# prestart-snapshot, so the world being replaced was just snapshotted, and
# before install-addons, which re-registers the add-ons with the world.
#
# A restore is requested by writing the archive's absolute path into
# $REQUEST. The minecraft-restore-request CronJob does that (README.md,
# "Restoring"). Supports Bedrockifier .mcworld files and the pre-start
# .tar.gz snapshots.
#
# If anything is wrong with the backup, the current world stays in place and
# the server starts as usual: the request is renamed to *.failed-<time>.
set -eu

DATA="${DATA:-/data}"
REQUEST="${REQUEST:-/backups/restore-request}"
LEVEL_NAME="${LEVEL_NAME:?}"

if [ ! -f "${REQUEST}" ]; then
  echo "no restore requested"
  exit 0
fi

ts="$(date +%Y%m%d-%H%M%S)"
src="$(head -n 1 "${REQUEST}")"
world="${DATA}/worlds/${LEVEL_NAME}"
stage="${DATA}/worlds/.restore-${ts}"

abort() {
  echo "RESTORE FAILED: $1. Starting with the current world."
  rm -rf "${stage}"
  mv "${REQUEST}" "${REQUEST}.failed-${ts}"
  exit 0
}

echo "restoring ${src}"
[ -f "${src}" ] || abort "${src} not found"
mkdir -p "${stage}"
case "${src}" in
  *.mcworld)
    # A .mcworld is a zip of the world folder's contents.
    unzip -q "${src}" -d "${stage}" || abort "could not unzip ${src}"
    new="${stage}"
    ;;
  *.tar.gz)
    # A pre-start snapshot holds worlds/<level> plus config files; only the
    # world is restored (the image rewrites server.properties on start).
    tar -xzf "${src}" -C "${stage}" || abort "could not untar ${src}"
    new="${stage}/worlds/${LEVEL_NAME}"
    ;;
  *)
    abort "${src} is not a .mcworld or .tar.gz"
    ;;
esac
[ -f "${new}/level.dat" ] || abort "${src} has no level.dat"
[ -d "${new}/db" ] || abort "${src} has no db folder"

# Keep the replaced world until the next restore, as a quick undo. (The
# pre-start snapshot from a moment ago has it too.)
rm -rf "${DATA}/worlds/.before-restore"
if [ -d "${world}" ]; then
  mv "${world}" "${DATA}/worlds/.before-restore"
fi
if [ "${new}" = "${stage}" ]; then
  mv "${stage}" "${world}"
else
  mv "${new}" "${world}"
  rm -rf "${stage}"
fi
mv "${REQUEST}" "${REQUEST}.done-${ts}"
echo "restored ${src} into ${world} (the previous world is in worlds/.before-restore)"
