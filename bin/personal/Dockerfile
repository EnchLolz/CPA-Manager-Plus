# The manager alone, connected to the CLIProxyAPI that already runs on the host.
# Upstream's image adds a launcher, a runtime supervisor and an ingress, which only
# its hosted Full Web mode uses.
FROM --platform=$BUILDPLATFORM node:22.23.4-alpine AS web-build
ARG VERSION=dev
# The panel embeds the license notices of everything it bundles.
RUN apk add --no-cache python3
WORKDIR /app
COPY package*.json ./
COPY apps/web/package.json ./apps/web/package.json
RUN npm ci
COPY LICENSE ./LICENSE
COPY apps/web ./apps/web
COPY bin/build ./bin/build
COPY bin/release ./bin/release
COPY apps/manager-server/internal/httpapi/web ./apps/manager-server/internal/httpapi/web
WORKDIR /app/apps/web
# The panel only recognises upstream's release tags in its footer.
RUN VERSION=${VERSION#ench-} npx vite build --config vite.manager.config.ts

FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS service-build
ARG VERSION=dev
ARG SOURCE_COMMIT=unknown
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src/apps/manager-server
COPY apps/manager-server/go.mod apps/manager-server/go.sum ./
RUN go mod download
COPY apps/manager-server ./
COPY --from=web-build /app/apps/web/dist/manager/index.html ./internal/httpapi/web/management.html
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags "-s -w -X github.com/seakee/cpa-manager-plus/apps/manager-server/internal/buildinfo.Version=$VERSION -X github.com/seakee/cpa-manager-plus/apps/manager-server/internal/buildinfo.SourceCommit=$SOURCE_COMMIT" -o /out/cpa-manager-plus ./cmd/cpa-manager-plus

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget tzdata
WORKDIR /app
COPY --from=service-build /out/cpa-manager-plus /usr/local/bin/cpa-manager-plus
ENV HTTP_ADDR=0.0.0.0:18317
ENV USAGE_DATA_DIR=/data
ENV USAGE_DB_PATH=/data/usage.sqlite
EXPOSE 18317
ENTRYPOINT ["cpa-manager-plus"]
