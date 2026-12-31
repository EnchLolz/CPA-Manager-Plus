//go:build !linux

package main

// DetectEffectiveMemoryLimitBytes returns 0 on non-Linux hosts so no forced
// GOMEMLIMIT is injected unless the operator sets GOMEMLIMIT explicitly.
func DetectEffectiveMemoryLimitBytes() uint64 {
	return 0
}
