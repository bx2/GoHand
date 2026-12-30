.PHONY: build install

build install:
	@set -e; \
	version=dev; \
	if [ -e .git ]; then \
		version=$$(git describe --tags --always --dirty \
			--match '[0-9]*.[0-9]*.[0-9]*' --match 'v[0-9]*.[0-9]*.[0-9]*'); \
	fi; \
	go $@ -ldflags "-X gohand/internal/config.Version=$${version#v}" ./cmd/gohand
