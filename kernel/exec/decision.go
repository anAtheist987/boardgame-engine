// Package exec coordinates private, serialized match transactions. The host
// holds the match lock. Nothing here opens a store or makes policy decisions.
package exec

import (
	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// Expose the shared decision primitives under the published Provider names.
type (
	Window   = kernel.Window
	Decision = kernel.Decision
	Issued   = kernel.Issued
	Issuer   = kernel.Issuer
)

// Open creates a window with its members in game-defined order.
func Open(join wire.Join, members []wire.ID) (Window, error) {
	return kernel.OpenWindow(join, members)
}
