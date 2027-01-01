# MA-Sync

Pure Go (`CGO_ENABLED=0`) Music Assistant & **Sendspin v1** handheld music player for **ROCKNIX** and Linux retro handheld custom firmwares, with offline caching, local SD card playback, Thai/CJK font rendering, and in-app updates.

## Features

- **Cloud Streaming (Sendspin v1)**: Encrypted Noise `KKpsk2` handshake (with legacy fallback), Opus / FLAC / PCM decoding, dynamic `required_lead_time_ms` & codec-aware `buffer_capacity` for fast seeks, and scheduled metadata extrapolation matching the official Sendspin specification.
- **Accurate Timeline & Fast Seek**: Combines Sendspin `metadata.timestamp` + `playback_speed` extrapolation, real-time Music Assistant `/ws` (`queue_time_updated` / `queue_updated` / `player_updated`) events, `pendingSeek` lock (zero snapback), bounded audio queue, and native seek for local WAV/MP3/FLAC/Vorbis files.
- **Offline-First Caching & Local SD Playback**: Auto-caches played cloud tracks (with ≥90% completeness verification and corrupt-cache cleanup), supports Pin/Unpin offline downloads, scans local music directories per CFW, and queues offline favorite actions until reconnect.
- **4-Tab Offline Dashboard**: `Queue` (live `%` progress), `Cached`, `SD`, and `Manage` (Retry Failed, Clean `.part`, Remove Offline).
- **Cross-CFW Detection & Controls**: Auto-detects 12 Linux handheld OSes (with Dual-SD support), loads each OS's `gamecontrollerdb.txt`, handles positional A/B & X/Y button swapping, syncs OS volume (`/usr/bin/volume`, `batocera-audio`, `wpctl`, `pactl`, `amixer`), suppresses ROCKNIX `mako` volume popups while running, and provides Pocket Lock screen-off mode.
- **In-App Updates**: Automatically checks GitHub Releases on startup and every 30 minutes (respecting skipped versions), verifies SHA-256 digests, validates ELF architecture, atomically swaps the binary without touching user config/cache/DB, and relaunches cleanly.
- **Phone QR Setup & Companion Search**: Built-in local web setup page for entering server URL/credentials from a phone, plus remote Thai/CJK search and queue control.
- **Tagged Rotating Logger & Log Viewer**: Filterable, color-coded in-app log viewer with automatic secret/token redaction.

## Supported Handheld OSes

### ROCKNIX OS (`aarch64`)
1. Download `MA-Sync-ROCKNIX-aarch64.zip` from GitHub Releases.
2. Extract `MA-Sync.sh` and `MA-Sync/` into `/storage/roms/ports/`.
3. Update gamelist if needed and launch **MA-Sync** from **Ports**.

### Knulli / Batocera (`aarch64` — Preview)
1. Download `MA-Sync-Knulli-aarch64.zip`.
2. Extract `MA-Sync.sh` and `MA-Sync/` into `/userdata/roms/tools/`.
3. Run **Update Gamelist** and launch **MA-Sync** from **Tools**.

### ArkOS / dArkOS (`aarch64` — Preview)
1. Download `MA-Sync-ArkOS-aarch64.zip`.
2. Extract `MA-Sync.sh` and `MA-Sync/` into `/roms/ports/` (or `/roms2/ports/` on dual-SD setups).
3. Launch **MA-Sync** from **Ports**.

### muOS / MustardOS (`aarch64` — Preview)
1. Download `MA-Sync-muOS-aarch64.muxapp`.
2. Copy to `ARCHIVE/` (`/mnt/mmc/ARCHIVE/` or `/mnt/sdcard/ARCHIVE/`).
3. Install via **Applications → Archive Manager** and launch **MA-Sync**.

### NextUI / TrimUI (`aarch64` — Preview)
1. Download `MA-Sync-NextUI-aarch64.pak.zip`.
2. Extract `MA-Sync.pak/` into `SD_ROOT/Tools/<platform>/`.
3. Launch **MA-Sync** from **Tools**.

### Anbernic Stock OS (`aarch64` — Preview)
1. Download `MA-Sync-Anbernic-aarch64.zip`.
2. Extract `MA-Sync.sh` and `MA-Sync/` into `/mnt/mmc/Roms/APPS/` (or `/mnt/sdcard/Roms/APPS/`).
3. Launch **MA-Sync** from **Apps**.

### Onion OS / Allium / MinUI / spruce / Koriki (`armv7` — Preview)
1. Download `MA-Sync-Onion-armv7.zip`.
2. Extract `MA-Sync/` into `/mnt/SDCARD/App/`.
3. Launch **MA-Sync** from **Apps**.

## CLI Usage

```bash
/storage/roms/ports/MA-Sync/ma-rocknix status
/storage/roms/ports/MA-Sync/ma-rocknix login --server https://music.example.com --token <TOKEN>
/storage/roms/ports/MA-Sync/ma-rocknix sync
/storage/roms/ports/MA-Sync/ma-rocknix search --q "เพลง"
/storage/roms/ports/MA-Sync/ma-rocknix scan
/storage/roms/ports/MA-Sync/ma-rocknix version
```

## Controls

| Action | Button |
|---|---|
| Navigate | D-Pad / Left Stick |
| Confirm / Play | A |
| Back / Cancel | B |
| Favorite (`★ Fav` on MA Server) | X |
| Pin Offline (`⬇ Pin` to SD) | Y |
| Switch Tabs / Seek ±10s | L1 / R1 |
| Pocket Lock (screen off) | Menu / F / M |
| Volume | Hardware Vol + / - |

## Building from Source

```bash
# Run unit tests & vet
make test
make vet

# Build all 7 handheld CFW packages (aarch64 + armv7)
make package-handhelds

# Build ROCKNIX only
make package
```

## Privacy

No personal credentials, tokens, server URLs, or device identifiers are bundled in this repository. All connection settings and cached media are stored locally on your device in `config.json` and `ma-sync.db` (ignored by git). Logs automatically redact bearer tokens, JWTs, and password fields.
