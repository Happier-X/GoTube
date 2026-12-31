module github.com/Happier-X/MoonTVPlus/apps/client

// go 行必须 >= 依赖要求的版本：mygo 自己的 go.mod 声明 go 1.27.3，
// 低于它时 `go mod tidy` 会自动抬高这一行，产生意料之外的 go.mod 改动。
// 具体补丁版见 DEPENDENCIES.md（建议用 go1.27.5 构建，并把 `go version` 记进验收记录）。
go 1.27.3

require (
	github.com/MoeForge/moejs v0.1.1
	github.com/andybalholm/cascadia v1.3.5
	github.com/ebitengine/purego v0.11.1
	github.com/egoist/mygo v1.0.0-beta.17
	golang.org/x/image v0.46.0
	golang.org/x/net v0.59.0
	golang.org/x/sys v0.50.0
	golang.org/x/text v0.43.0
)

require (
	github.com/MoeForge/moego v0.1.0-alpha.3 // indirect
	github.com/ProtonMail/go-crypto v1.4.1 // indirect
	github.com/cloudflare/circl v1.6.2 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/klauspost/compress v1.18.6 // indirect
	github.com/ulikunitz/xz v0.5.15 // indirect
	go.digitalxero.dev/rpm v0.3.4 // indirect
	golang.org/x/crypto v0.57.0 // indirect
)

tool github.com/egoist/mygo/cmd/mygo
