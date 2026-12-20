module github.com/Lee-xeo/Claude-Cage/mobile/bindings

go 1.26.12

require github.com/Lee-xeo/Claude-Cage v0.0.0

require (
	github.com/gorilla/websocket v1.5.3 // indirect
	golang.org/x/mobile v0.0.0-20261011034528-197770444867 // indirect
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/tools v0.52.0 // indirect
)

replace github.com/Lee-xeo/Claude-Cage => ../..

tool (
	golang.org/x/mobile/cmd/gobind
	golang.org/x/mobile/cmd/gomobile
)

replace github.com/Lee-xeo/Claude-Cage/shared => ../../shared
