//go:build tools

// Codegen plugins used by buf.gen.yaml, pinned here so they match the runtime
// libraries in go.mod (DECISIONS 020). Run with `go run <path>`.
package tools

import (
	_ "connectrpc.com/connect/cmd/protoc-gen-connect-go"
	_ "google.golang.org/protobuf/cmd/protoc-gen-go"
)
