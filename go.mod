module copycat

go 1.26.2

require (
	github.com/coder/websocket v1.8.17
	github.com/creack/pty v1.1.24
	github.com/pkg/sftp v1.13.13
	golang.org/x/crypto v0.62.0
	golang.org/x/term v0.49.0
)

require (
	github.com/kr/fs v0.1.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

ignore ./web/editor/node_modules
