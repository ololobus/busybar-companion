APP_ID := app.busybarcompanion.monitor
APP_DIRS := $(APP_ID) $(APP_ID)/appmeta $(APP_ID)/scripts
APP_FILES := $(addprefix $(APP_ID)/,appmeta/manifest.json appmeta/settings.json appmeta/icon_front_8x8.png appmeta/icon_back_11x11.png scripts/main.js)
BUILD_OUTPUT ?= dist/busybar-companion
RELEASE_DIR := dist/release
RELEASE_FILES := busybar-companion-linux-amd64 busybar-companion-linux-arm64 busybar-companion-linux-armv7 $(APP_ID).tgz

.PHONY: build app release test vet

build:
	mkdir -p "$(dir $(BUILD_OUTPUT))"
	GOOS=linux CGO_ENABLED=0 go build -trimpath -o "$(BUILD_OUTPUT)" ./cmd/busybar-companion

app:
	mkdir -p dist
	@if tar --version | grep -q bsdtar; then \
		COPYFILE_DISABLE=1 tar --format=ustar --no-recursion --uid 0 --gid 0 --uname root --gname root -czf dist/$(APP_ID).tgz -C busybar $(APP_DIRS) $(APP_FILES); \
	else \
		tar --format=ustar --no-recursion --owner=0 --group=0 --numeric-owner -czf dist/$(APP_ID).tgz -C busybar $(APP_DIRS) $(APP_FILES); \
	fi

release: app
	$(MAKE) GOARCH=amd64 BUILD_OUTPUT=$(RELEASE_DIR)/busybar-companion-linux-amd64 build
	$(MAKE) GOARCH=arm64 BUILD_OUTPUT=$(RELEASE_DIR)/busybar-companion-linux-arm64 build
	$(MAKE) GOARCH=arm GOARM=7 BUILD_OUTPUT=$(RELEASE_DIR)/busybar-companion-linux-armv7 build
	cp dist/$(APP_ID).tgz $(RELEASE_DIR)/
	cd $(RELEASE_DIR) && if command -v sha256sum >/dev/null 2>&1; then \
		sha256sum $(RELEASE_FILES) > SHA256SUMS; \
	else \
		shasum -a 256 $(RELEASE_FILES) > SHA256SUMS; \
	fi

test:
	go test ./...
	node --test busybar/test.js

vet:
	go vet ./...
