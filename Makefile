.PHONY: build test run release install
build:
	CGO_ENABLED=0 go build -trimpath -o archway ./cmd/archway
test:
	go vet ./... && go test -race -count=1 ./...
run: build
	./archway serve -config config.json
release:
	sh scripts/build-release.sh $(or $(VERSION),dev)
install: build
	./archway setup

.PHONY: desktop desktop-run
desktop:
	CGO_ENABLED=0 go build -trimpath -o archway-desktop ./cmd/archway-desktop
desktop-run: desktop
	./archway-desktop
