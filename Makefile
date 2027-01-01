.PHONY: test vet build-amd64 build-arm64 build-armv7 package package-rocknix package-knulli package-arkos package-muos package-nextui package-anbernic package-onion package-handhelds clean

BINARY_NAME := ma-rocknix
DIST_DIR := dist
PKG_STAGE := $(DIST_DIR)/MA-Sync
ZIP_ROCKNIX := $(DIST_DIR)/MA-Sync-ROCKNIX-aarch64.zip
ZIP_KNULLI := $(DIST_DIR)/MA-Sync-Knulli-aarch64.zip
ZIP_ARKOS := $(DIST_DIR)/MA-Sync-ArkOS-aarch64.zip
MUXAPP_MUOS := $(DIST_DIR)/MA-Sync-muOS-aarch64.muxapp
PAK_NEXTUI := $(DIST_DIR)/MA-Sync-NextUI-aarch64.pak.zip
ZIP_ANBERNIC := $(DIST_DIR)/MA-Sync-Anbernic-aarch64.zip
ZIP_ONION := $(DIST_DIR)/MA-Sync-Onion-armv7.zip
MUOS_STAGE := $(DIST_DIR)/muos-stage
MUOS_APP_DIR := $(MUOS_STAGE)/mnt/mmc/MUOS/application/MA-Sync
NEXTUI_STAGE := $(DIST_DIR)/nextui-stage
NEXTUI_PAK_DIR := $(NEXTUI_STAGE)/MA-Sync.pak
ONION_STAGE := $(DIST_DIR)/onion-stage
ONION_APP_DIR := $(ONION_STAGE)/MA-Sync

APP_VERSION ?= 0.6.0
UPDATE_REPO ?= multiratt/ma-sync

LDFLAGS := -s -w -X ma-rocknix/internal/version.AppVersion=$(APP_VERSION)
ifneq ($(UPDATE_REPO),)
LDFLAGS += -X ma-rocknix/internal/updater.DefaultRepo=$(UPDATE_REPO)
endif

test:
	CGO_ENABLED=0 SDL_VIDEODRIVER=dummy SDL_AUDIODRIVER=dummy go test -v ./...

vet:
	CGO_ENABLED=0 go vet -unsafeptr=false ./...

build-amd64:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY_NAME)-amd64 ./cmd/ma-rocknix

build-arm64:
	mkdir -p $(PKG_STAGE)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(PKG_STAGE)/$(BINARY_NAME) ./cmd/ma-rocknix
	chmod +x $(PKG_STAGE)/$(BINARY_NAME)
	cp packaging/rocknix/config.example.json $(PKG_STAGE)/config.example.json
	cp README.md $(PKG_STAGE)/README.md

build-armv7:
	mkdir -p $(ONION_APP_DIR)/app
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="$(LDFLAGS)" -o $(ONION_APP_DIR)/app/$(BINARY_NAME) ./cmd/ma-rocknix
	chmod +x $(ONION_APP_DIR)/app/$(BINARY_NAME)

package-rocknix: build-arm64
	cp packaging/rocknix/MA-Sync.sh $(DIST_DIR)/MA-Sync.sh
	chmod +x $(DIST_DIR)/MA-Sync.sh
	rm -f $(ZIP_ROCKNIX)
	cd $(DIST_DIR) && zip -r MA-Sync-ROCKNIX-aarch64.zip MA-Sync.sh MA-Sync

package-knulli: build-arm64
	cp packaging/knulli/MA-Sync.sh $(DIST_DIR)/MA-Sync.sh
	chmod +x $(DIST_DIR)/MA-Sync.sh
	rm -f $(ZIP_KNULLI)
	cd $(DIST_DIR) && zip -r MA-Sync-Knulli-aarch64.zip MA-Sync.sh MA-Sync

package-arkos: build-arm64
	cp packaging/arkos/MA-Sync.sh $(DIST_DIR)/MA-Sync.sh
	chmod +x $(DIST_DIR)/MA-Sync.sh
	rm -f $(ZIP_ARKOS)
	cd $(DIST_DIR) && zip -r MA-Sync-ArkOS-aarch64.zip MA-Sync.sh MA-Sync

package-anbernic: build-arm64
	cp packaging/anbernic/MA-Sync.sh $(DIST_DIR)/MA-Sync.sh
	chmod +x $(DIST_DIR)/MA-Sync.sh
	rm -f $(ZIP_ANBERNIC)
	cd $(DIST_DIR) && zip -r MA-Sync-Anbernic-aarch64.zip MA-Sync.sh MA-Sync

package-muos: build-arm64
	rm -rf $(MUOS_STAGE) $(MUXAPP_MUOS)
	mkdir -p $(MUOS_APP_DIR)/glyph
	cp $(PKG_STAGE)/$(BINARY_NAME) $(MUOS_APP_DIR)/$(BINARY_NAME)
	cp packaging/muos/mux_launch.sh $(MUOS_APP_DIR)/mux_launch.sh
	cp packaging/muos/mux_launch.ini $(MUOS_APP_DIR)/mux_launch.ini
	cp packaging/rocknix/config.example.json $(MUOS_APP_DIR)/config.example.json
	cp README.md $(MUOS_APP_DIR)/README.md
	chmod +x $(MUOS_APP_DIR)/$(BINARY_NAME) $(MUOS_APP_DIR)/mux_launch.sh
	cd $(MUOS_STAGE) && zip -r ../MA-Sync-muOS-aarch64.muxapp mnt

package-nextui: build-arm64
	rm -rf $(NEXTUI_STAGE) $(PAK_NEXTUI)
	mkdir -p $(NEXTUI_PAK_DIR)
	cp $(PKG_STAGE)/$(BINARY_NAME) $(NEXTUI_PAK_DIR)/$(BINARY_NAME)
	cp packaging/nextui/launch.sh $(NEXTUI_PAK_DIR)/launch.sh
	cp packaging/nextui/pak.json $(NEXTUI_PAK_DIR)/pak.json
	cp packaging/rocknix/config.example.json $(NEXTUI_PAK_DIR)/config.example.json
	cp README.md $(NEXTUI_PAK_DIR)/README.md
	chmod +x $(NEXTUI_PAK_DIR)/$(BINARY_NAME) $(NEXTUI_PAK_DIR)/launch.sh
	cd $(NEXTUI_STAGE) && zip -r ../MA-Sync-NextUI-aarch64.pak.zip MA-Sync.pak

package-onion: build-armv7
	rm -f $(ZIP_ONION)
	cp packaging/onion/launch.sh $(ONION_APP_DIR)/launch.sh
	cp packaging/onion/onion-app.json $(ONION_APP_DIR)/config.json
	cp packaging/rocknix/config.example.json $(ONION_APP_DIR)/app/config.example.json
	cp README.md $(ONION_APP_DIR)/README.md
	chmod +x $(ONION_APP_DIR)/launch.sh
	cd $(ONION_STAGE) && zip -r ../MA-Sync-Onion-armv7.zip MA-Sync

package: package-rocknix

package-handhelds: package-rocknix package-knulli package-arkos package-muos package-nextui package-anbernic package-onion

clean:
	rm -rf $(DIST_DIR)
