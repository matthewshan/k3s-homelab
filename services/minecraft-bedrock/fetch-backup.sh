#!/bin/sh
# Picks a backup, checks it and writes a restore request for restore-world.sh.
# Runs in the rclone image (BusyBox sh). Used by the minecraft-restore-request
# and minecraft-restore-drill CronJobs (cronjob-restore.yaml).
#
# SOURCE:
#   list                print the backups here and offsite, request nothing
#   latest              newest .mcworld on the backups volume (default)
#   <file>              a file on the backups volume, e.g.
#                       survival.20261223-080500.mcworld or
#                       prestart/prestart-20261223-030000.tar.gz
#   offsite             newest .mcworld on the offsite remote
#   offsite:<file>      a file on the offsite remote
# BACKUPS: the backups volume (default /backups)
# STAGE:   where the chosen backup and the request go (default $BACKUPS). Local
#          files are copied there too: the restart that does the restore first
#          takes a new pre-start snapshot and prunes the oldest one, which
#          could be the very file you asked for.
set -eu
SOURCE="${SOURCE:-latest}"
BACKUPS="${BACKUPS:-/backups}"
STAGE="${STAGE:-${BACKUPS}}"
RCLONE_CONF_SRC="${RCLONE_CONF_SRC:-/secret/rclone.conf}"
DEST_FILE="${DEST_FILE:-/secret/destination}"

die() { echo "ERROR: $1"; exit 1; }

# Sets $dest and the rclone config from Secret minecraft-offsite.
offsite_setup() {
  [ -f "${RCLONE_CONF_SRC}" ] && [ -f "${DEST_FILE}" ] \
    || die "Secret minecraft-offsite is missing (README.md, Offsite backups)"
  cp "${RCLONE_CONF_SRC}" /tmp/rclone.conf
  export RCLONE_CONFIG=/tmp/rclone.conf
  dest="$(cat "${DEST_FILE}")"
}

# A failed run must not leave an older request behind.
if [ "${SOURCE}" != list ]; then
  rm -f "${STAGE}/restore-request"
fi

case "${SOURCE}" in
  list)
    echo "On the backups volume (newest first):"
    (cd "${BACKUPS}" && ls -1t -- *.mcworld prestart/*.tar.gz 2>/dev/null) || true
    if [ -f "${RCLONE_CONF_SRC}" ]; then
      offsite_setup
      echo "Offsite, with each file's time (newest first):"
      rclone lsf "${dest}" -R --files-only --format tp --separator '  ' \
        --include '/*.mcworld' --include '/prestart/*.tar.gz' | sort -r
    fi
    exit 0
    ;;
  latest)
    name="$(cd "${BACKUPS}" && ls -1t -- *.mcworld 2>/dev/null | head -n 1)" || true
    [ -n "${name}" ] || die "no .mcworld files in ${BACKUPS}"
    file="${BACKUPS}/${name}"
    ;;
  offsite|offsite:*)
    offsite_setup
    name="${SOURCE#offsite}"
    name="${name#:}"
    if [ -z "${name}" ]; then
      name="$(rclone lsf "${dest}" --files-only --format tp --separator ';' --time-format unix \
        --include '/*.mcworld' | sort -t';' -k1,1n | tail -n 1 | cut -d';' -f2)"
      [ -n "${name}" ] || die "no .mcworld files offsite"
    fi
    rm -rf "${STAGE}/restore"
    mkdir -p "${STAGE}/restore"
    file="${STAGE}/restore/$(basename "${name}")"
    echo "downloading ${name} from offsite"
    rclone copyto "${dest}/${name}" "${file}" -v || die "download of ${name} failed"
    ;;
  *)
    file="${BACKUPS}/${SOURCE}"
    [ -f "${file}" ] || die "${file} not found. Backups: $(cd "${BACKUPS}" && ls -1 -- *.mcworld prestart/*.tar.gz 2>/dev/null | tr '\n' ' ')"
    ;;
esac

case "${file}" in
  *.mcworld) unzip -l "${file}" | grep -q ' level\.dat$' || die "${file} has no level.dat" ;;
  *.tar.gz) tar -tzf "${file}" | grep -q '^worlds/[^/]*/level\.dat$' || die "${file} has no world" ;;
  *) die "${file} is not a .mcworld or .tar.gz" ;;
esac

case "${SOURCE}" in
  offsite|offsite:*) ;;
  *)
    rm -rf "${STAGE}/restore"
    mkdir -p "${STAGE}/restore"
    cp -p "${file}" "${STAGE}/restore/" || die "could not copy ${file}"
    file="${STAGE}/restore/$(basename "${file}")"
    ;;
esac

echo "${file}" > "${STAGE}/restore-request"
echo "restore requested: ${file} ($(du -h "${file}" | cut -f1))"
