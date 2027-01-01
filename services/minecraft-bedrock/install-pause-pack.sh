#!/bin/sh
# Installs our own "pause when empty" behavior pack (pause-when-empty.js, plus
# the teleport commands in player-teleport.js) and registers it with the world. Runs as an init container (Alpine/BusyBox)
# after install-addons.sh, which writes the world's pack list.
set -eu

DATA="${DATA:-/data}"
SCRIPTS="${SCRIPTS:-/scripts}"
LEVEL_NAME="${LEVEL_NAME:?}"
UUID="5b0c3a86-6f0e-4a1f-9a55-0a5f6d0d7c11"
VERSION="1, 0, 0"
PACK="${DATA}/behavior_packs/pause_when_empty"
LIST="${DATA}/worlds/${LEVEL_NAME}/world_behavior_packs.json"

mkdir -p "${PACK}/scripts"
cp "${SCRIPTS}/pause-when-empty.manifest.json" "${PACK}/manifest.json"
cp "${SCRIPTS}/pause-when-empty.js" "${PACK}/scripts/main.js"
cp "${SCRIPTS}/player-teleport.js" "${PACK}/scripts/player-teleport.js"

if [ ! -f "${LIST}" ]; then
  echo "no pack list at ${LIST}, not registering the pause pack"
elif grep -q "${UUID}" "${LIST}"; then
  echo "pause pack already registered"
else
  # Insert it as the first entry, right after the opening bracket.
  sed "1s/^\[\$/[\n  {\"pack_id\": \"${UUID}\", \"version\": [${VERSION}]},/" "${LIST}" > "${LIST}.new"
  if grep -q "${UUID}" "${LIST}.new"; then
    mv "${LIST}.new" "${LIST}"
    echo "pause pack registered with world ${LEVEL_NAME}"
  else
    rm -f "${LIST}.new"
    echo "WARNING: unexpected format in ${LIST}, not registering the pause pack"
  fi
fi
