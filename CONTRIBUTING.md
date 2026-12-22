# Contributing to Archive

Pull requests are welcome. For a non-trivial change, open a draft pull request that describes the approach first, so we can agree on it before you code.

- Bugs: send a pull request with a fix or a failing test, and say which image (`sha-<commit>`) you ran, with logs minus secrets.
- Security: report privately as [SECURITY.md](SECURITY.md) says, never in a public pull request.

## Setup

```bash
git clone https://github.com/rossetv/archive.git
cd archive
make build
```

Archive needs the Go version in `go.mod`.

## Checks

CI requires every check below; `make check` runs them all. `gitleaks`, `golangci-lint` and `govulncheck` need to be on `PATH`.

```bash
make check      # gofmt, go vet, golangci-lint, tests and (if gitleaks is installed) the secret scan
make hooks      # install a pre-push hook that runs make check and the secret scan
```

Changing a dependency needs `go mod tidy`, with `go.mod` and `go.sum` committed.

## Browser tests

`test/browser` drives the pages in Chromium and WebKit, at laptop and phone size, against a stand-in Archive: made-up documents and people, with fake AI, mail and Access, and nothing leaving the machine. It needs Node, and CI runs it on every pull request, inside Playwright's container image. A change of the `@playwright/test` version needs the image's tag and digest in `.github/workflows/ci.yml` changed with it.

```bash
make browser                                   # the stand-in's own tests, then every browser test
cd test/browser && npx playwright test library # one area, once installed
```

`make check` does not run the stand-in's own tests; `make browser` does. On Linux, Playwright also needs its system libraries, once: `cd test/browser && npx playwright install-deps chromium webkit` (after `npm ci`).

To use the stand-in by hand:

```bash
go build -tags dev,nodynamic,wasm2go -o bin/standin ./internal/devtools/standin
bin/standin -data "$PWD/data/standin" -port 8181 -tls
```

`-tls` is needed because WebKit drops the session cookie over plain http. When it prints `ready`, open `https://localhost:8182` and accept the self-signed certificate. `data/standin/standin.json` holds the password, the people with their `totp_secret` and a signed-in session each, and the `control` address. `bin/standin -h` lists the flags. It accepts only a mail server on this machine (127.0.0.1, ::1 or localhost): saving, testing or checking any other is refused.

The control address takes `POST` requests with a JSON body:

```bash
curl -d '{"user":"alex"}' "$CONTROL/totp"      # the 6-digit code; also lets that person sign in again at once
curl -d '{"kind":"invite"}' "$CONTROL/link"    # or recovery, passkey, setup; "state": "spent" or "expired"
curl -d '{}' "$CONTROL/mail"                   # a mail with a document arrives
curl -d '{"mode":"down"}' "$CONTROL/mailserver" # or ok, badpassword
curl -d '{"mode":"error500"}' "$CONTROL/ai"    # or ok, slow, error400, badkey, hang
curl -d '{}' "$CONTROL/retry"                  # run queued retries now
```

With `-mode access` there is no sign-in page: every request needs the header `Cf-Access-Jwt-Assertion` set to that person's `access_jwt` from `standin.json`, so a browser needs an extension that adds it.

One spec file per area. A test changes only documents it added itself (`addDocument` in `support/documents.js`), or puts back what it changed; one that changes shared settings asks for its own stand-in (see `support/fixtures.js`). Never sign out a seeded session: later tests use it.

## Standards

Follow the conventions of the file you are editing. Comment only a why the code cannot show. New behaviour needs tests, and a bug fix a regression test. One logical change per commit and per pull request.

- Commits are signed; unsigned commits are not accepted.
- Use [Conventional Commits](https://www.conventionalcommits.org/): imperative, lowercase, no trailing period.
- Branch from `main` (`fix/…`, `feat/…`, `ci/…`), open the pull request against `main`, run `make check`, and keep the description to what changed and why.
