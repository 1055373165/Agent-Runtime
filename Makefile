BINARY := bin/anvil
BENCH_BIN := bin/anvil-bench
PKG := ./...

.PHONY: build test race vet policy deps-check bench certify docker-build check clean

build:
	@mkdir -p bin
	go build -trimpath -o $(BINARY) ./cmd/anvil
	go build -trimpath -o $(BENCH_BIN) ./cmd/anvil-bench

deps-check:
	@count=$$(go list -m all | wc -l | tr -d ' '); \
	mod=$$(go list -m all | head -n 1); \
	if [ "$$count" -ne 1 ] || [ "$$mod" != "anvil.dev/anvil" ]; then \
		echo "ERROR: zero external dependency law violated:"; \
		go list -m all; \
		exit 1; \
	fi; \
	echo "DEPS OK: $$mod (0 external dependencies)"

vet:
	go vet $(PKG)

test:
	go test $(PKG)

race:
	go test -race -count=1 $(PKG)

policy:
	go run ./cmd/anvil policy check --root .

bench:
	go test -bench=. -benchmem -run='^$$' ./internal/policy ./internal/provider ./internal/contexteng ./internal/aci ./internal/memory ./internal/store

certify: build
	./$(BENCH_BIN) -certify -root .

docker-build:
	docker build -t anvil:latest .

check: vet policy race

clean:
	rm -rf bin .anvil
