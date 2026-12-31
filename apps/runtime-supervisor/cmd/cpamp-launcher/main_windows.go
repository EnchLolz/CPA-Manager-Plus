//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
)

func main() {
	if err := runLauncherEntrypointWindows(os.Args, os.Environ()); err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runLauncherEntrypointWindows(args []string, environ []string) error {
	envMap := environSliceToMap(environ)
	getenv := func(k string) string { return envMap[k] }

	var cliArgs []string
	if len(args) > 1 {
		cliArgs = args[1:]
	}
	if len(cliArgs) > 0 && cliArgs[0] == "storage-check" {
		return runStorageCheckWindows(cliArgs[1:], os.Stdout, os.Stderr)
	}

	opts, err := ParseLauncherCLIArgs(cliArgs, getenv)
	if err != nil {
		return err
	}
	if opts.ShowHelp {
		printLauncherUsage()
		return nil
	}
	if opts.Mode == LauncherModeDocker {
		return errors.New("docker mode is only supported on linux")
	}
	if opts.Mode == LauncherModeNativeUser {
		return errors.New("native-user mode is only supported on linux")
	}
	return runNativeLauncherWindows(opts, args, environ)
}
