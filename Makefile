BINARY := bastx
LINUX_BIN := bin/bastx-linux-amd64

.PHONY: build build-linux test vet clean demo

build:
	go build -o bin/$(BINARY) ./cmd/bastx

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o $(LINUX_BIN) ./cmd/bastx

test:
	go test -v ./...

vet:
	go vet ./...

demo: build
	./bin/$(BINARY) --demo

clean:
	rm -rf bin/
