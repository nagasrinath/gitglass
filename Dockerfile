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

FROM alpine:3.24
# git-daemon carries git's HTTP backend, which serves clones. Mounted
# repositories usually belong to another user id than the one below, and git
# refuses to serve those unless told the directory is safe; the container
# only ever sees what was mounted into it, read-only.
RUN apk add --no-cache git git-daemon \
 && adduser -D -H -u 10001 gitglass \
 && git config --system safe.directory '*'
COPY --from=build /out/gitglass /usr/local/bin/gitglass
COPY LICENSE THIRD_PARTY_LICENSES.md /usr/share/licenses/gitglass/
USER gitglass
EXPOSE 8080
VOLUME /srv/git
ENTRYPOINT ["gitglass", "-addr", ":8080"]
CMD ["/srv/git"]
