<a href="https://hidetxt.com"><img src="docs/hero.png" alt="HideTXT: one-time secrets the server can't read. Encrypted in the browser, one Go binary, AGPL-3.0." width="100%"></a>

# HideTXT

[![Try it](https://img.shields.io/badge/Try_it-hidetxt.com-d91f35?style=flat-square)](https://hidetxt.com)
[![Release](https://img.shields.io/github/v/release/hidetxt/hidetxt?style=flat-square&color=161618)](https://github.com/hidetxt/hidetxt/releases/latest)
[![License](https://img.shields.io/badge/license-AGPL--3.0-2563eb?style=flat-square)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/Linux-amd64_%7C_arm64-6b7280?style=flat-square&logo=linux&logoColor=white)](https://github.com/hidetxt/hidetxt/releases/latest)
[![Security model](https://img.shields.io/badge/Security_model-documented-22c55e?style=flat-square)](https://hidetxt.com/docs/security-model/)

**Send a password, an API key or any text as a link that works once.** The browser encrypts the note with AES-256-GCM under a key that lives only in the link's `#fragment`, so the server stores ciphertext it cannot read and deletes it after the last allowed view or at expiry.

Use it at [hidetxt.com](https://hidetxt.com), or run your own in one command. This repository is exactly the app that runs hidetxt.com; the encryption code is [`crypto.mjs`](internal/web/ui/assets/crypto.mjs), served unminified at `/assets/crypto.mjs`, so anyone can compare what their browser runs with this file.

## Quick start

On a Linux server with systemd, as root:

```sh
curl -fsSL https://hidetxt.com/install.sh | sudo sh
```

With your own domain, put it after `--domain`:

```sh
curl -fsSL https://hidetxt.com/install.sh | sudo sh -s -- --domain notes.example.com
```

The installer ends with the address to open, or with what went wrong and how to fix it. Details, updates and running behind your own proxy: [Install](#install). Prefer to look before you run it? [Download, check, then run](#check-a-release-yourself).

## Why HideTXT

- **The server can't read your notes.** The key is created in the browser and travels only in the link's `#fragment`, which browsers never send to a server.
- **Read once, then gone.** The ciphertext is deleted after the last allowed view, at expiry, or when you destroy it from the private status link.
- **Nothing to run beside it.** One binary with SQLite inside, no database server, no Redis, no accounts, no analytics.

## At a glance

| | |
|---|---|
| Encryption | AES-256-GCM in the browser; the key exists only in the link's `#fragment`, which browsers never send |
| Passphrase | optional, PBKDF2-SHA256 with 600,000 iterations; five wrong tries destroy the note |
| Server | one Go binary of about 14 MB with SQLite inside; two direct dependencies |
| HTTPS | Let's Encrypt built in with `--domain`, or any reverse proxy |
| Memory | about 12 MB idle, under 30 MB at 250 notes per second on a 1 vCPU VPS |
| Front end | plain HTML and JavaScript: no framework, no tracking, no third-party scripts |
| Install | one command on Linux with systemd, amd64 or arm64; Docker image optional |
| License | AGPL-3.0 |

## Features

- **Burn after reading.** Expiry from 5 minutes to 30 days, 1 to 100 views; the ciphertext is deleted at the last one.
- **Private status link.** See whether the note was opened, optionally when, and destroy it before anyone reads it.
- **Safe from link previews.** Reading takes a click on “Read and destroy note”, so chat apps that fetch links for a preview never burn a note.
- **Passphrase and QR code.** Send the passphrase over another channel, or hand the link over as a QR code drawn in the page.
- **`.txt` files.** Load a text file and the recipient downloads it with its name.
- **Counts without tracking.** Daily totals of notes created and how they ended, with no note ids; `hidetxt stats` prints them.

## How it works

```mermaid
sequenceDiagram
    participant S as Sender's browser
    participant H as HideTXT server
    participant R as Recipient's browser
    S->>S: random key, AES-256-GCM
    S->>H: ciphertext only
    H-->>S: note id and a private status link
    S-)R: link your.domain/n/ID#35;KEY, over any channel
    R->>H: ID and a read token, after a click on “Read and destroy note”
    H-->>R: ciphertext, then deletes it
    R->>R: decrypt with KEY from the fragment
```

A passphrase, if the sender sets one, is mixed into the key with PBKDF2 (600,000 rounds), and the server allows five wrong tries before it destroys the note. The full model is on [hidetxt.com/docs/security-model](https://hidetxt.com/docs/security-model/).

## How it compares

| | Encryption | What you run |
|---|---|---|
| **HideTXT** | in the browser (AES-256-GCM), key in the URL fragment | one Go binary with SQLite |
| PrivateBin | in the browser (AES-256-GCM), key in the URL fragment | PHP with nginx and PHP-FPM |
| Yopass | in the browser (OpenPGP), key in the URL fragment | a Rust server plus Memcached or Redis |
| OneTimeSecret | on the server, with a server-side key | Ruby and Redis |

Longer comparisons, with sources: [hidetxt.com/self-hosted](https://hidetxt.com/self-hosted/).

## Install

On a Linux server with systemd (amd64 or arm64) and ports 80 and 443 open:

```sh
curl -fsSL https://hidetxt.com/install.sh | sudo sh -s -- --domain notes.example.com
```

The installer downloads the release binary, checks it against the release checksums and their signature by the HideTXT release key built into the installer, creates the `hidetxt` user and `/var/lib/hidetxt`, and starts the `hidetxt` systemd service. HideTXT gets a Let's Encrypt certificate on its own, and the installer waits for it, then prints the address to open. If something stops it, the installer says what and how to fix it: a port taken by another web server, a domain with no DNS record or pointing elsewhere, a closed firewall. These checks run for a new or changed domain only; `--skip-checks` installs anyway. HideTXT sends HSTS for that name only, not for its subdomains.

Without `--domain`, a first install serves the server's public IP, `https://203.0.113.9`, with a six-day Let's Encrypt certificate it renews on its own. A server behind a router or cloud NAT has no public IP of its own: give `--domain` the domain or the public IP instead. `--local` listens on `127.0.0.1:8080` for a TLS proxy of your own (see [Behind a proxy](#behind-a-proxy)). Plain HTTP does not work outside localhost: browsers only allow the encryption API on HTTPS pages.

To update, run the same command again; `--version v0.15.6` installs a given release. Settings and notes are kept.

To remove HideTXT, run it with `--uninstall`: the service and binary go, the notes and settings stay. Add `--purge` to delete the notes, the settings and the `hidetxt` user as well.

### Check a release yourself

The one-line install checks the binary for you. To check the installer too, download it, check it, then run it:

```sh
curl -fsSL --remote-name-all https://github.com/hidetxt/hidetxt/releases/latest/download/{install.sh,RELEASE,RELEASE.sig}
echo 'hidetxt-release ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINYFkk8tO2wGBJau8NBXj/GOKFn5XMgjv6ThR9b6E7QQ' > signers
ssh-keygen -Y verify -f signers -I hidetxt-release -n hidetxt-release -s RELEASE.sig < RELEASE
grep install.sh RELEASE | sha256sum -c -
```

The third command must print `Good "hidetxt-release" signature` with this key fingerprint, the last one `install.sh: OK`:

```
SHA256:3YDo4xc14/gDrB2ydxK5n1tqd1I1th1oUYClyglfxKA
```

The same fingerprint is on [hidetxt.com](https://hidetxt.com/self-hosted/hide-txt-docker/#verify). If a check fails or the two fingerprints differ, don't install. If everything matches, read the script and run it:

```sh
less install.sh
sudo sh install.sh --domain notes.example.com
```

## Settings

Every flag can also be set as an environment variable `HIDETXT_<NAME>` in `/etc/hidetxt/hidetxt.env`, followed by `systemctl restart hidetxt`.

| Flag | Default | What it does |
| --- | --- | --- |
| `--domain` | | serve HTTPS for this name, or for this public IP address, on ports 443 and 80 with a Let's Encrypt certificate (the installer takes IPv4 only) |
| `--acme-directory` | Let's Encrypt | the ACME directory that issues the certificate |
| `--listen` | `127.0.0.1:8080` | address to listen on without `--domain` |
| `--data` | `/var/lib/hidetxt` | database and certificates; the installer lets the service write only here, so after changing it run the installer again |
| `--storage-cap-mb` | `2048` | total size of stored notes; new notes are refused above it |
| `--trusted-proxies` | | CIDRs of proxies whose client-address header is believed |
| `--client-ip-header` | `X-Real-IP` | that header |
| `--frame-ancestors` | | an origin allowed to embed the note form, e.g. `https://example.com`, or `self` when a site on the same host embeds it from `/new` |
| `--home` | `/` | where the logo links to |
| `--header-links`, `--footer-links` | footer: the source code | `Label=URL;Label=URL` |
| `--site-chrome` | off | the hidetxt.com header, menu and footer instead of the short ones; for the hosted service, its links point at hidetxt.com pages |

## Behind a proxy

Rate limits count requests per client address. Behind a reverse proxy every request comes from the proxy, so tell HideTXT to read the client address from a header, and make the proxy overwrite that header (not append to it):

```sh
HIDETXT_TRUSTED_PROXIES=127.0.0.1/32
```

Caddy: `reverse_proxy 127.0.0.1:8080 { header_up X-Real-IP {remote_host} }`. nginx: `proxy_set_header X-Real-IP $remote_addr;`. If a client can reach HideTXT without the proxy, or the proxy passes the client's own `X-Real-IP` through, the limits can be dodged.

## Docker

We don't publish a ready-made image: you build it yourself from the `Dockerfile` in this repository. The image holds the binary and CA certificates only. It listens on 8080 inside the container and keeps its data in `/data`:

```sh
docker build -t hidetxt .
docker run -d --name hidetxt -p 127.0.0.1:8080:8080 -v hidetxt:/data hidetxt
```

Put a TLS proxy in front as above, with `-e HIDETXT_TRUSTED_PROXIES=<the proxy's address as the container sees it>`.

## What is stored

- Per note: the ciphertext, its IV, a SHA-256 hash of the read token from the link, a hash of the status-link token, view counts, creation and expiry time, and, if a passphrase was set, its salt and a hash of the derived check value. The key and the text never reach the server.
- After the last view, a destroy from the status link, or five wrong passphrases, the ciphertext is deleted at once. The rest of the row stays until the note's original expiry (at most 30 days), so the status link can say what happened; then it is deleted too. Read times are kept only if the sender asked for read receipts.
- Daily totals with no note id: notes created, counted on the day of creation, and how notes ended (read, destroyed, locked by wrong passphrases, expired with views left) plus views taken, counted on the day the expired record is deleted, never at the time of reading. Totals are kept for 400 days. `sudo -u hidetxt hidetxt stats` prints the last 30 days (`--days N` for more, `--data DIR` if you changed `HIDETXT_DATA`); in Docker, `docker exec <container> /hidetxt stats`.
- No request logs. The app logs its start and errors that carry no request data: certificate, database and internal errors.
- SQLite runs with `secure_delete`, so freed pages in the database file are overwritten, and the write-ahead log is truncated after each deletion; truncating frees its blocks without overwriting them. Copies outside the database file are out of its reach: filesystem snapshots, backups, and copy-on-write filesystems (btrfs, ZFS) can keep old blocks. Leave `/var/lib/hidetxt` out of backups and snapshots.

## Resources

Measured on a 1 vCPU, 2 GB VPS: about 12 MB of memory idle and under 30 MB while creating and opening 250 notes per second, with most of the time spent waiting on the disk (every write is synced). The database file grows with the notes it holds; space freed by deleted notes is reused for new ones.

## Build

Go 1.27, no C compiler needed:

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=dev" -o hidetxt ./cmd/hidetxt
go test -race ./...
```

## License

[GNU Affero General Public License v3.0](LICENSE). If you run a modified HideTXT as a service for others, you have to offer them the source of your version.
