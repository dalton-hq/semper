// gomobile and gobind for the phone app, pinned apart from the daemon's
// go.mod (DECISIONS 240): gomobile bind needs golang.org/x/mobile in the
// module it runs from, and nothing of it ships in semper.
module github.com/dalton-hq/semper/apps/mobile/gomobile

go 1.27.5

require github.com/dalton-hq/semper v0.0.0-00010101000000-000000000000

require (
	connectrpc.com/connect v1.18.1 // indirect
	github.com/BurntSushi/toml v1.6.0 // indirect
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/zalando/go-keyring v0.2.8 // indirect
	golang.org/x/mobile v0.0.0-20261117202452-47699113848a // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
	google.golang.org/protobuf v1.36.7 // indirect
	rsc.io/qr v0.2.0 // indirect
)

replace github.com/dalton-hq/semper => ../../..

tool (
	golang.org/x/mobile/cmd/gobind
	golang.org/x/mobile/cmd/gomobile
)
