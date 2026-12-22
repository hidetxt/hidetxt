#!/bin/sh
# Installs HideTXT as a systemd service: downloads a release binary, checks it against the release checksums,
# creates the hidetxt user and /var/lib/hidetxt, and starts the service. Run it again to update or change settings.
#   curl -fsSL https://hidetxt.com/install.sh | sudo sh
#   curl -fsSL https://hidetxt.com/install.sh | sudo sh -s -- --domain notes.example.com
set -eu

RELEASES=${HIDETXT_RELEASES:-https://github.com/hidetxt/hidetxt/releases}
BIN=/usr/local/bin/hidetxt
DATA=/var/lib/hidetxt
ENV_FILE=/etc/hidetxt/hidetxt.env
UNIT=/etc/systemd/system/hidetxt.service
# the release key: the RELEASE file (version and checksums) must carry its signature, so a changed GitHub release alone
# cannot ship a changed binary or pass an older release off as another one
SIGNER='hidetxt-release ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINYFkk8tO2wGBJau8NBXj/GOKFn5XMgjv6ThR9b6E7QQ'

usage() {
  cat <<EOF
Usage: install.sh [--domain NAME | --local] [--version VERSION] [--skip-checks]
       install.sh --uninstall [--purge]

  (no option)        first install: serve https://<this server's public IP> with a free certificate
  --domain NAME      serve https://NAME on ports 80 and 443 with a Let's Encrypt certificate;
                     NAME may also be a public IPv4 address
  --local            listen on 127.0.0.1:8080 only, for your own TLS proxy in front
  --skip-checks      install even if the port and DNS checks for a new domain fail
  --version VERSION  a release tag such as v0.4.0 (default: the latest release)
  --uninstall        stop and remove the service and the binary; settings, notes and the hidetxt user stay
  --purge            with --uninstall, also delete the notes, the settings and the hidetxt user
EOF
}

main() {
  domain="" version=latest uninstall="" purge="" local="" skip=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) [ $# -ge 2 ] || fail "--domain needs a name"; domain="$2"; shift 2 ;;
      --domain=*) domain="${1#*=}"; shift ;;
      --version) [ $# -ge 2 ] || fail "--version needs a tag"; version="$2"; shift 2 ;;
      --version=*) version="${1#*=}"; shift ;;
      --local) local=1; shift ;;
      --skip-checks) skip=1; shift ;;
      --uninstall) uninstall=1; shift ;;
      --purge) purge=1; shift ;;
      -h | --help) usage; exit 0 ;;
      *) usage >&2; fail "unknown option $1" ;;
    esac
  done
  # a DNS name with a dot, or a public IPv4 address: the certificate is issued for exactly this
  case "$domain" in *:*) fail "--domain takes a domain name or an IPv4 address" ;; esac
  if is_ip "$domain"; then
    is_public "$domain" || fail "$domain is not a public address: give the address the internet reaches this server at, or a domain name"
  else
    case "$domain" in
      *[!a-zA-Z0-9.-]* | .* | -* | *. | *- | *..* | *.-* | *-.*) fail "--domain wants a host name such as notes.example.com" ;;
    esac
    case "$domain" in "" | *.*[a-zA-Z]*) ;; *) fail "--domain wants a host name such as notes.example.com" ;; esac
  fi
  [ -z "$local" ] || [ -z "$domain" ] || fail "--local and --domain do not go together"
  case "$version" in latest | v[0-9]*.[0-9]*.[0-9]*) ;; *) fail "--version wants a tag such as v0.4.0" ;; esac
  case "$version" in *[!a-zA-Z0-9.+-]*) fail "--version wants a tag such as v0.4.0" ;; esac

  [ -z "$purge" ] || [ -n "$uninstall" ] || fail "--purge goes with --uninstall"
  [ "$(id -u)" -eq 0 ] || fail "run as root (sudo sh install.sh ...)"
  # plain su keeps a user PATH without the sbin directories
  PATH="$PATH:/usr/local/sbin:/usr/sbin:/sbin"
  [ -d /run/systemd/system ] && command -v systemctl >/dev/null || fail "systemd is required"
  # one run at a time: the staged binary, the backups and uninstall share fixed paths
  if command -v flock >/dev/null; then
    exec 9>/run/hidetxt-install.lock
    flock -n 9 || fail "another hidetxt install or uninstall is running"
  fi
  if [ -n "$uninstall" ]; then remove; exit 0; fi
  for c in sha256sum useradd install; do command -v $c >/dev/null || fail "$c is required"; done
  command -v ssh-keygen >/dev/null || fail "ssh-keygen is required to check the release signature (apt install openssh-client)"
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
  fetch "$base/RELEASE" "$tmp/RELEASE" && fetch "$base/RELEASE.sig" "$tmp/RELEASE.sig" ||
    fail "cannot download the signed release file (releases before v0.14 are not signed)"
  printf '%s\n' "$SIGNER" >"$tmp/signers"
  if ! ssh-keygen -Y verify -f "$tmp/signers" -I hidetxt-release -n hidetxt-release -s "$tmp/RELEASE.sig" <"$tmp/RELEASE" >"$tmp/verify" 2>&1; then
    grep -q '^Good' "$tmp/verify" || ! grep -qi -e 'unknown option' -e 'usage' "$tmp/verify" ||
      fail "this ssh-keygen cannot check signatures (OpenSSH 8.1 or newer is needed)"
    fail "the release signature does not match the HideTXT release key, nothing installed"
  fi
  # first line: the version the signature vouches for
  rel=$(sed -n '1s/^hidetxt \(v[0-9][0-9.]*\)$/\1/p' "$tmp/RELEASE")
  [ -n "$rel" ] || fail "the release file names no version"
  [ "$version" = latest ] || [ "$version" = "$rel" ] || fail "asked for $version, but the signed release is $rel"
  if [ "$version" = latest ] && [ -e "$BIN" ]; then
    # latest never goes back: an old signed release served as the latest is refused, --version installs one on purpose
    if command -v runuser >/dev/null; then cur=$(runuser -u nobody -- "$BIN" version 2>/dev/null); else cur=$("$BIN" version 2>/dev/null); fi || cur=""
    cur=${cur%%[+-]*}
    case "$cur" in
      [0-9]*.[0-9]*.[0-9]*) ;;
      *) fail "cannot read the installed version; use --version $rel to install this release anyway" ;;
    esac
    [ "$(printf '%s\n%s\n' "$cur" "${rel#v}" | sort -V | tail -n 1)" = "${rel#v}" ] ||
      fail "the latest release ($rel) is older than the installed $cur; use --version $rel to go back on purpose"
  fi
  fetch "$base/hidetxt-linux-$arch" "$tmp/hidetxt-linux-$arch" || fail "cannot download the binary"
  [ "$(grep -c "  hidetxt-linux-$arch\$" "$tmp/RELEASE")" -eq 1 ] || fail "no checksum for hidetxt-linux-$arch"
  (cd "$tmp" && grep "  hidetxt-linux-$arch\$" RELEASE | sha256sum -c --quiet -) || fail "checksum mismatch, nothing installed"
  # next to its final place, not in a /tmp that may be mounted noexec
  install -m 755 "$tmp/hidetxt-linux-$arch" "$BIN.new"
  # as nobody, like the service never as root
  if command -v runuser >/dev/null; then new=$(runuser -u nobody -- "$BIN.new" version); else new=$("$BIN.new" version); fi ||
    fail "the downloaded binary does not run here"
  case "$new" in "${rel#v}" | "${rel#v}+"*) ;; *) fail "the binary says $new, the signed release $rel" ;; esac

  # a first install without options serves the public IP; an update keeps what the settings say
  if [ -z "$domain" ] && [ -z "$local" ] && [ ! -f "$ENV_FILE" ]; then
    ip_capable "$rel" || fail "$rel needs --domain NAME or --local"
    command -v ip >/dev/null || fail "cannot find this server's IP address (the ip command is missing); run again with --domain NAME, or --domain and the server's public IPv4 address"
    domain=$(public_ip) || fail "this server has no public IPv4 address of its own (it sits behind a router or a cloud NAT).
  Run the command again with --domain and either a domain name whose A record points to the server's public IP,
  or that public IP itself, if ports 80 and 443 there reach this server. --local installs it for your own proxy."
    say "no --domain given: using this server's public IP $domain"
  fi
  if is_ip "$domain" && ! ip_capable "$rel"; then fail "$rel cannot serve an IP address; give --domain a domain name"; fi
  # checks for a new or changed address only: an update with the same command must not fail on them
  if [ -n "$domain" ] && [ "$domain" != "$([ ! -f "$ENV_FILE" ] || setting DOMAIN)" ]; then
    if [ -n "$skip" ]; then say "skipping the port and DNS checks"; else precheck "$domain"; fi
  fi

  install -d -m 755 /etc/hidetxt
  [ ! -f "$ENV_FILE" ] || cp -p "$ENV_FILE" "$tmp/env.old"
  if [ ! -f "$ENV_FILE" ]; then
    printf 'HIDETXT_DATA=%s\n' "$DATA" >"$ENV_FILE"
    chmod 644 "$ENV_FILE"
  fi
  # the domain is the one setting the installer owns; everything else in the file is left alone
  if [ -n "$local" ]; then
    sed -i '/^HIDETXT_DOMAIN=/d' "$ENV_FILE"
    # a listen address left from before comes into force now: kept if it is local, replaced if it is not
    case "$(setting LISTEN)" in
      "" | 127.*:* | localhost:* | "[::1]":*) ;;
      *)
        say "HIDETXT_LISTEN=$(setting LISTEN) is not local; --local sets it to 127.0.0.1:8080"
        sed -i '/^HIDETXT_LISTEN=/d' "$ENV_FILE"
        [ -z "$(tail -c 1 "$ENV_FILE")" ] || echo >>"$ENV_FILE"
        printf 'HIDETXT_LISTEN=127.0.0.1:8080\n' >>"$ENV_FILE"
        ;;
    esac
  elif [ -n "$domain" ]; then
    sed -i '/^HIDETXT_DOMAIN=/d' "$ENV_FILE"
    [ -z "$(tail -c 1 "$ENV_FILE")" ] || echo >>"$ENV_FILE"
    printf 'HIDETXT_DOMAIN=%s\n' "$domain" >>"$ENV_FILE"
  fi
  domain=$(setting DOMAIN)
  data=$(setting DATA)
  data=${data:-$DATA}
  check_data "$data"
  listen=$(setting LISTEN)
  listen=${listen:-127.0.0.1:8080}

  id hidetxt >/dev/null 2>&1 ||
    useradd --system --home-dir "$data" --no-create-home --shell /usr/sbin/nologin hidetxt
  install -d -o hidetxt -g hidetxt -m 700 "$data"

  [ ! -f "$BIN" ] || cp -p "$BIN" "$BIN.old"
  [ ! -f "$UNIT" ] || cp -p "$UNIT" "$UNIT.old"
  mv -f "$BIN.new" "$BIN"
  # every step from here on rolls back on failure instead of leaving set -e to exit half way
  { write_unit "$data" && systemctl daemon-reload && systemctl enable -q hidetxt; } || rollback "could not set up the service"
  systemctl reset-failed hidetxt 2>/dev/null || true
  systemctl restart hidetxt || true
  if ! wait_ready "$domain" "$listen"; then
    journalctl -u hidetxt -n 20 --no-pager >&2 || true
    rollback "hidetxt $new did not start"
  fi
  rm -f "$BIN.old" "$UNIT.old"
  say "installed hidetxt $new"
  say "settings: $ENV_FILE (hidetxt serve --help lists them), then: systemctl restart hidetxt"
  if [ -z "$domain" ]; then
    say "listening on $listen; put a TLS proxy in front of it, or run this again with --domain NAME"
    return
  fi
  host=$domain
  case "$host" in *:*) host="[$host]" ;; esac
  wait_cert "$host"
  if is_ip "$domain"; then
    say "certificates for an IP last six days, and HideTXT renews them on its own about three days before they end"
    say "this address is tied to the IP; for a name, point a domain's A record here and run the command again with --domain NAME"
  fi
}

