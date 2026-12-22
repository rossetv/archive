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

## Standards

Follow the conventions of the file you are editing. Comment only a why the code cannot show. New behaviour needs tests, and a bug fix a regression test. One logical change per commit and per pull request.

- Commits are signed; unsigned commits are not accepted.
- Use [Conventional Commits](https://www.conventionalcommits.org/): imperative, lowercase, no trailing period.
- Branch from `main` (`fix/…`, `feat/…`, `ci/…`), open the pull request against `main`, run `make check`, and keep the description to what changed and why.
