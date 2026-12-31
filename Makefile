VERSION := $(shell cat VERSION)
DIST_BUILD := go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)"
APPLE_BUILD := xcodebuild -project apple/TCIAnnouncer.xcodeproj -scheme TCIAnnouncer -configuration Release -derivedDataPath build/apple

.PHONY: build test dist apple-test apple-build clean

build:
	go build -o tci-announcer ./cmd/tci-announcer

test:
	go vet ./... && go test -race ./...

# linux-armv6 runs on every Pi, the Zero and the 1 included.
dist: export CGO_ENABLED = 0
dist:
	rm -rf dist
	GOOS=windows GOARCH=amd64 $(DIST_BUILD) -o dist/tci-announcer-windows-amd64.exe ./cmd/tci-announcer
	GOOS=windows GOARCH=arm64 $(DIST_BUILD) -o dist/tci-announcer-windows-arm64.exe ./cmd/tci-announcer
	GOOS=linux GOARCH=amd64 $(DIST_BUILD) -o dist/tci-announcer-linux-amd64 ./cmd/tci-announcer
	GOOS=linux GOARCH=arm64 $(DIST_BUILD) -o dist/tci-announcer-linux-arm64 ./cmd/tci-announcer
	GOOS=linux GOARCH=arm GOARM=6 $(DIST_BUILD) -o dist/tci-announcer-linux-armv6 ./cmd/tci-announcer
	GOOS=darwin GOARCH=arm64 $(DIST_BUILD) -o dist/tci-announcer-macos-arm64 ./cmd/tci-announcer
	GOOS=darwin GOARCH=amd64 $(DIST_BUILD) -o dist/tci-announcer-macos-amd64 ./cmd/tci-announcer

apple-test:
	swift test --package-path apple/AnnouncerCore

apple-build:
	$(APPLE_BUILD) -destination 'platform=macOS' build
	$(APPLE_BUILD) -destination 'generic/platform=iOS Simulator' build

clean:
	rm -rf tci-announcer dist build/apple apple/AnnouncerCore/.build
