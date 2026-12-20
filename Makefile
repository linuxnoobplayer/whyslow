BINARY := whyslow

.PHONY: build test release install install-system clean

build:
	go build -o $(BINARY) .

test:
	go vet ./...
	go test ./...

release:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/$(BINARY)-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/$(BINARY)-linux-arm64 .

install: build
	mkdir -p $(HOME)/.local/bin
	install -m 755 $(BINARY) $(HOME)/.local/bin/$(BINARY)

install-system: build
	sudo install -m 755 $(BINARY) /usr/local/bin/$(BINARY)

clean:
	rm -rf $(BINARY) dist
