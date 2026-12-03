FROM --platform=$BUILDPLATFORM oven/bun:1.4.5-alpine@sha256:da816670775f4c2b4e990b6b1847cf5540dcdc721a42033dd331ce7a88ba6a3b AS bun

FROM --platform=$BUILDPLATFORM node:26.13.1-alpine@sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5 AS frontend
WORKDIR /src/app
COPY --from=bun /usr/local/bin/bun /usr/local/bin/bun
COPY app/package.json app/bun.lock ./
RUN bun install --frozen-lockfile
COPY app/ ./

FROM frontend AS frontend-test
RUN bun run lint && bun run test

FROM frontend AS frontend-build
ARG SHIORI_BUILD
ENV SHIORI_BUILD=$SHIORI_BUILD
RUN bun run build

FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS backend
ENV GOTOOLCHAIN=local
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=frontend-build /src/app/dist/ ./static/

FROM backend AS backend-test
RUN CGO_ENABLED=0 go vet -mod=readonly ./... && CGO_ENABLED=0 go test -mod=readonly ./...

FROM backend AS backend-build
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
    -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /shiori-server .

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
WORKDIR /app
# pg_dump and pg_restore for built-in backups; keep the major in step with the Compose PostgreSQL.
RUN apk add --no-cache font-noto-cjk=0_git20220127-r1 postgresql16-client~16
COPY --from=backend /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=backend-build /shiori-server /usr/local/bin/shiori
RUN ln -s /usr/local/bin/shiori /usr/local/bin/openjam \
    && mkdir -p /data && chown 10001:10001 /data
USER 10001:10001
EXPOSE 8080

HEALTHCHECK --interval=10s --timeout=5s --start-period=15s --retries=5 \
    CMD wget -qO /dev/null "http://127.0.0.1:${PORT:-8080}/readyz" || exit 1

ENTRYPOINT ["/usr/local/bin/shiori"]
CMD ["api"]
