#!/bin/bash
# MA-Sync launcher for ArkOS / dArkOS (aarch64)

if [ -f /etc/profile ]; then
  . /etc/profile
fi

CUR_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_DIR="$CUR_DIR/MA-Sync"
mkdir -p "$APP_DIR/logs"

export MA_PLATFORM="${MA_PLATFORM:-arkos}"
export MA_APP_DIR="$APP_DIR"
export SDL_GAMECONTROLLERCONFIG_FILE="${SDL_GAMECONTROLLERCONFIG_FILE:-$CUR_DIR/PortMaster/gamecontrollerdb.txt}"

chmod +x "$APP_DIR/ma-rocknix"
cd "$APP_DIR" || exit 1

exec "$APP_DIR/ma-rocknix" >> "$APP_DIR/logs/stdout.log" 2>&1
