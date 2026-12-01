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
- `render.go` does highlighting, Markdown and template helpers.
- `templates/` and `static/` are the whole frontend.

Repository content is untrusted input. Anything that reaches a git command
line, an HTML page or a response header needs to be handled with that in mind.

## Pull requests

- Keep each pull request to one change, with a test where it makes sense.
- Make sure `go test ./...`, `go vet ./...` and `gofmt` are clean.
- Write commit subjects in the imperative ("Add blame view").

By contributing you agree that your work is licensed under the
[MIT License](LICENSE).
