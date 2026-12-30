#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() {
    cat <<'HELP'
Usage: bash scripts/install.sh [--wheel PATH_OR_HTTPS_URL]
       [--lan-host PRIVATE_IPV4] [--lan-name HOSTNAME]
       [--port PORT] [--lan-tls-port PORT] [--instance NAME]

Build from this checkout when --wheel is omitted, or install a prebuilt
Linux ARM64 or AMD64 wheel with pip. Start PiTakt as a systemd user service.
The default instance is pitakt-native. LAN access is optional.
HELP
}

fail() { printf 'PiTakt: %s\n' "$*" >&2; exit 1; }

wheel=
lan_host=
lan_name=
port=8765
tls_port=8766
instance=pitakt-native
while (($#)); do
    case "$1" in
        -h|--help) usage; exit 0 ;;
        --wheel|--lan-host|--lan-name|--port|--lan-tls-port|--instance)
            (($# >= 2)) && [[ -n "$2" && "$2" != --* ]] || fail "Missing value for $1."
            case "$1" in
                --wheel) wheel=$2 ;;
                --lan-host) lan_host=$2 ;;
                --lan-name) lan_name=$2 ;;
                --port) port=$2 ;;
                --lan-tls-port) tls_port=$2 ;;
                --instance) instance=$2 ;;
            esac
            shift 2 ;;
        *) fail "Unknown option: $1. See --help." ;;
    esac
done

[[ "$instance" =~ ^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$ ]] || fail "Invalid instance name."
[[ "$port" =~ ^[0-9]{1,5}$ && "$tls_port" =~ ^[0-9]{1,5}$ ]] || fail "Ports must be numeric."
((10#$port >= 1024 && 10#$port <= 65535 && 10#$tls_port >= 1024 && 10#$tls_port <= 65535)) ||
    fail "Use unprivileged ports from 1024 to 65535."
[[ -z "$lan_name" || -n "$lan_host" ]] || fail "--lan-name requires --lan-host."
case "$(uname -s):$(uname -m)" in
    Linux:aarch64|Linux:arm64) arch=arm64 ;;
    Linux:x86_64) arch=amd64 ;;
    *) fail "PiTakt wheels require 64-bit ARM or x86 Linux." ;;
esac
python=${PITAKT_PYTHON:-python3}
"$python" -c 'import sys; sys.exit(sys.version_info < (3, 11))' ||
    fail "Python 3.11 or newer is required."
command -v systemctl >/dev/null && systemctl --user show-environment >/dev/null 2>&1 ||
    fail "A systemd user session is required for autostart. See the manual pip install instructions."

