# GoTube Client Agent Guide

`apps/client` is a MyGo application built with `github.com/egoist/mygo` (pinned in `go.mod`).

## Official MyGo guidance

Before changing Go code, native UI, automation, native modules, or build configuration, load the official guidance matching the pinned MyGo version from this directory:

```sh
go tool mygo skills
go tool mygo skills get maintenance
go tool mygo skills get automation
go tool mygo skills get native-modules
```

Also read the pinned MyGo module's official `AGENTS.md` and `docs/architecture.md` before changing framework-facing code:

```sh
go list -m -f '{{.Dir}}' github.com/egoist/mygo
```

Upstream references: <https://github.com/egoist/mygo/blob/main/AGENTS.md> and <https://mygo.run/docs/>.

The `mygo-skills` skill in `.agents/skills/` and `.claude/skills/` is the official loader for those guides. Keep it in sync with the MyGo CLI template.

## GoTube project notes

- Android build requires Go 1.27.3+ (CI uses 1.27.5) and `go tool mygo build -platform android`.
- Run `go test ./...`, `go mod tidy -diff`, and `go mod verify` before release changes.
- Keep application id `com.moontvplus.phone`, preview id `com.moontvplus.mygo.preview`, `client-v*` tags, and release asset names `moontvplus-phone-<version>-release-signed.apk` for in-app update compatibility.
- The `Publish Android Release` workflow in `.github/workflows/android-release.yml` bumps `mygo.json` version/versionCode, builds the signed APK, publishes the GitHub release, deploys Cloudflare, and verifies anonymous updates.
- Keep existing Windows output and service behavior aligned with `WINDOWS.md` and `README.md`; prefer existing implementation patterns in `apps/client` before introducing new abstractions.
