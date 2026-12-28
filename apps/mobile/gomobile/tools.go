//go:build tools

// Keeps the bound package in this module's build list, so gomobile bind
// finds it through the replace in go.mod.
package tools

import _ "github.com/dalton-hq/semper/apps/mobile/semperlink"
