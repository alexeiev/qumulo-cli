#!/usr/bin/env python3
"""Exercise the published installer against locally served release assets."""

import hashlib
import http.server
import os
from pathlib import Path
import shutil
import ssl
import subprocess
import sys
import tarfile
import tempfile
import threading


REPOSITORY = "/alexeiev/qumulo-cli/releases"


class ReleaseHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        release = self.server
        release.requests.append(self.path)
        if self.path == f"{REPOSITORY}/latest":
            self.send_response(302)
            self.send_header("Location", f"{REPOSITORY}/tag/{release.tag}")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if self.path == f"{REPOSITORY}/tag/{release.tag}":
            self.send_response(200)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return

        prefix = f"{REPOSITORY}/download/{release.tag}/"
        name = self.path.removeprefix(prefix)
        asset = release.assets / name
        if not self.path.startswith(prefix) or "/" in name or not asset.is_file():
            self.send_error(404)
            return

        if name == release.missing_asset:
            self.send_error(404)
            return
        if name == release.corrupted_asset:
            body = b"download corrompido"
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            with asset.open("rb") as source:
                self.send_response(200)
                self.send_header("Content-Length", str(asset.stat().st_size))
                self.end_headers()
                shutil.copyfileobj(source, self.wfile)

    def log_message(self, *_):
        pass


def run_checks(tag, assets, root, release, system_install):
    os_name = {"Darwin": "darwin", "Linux": "linux"}[os.uname().sysname]
    arch = {"x86_64": "amd64", "arm64": "arm64", "aarch64": "arm64"}[os.uname().machine]
    filename = f"qumulo-cli-{tag}-{os_name}-{arch}.tar.gz"
    asset_path = f"{REPOSITORY}/download/{tag}/{filename}"
    manifest_path = f"{REPOSITORY}/download/{tag}/checksums.txt"
    curl = shutil.which("curl")
    uname = shutil.which("uname")

    shims = root / "shims"
    shims.mkdir()
    curl_shim = shims / "curl"
    curl_shim.write_text(
        '#!/bin/sh\n'
        'exec "$TEST_CURL" --disable --noproxy "*" --cacert "$TEST_CERT" '
        '--connect-to "github.com:443:127.0.0.1:$TEST_PORT" "$@"\n'
    )
    curl_shim.chmod(0o755)
    uname_shim = shims / "uname"
    uname_shim.write_text(
        '#!/bin/sh\n'
        'if [ "$1" = -r ] && [ -n "${TEST_KERNEL:-}" ]; then\n'
        '    printf "%s\\n" "$TEST_KERNEL"\n'
        'elif [ "$1" = -m ] && [ -n "${TEST_ARCH:-}" ]; then\n'
        '    printf "%s\\n" "$TEST_ARCH"\n'
        'else\n'
        '    exec "$TEST_UNAME" "$@"\n'
        'fi\n'
    )
    uname_shim.chmod(0o755)
    if os_name == "darwin":
        sw_vers_shim = shims / "sw_vers"
        sw_vers_shim.write_text(
            '#!/bin/sh\n'
            'if [ -n "${TEST_MACOS:-}" ]; then\n'
            '    printf "%s\\n" "$TEST_MACOS"\n'
            'else\n'
            '    exec /usr/bin/sw_vers "$@"\n'
            'fi\n'
        )
        sw_vers_shim.chmod(0o755)

    home = root / "home"
    home.mkdir()
    env = dict(os.environ, HOME=str(home), PATH=f"{shims}{os.pathsep}{os.environ['PATH']}",
               TEST_CURL=curl, TEST_UNAME=uname, TEST_CERT=str(root / "cert.pem"),
               TEST_PORT=str(release.server_port))
    installer_url = f"https://github.com{REPOSITORY}/download/{tag}/install.sh"
    install_dir = Path("/usr/local/bin") if system_install else root / "bin"
    binary = install_dir / "qumulo-cli"
    if os.path.lexists(binary):
        raise SystemExit(f"O teste requer um destino livre: {binary}")
    staged_before = set(install_dir.glob(".qumulo-cli.*"))

    def install(*args, expected_error=None, pipe=False, **overrides):
        release.requests.clear()
        if not system_install and not any(arg == "--dir" for arg in args):
            args = (*args, "--dir", str(install_dir))
        if pipe:
            command = ["bash", "-o", "pipefail", "-c",
                       'curl -fsSL "$0" | bash -s -- "$@"', installer_url, *args]
        else:
            command = ["bash", str(assets / "install.sh"), *args]
        result = subprocess.run(command, env=env | overrides, text=True,
                                capture_output=True, timeout=30)
        if expected_error is None:
            assert result.returncode == 0, result.stderr
        else:
            assert result.returncode != 0 and expected_error in result.stderr, result.stderr
        return release.requests[:]

    requests = install(pipe=True)
    assert requests == [f"{REPOSITORY}/download/{tag}/install.sh", f"{REPOSITORY}/latest",
                        f"{REPOSITORY}/tag/{tag}", manifest_path, asset_path], requests
    with tarfile.open(assets / filename) as archive:
        assert archive.getnames() == ["qumulo-cli"]
        expected_binary = archive.extractfile("qumulo-cli").read()
    assert binary.read_bytes() == expected_binary
    cli_env = {"HOME": str(home), "PATH": os.defpath}

    def cli(*args):
        return subprocess.check_output([binary, *args], env=cli_env, text=True, timeout=10)

    assert cli("--version").strip() == tag[1:]
    assert "qumulo-cli update" in cli("man")
    assert "Uso: qumulo-cli update" in cli("update", "--help")
    assert cli("__complete", "prefix=upd") == "update\n"

    destination = root / "diretório alternativo"
    requests = install(f"--version={tag}", "--dir", str(destination))
    assert requests == [manifest_path, asset_path], requests
    assert (destination / "qumulo-cli").read_bytes() == expected_binary

    if os_name == "darwin" and arch == "arm64":
        requests = install(f"--version={tag}", TEST_ARCH="x86_64")
        assert requests == [manifest_path, asset_path], requests

    release.corrupted_asset = filename
    install(expected_error="SHA-256 divergente")
    assert binary.read_bytes() == expected_binary
    release.corrupted_asset = None
    release.missing_asset = filename
    install(expected_error="Falha ao descarregar")
    assert binary.read_bytes() == expected_binary
    release.missing_asset = None

    if os_name == "darwin":
        requests = install(expected_error="Requer macOS 13", TEST_MACOS="12.7.6")
    else:
        requests = install(expected_error="Requer Linux 3.2", TEST_KERNEL="3.1.10-test")
    assert requests == [], requests
    requests = install(expected_error="Arquitetura incompatível", TEST_ARCH="i686")
    assert requests == [], requests
    assert binary.read_bytes() == expected_binary

    wrong_tag = "v0.0.1" if tag == "v0.0.0" else "v0.0.0"
    wrong_assets = root / "wrong-assets"
    wrong_assets.mkdir()
    wrong_name = f"qumulo-cli-{wrong_tag}-{os_name}-{arch}.tar.gz"
    shutil.copyfile(assets / filename, wrong_assets / wrong_name)
    digest = hashlib.sha256((wrong_assets / wrong_name).read_bytes()).hexdigest()
    (wrong_assets / "checksums.txt").write_text(f"{digest}  {wrong_name}\n")
    release.tag, release.assets = wrong_tag, wrong_assets
    install(expected_error="A versão do binário diverge")
    assert binary.read_bytes() == expected_binary
    assert set(install_dir.glob(".qumulo-cli.*")) == staged_before
    print(f"Release simulada validada em {os_name}/{arch} ({tag}).")


