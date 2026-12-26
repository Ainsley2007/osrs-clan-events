STATICCHECK_VERSION := v0.7.0

.PHONY: run build clean test check

run:
	go run cmd/osrs-events/main.go

build:
	go build -o bin/osrs-events cmd/osrs-events/main.go

clean:
	rm -rf bin/

test:
	go test ./...

check:
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...
	go test ./...
