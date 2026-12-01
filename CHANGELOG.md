# Changelog

Notable changes to gitglass. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). Until 1.0, a minor release may
change URLs and flags.

## Unreleased

## [0.1.0] - 2026-12-01

First public release. Install it with Homebrew, Docker, Nix, `go install` or
a prebuilt binary; the README has the commands.

### Added

- Repository list, and for each repository a summary, tree, file, blame, log,
  commit and refs page.
- Syntax highlighting in files, blame and diffs; rendered Markdown.
- Raw files, `.tar.gz` and `.zip` archives, patches and an Atom feed.
- Read-only `git clone` over smart HTTP.
- Light and dark themes that follow the system setting.
- For public instances: a limit on concurrent git work (`-max-git`), time
  limits on every request, a `robots.txt`, and cache validation for pages
  addressed by a full commit hash.

[0.1.0]: https://github.com/nagasrinath/gitglass/releases/tag/v0.1.0
