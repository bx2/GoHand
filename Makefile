.PHONY: build install tests run lint

build install:
	@set -e; \
	version=dev; \
	if [ -e .git ]; then \
		version=$$(git describe --tags --always --dirty \
			--match '[0-9]*.[0-9]*.[0-9]*' --match 'v[0-9]*.[0-9]*.[0-9]*'); \
	fi; \
	go $@ -ldflags "-X gohand/internal/config.Version=$${version#v}" ./cmd/gohand

tests:
	go test -count=1 -race ./...

run: build
	./gohand $(ARGS)

lint:
	@files=$$(gofmt -l .) || exit 1; \
	if [ -n "$$files" ]; then printf 'Run gofmt on:\n%s\n' "$$files"; exit 1; fi
	go vet ./...
	semgrep scan --config .semgrep --metrics off --disable-version-check --error .
