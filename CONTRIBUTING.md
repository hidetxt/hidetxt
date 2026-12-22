# Contributing

Bug reports, questions and small fixes are welcome.

## Report a problem

- **A bug or an idea:** open an [issue](https://github.com/hidetxt/hidetxt/issues/new/choose).
- **A security problem:** don't open an issue, report it privately as described in [SECURITY.md](SECURITY.md).

Never paste a real note link, a passphrase or a status link into an issue. The link is the key to the note.

## Send a change

Open an issue first for anything bigger than a small fix, so we can agree on it before you spend time.

This repository is updated once per release, as one commit. We don't merge pull requests with the button: an accepted change goes into the next release, the release note names you, and the pull request is closed with a link to it.

A change is easier to accept when it:

- does one thing and says why;
- comes with a test, if it changes behavior;
- adds no dependency, no outside request and no tracking;
- keeps the encryption in [`crypto.mjs`](internal/web/ui/assets/crypto.mjs) readable: it is served as it is, without a build step.

## Run it locally

Go 1.27, no C compiler needed:

```sh
go run ./cmd/hidetxt --data ./data
```

Open `http://127.0.0.1:8080`. Browsers allow the encryption API on localhost without HTTPS.

Before you send a change:

```sh
gofmt -l .
go vet ./...
go test -race ./...
```

## License

By sending a change you agree that it is released under the [AGPL-3.0](LICENSE), like the rest of HideTXT.
