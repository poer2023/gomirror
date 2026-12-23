.PHONY: test macos-app ios-project windows-check clean

test:
	go test -race -v ./...

windows-check:
	GOOS=windows CGO_ENABLED=0 go build ./internal/protocol/... ./internal/fec/... ./internal/pipeline/... ./internal/ios/...

macos-app:
	bash scripts/bundle-macos.sh

ios-project:
	cd ios-companion && xcodegen generate

clean:
	rm -rf build ios-companion/GoMirrorCompanion.xcodeproj
