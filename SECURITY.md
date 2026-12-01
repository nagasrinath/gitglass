# Security

gitglass renders untrusted repository content and passes user-supplied paths and
revisions to git, so security reports are taken seriously.

## Reporting a vulnerability

Please do not open a public issue. Use GitHub's private reporting instead:
[Report a vulnerability](https://github.com/nagasrinath/gitglass/security/advisories/new).

Include the version (`gitglass -version`), how to reproduce the problem and what
an attacker could do with it. You should hear back within a week.

## Supported versions

Only the latest release receives security fixes.

## Scope

gitglass is read-only and has no authentication by design. Every repository under
the served directory being publicly readable is expected behaviour, not a
vulnerability. That includes repositories reached through a symbolic link
inside it.
