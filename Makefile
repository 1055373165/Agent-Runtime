BINARY := bin/anvil
PKG := ./...

.PHONY: build test race vet policy check clean

build:
	@mkdir -p bin
	go build -trimpath -o $(BINARY) ./cmd/anvil

vet:
	go vet $(PKG)

test:
	go test $(PKG)

race:
	go test -race -count=1 $(PKG)

policy:
	go run ./cmd/anvil policy check --root .

check: vet policy race

clean:
	rm -rf bin .anvil
