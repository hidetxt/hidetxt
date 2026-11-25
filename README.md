# HideTXT

One-time secret notes with zero-knowledge encryption. The browser encrypts the note with AES-256-GCM under a key that lives only in the link's `#fragment`, so the server stores ciphertext it cannot read and deletes it after the last allowed view or at expiry. One Go binary with an embedded SQLite database, no other services.

This is the app that runs [hidetxt.com](https://hidetxt.com). The encryption code is [`internal/web/ui/assets/crypto.mjs`](internal/web/ui/assets/crypto.mjs), served unminified at `/assets/crypto.mjs`.

## Install

On a Linux server with systemd (amd64 or arm64), with DNS for your domain pointing at it and ports 80 and 443 open:

```sh
curl -fsSL https://github.com/hidetxt/hidetxt/releases/latest/download/install.sh | sudo sh -s -- --domain notes.example.com
```

The installer downloads the release binary, checks it against the release checksums, creates the `hidetxt` user and `/var/lib/hidetxt`, and starts the `hidetxt` systemd service. HideTXT then requests a Let's Encrypt certificate right away and serves `https://notes.example.com` once it is issued. Certificate errors show up in `journalctl -u hidetxt`. It sends HSTS for that name only, not for its subdomains.

Without `--domain` it listens on `127.0.0.1:8080` for a TLS proxy of your own (see [Behind a proxy](#behind-a-proxy)). Plain HTTP does not work outside localhost: browsers only allow the encryption API on HTTPS pages.

To update, run the same command again; `--version v0.4.0` installs a given release. Settings and notes are kept.

## Settings

Every flag can also be set as an environment variable `HIDETXT_<NAME>` in `/etc/hidetxt/hidetxt.env`, followed by `systemctl restart hidetxt`.

| Flag | Default | What it does |
| --- | --- | --- |
| `--domain` | | serve HTTPS for this name on ports 443 and 80 with a Let's Encrypt certificate |
| `--listen` | `127.0.0.1:8080` | address to listen on without `--domain` |
| `--data` | `/var/lib/hidetxt` | database and certificates; the installer lets the service write only here, so after changing it run the installer again |
| `--storage-cap-mb` | `2048` | total size of stored notes; new notes are refused above it |
| `--trusted-proxies` | | CIDRs of proxies whose client-address header is believed |
| `--client-ip-header` | `X-Real-IP` | that header |
| `--frame-ancestors` | | an origin allowed to embed the note form, e.g. `https://example.com` |
| `--home` | `/` | where the logo links to |
| `--header-links`, `--footer-links` | footer: the source code | `Label=URL;Label=URL` |

## Behind a proxy

Rate limits count requests per client address. Behind a reverse proxy every request comes from the proxy, so tell HideTXT to read the client address from a header, and make the proxy overwrite that header (not append to it):

```sh
HIDETXT_TRUSTED_PROXIES=127.0.0.1/32
```

Caddy: `reverse_proxy 127.0.0.1:8080 { header_up X-Real-IP {remote_host} }`. nginx: `proxy_set_header X-Real-IP $remote_addr;`. If a client can reach HideTXT without the proxy, or the proxy passes the client's own `X-Real-IP` through, the limits can be dodged.

## Docker

The image holds the binary and CA certificates only. It listens on 8080 inside the container and keeps its data in `/data`:

```sh
docker build -t hidetxt .
docker run -d --name hidetxt -p 127.0.0.1:8080:8080 -v hidetxt:/data hidetxt
```

Put a TLS proxy in front as above, with `-e HIDETXT_TRUSTED_PROXIES=<the proxy's address as the container sees it>`.

## What is stored

- Per note: the ciphertext, its IV, a SHA-256 hash of the read token from the link, a hash of the status-link token, view counts, creation and expiry time, and, if a passphrase was set, its salt and a hash of the derived check value. The key and the text never reach the server.
- After the last view, a destroy from the status link, or five wrong passphrases, the ciphertext is deleted at once. The rest of the row stays until the note's original expiry (at most 30 days), so the status link can say what happened; then it is deleted too. Read times are kept only if the sender asked for read receipts.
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
