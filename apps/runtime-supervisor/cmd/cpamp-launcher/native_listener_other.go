//go:build unix && !linux

package main

func configureNativeListenerHandoff(_ *SupervisorConfig, _, _ string) bool {
	return false
}
