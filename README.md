# gitglass

[![CI](https://github.com/nagasrinath/gitglass/actions/workflows/ci.yml/badge.svg)](https://github.com/nagasrinath/gitglass/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

A small, read-only web frontend for git repositories, in the spirit of cgit.
One binary, no JavaScript, no database, no configuration file.

## Install

```sh
go install github.com/nagasrinath/gitglass@latest
```

Or build from source:

```sh
git clone https://github.com/nagasrinath/gitglass
cd gitglass
go build
```

gitglass needs Go 1.25 or newer to build and `git` on `PATH` to run.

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

`git clone http://host/repo` works over smart HTTP. Pushing is refused.

## Deploying

gitglass has no authentication and no TLS: every repository under the root is
public to whoever can reach the port. Put it behind a reverse proxy for HTTPS,
and set `X-Forwarded-Proto` so clone URLs show the right scheme.

## Contributing

Bug reports and patches are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md).
To report a vulnerability, see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE). gitglass builds on [chroma](https://github.com/alecthomas/chroma)
and [goldmark](https://github.com/yuin/goldmark), both MIT licensed, and uses
icons from [Lucide](https://lucide.dev) (ISC). The licences of everything a
gitglass binary contains are in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
