BINARY := bin/agentrt
PKG := ./...

.PHONY: build test race vet policy check clean

build:
	@mkdir -p bin
	go build -trimpath -o $(BINARY) ./cmd/agentrt

vet:
	go vet $(PKG)

test:
	go test $(PKG)

race:
	go test -race -count=1 $(PKG)

policy:
	go run ./cmd/agentrt policy check --root .

check: vet policy race

clean:
	rm -rf bin .agentrt
