# The build runs on the builder's platform and cross-compiles for the target platform, so that
# arm64 images are produced without emulating the Go compiler (docker buildx --platform ...).
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
ARG TARGETOS TARGETARCH
# Release version for server_info; without a value the binary reports "dev".
ARG VERSION=dev
# Commit date (YYYY-MM-DD) for support and diagnosis.
ARG BUILD_DATE=
# Optional Go build tags; empty for the Community edition.
ARG GO_TAGS=
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Migrations are in the binary via go:embed, the image needs no further files.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -tags "${GO_TAGS}" -ldflags="-s -w -X github.com/behringer24/atrium-tablinum/internal/product.Version=${VERSION} -X github.com/behringer24/atrium-tablinum/internal/product.BuildDate=${BUILD_DATE}" -o /out/atrium-tablinum ./cmd/server
# The licences of what the binary contains, for /licenses of the image: the licence and notice files of the Go
# standard library and of every module (modules/<path>), and the modules with their versions (modules.txt). A module
# without a licence file stops the build.
RUN set -e; out=/out/licenses; mkdir -p "$out/modules/std"; \
    cp "$(go env GOROOT)/LICENSE" "$out/modules/std/"; echo "std $(go env GOVERSION)" > "$out/modules.txt"; \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go list -tags "${GO_TAGS}" -deps \
      -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/server | sort -u > /tmp/modules; \
    while read -r path version dir; do \
      found=; \
      for f in "$dir"/*; do \
        [ -f "$f" ] || continue; \
        case "$(basename "$f" | tr 'A-Z' 'a-z')" in \
          licen[cs]e*|copying*|notice*|patents*) mkdir -p "$out/modules/$path"; cp "$f" "$out/modules/$path/"; found=1 ;; \
        esac; \
      done; \
      [ -n "$found" ] || { echo "no licence file in $path $version" >&2; exit 1; }; \
      echo "$path $version" >> "$out/modules.txt"; \
    done < /tmp/modules

FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
# Security updates that the pinned base image does not have yet. The build passes the day (PACKAGES_DATE), so that a
# layer cache does not keep the packages of an earlier day.
ARG PACKAGES_DATE=
RUN echo "Alpine packages of ${PACKAGES_DATE:-today}" && apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 atrium
USER atrium
COPY --from=build /out/atrium-tablinum /usr/local/bin/atrium-tablinum
COPY LICENSE NOTICE /licenses/
COPY --from=build /out/licenses/ /licenses/
LABEL org.opencontainers.image.title="Atrium Tablinum" \
      org.opencontainers.image.description="Shared knowledge store for AI assistants (MCP)" \
      org.opencontainers.image.licenses="Elastic-2.0" \
      org.opencontainers.image.source="https://github.com/behringer24/atrium-tablinum" \
      org.opencontainers.image.vendor="behringer24"
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=3s --start-period=20s --retries=5 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["atrium-tablinum"]
CMD ["-config", "/etc/atrium-tablinum/config.yaml"]
