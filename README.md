# gitglass

[![CI](https://github.com/nagasrinath/gitglass/actions/workflows/ci.yml/badge.svg)](https://github.com/nagasrinath/gitglass/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

A small, read-only web frontend for git repositories, in the spirit of cgit.
One binary, no JavaScript, no database, no configuration file.

![The history of a repository in gitglass](docs/log.png)

## Install

| Method | How |
|---|---|
| Homebrew | `brew install nagasrinath/tap/gitglass` (builds from source) |
| Docker | `docker run --rm -p 8080:8080 -v /srv/git:/srv/git:ro ghcr.io/nagasrinath/gitglass` |
| Nix | `nix run github:nagasrinath/gitglass -- /srv/git` |
| Go | `go install github.com/nagasrinath/gitglass@latest` |
| Binaries | [Releases](https://github.com/nagasrinath/gitglass/releases) for Linux and macOS, amd64 and arm64 |

Or build from source:

```sh
git clone https://github.com/nagasrinath/gitglass
cd gitglass
go build
```

gitglass runs on Linux and macOS. It needs git 2.30 or newer on `PATH`; the
Docker image and the Nix package bring their own. Building takes Go 1.25 or
newer.

## Usage

```sh
gitglass /srv/git              # serve every repository under /srv/git
gitglass .                     # serve just the repository you are in
gitglass -addr :8080 -title "my code" /srv/git
```

| Flag | Default | |
|---|---|---|
| `-addr` | `127.0.0.1:8080` | address to listen on |
| `-title` | `gitglass` | site title |
| `-depth` | `3` | how many directory levels to search for repositories |
| `-max-git` | 4 per CPU | requests that may run git at once; downloads and clones get half; `0` for no limit |
| `-version` | | print the version and exit |

Repositories are found by scanning the directory (bare or not, so
`group/project.git` works). The list refreshes on its own. A repository's
`description` file is shown next to its name.

## What it serves

| URL | |
|---|---|
| `/` | repository list |
| `/repo` | summary: clone URL, recent commits, README |
| `/repo/tree/<ref>/<path>` | directories and files, with syntax highlighting; Markdown is rendered, `?plain=1` shows its source |
| `/repo/raw/<ref>/<path>` | raw file |
| `/repo/blame/<ref>/<path>` | who last changed each line |
| `/repo/log/<ref>/<path>` | history of a branch, directory or file; `?q=` searches commit messages |
| `/repo/commit/<rev>` | commit with diff |
| `/repo/commit/<rev>.patch` | the same commit as a patch for `git am` |
| `/repo/atom` | Atom feed of recent commits |
| `/repo/refs` | branches and tags |
| `/repo/archive/<ref>.tar.gz` | snapshot (`.zip` also works) |
| `/robots.txt` | asks crawlers to stay out of blame, raw files, archives, patches and searches |

`git clone http://host/repo` works over git's smart HTTP protocol, which
gitglass serves itself with `git upload-pack`. Pushing is refused, and so is
the older "dumb" protocol, which only git releases before 1.6.6 need.

| | |
|---|---|
| ![A file with syntax highlighting](docs/file.png) | ![The files a commit changed, and its diff](docs/commit.png) |

## Deploying

gitglass has no authentication and no TLS: every repository under the root is
public to whoever can reach the port. Put it behind a reverse proxy for HTTPS,
and set `X-Forwarded-Proto` so clone URLs show the right scheme.

gitglass only reads the repositories, so it can run as any user that may read
them, and needs no `safe.directory` exception for repositories that belong to
someone else: it names each repository with `--git-dir`, and `git upload-pack`,
which serves clones, is built to serve untrusted ones. A systemd unit:

```ini
[Unit]
Description=gitglass
After=network.target

[Service]
User=git
ExecStart=/usr/local/bin/gitglass -addr 127.0.0.1:8080 /srv/git
Restart=on-failure
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
```

In Docker, mount the repositories read-only. The image runs as user id 10001,
and gitglass needs nothing the flags below take away:

```sh
docker run -d --name gitglass --init \
  -p 127.0.0.1:8080:8080 \
  -v /srv/git:/srv/git:ro \
  --read-only --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m \
  --cap-drop ALL --security-opt no-new-privileges:true \
  --pids-limit 256 --memory 1g \
  ghcr.io/nagasrinath/gitglass
```

`--init` puts a small init process in front of gitglass to clean up after git
commands that end early. The rest give it a read-only filesystem, no Linux
capabilities, no way to gain privileges, and a cap on processes and memory.
Publishing the port on `127.0.0.1` leaves it to the reverse proxy below.

A public instance will be crawled. gitglass limits how much git work runs at
once (`-max-git`) and answers 503 with `Retry-After` beyond that, stops any
request that runs too long, marks its most expensive links `nofollow`, and
lets pages addressed by a full commit hash be revalidated without running
git. Rate limiting by address is left to the proxy.

With Caddy in front, which sets `X-Forwarded-Proto` itself:

```
git.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

With nginx:

```nginx
server {
    listen 443 ssl;
    server_name git.example.com;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
    }
}
```

## Contributing

Bug reports and patches are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md).
To report a vulnerability, see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE). gitglass builds on [chroma](https://github.com/alecthomas/chroma)
and [goldmark](https://github.com/yuin/goldmark), both MIT licensed, and uses
icons from [Lucide](https://lucide.dev) (ISC). The licences of everything a
gitglass binary contains are in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
