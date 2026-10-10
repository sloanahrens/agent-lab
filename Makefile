.PHONY: build test lint gate presubmit install clean
build:
	go build ./...
test:
	go test ./... -count=1
lint:
	go vet ./...
	@test -z "$$(gofmt -l . | tee /dev/stderr)"
gate: lint test
presubmit: lint
install:
	go install ./...
clean:
	rm -rf bin
