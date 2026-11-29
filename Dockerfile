FROM oven/bun:1.4.4@sha256:1d22548f177f4ff38e0c15baa3c2c46c6c2060ba2d1bc573bb4720b407548f1d AS builder

WORKDIR /build/web
ARG PUBLIC_CDN_URL=""
ENV PUBLIC_CDN_URL=${PUBLIC_CDN_URL}
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY ./web ./
COPY ./VERSION /build/VERSION
RUN VITE_REACT_APP_VERSION=$(cat /build/VERSION) bun run build

FROM oven/bun:1.4.4@sha256:1d22548f177f4ff38e0c15baa3c2c46c6c2060ba2d1bc573bb4720b407548f1d AS docs-builder

WORKDIR /build/docs-site
COPY docs-site/package.json docs-site/bun.lock ./
RUN bun install --frozen-lockfile
COPY ./docs-site ./
RUN VITEPRESS_BASE=/docs/ VITEPRESS_OUT=../dist bun run build

FROM golang:1.26.11-alpine@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb AS builder2
ENV GO111MODULE=on CGO_ENABLED=0 GOWORK=off

ARG TARGETOS
ARG TARGETARCH
ENV GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64}
ENV GOEXPERIMENT=greenteagc

WORKDIR /build

COPY go.mod go.sum ./
# relaykit is a local submodule referenced via replace; its go.mod must be
# present for go mod download to resolve the main module graph.
COPY relaykit/go.mod ./relaykit/go.mod
RUN go mod download

# Copy only Go source packages (and their //go:embed assets) so edits to docs-site/
# or non-embedded web/ source files do not invalidate the Go build layers.
COPY main.go ./
COPY common ./common
COPY constant ./constant
COPY controller ./controller
COPY dto ./dto
COPY i18n ./i18n
COPY logger ./logger
COPY middleware ./middleware
COPY model ./model
COPY pkg ./pkg
COPY plugins ./plugins
COPY relay ./relay
COPY relaykit ./relaykit
COPY router ./router
COPY service ./service
COPY setting ./setting
COPY types ./types
COPY VERSION ./VERSION
COPY --from=builder /build/web/dist ./web/dist
RUN go build -tags=nomsgpack -pgo="$(go list -m -f '{{.Dir}}' github.com/Calcium-Ion/moejs)/default.pgo" -ldflags "-s -w -X 'github.com/QuantumNous/new-api/common.Version=$(cat VERSION)'" -o new-api

FROM debian:bookworm-slim@sha256:f06537653ac770703bc45b4b113475bd402f451e85223f0f2837acbf89ab020a

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates \
    && groupadd -g 10001 adtyai \
    && useradd -u 10001 -g 10001 -m -d /home/adtyai -s /usr/sbin/nologin adtyai \
    && mkdir -p /data /app/logs \
    && chown -R 10001:10001 /data /app/logs

COPY --from=builder2 /build/new-api /
# Keep /app/docs owned by root:root as read-only static assets for the non-root runtime user.
COPY --from=docs-builder /build/docs-site/dist /app/docs
COPY LICENSE NOTICE THIRD-PARTY-LICENSES.md /licenses/
EXPOSE 3000
WORKDIR /data
USER 10001:10001
ENTRYPOINT ["/new-api"]
