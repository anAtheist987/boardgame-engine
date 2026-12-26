//go:build !bge_test

package plugin

// Release builds contain neither a marker factory nor a sampling hook.
type gatePrivacy struct{}
type gateDisclosures struct{}
