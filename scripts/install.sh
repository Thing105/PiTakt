#!/usr/bin/env bash
set -euo pipefail
umask 077

usage() {
    cat <<'HELP'
Usage: bash install.sh [--release | --release-tag vX.Y.Z | --wheel PATH_OR_HTTPS_URL]
       [--lan-host PRIVATE_IPV4] [--lan-name HOSTNAME]
       [--port PORT] [--lan-tls-port PORT] [--instance NAME] [--update] [--non-interactive]

Install a GitHub Release wheel with pip, or build from a source checkout.
Use --update for an existing installer-managed service.
The default instance is pitakt-native. Interactive setup suggests LAN and
account settings. Non-interactive setup is local-only without --lan-host.
HELP
}

fail() { printf 'PiTakt: %s\n' "$*" >&2; exit 1; }

wheel=
release=false
release_tag=
updating=false
lan_host=
lan_name=
port=8765
tls_port=8766
instance=pitakt-native
interactive=false
[[ -t 0 ]] && interactive=true
while (($#)); do
    case "$1" in
        -h|--help) usage; exit 0 ;;
        --release) release=true; shift ;;
        --update) updating=true; shift ;;
        --non-interactive) interactive=false; shift ;;
        --wheel|--release-tag|--lan-host|--lan-name|--port|--lan-tls-port|--instance)
            (($# >= 2)) && [[ -n "$2" && "$2" != --* ]] || fail "Missing value for $1."
            case "$1" in
                --wheel) wheel=$2 ;;
                --release-tag) release=true; release_tag=$2 ;;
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
[[ -z "$wheel" ]] || ! "$release" || fail "Choose either a wheel or a GitHub release."
version_pattern='^v(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}$'
[[ -z "$release_tag" || "$release_tag" =~ $version_pattern ]] || fail "Use a tag of the form vX.Y.Z."
case "$(uname -s):$(uname -m)" in
    Linux:aarch64|Linux:arm64) arch=arm64; wheel_arch=linux_aarch64 ;;
    Linux:x86_64) arch=amd64; wheel_arch=linux_x86_64 ;;
    *) fail "PiTakt wheels require 64-bit ARM or x86 Linux." ;;
esac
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
if "$updating"; then
    [[ -f "$unit_path" && ! -L "$unit_path" && -x "$install_path/venv/bin/pitakt-native" &&
        -f "$profile/credentials.toml" ]] &&
        grep -Fxq '# Installed by PiTakt' "$unit_path" ||
        fail "No installer-managed PiTakt service to update."
elif [[ -e "$unit_path" || -L "$unit_path" ]] ||
    [[ "$(systemctl --user show -p LoadState --value "$unit" 2>/dev/null || true)" == loaded ]]; then
    fail "Service $unit already exists. Run with --update to keep its configuration and history."
fi

python=${PITAKT_PYTHON:-python3}
packages=()
if [[ "$python" == python3 ]]; then
    if ! command -v python3 >/dev/null; then
        packages+=(python3 python3-venv)
    elif ! python3 -c 'import venv, ensurepip' 2>/dev/null &&
        ! python3 -m pip --version >/dev/null 2>&1; then
        packages+=(python3-venv)
    fi
fi
if "$interactive" && ! "$updating" && [[ -z "$lan_host" ]] && ! command -v ip >/dev/null; then
    packages+=(iproute2)
