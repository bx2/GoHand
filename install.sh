#!/bin/sh
set -eu

install_gohand() (
    case $(uname -s) in
        Darwin) os=darwin ;;
        Linux) os=linux ;;
        *) echo 'GoHand requires macOS or Linux.' >&2; exit 1 ;;
    esac
    case $(uname -m) in
        arm64|aarch64) arch=arm64 ;;
        x86_64|amd64) arch=amd64 ;;
        *) echo 'GoHand requires arm64 or amd64.' >&2; exit 1 ;;
    esac

    bin=${HOME:?}/.local/bin
    mkdir -p "$bin"
    if [ -d "$bin/gohand" ]; then
        echo "$bin/gohand is a directory." >&2
        exit 1
    fi
    tmp=$(mktemp -d "$bin/.gohand.XXXXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    cd "$tmp"
    base=https://github.com/bx2/GoHand/releases/latest/download
    asset=gohand-$os-$arch
    curl -fsSL --proto '=https' "$base/checksums.txt" -o checksums.txt
    curl -fsSL --proto '=https' "$base/$asset" -o "$asset"
    expected=$(awk -v name="$asset" '$2 == name {print $1}' checksums.txt)
    if command -v sha256sum >/dev/null; then
        actual=$(sha256sum "$asset")
    else
        actual=$(shasum -a 256 "$asset")
    fi
    if [ ! -s "$asset" ] || [ "${actual%% *}" != "$expected" ]; then
        echo 'GoHand checksum verification failed.' >&2
        exit 1
    fi
    chmod 755 "$asset"
    mv -f "$asset" "$bin/gohand"
    echo "Installed $bin/gohand"
    case ":$PATH:" in
        *":$bin:"*) ;;
        *) echo "Add $bin to your PATH to run gohand." ;;
    esac
)

install_gohand
