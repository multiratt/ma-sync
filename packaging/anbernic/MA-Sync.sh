#!/bin/bash
# MA-Sync launcher for Anbernic Stock OS (aarch64)

if [ -f /etc/profile ]; then
  . /etc/profile
fi

CUR_DIR="$(cd "$(dirname "$0")" && pwd)"
APP_DIR="$CUR_DIR/MA-Sync"
mkdir -p "$APP_DIR/logs"

export MA_PLATFORM="${MA_PLATFORM:-anbernic}"
export MA_APP_DIR="$APP_DIR"

chmod +x "$APP_DIR/ma-rocknix"
cd "$APP_DIR" || exit 1

exec "$APP_DIR/ma-rocknix" >> "$APP_DIR/logs/stdout.log" 2>&1
