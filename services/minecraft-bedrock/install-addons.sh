#!/bin/sh
# Installs the pinned Bedrock add-ons into the server's data volume and
# registers them with the world. Runs as an init container (Alpine/BusyBox)
# while BDS is stopped.
#
# Pack files come from the authors' own sources, pinned by sha256, and are
# cached in $DATA/addons so they're downloaded once. They are never committed
# to this (public) repo and never fetched from CurseForge.
#
# To update a pack: change its URL, sha256 and version below. A failed
# download keeps the previously installed versions, so a vanished URL can't
# take the server down.
set -eu

DATA="${DATA:-/data}"
LEVEL_NAME="${LEVEL_NAME:?}"
CACHE="${DATA}/addons"
WORLD="${DATA}/worlds/${LEVEL_NAME}"

# Modern Furniture WE 14.6 by Trotamundos872 (26.70). All Rights Reserved:
# download for our own server only, never redistribute.
MF_BP_URL="https://www.trmc-addons.com/add-ons/modern-furniture/download/Modern%20Furniture%20WE%2014.6%20BP.mcpack"
MF_BP_SHA="6c3a9233c7ae7763845a25c6e723c9f78608085a59e2c0ee0cce7f73c004e5c4"
MF_RP_URL="https://www.trmc-addons.com/add-ons/modern-furniture/download/Modern%20Furniture%20WE%2014.6%20RP.mcpack"
MF_RP_SHA="efbe237f3b873e6abfce30c39ac875a5f70e3d225e60a23851e8042bc901273b"
MF_BP_UUID="3372f9e4-e31e-440a-bf8e-ea45c1f1d9a5"; MF_BP_VER="1, 0, 1"
MF_RP_UUID="74bd31f3-4b66-446c-b8b2-65d01ac591a9"; MF_RP_VER="1, 0, 1"

# Farmer's Delight Bedrock 5.0.5 (GPLv3), built .mcaddon from the author's
# repo, pinned to commit 76485e4.
FD_URL="https://raw.githubusercontent.com/ShangguanXi/FarmersDelightBedrock/76485e40500a8ed32265f7fc510f06d5e0e4cb94/FarmersDelightV5.0.5-26.0%2B.mcaddon"
FD_SHA="cb73ad73f266d031993ad5744c4112e50256f11011c45428d0242b3f3698ee73"
FD_BP_UUID="d0131071-9ec1-edcd-6871-857c700703d8"; FD_BP_VER="5, 0, 5"
FD_RP_UUID="98836a6c-fe16-60f4-87a4-5afb6439bd9f"; FD_RP_VER="5, 0, 5"

marker="${MF_BP_SHA} ${MF_RP_SHA} ${FD_SHA}"
# BDS creates the pack folders on its first install, but on an empty volume
# (after a disk loss, or in the restore drill) this runs before that.
mkdir -p "${CACHE}" "${WORLD}" "${DATA}/behavior_packs" "${DATA}/resource_packs"

# Registers the add-ons with the world. Also runs when they're already
# installed, so a world restored from an older backup always gets them.
register() {
  cat > "${WORLD}/world_behavior_packs.json" <<EOF
[
  {"pack_id": "${MF_BP_UUID}", "version": [${MF_BP_VER}]},
  {"pack_id": "${FD_BP_UUID}", "version": [${FD_BP_VER}]}
]
EOF
  cat > "${WORLD}/world_resource_packs.json" <<EOF
[
  {"pack_id": "${MF_RP_UUID}", "version": [${MF_RP_VER}]},
  {"pack_id": "${FD_RP_UUID}", "version": [${FD_RP_VER}]}
]
EOF
}

if [ -f "${CACHE}/.installed" ] && [ "$(cat "${CACHE}/.installed")" = "${marker}" ]; then
  register
  echo "add-ons already installed at the pinned versions"
  exit 0
fi

# fetch <file> <sha256> <url>: use the cached copy if it matches, else download.
fetch() {
  f="${CACHE}/$1"
  if [ -f "${f}" ] && echo "$2  ${f}" | sha256sum -c -s; then
    echo "using cached $1"
    return 0
  fi
  echo "downloading $1"
  rm -f "${f}.partial"
  wget -q -T 60 -O "${f}.partial" "$3" || { echo "download failed: $1"; rm -f "${f}.partial"; return 1; }
  if ! echo "$2  ${f}.partial" | sha256sum -c -s; then
    echo "checksum mismatch: $1"
    rm -f "${f}.partial"
    return 1
  fi
  mv "${f}.partial" "${f}"
}

if ! { fetch modern-furniture-bp.mcpack "${MF_BP_SHA}" "${MF_BP_URL}" &&
       fetch modern-furniture-rp.mcpack "${MF_RP_SHA}" "${MF_RP_URL}" &&
       fetch farmers-delight.mcaddon "${FD_SHA}" "${FD_URL}"; }; then
  if [ -f "${CACHE}/.installed" ]; then
    echo "WARNING: could not fetch the new pinned add-ons; keeping the installed versions"
    exit 0
  fi
  echo "ERROR: add-ons are not installed and could not be fetched"
  exit 1
fi

stage="$(mktemp -d)"
trap 'rm -rf "${stage}"' EXIT
unzip -q "${CACHE}/modern-furniture-bp.mcpack" -d "${stage}/mf-bp"
unzip -q "${CACHE}/modern-furniture-rp.mcpack" -d "${stage}/mf-rp"
unzip -q "${CACHE}/farmers-delight.mcaddon" -d "${stage}/fd"

# place <staged dir> <expected uuid> <destination>
place() {
  grep -q "\"$2\"" "$1/manifest.json" || { echo "ERROR: $1/manifest.json lacks uuid $2"; exit 1; }
  rm -rf "$3.new"
  cp -r "$1" "$3.new"
  rm -rf "$3"
  mv "$3.new" "$3"
  echo "installed $3"
}
place "${stage}/mf-bp" "${MF_BP_UUID}" "${DATA}/behavior_packs/modern_furniture_bp"
place "${stage}/mf-rp" "${MF_RP_UUID}" "${DATA}/resource_packs/modern_furniture_rp"
place "${stage}/fd/B" "${FD_BP_UUID}" "${DATA}/behavior_packs/farmers_delight_bp"
place "${stage}/fd/R" "${FD_RP_UUID}" "${DATA}/resource_packs/farmers_delight_rp"

register

echo "${marker}" > "${CACHE}/.installed"
echo "add-ons installed and registered with world ${LEVEL_NAME}"
