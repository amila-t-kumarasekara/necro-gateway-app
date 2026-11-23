.PHONY: build test prop golden up down graveyard e2e vet
build:
	go build -o bin/necro ./cmd/necro
	go build -o bin/graveyard ./graveyard
test:
	go test ./...
prop:
	go test -race ./internal/domain ./internal/schema ./internal/invoke ./internal/discovery/soap -run Prop -rapid.checks=500
vet:
	go vet ./...
golden:
	UPDATE_GOLDEN=1 go test ./internal/golden/...
graveyard: build
	./bin/graveyard
up:
	docker compose up --build
down:
	docker compose down
e2e: build
	bash scripts/e2e.sh
