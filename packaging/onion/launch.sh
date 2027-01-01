#!/bin/sh
# MA-Sync launcher for Onion OS / Allium / MinUI / spruce / Koriki (ARMv7)

LAUNCHER_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_DIR="$LAUNCHER_DIR/app"
mkdir -p "$APP_DIR/logs"

export MA_PLATFORM="${MA_PLATFORM:-onion}"
export MA_APP_DIR="$APP_DIR"
if [ -f /mnt/SDCARD/RetroArch/.retroarch/gamecontrollerdb.txt ]; then
  export SDL_GAMECONTROLLERCONFIG_FILE="${SDL_GAMECONTROLLERCONFIG_FILE:-/mnt/SDCARD/RetroArch/.retroarch/gamecontrollerdb.txt}"
fi

chmod +x "$APP_DIR/ma-rocknix"
cd "$APP_DIR" || exit 1

exec "$APP_DIR/ma-rocknix" >> "$APP_DIR/logs/stdout.log" 2>&1
