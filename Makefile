.PHONY: build test vet race bench clean

build:
	go build -o bin/agentvcr ./cmd/agentvcr

vet:
	go vet ./...

test:
	go test -v ./...

race:
	go test -race ./...

bench:
	go test -bench=. -benchmem ./...

clean:
	rm -rf bin
