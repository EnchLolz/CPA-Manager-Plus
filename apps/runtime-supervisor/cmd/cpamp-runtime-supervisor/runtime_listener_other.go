//go:build !linux

package main

import (
	"errors"
	"net"
)

func adoptRuntimeListener(string, bool) (net.Listener, error) {
	return nil, errors.New(runtimeListenFDEnv + " is supported only on Linux")
}
