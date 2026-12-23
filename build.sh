#!/bin/sh
set -eu
cd "$(dirname "$0")"

case ${1:-build} in
    build|install) ;;
    *) echo 'Usage: build.sh [build|install]' >&2; exit 2 ;;
esac

version=dev
if [ -e .git ]; then
    version=$(git describe --tags --match '[0-9]*.[0-9]*.[0-9]*' --match 'v[0-9]*.[0-9]*.[0-9]*' --always --dirty)
    version=${version#v}
fi
exec go "${1:-build}" -ldflags "-X gohand/internal/config.Version=$version" ./cmd/gohand
