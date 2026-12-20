//go:build !packedassets

package bundle

import "embed"

// Files is the development asset tree for plain go run, go build and go test.
//
//go:embed config.json icon.png packs/**
var Files embed.FS
