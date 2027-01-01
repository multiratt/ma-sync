#!/bin/sh
# MA-Sync launcher for muOS / MustardOS (aarch64)

if [ -f /opt/muos/script/var/func.sh ]; then
  . /opt/muos/script/var/func.sh
fi

APP_DIR="$(cd "$(dirname "$0")" && pwd)"
mkdir -p "$APP_DIR/logs"

export MA_PLATFORM="${MA_PLATFORM:-muos}"
export MA_APP_DIR="$APP_DIR"
if [ -f /opt/muos/device/current/control/gamecontrollerdb.txt ]; then
  export SDL_GAMECONTROLLERCONFIG_FILE="${SDL_GAMECONTROLLERCONFIG_FILE:-/opt/muos/device/current/control/gamecontrollerdb.txt}"
fi

chmod +x "$APP_DIR/ma-rocknix"
cd "$APP_DIR" || exit 1

exec "$APP_DIR/ma-rocknix" >> "$APP_DIR/logs/stdout.log" 2>&1