fi
if ((${#packages[@]})); then
    if "$interactive" && command -v apt-get >/dev/null && command -v sudo >/dev/null; then
        read -r -p "Install missing system packages (${packages[*]}) with sudo? [y/N]: " answer
        [[ "$answer" == [Yy] || "$answer" == [Yy][Ee][Ss] ]] ||
            fail "Install these prerequisites and run the installer again: ${packages[*]}."
        sudo apt-get update
        sudo apt-get install -- "${packages[@]}"
    else
        fail "Install these prerequisites with your system package manager: ${packages[*]}."
    fi
fi
"$python" -c 'import sys, venv; sys.exit(sys.version_info < (3, 11))' ||
    fail "Python 3.11 or newer with venv is required."

wait_for_monitor() {
     "$python" - "$profile/config.toml" <<'PY'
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
}

work=$(mktemp -d)
rollback=false
cleanup() {
    local result=$?
    if "$rollback"; then
        systemctl --user stop "$unit" || true
        if mv -- "$venv" "$work/failed-venv" && mv -- "$work/previous-venv" "$venv" &&
            systemctl --user start "$unit" && wait_for_monitor; then
            printf 'Restored and restarted the previous PiTakt installation.\n' >&2
        else
            printf 'Automatic recovery failed. The update files are in %s.\n' "$work" >&2
            return "$result"
        fi
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
if [[ -z "$wheel" ]] && ! "$release"; then
    source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
    if [[ ! -f "$source_dir/native/go.mod" || ! -f "$source_dir/scripts/build_native_wheel.py" ]]; then
        release=true
    fi
fi
if "$release"; then
    command -v curl >/dev/null && command -v sha256sum >/dev/null ||
        fail "Install curl and sha256sum (coreutils) to download a release."
    release_url=https://github.com/Thing105/PiTakt/releases
    download=(curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https')
    if [[ -z "$release_tag" ]]; then
        resolved=$("${download[@]}" --output /dev/null --write-out '%{url_effective}' "$release_url/latest") ||
            fail "Could not find a published PiTakt release."
        release_tag=${resolved#"$release_url/tag/"}
        [[ "$release_tag" =~ $version_pattern ]] || fail "Could not resolve a stable PiTakt release tag."
    fi
    filename="pitakt_native-${release_tag#v}-py3-none-$wheel_arch.whl"
    wheel="$work/$filename"
    printf 'Downloading PiTakt %s for %s...\n' "$release_tag" "$arch"
    "${download[@]}" --output "$wheel" "$release_url/download/$release_tag/$filename"
    "${download[@]}" --output "$work/SHA256SUMS" "$release_url/download/$release_tag/SHA256SUMS"
    expected=$(awk -v filename="$filename" '$2 == filename { print $1 }' "$work/SHA256SUMS")
    [[ "$expected" =~ ^[[:xdigit:]]{64}$ ]] || fail "The release checksum for $filename is missing or invalid."
    (cd -- "$work" && printf '%s  %s\n' "$expected" "$filename" | sha256sum --check --status) ||
        fail "The downloaded wheel failed checksum verification."
elif [[ -z "$wheel" ]]; then
    command -v go >/dev/null || fail "The source build requires Go 1.24 or newer. A wheel only needs Python."
    flags="-s -w"
    release_tag=$(git -C "$source_dir" describe --tags --exact-match --match 'v[0-9]*' HEAD 2>/dev/null || true)
    if [[ "$release_tag" =~ $version_pattern ]]; then
        flags+=" -X main.version=$release_tag"
    else
        release_tag=
    fi
    printf 'Building PiTakt for Linux %s...\n' "$arch"
    (cd -- "$source_dir/native" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
        go build -trimpath -ldflags="$flags" -o "$work/pitakt" .)
    wheel=$("$python" "$source_dir/scripts/build_native_wheel.py" --arch "$arch" \
        --binary "$work/pitakt" --output "$work" --release-tag "$release_tag")
fi
case "$wheel" in
    https://*) ;;
    *://*) fail "Use a local wheel or an HTTPS wheel URL." ;;
    *) [[ -f "$wheel" ]] || fail "Wheel file not found." ;;
esac

mkdir -p -- "$install_path" "$unit_dir"
venv="$install_path/venv"
if "$updating"; then
    cp -a -- "$venv" "$work/previous-venv"
    systemctl --user stop "$unit"
    rollback=true
fi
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

local_addresses() {
    "$python" -c '
import ipaddress
import re
import subprocess

def ip(*args):
    try:
        return subprocess.check_output(["ip", *args], text=True, stderr=subprocess.DEVNULL)
    except (OSError, subprocess.CalledProcessError):
        return ""

preferred = re.findall(r"\bsrc ([0-9.]+)", ip("-4", "route", "show", "default"))
assigned = re.findall(r"\binet ([0-9.]+)/", ip("-4", "-o", "address", "show", "scope", "global"))
networks = [ipaddress.ip_network(cidr) for cidr in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")]
for address in dict.fromkeys(preferred + assigned):
    if address in assigned and any(ipaddress.ip_address(address) in network for network in networks):
        print(address)
'
}

suggest_lan_name() {
    local reply
    if command -v busctl >/dev/null &&
        reply=$(busctl --timeout=2s call org.freedesktop.Avahi / org.freedesktop.Avahi.Server GetHostNameFqdn 2>/dev/null) &&
        [[ "$reply" =~ ^s[[:space:]]\"([^\"]+)\"$ ]]; then
        printf '%s\n' "${BASH_REMATCH[1]}"
        return
    fi
    local host
    host=$(hostname)
    [[ "$host" == *.* ]] || host+=.local
    printf '%s\n' "$host"
}

prompt_profile() {
    local answer suggestion entered confirmed suggested_name
    local LC_ALL=C
    local name_pattern='^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+$'
    local -a addresses
    if [[ -z "$lan_host" ]]; then
        mapfile -t addresses < <(local_addresses)
        suggestion=${addresses[0]:-local}
        while true; do
            read -r -p "LAN IPv4 [$suggestion] (type local for this machine only): " answer
            answer=${answer:-$suggestion}
            [[ "$answer" == local ]] && break
            if printf '%s\n' "${addresses[@]}" | grep -Fxq -- "$answer"; then
                lan_host=$answer
                break
            fi
            printf 'Choose an assigned private IPv4 address: %s\n' "${addresses[*]:-(none detected)}" >&2
        done
    fi
    if [[ -n "$lan_host" && -z "$lan_name" ]]; then
        suggested_name=$(suggest_lan_name)
        [[ "$suggested_name" =~ $name_pattern ]] || suggested_name=ip
        while true; do
            read -r -p "LAN hostname [$suggested_name] (type ip to use the address only): " answer
            answer=${answer:-$suggested_name}
            [[ "$answer" == ip ]] && break
            if [[ ${#answer} -le 253 && "$answer" =~ $name_pattern && ! "$answer" =~ ^[0-9.]+$ ]]; then
                lan_name=$answer
                break
            fi
            printf 'Enter a DNS name such as mypi.local, or type ip.\n' >&2
        done
    fi
    while true; do
        read -r -p 'PiTakt username [admin]: ' answer
        username=${answer:-admin}
        [[ "$username" =~ ^[A-Za-z0-9_.-]{1,64}$ ]] && break
        printf 'Use 1–64 letters, digits, dots, underscores or hyphens.\n' >&2
    done
    while true; do
        read -rs -p 'PiTakt password (12–256 bytes, Enter to generate one): ' entered
        printf '\n'
        [[ -z "$entered" ]] && break
        if ((${#entered} < 12 || ${#entered} > 256)); then
            printf 'Password must be between 12 and 256 bytes. Try again.\n' >&2
            continue
        fi
        read -rs -p 'Repeat password: ' confirmed
        printf '\n'
        if [[ "$entered" == "$confirmed" ]]; then
            password=$entered
            break
        fi
        printf 'Passwords did not match. Try again.\n' >&2
    done
}

if [[ ! -e "$profile/credentials.toml" ]]; then
    username=admin
    password=
    if "$interactive"; then prompt_profile; fi
    printf '\nInitializing the private PiTakt profile...\n'
    init_args=(init --data-dir "$profile" --port "$port" --username "$username"
        --lan-host "$lan_host" --lan-name "$lan_name" --lan-tls-port "$tls_port")
    if [[ -n "$password" ]]; then
        printf '%s' "$password" | "$binary" "${init_args[@]}" --password-stdin
    else
        "$binary" "${init_args[@]}"
    fi
    unset password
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
if "$updating"; then
    printf '\nStarting updated %s...\n' "$unit"
    systemctl --user start "$unit"
else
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
fi
if ! wait_for_monitor
then
    fail "Dashboard did not start. Check: journalctl --user -u $unit"
fi
rollback=false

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
