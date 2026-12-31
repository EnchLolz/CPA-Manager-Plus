//go:build !windows

package main

func applyPrivatePathACL(_ string, _ bool) error {
	return nil
}