# an IPv4 address: four numbers 0-255 without leading zeros
is_ip() {
  case "$1" in *[!0-9.]* | *..* | .* | *.) return 1 ;; esac
  old=$IFS IFS=.
  # shellcheck disable=SC2086
  set -- $1
  IFS=$old
  [ $# -eq 4 ] || return 1
  for n in "$@"; do
    case "$n" in 0) ;; 0* | ????*) return 1 ;; esac
    [ "$n" -le 255 ] || return 1
  done
}

# a public IPv4 address, the only kind Let's Encrypt certifies: not private, loopback, link-local, carrier NAT,
# documentation, benchmarking, multicast or reserved space
is_public() {
  is_ip "$1" || return 1
  case "$1" in
    0.* | 10.* | 127.* | 169.254.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].*) return 1 ;;
    100.6[4-9].* | 100.[7-9][0-9].* | 100.1[01][0-9].* | 100.12[0-7].*) return 1 ;;
    192.0.0.* | 192.0.2.* | 198.18.* | 198.19.* | 198.51.100.* | 203.0.113.*) return 1 ;;
    22[4-9].* | 2[3-5][0-9].*) return 1 ;;
  esac
}

# the source address the server uses to reach the internet, if it is a public IPv4 address: a server reachable
# only by IPv6 or only through NAT gets no address here, since https://<it> would not open for most visitors
public_ip() {
  a=$(ip -4 -o route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
  [ -n "$a" ] && is_public "$a" && echo "$a"
}

# Checks what would stop the certificate before anything is installed: busy ports and DNS that points elsewhere.
# Every refusal can be overridden with --skip-checks.
precheck() {
  if command -v ss >/dev/null; then
    for port in 80 443; do
      line=$(ss -Hltnp "sport = :$port" 2>/dev/null | grep -v '"hidetxt"' | head -n 1)
      [ -n "$line" ] || continue
      who=$(printf '%s\n' "$line" | sed -n 's/.*users:(("\([^"]*\)".*/\1/p')
      pid=$(printf '%s\n' "$line" | sed -n 's/.*pid=\([0-9]*\).*/\1/p')
      unit=$(ps -o unit= -p "$pid" 2>/dev/null | tr -d ' ' || true)
      # no command to stop it: on a remote server that program may be the way in (SSH on 443)
      fail "port $port is already used by ${who:-another program}${unit:+ ($unit)}${pid:+, pid $pid}. HideTXT needs ports 80 and 443: free them, or keep that program and run HideTXT behind it with --local. --skip-checks installs anyway."
    done
  else
    say "cannot check ports 80 and 443 (the ss command is missing); they must be free"
  fi
  if command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q '^Status: active'; then
    rules=$(ufw status | grep ' ALLOW' | grep -v ' ALLOW OUT' || true)
    # an application profile such as "Nginx Full" opens both web ports
    if ! printf '%s\n' "$rules" | grep -Eq '^(Nginx|Apache|WWW|Caddy)[ A-Za-z]* Full '; then
      for port in 80 443; do
        printf '%s\n' "$rules" | grep -Eq "^($port|80,443)(/tcp)?( \(v6\))? " ||
          say "the ufw firewall is on and port $port is not open there; open it with: ufw allow $port/tcp"
      done
    fi
  fi
  is_ip "$1" && return 0
  # asked from DNS itself by the new binary: getent reads /etc/hosts and hides AAAA records on a server without IPv6
  if ! addrs=$(as_nobody "$BIN.new" dns "$1" 2>/dev/null); then
    say "cannot ask DNS about $1 from here; it must point to this server"
    return 0
  fi
  addrs=$(printf '%s\n' "$addrs" | sort -u | tr '\n' ' ')
  mine=$(command -v ip >/dev/null && public_ip || true)
  if [ -z "${addrs% }" ]; then
    fail "$1 has no DNS record yet. At your domain registrar or DNS host add: type A, name $1, value ${mine:-<the public IP of this server>}. Then run this again (a new record can take a few minutes). --skip-checks installs anyway."
  fi
  # behind a NAT the public IPv4 is not on this machine, so the comparison is left to the certificate itself
  [ -n "$mine" ] || return 0
  local_addrs=" $mine $(ip -o addr show scope global 2>/dev/null | awk '{sub("/.*","",$4); print $4}' | tr '\n' ' ')"
  bad4="" bad6=""
  for a in $addrs; do
    case "$local_addrs" in *" $a "*) continue ;; esac
    case "$a" in *:*) bad6="$bad6 $a" ;; *) bad4="$bad4 $a" ;; esac
  done
  # every A record counts: Let's Encrypt may check any of them
  [ -z "$bad4" ] ||
    fail "$1 points to$bad4, which is not this server ($mine). Its A record must be $mine and nothing else; if it is on Cloudflare, set it to DNS only (grey cloud). Then run this again. --skip-checks installs anyway."
  # Let's Encrypt tries IPv6 first, so an AAAA record for another machine fails the certificate even with a right A record
  [ -z "$bad6" ] ||
    fail "$1 has an AAAA (IPv6) record,$bad6, that is not this server. Delete that AAAA record, or point it to this server's IPv6 address. Then run this again. --skip-checks installs anyway."
}

