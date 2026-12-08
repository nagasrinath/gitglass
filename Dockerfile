# syntax=docker/dockerfile:1

# The build stage runs on the builder's own architecture and cross-compiles,
# so a multi-platform build does not compile Go under emulation.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.buildVersion=$VERSION" -o /out/gitglass .

FROM alpine:3.25
# Mounted repositories usually belong to another user id than the one below.
# That needs no safe.directory exception: gitglass names every repository
# with --git-dir, and git upload-pack is built to serve untrusted ones.
RUN apk add --no-cache git \
 && adduser -D -H -u 10001 gitglass
COPY --from=build /out/gitglass /usr/local/bin/gitglass
COPY LICENSE THIRD_PARTY_LICENSES.md /usr/share/licenses/gitglass/
USER gitglass
EXPOSE 8080
VOLUME /srv/git
ENTRYPOINT ["gitglass", "-addr", ":8080"]
CMD ["/srv/git"]
