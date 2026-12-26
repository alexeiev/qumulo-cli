#!/usr/bin/env bash

# Keep execution on the final line so an incomplete download cannot start installation.
set -euo pipefail

die() {
    printf 'Erro: %s\n' "$*" >&2
    exit 1
}

fetch() {
    curl --disable --fail --silent --show-error --location \
        --proto '=https' --proto-redir '=https' --max-redirs 5 \
        --connect-timeout 10 --max-time 120 "$@"
}

detect_platform() {
    local machine major minor
    machine=$(uname -m)
    case "$(uname -s)" in
        Darwin)
            os=darwin
            os_version=$(sw_vers -productVersion)
            if [[ "$machine" == x86_64 && "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" == 1 ]]; then
                machine=arm64
            fi
            [[ "$os_version" =~ ^([0-9]+)(\.|$) ]] || die "Versão de macOS ilegível: $os_version"
            major=${BASH_REMATCH[1]}
            (( 10#$major >= 13 )) || die "macOS $os_version incompatível. Requer macOS 13 ou posterior."
            ;;
        Linux)
            os=linux
            os_version=$(uname -r)
            [[ "$os_version" =~ ^([0-9]+)\.([0-9]+)(\.|-|$) ]] || die "Versão do kernel Linux ilegível: $os_version"
            major=${BASH_REMATCH[1]}
            minor=${BASH_REMATCH[2]}
            (( 10#$major > 3 || (10#$major == 3 && 10#$minor >= 2) )) ||
                die "Kernel Linux $os_version incompatível. Requer Linux 3.2 ou posterior."
            ;;
        *) die "Sistema operativo incompatível: $(uname -s). Suportados: Linux e macOS." ;;
    esac

    case "$machine" in
        x86_64|amd64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        *) die "Arquitetura incompatível: $machine. Suportadas: AMD64 e ARM64." ;;
    esac
}

cleanup() {
    if [[ -n "$staged" ]]; then
        rm -f -- "$staged"
    fi
    rm -rf -- "$scratch"
}

main() {
    local install_dir="" tag="" latest_url url asset expected actual installed_version
    local repo=https://github.com/alexeiev/qumulo-cli
    while (( $# )); do
        case "$1" in
            --dir|--version)
                [[ $# -ge 2 && -n "$2" && "$2" != --* ]] || die "Falta o valor de $1."
                if [[ "$1" == --dir ]]; then
                    install_dir=$2
                else
                    tag=$2
                fi
                shift
                ;;
            --dir=*) install_dir=${1#*=}; [[ -n "$install_dir" ]] || die "Falta o valor de --dir." ;;
            --version=*) tag=${1#*=}; [[ -n "$tag" ]] || die "Falta o valor de --version." ;;
            -h|--help)
                printf '%s\n' 'Uso: install.sh [--dir DIRETÓRIO] [--version vX.Y.Z]' \
                    'Instala a última release estável em ~/.local/bin por padrão.'
                return 0
                ;;
            *) die "Opção desconhecida: $1" ;;
        esac
        shift
    done
    install_dir=${install_dir:-"${HOME:?Defina HOME ou indique --dir}/.local/bin"}

    detect_platform
    command -v curl >/dev/null 2>&1 || die "É necessário instalar curl."
    command -v tar >/dev/null 2>&1 || die "É necessário instalar tar."
    local checksum_cmd=(sha256sum)
    if ! command -v sha256sum >/dev/null 2>&1; then
        command -v shasum >/dev/null 2>&1 || die "É necessário instalar sha256sum ou shasum."
        checksum_cmd=(shasum -a 256)
    fi

    if [[ -z "$tag" ]]; then
        latest_url=$(fetch --output /dev/null --write-out '%{url_effective}' "$repo/releases/latest") ||
            die "Não foi possível consultar a última release estável."
        tag=${latest_url#"$repo/releases/tag/"}
        [[ "$tag" != "$latest_url" ]] || die "A última release estável não está disponível."
    fi
    [[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
        die "Tag de release inválida: $tag. Use vX.Y.Z."

    asset="qumulo-cli-$tag-$os-$arch.tar.gz"
    url="$repo/releases/download/$tag"
    printf 'A descarregar %s para %s %s (%s).\n' "$asset" "$os" "$os_version" "$arch" >&2

    # These paths remain in scope when the EXIT trap runs, even after main returns.
    scratch=$(mktemp -d)
    staged=
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM

    fetch --output "$scratch/checksums.txt" "$url/checksums.txt" || die "Falha ao descarregar checksums.txt."
    expected=$(awk -v asset="$asset" '$2 == asset { count++; if (NF == 2) print $1 } END { if (count != 1) exit 1 }' \
        "$scratch/checksums.txt") || die "Checksum ausente ou duplicado para $asset."
    [[ "$expected" =~ ^[0-9a-f]{64}$ ]] || die "Checksum SHA-256 inválido para $asset."

    fetch --output "$scratch/$asset" "$url/$asset" || die "Falha ao descarregar $asset."
    actual=$("${checksum_cmd[@]}" < "$scratch/$asset") || die "Falha ao calcular o SHA-256."
    [[ "${actual%% *}" == "$expected" ]] || die "SHA-256 divergente para $asset."

    [[ "$(tar -tzf "$scratch/$asset")" == qumulo-cli ]] || die "Conteúdo inesperado em $asset."
    mkdir -p -- "$install_dir" || die "Não foi possível criar $install_dir."
    install_dir=$(cd -- "$install_dir" && pwd -P) || die "Não foi possível abrir $install_dir."
    [[ ! -d "$install_dir/qumulo-cli" ]] || die "O destino qumulo-cli é um diretório."
    staged=$(mktemp "$install_dir/.qumulo-cli.XXXXXX")
    tar -xOzf "$scratch/$asset" qumulo-cli > "$staged" || die "Falha ao extrair $asset."
    chmod 0755 "$staged"
    installed_version=$("$staged" --version) || die "O binário de $asset não executa neste sistema."
    [[ "$installed_version" == "${tag#v}" ]] || die "A versão do binário diverge da tag $tag."
    mv -f -- "$staged" "$install_dir/qumulo-cli" || die "Falha ao substituir o executável."
    staged=

    printf 'Qumulo CLI %s instalada em %s/qumulo-cli\n' "$tag" "$install_dir"
}

main "$@"