# releases before 0.15 cannot serve an IP address
ip_capable() { [ "$(printf '%s\n%s\n' 0.15.0 "${1#v}" | sort -V | head -n 1)" = 0.15.0 ]; }

as_nobody() { if command -v runuser >/dev/null; then runuser -u nobody -- "$@"; else "$@"; fi; }

# Waits for the service to report its certificate and says what to open, or what stopped it and how to fix that.
# The service holds one certificate, so its log lines are matched without the address, which may be spelled differently.
wait_cert() {
  since=$(systemctl show -p ActiveEnterTimestamp --value hidetxt)
  i=0
  while [ $i -lt 90 ]; do
    log=$(journalctl -u hidetxt --since "$since" -o cat --no-pager 2>/dev/null | grep '^certificate for ' || true)
    if printf '%s\n' "$log" | grep -q '^certificate for [^ ]* ready'; then
      say "certificate ready. Open https://$1 and create your first note."
      return 0
    fi
    # a saved copy being replaced is not a failure: the order that follows decides
    err=$(printf '%s\n' "$log" | grep -v -e '^certificate for [^ ]* ready' -e 'saved copy unusable' | grep . | tail -n 1)
    if [ -n "$err" ]; then
      say "the service runs, but Let's Encrypt has not issued the certificate yet:"
      echo "  ${err#certificate for *: }" >&2
      case "$err" in
        *"failed authorizations"*) say "Let's Encrypt paused new attempts for an hour after failed checks: fix ports 80/443 or DNS meanwhile; HideTXT retries on its own." ;;
        *"too many certificates"*) say "too many certificates were issued for this name this week; HideTXT retries on its own." ;;
        *rateLimited*) say "Let's Encrypt's rate limit for this server; HideTXT retries on its own." ;;
        *"register:"* | *"directory:"*) say "this server cannot reach Let's Encrypt: outgoing HTTPS (port 443) must be allowed. HideTXT retries on its own." ;;
        *NXDOMAIN* | *"DNS problem"* | *"no valid A records"*) say "fix the DNS records so they point to this server; HideTXT retries on its own." ;;
        # autocert keeps the CA's reason to itself and reports only this
        *"no viable challenge"*) say "Let's Encrypt could not verify the domain: its A record (and AAAA, if any) must point to this server, and ports 80 and 443 must be open to the internet. HideTXT retries on its own." ;;
        *"]:"* | *"AAAA"*) say "Let's Encrypt went to an IPv6 address: delete the AAAA record or point it to this server. HideTXT retries on its own." ;;
        *) say "Let's Encrypt must reach this server on port 80 from the internet: open ports 80 and 443 in the firewall and in your hosting provider's panel. HideTXT retries on its own." ;;
      esac
      say "after fixing it, retry at once with: systemctl restart hidetxt; follow it with: journalctl -u hidetxt -f"
      return 0
    fi
    i=$((i + 1))
    sleep 1
  done
  say "still waiting for the certificate after 90 seconds; follow it with: journalctl -u hidetxt -f, then open https://$1"
}