config_root=${XDG_CONFIG_HOME:-$HOME/.config}
data_root=${XDG_DATA_HOME:-$HOME/.local/share}
[[ "$config_root" = /* && "$data_root" = /* ]] || fail "XDG paths must be absolute."
profile="$config_root/$instance"
install_path="$data_root/$instance/install"
unit_dir="$config_root/systemd/user"
unit="$instance.service"
unit_path="$unit_dir/$unit"
if [[ -e "$unit_path" || -L "$unit_path" ]] ||
    [[ "$(systemctl --user show -p LoadState --value "$unit" 2>/dev/null || true)" == loaded ]]; then
    fail "Service $unit already exists. See the update and removal instructions."
fi

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
if [[ -z "$wheel" ]]; then
    source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
    [[ -f "$source_dir/native/go.mod" && -f "$source_dir/scripts/build_native_wheel.py" ]] ||
        fail "Run from a source checkout or supply --wheel."
    command -v go >/dev/null || fail "The source build requires Go 1.24 or newer. A wheel only needs Python."
    printf 'Building PiTakt for Linux %s...\n' "$arch"
    (cd -- "$source_dir/native" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
        go build -trimpath -ldflags="-s -w" -o "$work/pitakt" .)
    wheel=$("$python" "$source_dir/scripts/build_native_wheel.py" --arch "$arch" \
        --binary "$work/pitakt" --output "$work")
fi
case "$wheel" in
    https://*) ;;
    *://*) fail "Use a local wheel or an HTTPS wheel URL." ;;
    *) [[ -f "$wheel" ]] || fail "Wheel file not found." ;;
esac

mkdir -p -- "$install_path" "$unit_dir"
venv="$install_path/venv"
printf 'Installing the PiTakt wheel with pip...\n'
if "$python" -m venv "$venv" 2>"$work/venv-error"; then
    "$venv/bin/python" -m pip --disable-pip-version-check install --no-index --no-deps --force-reinstall -- "$wheel"
else
    if ! "$python" -m pip --version >/dev/null 2>&1; then
        cat "$work/venv-error" >&2
        fail "Python needs venv with ensurepip, or an available pip to populate the environment."
    fi
    "$python" -m venv --without-pip "$venv"
    "$python" -m pip --python "$venv/bin/python" --disable-pip-version-check install --no-index --no-deps --force-reinstall -- "$wheel"
fi
binary="$venv/bin/pitakt-native"
[[ -x "$binary" ]] || fail "The wheel did not provide pitakt-native."
if [[ ! -e "$profile/credentials.toml" ]]; then
    printf '\nInitializing the private PiTakt profile...\n'
    "$binary" init --data-dir "$profile" --port "$port" \
        --lan-host "$lan_host" --lan-name "$lan_name" --lan-tls-port "$tls_port"
else
    printf '\nUsing the existing configuration and account in %s.\n' "$profile"
fi
info=$("$binary" info --data-dir "$profile")
"$python" - "$profile/config.toml" <<'PY' || fail "Choose free ports or correct the addresses in the profile."
import socket
import sys
import tomllib
from contextlib import ExitStack

with open(sys.argv[1], "rb") as file:
    config = tomllib.load(file)
port = config.get("port", 8765)
endpoints = [(config.get("host", "127.0.0.1"), port)]
if host := config.get("lan_host"):
    endpoints.append((host, port))
    if tls_port := config.get("lan_tls_port"):
        endpoints.append((host, tls_port))
with ExitStack() as stack:
    for host, port in endpoints:
        family = socket.AF_INET6 if ":" in host else socket.AF_INET
        sock = stack.enter_context(socket.socket(family))
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            sock.bind((host, port))
        except OSError as error:
            sys.exit(f"Cannot bind {host}:{port}: {error.strerror}")
PY

systemd_arg() {
    local arg=$1
    [[ "$arg" != *$'\n'* && "$arg" != *$'\r'* ]] || fail "Unsupported newline in path."
    arg=${arg//\\/\\\\}
    arg=${arg//\"/\\\"}
    arg=${arg//%/%%}
    arg=${arg//\$/\$\$}
    printf '"%s"' "$arg"
}
cat > "$work/service" <<EOF
# Installed by PiTakt
[Unit]
Description=PiTakt system monitor

[Service]
Type=exec
ExecStart=$(systemd_arg "$binary") serve --data-dir $(systemd_arg "$profile")
Restart=on-failure
RestartSec=3
UMask=0077
NoNewPrivileges=true

[Install]
WantedBy=default.target
EOF
(set -o noclobber; cat "$work/service" > "$unit_path")
systemctl --user daemon-reload
printf '\nEnabling and starting %s...\n' "$unit"
systemctl --user enable --now "$unit"
if ! "$python" - "$profile/config.toml" <<'PY'
import sys
import time
import tomllib
import urllib.request

with open(sys.argv[1], "rb") as file:
    config = tomllib.load(file)
host = config.get("host", "127.0.0.1")
if ":" in host:
    host = f"[{host}]"
url = f"http://{host}:{config.get('port', 8765)}/monitor"
browser = urllib.request.build_opener(urllib.request.ProxyHandler({}))
for _ in range(25):
    try:
        with browser.open(url, timeout=1) as response:
            if b"PiTakt" in response.read(32768):
                sys.exit(0)
    except OSError:
        pass
    time.sleep(0.2)
sys.exit(1)
PY
then
    fail "Dashboard did not start. Check: journalctl --user -u $unit"
fi

user=$(id -un)
linger=$(loginctl show-user "$user" -p Linger --value 2>/dev/null || true)
if [[ "$linger" != yes ]] && loginctl --no-ask-password enable-linger "$user" 2>/dev/null; then
    linger=$(loginctl show-user "$user" -p Linger --value 2>/dev/null || true)
fi
if [[ "$linger" == yes ]]; then
    printf 'Autostart: enabled at machine boot, before login.\n'
else
    printf 'Autostart: enabled at user login. An administrator can run loginctl enable-linger %s for startup before login.\n' "$user"
fi
printf '\n%s\n' "$info"
printf 'Service status: systemctl --user status %s\n' "$unit"
