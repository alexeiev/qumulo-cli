#!/usr/bin/env bash
set -euo pipefail

tag=${1:-}
destination=${2:-}
if [[ $# != 2 || ! "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ || -z "$destination" ]]; then
    printf 'Uso: %s vX.Y.Z NOVO_DIRETÓRIO\n' "$0" >&2
    exit 1
fi
if [[ -e "$destination" || -L "$destination" ]]; then
    printf 'O destino já existe: %s\n' "$destination" >&2
    exit 1
fi

scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT

for os in linux darwin; do
    for arch in amd64 arm64; do
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" GOAMD64=v1 GOARM64=v8.0 \
            go build -mod=readonly -trimpath -buildvcs=false \
            -ldflags "-X qumulo-cli/internal/cli.version=${tag#v}" \
            -o "$scratch/qumulo-cli" .
        COPYFILE_DISABLE=1 tar -czf "$scratch/qumulo-cli-$tag-$os-$arch.tar.gz" \
            -C "$scratch" qumulo-cli
    done
done

cp install.sh LICENSE "$scratch/"
(
    cd "$scratch"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum qumulo-cli-*.tar.gz install.sh LICENSE
    else
        shasum -a 256 qumulo-cli-*.tar.gz install.sh LICENSE
    fi
) > "$scratch/checksums.txt"

mkdir -- "$destination"
mv -- "$scratch"/qumulo-cli-*.tar.gz "$scratch/checksums.txt" "$scratch/install.sh" "$scratch/LICENSE" "$destination/"