def main():
    if len(sys.argv) != 3 and sys.argv[3:] != ["--system"]:
        raise SystemExit(f"Uso: {sys.argv[0]} vX.Y.Z DIRETÓRIO_DOS_ASSETS [--system]")
    tag, assets = sys.argv[1], Path(sys.argv[2]).resolve()
    system_install = sys.argv[3:] == ["--system"]
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        config = root / "openssl.cnf"
        config.write_text(
            "[req]\nprompt = no\ndistinguished_name = dn\nx509_extensions = tls\n"
            "[dn]\nCN = github.com\n[tls]\nsubjectAltName = DNS:github.com\n"
        )
        subprocess.run(["openssl", "req", "-new", "-x509", "-newkey", "rsa:2048",
                        "-nodes", "-days", "1", "-config", str(config),
                        "-keyout", str(root / "key.pem"), "-out", str(root / "cert.pem")],
                       check=True, capture_output=True)
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(root / "cert.pem", root / "key.pem")
        with http.server.ThreadingHTTPServer(("127.0.0.1", 0), ReleaseHandler) as release:
            release.socket = tls.wrap_socket(release.socket, server_side=True)
            release.tag, release.assets, release.requests = tag, assets, []
            release.corrupted_asset, release.missing_asset = None, None
            server = threading.Thread(target=release.serve_forever)
            server.start()
            try:
                run_checks(tag, assets, root, release, system_install)
            finally:
                release.shutdown()
                server.join()


if __name__ == "__main__":
    main()