# The data folder is handed to the hidetxt user and is the only place the service may write, so it must not be a
# system folder or someone else's: a typo such as HIDETXT_DATA=/etc would otherwise give the app /etc.
check_data() {
  case "$1" in /*) ;; *) fail "HIDETXT_DATA in $ENV_FILE must be an absolute path" ;; esac
  case "$1" in */ | *//* | */./* | */. | */../* | */..) fail "HIDETXT_DATA in $ENV_FILE must be a plain path such as /var/lib/hidetxt" ;; esac
  case "$1" in
    / | /bin* | /boot* | /dev* | /etc* | /lib* | /proc* | /root* | /run* | /sbin* | /sys* | /tmp* | /usr* | \
      /home | /home/* | /mnt | /opt | /srv | /var | /var/lib | /var/log* | /var/tmp* | /var/cache* | /var/spool*)
      fail "HIDETXT_DATA=$1 is a system folder; use a folder of its own such as /var/lib/hidetxt" ;;
  esac
  # the path goes into the systemd unit as is: spaces would split it and % would expand
  case "$1" in *[!A-Za-z0-9/._-]*) fail "HIDETXT_DATA=$1: use only letters, digits and / . _ -" ;; esac
  # the system-folder check reads the path as written, so no part of it may be a symlink into one
  [ "$(realpath -m "$1")" = "$1" ] || fail "HIDETXT_DATA=$1 goes through a symlink; give the real path"
  [ -d "$1" ] || return 0
  case "$(stat -c %U "$1")" in
    hidetxt) ;;
    # a fresh disk: root's, with lost+found at most
    root) [ -z "$(ls -A "$1" | grep -vx lost+found)" ] || fail "HIDETXT_DATA=$1 already holds files; use an empty folder" ;;
    *) fail "HIDETXT_DATA=$1 belongs to another user; use a folder of its own" ;;
  esac
}

# Without --purge only the service and the binary go: the settings and the hidetxt user stay, so the notes keep their
# owner and their recorded folder for a reinstall or a later --purge. A service that will not stop stops it all.
remove() {
  data=""
  [ ! -f "$ENV_FILE" ] || data=$(setting DATA)
  data=${data:-$DATA}
  # removal goes on only once the service is known to be gone or stopped, not on a failed systemctl call
  if [ "$(systemctl show -p LoadState --value hidetxt 2>/dev/null)" != not-found ]; then
    systemctl stop hidetxt || fail "could not stop hidetxt; nothing removed"
    case "$(systemctl is-active hidetxt 2>/dev/null || true)" in
      inactive | failed) ;;
      *) fail "hidetxt may still be running; nothing removed" ;;
    esac
    systemctl disable -q hidetxt 2>/dev/null || true
  fi
  rm -f "$UNIT" "$UNIT.old" "$BIN" "$BIN.old" "$BIN.new"
  systemctl daemon-reload
  systemctl reset-failed hidetxt 2>/dev/null || true
  if [ -z "$purge" ]; then
    say "removed the hidetxt service; the notes stay in $data and the settings in $ENV_FILE (--uninstall --purge deletes them)"
    return
  fi
  if [ ! -d "$data" ]; then
    :
  elif ! (check_data "$data") >/dev/null 2>&1 || ! id hidetxt >/dev/null 2>&1; then
    say "left $data in place: it does not look like a HideTXT data folder"
  elif [ -d "$data" ] && [ "$(stat -c %U "$data")" = hidetxt ]; then
    # only what HideTXT writes and the hidetxt user owns, never the whole tree a setting points at
    find "$data" -maxdepth 1 -user hidetxt -type f \( -name hidetxt.db -o -name hidetxt.db-wal -o -name hidetxt.db-shm \) -delete
    if [ -d "$data/certs" ] && [ ! -L "$data/certs" ] && [ "$(stat -c %U "$data/certs")" = hidetxt ]; then
      find "$data/certs" -mindepth 1 -maxdepth 1 -user hidetxt -type f -delete
      rmdir "$data/certs" 2>/dev/null || true
    fi
    if rmdir "$data" 2>/dev/null; then say "deleted the notes and $data"; else say "deleted the notes; $data holds other files and stays"; fi
  fi
  rm -f "$ENV_FILE"
  rmdir /etc/hidetxt 2>/dev/null || true
  ! id hidetxt >/dev/null 2>&1 || userdel hidetxt || say "could not remove the hidetxt user"
  say "removed the hidetxt service, its settings and its user"
}

# Puts the previous binary, service settings and env file back and restarts it, then fails with the reason.
rollback() {
  if [ ! -f "$BIN.old" ]; then
    # a first install that never started leaves nothing behind that would run or be taken for an install
    systemctl disable --now -q hidetxt 2>/dev/null || true
    rm -f "$UNIT" "$BIN"
    [ -f "$tmp/env.old" ] || rm -f "$ENV_FILE"
    systemctl daemon-reload || true
    fail "$1; the service and the binary were removed again"
  fi
  mv -f "$BIN.old" "$BIN"
  # the old binary goes back under its old service settings, which may be what the new ones broke
  [ ! -f "$UNIT.old" ] || mv -f "$UNIT.old" "$UNIT"
  [ ! -f "$tmp/env.old" ] || cp -p "$tmp/env.old" "$ENV_FILE"
  systemctl daemon-reload || true
  # the failed version used up systemd's restart budget
  systemctl reset-failed hidetxt 2>/dev/null || true
  systemctl restart hidetxt || true
  l=$(setting LISTEN)
  wait_ready "$(setting DOMAIN)" "${l:-127.0.0.1:8080}" || fail "$1, and the previous version did not come back either"
  fail "$1; the previous version is back"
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
  cat >"$UNIT" <<EOF || return 1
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
# a crash loop backs off to 5 minutes instead of filling the journal (older systemd ignores these two)
RestartSteps=10
RestartMaxDelaySec=300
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
ProtectKernelLogs=yes
ProtectClock=yes
ProtectHostname=yes
ProtectProc=invisible
ProcSubset=pid
RestrictRealtime=yes
RestrictSUIDSGID=yes
RemoveIPC=yes
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources
SystemCallErrorNumber=EPERM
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
