# Contributing

Thanks for taking the time to help.

## Reporting bugs

Open an issue with what you did, what you expected and what happened. The
output of `gitglass -version` and `git --version` helps. Security problems go
through [SECURITY.md](SECURITY.md), not the issue tracker.

## Proposing changes

gitglass aims to stay small: one binary, no JavaScript, no database, no
configuration file. For anything larger than a fix, open an issue first so we
can agree on the shape before you write code.

## Development

```sh
go build && ./gitglass .  # run against this repository
go test ./...
go vet ./...
gofmt -l .                # should print nothing
```

- `git.go` runs git and parses its output.
- `server.go` holds routing and page handlers.
- `smarthttp.go` serves `git clone` over HTTP.
- `render.go` does highlighting, Markdown and template helpers.
- `templates/` and `static/` are the whole frontend.

Repository content is untrusted input. Anything that reaches a git command
line, an HTML page or a response header needs to be handled with that in mind.

## Pull requests

- Keep each pull request to one change, with a test where it makes sense.
- Make sure `go test ./...`, `go vet ./...` and `gofmt` are clean.
- Write commit subjects in the imperative ("Add blame view").
- Add a line to `CHANGELOG.md` under "Unreleased" for anything a user would notice.

## Versions and releases

gitglass uses [Semantic Versioning](https://semver.org/). Until 1.0, a minor
release may change URLs and flags; the changelog says so when one does.

To cut a release:

1. Move the "Unreleased" entries in `CHANGELOG.md` under a new version heading
   with the date.
2. Set the same version in `flake.nix`.
3. Commit, then tag it: `git tag -a v0.1.0 -m v0.1.0 && git push --tags`.

The tag starts the release workflow, which publishes the binaries, the Docker
image and the Homebrew formula.

By contributing you agree that your work is licensed under the
[MIT License](LICENSE).
