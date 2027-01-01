.PHONY: build test cover lint fields vulncheck

build:
	go build -trimpath -o googleads-cli .

test:
	go test -race -count=1 ./...

cover:
	scripts/cover.sh 95

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...

fields:
	scripts/update-fields.sh v26

vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
