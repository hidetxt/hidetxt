#!/bin/sh
# Installs HideTXT as a systemd service: downloads a release binary, checks it against the release checksums,
# creates the hidetxt user and /var/lib/hidetxt, and starts the service. Run it again to update or change settings.
#   curl -fsSL https://github.com/hidetxt/hidetxt/releases/latest/download/install.sh | sudo sh -s -- --domain notes.example.com
set -eu

RELEASES=${HIDETXT_RELEASES:-https://github.com/hidetxt/hidetxt/releases}
BIN=/usr/local/bin/hidetxt
DATA=/var/lib/hidetxt
ENV_FILE=/etc/hidetxt/hidetxt.env
UNIT=/etc/systemd/system/hidetxt.service

usage() {
  cat <<EOF
Usage: install.sh [--domain NAME] [--version VERSION]

  --domain NAME      serve https://NAME on ports 80 and 443 with a Let's Encrypt certificate;
                     without it HideTXT listens on 127.0.0.1:8080 for your own TLS proxy
  --version VERSION  a release tag such as v0.4.0 (default: the latest release)
EOF
}

main() {
  domain="" version=latest
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) [ $# -ge 2 ] || fail "--domain needs a name"; domain="$2"; shift 2 ;;
      --domain=*) domain="${1#*=}"; shift ;;
      --version) [ $# -ge 2 ] || fail "--version needs a tag"; version="$2"; shift 2 ;;
      --version=*) version="${1#*=}"; shift ;;
      -h | --help) usage; exit 0 ;;
      *) usage >&2; fail "unknown option $1" ;;
    esac
  done
  # a DNS name with a dot: the certificate is issued for exactly this, an IP address or localhost never gets one
  case "$domain" in
    *[!a-zA-Z0-9.-]* | .* | -* | *. | *- | *..* | *.-* | *-.*) fail "--domain wants a host name such as notes.example.com" ;;
  esac
  case "$domain" in "" | *.*[a-zA-Z]*) ;; *) fail "--domain wants a host name such as notes.example.com" ;; esac
  case "$version" in latest | v[0-9]*.[0-9]*.[0-9]*) ;; *) fail "--version wants a tag such as v0.4.0" ;; esac
  case "$version" in *[!a-zA-Z0-9.+-]*) fail "--version wants a tag such as v0.4.0" ;; esac

  [ "$(id -u)" -eq 0 ] || fail "run as root (sudo sh install.sh ...)"
  # plain su keeps a user PATH without the sbin directories
  PATH="$PATH:/usr/local/sbin:/usr/sbin:/sbin"
  [ -d /run/systemd/system ] && command -v systemctl >/dev/null || fail "systemd is required"
  for c in sha256sum useradd install; do command -v $c >/dev/null || fail "$c is required"; done
  if command -v curl >/dev/null; then fetch() { curl -fsSL --proto '=https' --tlsv1.2 -o "$2" "$1"; }
  elif command -v wget >/dev/null; then fetch() { wget -q --https-only -O "$2" "$1"; }
  else fail "curl or wget is required"; fi

  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) fail "no release for $(uname -m); amd64 and arm64 are built" ;;
  esac
  if [ "$version" = latest ]; then base="$RELEASES/latest/download"; else base="$RELEASES/download/$version"; fi

  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp" "$BIN.new"' EXIT
  say "downloading hidetxt-linux-$arch ($version)"
  fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || fail "cannot download $base/SHA256SUMS"
  fetch "$base/hidetxt-linux-$arch" "$tmp/hidetxt-linux-$arch" || fail "cannot download the binary"
  [ "$(grep -c "  hidetxt-linux-$arch\$" "$tmp/SHA256SUMS")" -eq 1 ] || fail "no checksum for hidetxt-linux-$arch"
  (cd "$tmp" && grep "  hidetxt-linux-$arch\$" SHA256SUMS | sha256sum -c --quiet -) || fail "checksum mismatch, nothing installed"
  # next to its final place, not in a /tmp that may be mounted noexec
  install -m 755 "$tmp/hidetxt-linux-$arch" "$BIN.new"
  # as nobody, like the service never as root
  if command -v runuser >/dev/null; then new=$(runuser -u nobody -- "$BIN.new" version); else new=$("$BIN.new" version); fi ||
    fail "the downloaded binary does not run here"

  install -d -m 755 /etc/hidetxt
  if [ ! -f "$ENV_FILE" ]; then
    printf 'HIDETXT_DATA=%s\n' "$DATA" >"$ENV_FILE"
    chmod 644 "$ENV_FILE"
  fi
  # the domain is the one setting the installer owns; everything else in the file is left alone
  if [ -n "$domain" ]; then
    sed -i '/^HIDETXT_DOMAIN=/d' "$ENV_FILE"
    [ -z "$(tail -c 1 "$ENV_FILE")" ] || echo >>"$ENV_FILE"
    printf 'HIDETXT_DOMAIN=%s\n' "$domain" >>"$ENV_FILE"
  fi
  domain=$(setting DOMAIN)
  data=$(setting DATA)
  data=${data:-$DATA}
  case "$data" in /*) ;; *) fail "HIDETXT_DATA in $ENV_FILE must be an absolute path" ;; esac
  listen=$(setting LISTEN)
  listen=${listen:-127.0.0.1:8080}

  id hidetxt >/dev/null 2>&1 ||
    useradd --system --home-dir "$data" --no-create-home --shell /usr/sbin/nologin hidetxt
  install -d -o hidetxt -g hidetxt -m 700 "$data"

  [ ! -f "$BIN" ] || cp -p "$BIN" "$BIN.old"
  mv -f "$BIN.new" "$BIN"
  write_unit "$data"
  systemctl daemon-reload
  systemctl enable -q hidetxt
  systemctl reset-failed hidetxt 2>/dev/null || true
  systemctl restart hidetxt

  if ! wait_ready "$domain" "$listen"; then
    journalctl -u hidetxt -n 20 --no-pager >&2 || true
    if [ -f "$BIN.old" ]; then
      mv -f "$BIN.old" "$BIN"
      # the failed version used up systemd's restart budget
      systemctl reset-failed hidetxt 2>/dev/null || true
      systemctl restart hidetxt || true
      fail "hidetxt $new did not start; the previous version is back"
    fi
    fail "hidetxt did not start"
  fi
  rm -f "$BIN.old"
  say "installed hidetxt $new"
  if [ -n "$domain" ]; then
    say "https://$domain is up once its certificate is issued (DNS must point here, ports 80 and 443 open); errors show in journalctl -u hidetxt"
  else
    say "listening on $listen; put a TLS proxy in front of it, or run this again with --domain NAME"
  fi
  say "settings: $ENV_FILE (hidetxt serve --help lists them), then: systemctl restart hidetxt"
}

# the last value of HIDETXT_<name> in the env file
setting() { sed -n "s/^HIDETXT_$1=//p" "$ENV_FILE" | tail -n 1; }

wait_ready() {
  # with a domain, port 80 answers with the redirect as soon as the service runs; 443 waits for the certificate
  if [ -n "$1" ]; then url=http://127.0.0.1/ want="^HTTP/1.1 301"; else
    port=${2##*:} host=${2%:*}
    case "$host" in "" | 0.0.0.0 | "[::]") host=127.0.0.1 ;; esac
    url="http://$host:$port/health" want='"ok":true'
  fi
  i=0
  until systemctl is-active -q hidetxt && probe "$url" | grep -q "$want"; do
    i=$((i + 1))
    [ $i -lt 20 ] || return 1
    sleep 1
  done
}

probe() {
  if command -v curl >/dev/null; then curl -s -i --max-time 2 "$1" || true
  else wget -q -S -O - --max-redirect=0 --timeout=2 "$1" 2>&1 | sed 's/^  //' || true; fi
}

write_unit() {
  cat >"$UNIT" <<EOF
[Unit]
Description=HideTXT one-time secret notes
After=network-online.target
Wants=network-online.target

[Service]
User=hidetxt
Group=hidetxt
EnvironmentFile=$ENV_FILE
ExecStart=$BIN serve
Restart=on-failure
RestartSec=2
UMask=0077
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
ReadWritePaths=$1

[Install]
WantedBy=multi-user.target
EOF
  chmod 644 "$UNIT"
}

say() { echo "hidetxt: $1"; }
fail() {
  echo "hidetxt: $1" >&2
  exit 1
}

# parsed whole before it runs, so a pipe cut short mid-download cannot run half a script
main "$@"
