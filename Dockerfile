# Base images are pinned by digest. The weekly scheduled build sets
# BASE_PIN=latest to resolve the plain tags instead and pick up base-image fixes.
ARG BASE_PIN=pinned
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS go-pinned
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS go-latest
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS runtime-pinned
FROM gcr.io/distroless/static-debian12:nonroot AS runtime-latest

FROM go-${BASE_PIN} AS build
ARG TARGETOS
ARG TARGETARCH
ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
# wasm2go: the HEIC decoder as plain Go, whose memory the GC can take back
# whole, instead of a second WebAssembly runtime.
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -buildvcs=false -tags nodynamic,wasm2go -ldflags="-s -w" -o /out/archive ./cmd/archive
RUN mkdir /data

FROM runtime-${BASE_PIN}
# Links the package to the repository, so the retention job's token can manage it.
LABEL org.opencontainers.image.source=https://github.com/rossetv/archive
COPY --from=build /out/archive /archive
# A fresh named volume copies this folder's owner; a bind mount must be owned by 65532.
COPY --from=build --chown=65532:65532 /data /data
VOLUME /data
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s --start-period=20s --retries=3 CMD ["/archive", "healthcheck"]
ENTRYPOINT ["/archive"]
CMD ["serve"]
