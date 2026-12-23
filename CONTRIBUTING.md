# Contributing

![Your branch, then a pull request against main, then CI, then a signed image.](docs/images/contributing.svg)

```bash
git clone https://github.com/rossetv/archive.git
cd archive
make build      # needs the Go version in go.mod
make check      # gofmt, vet, golangci-lint, tests, secret scan
make hooks      # runs make check before each push
```

`make check` needs `golangci-lint` on your `PATH`, and scans for secrets if `gitleaks` is there too. The browser tests run apart: see [Testing](docs/testing.md).

- **Big change?** Open a draft pull request with the approach first.
- **Bug?** Send a fix or a failing test, with the image you ran (`sha-<commit>`) and logs without secrets.
- **Vulnerability?** Report it [privately](SECURITY.md), never in a pull request.

One logical change per pull request. New behaviour needs a test, a bug fix a regression test. Follow the file you are in, and comment only a why the code cannot show. Commits are signed and use [Conventional Commits](https://www.conventionalcommits.org/). After changing a dependency, run `go mod tidy`.
