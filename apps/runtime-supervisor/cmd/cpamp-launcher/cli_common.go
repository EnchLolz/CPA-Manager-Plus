package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	// Version is the build-time launcher version injected via -ldflags "-X main.Version=...".
	Version = "dev"
	// SourceCommit is the build-time git commit SHA injected via -ldflags "-X main.SourceCommit=...".
	SourceCommit = "unknown"
)

const (
	LauncherModeDocker     = "docker"
	LauncherModeNative     = "native"
	LauncherModeNativeUser = "native-user"
	DefaultNativeHome      = "/opt/cpamp"
)

// LauncherCLIOptions holds parsed command-line flags for cpamp-launcher.
type LauncherCLIOptions struct {
	Mode     string
	HomeDir  string
	ShowHelp bool
}

func printLauncherUsage() {
	fmt.Fprintln(os.Stdout, "Usage: cpamp-launcher [--mode=docker|native|native-user] [--home=<dir>]")
	fmt.Fprintln(os.Stdout, "       cpamp-launcher storage-check [--data-dir <dir>] [--require-empty] [--expect-storage-id <id>] [--init-storage-id] [--json]")
}

// ParseLauncherCLIArgs parses --mode=docker|native and --home=<dir> flags.
func ParseLauncherCLIArgs(args []string, getenv func(string) string) (LauncherCLIOptions, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	opts := LauncherCLIOptions{
		Mode: LauncherModeDocker,
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help" || arg == "help":
			opts.ShowHelp = true
		case arg == "run":
			// Allowed compatibility verb used by cpamp-native-launcher.
		case arg == "--mode":
			if i+1 >= len(args) {
				return LauncherCLIOptions{}, errors.New("--mode requires a value (docker|native)")
			}
			i++
			opts.Mode = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--mode="):
			opts.Mode = strings.TrimSpace(strings.TrimPrefix(arg, "--mode="))
		case arg == "--home":
			if i+1 >= len(args) {
				return LauncherCLIOptions{}, errors.New("--home requires a directory path")
			}
			i++
			opts.HomeDir = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--home="):
			opts.HomeDir = strings.TrimSpace(strings.TrimPrefix(arg, "--home="))
		default:
			return LauncherCLIOptions{}, fmt.Errorf("unsupported argument %q", arg)
		}
	}

	switch opts.Mode {
	case LauncherModeDocker, LauncherModeNative, LauncherModeNativeUser:
	default:
		return LauncherCLIOptions{}, fmt.Errorf("invalid --mode %q (want docker, native, or native-user)", opts.Mode)
	}

	if opts.Mode == LauncherModeNative || opts.Mode == LauncherModeNativeUser {
		if opts.HomeDir == "" {
			opts.HomeDir = strings.TrimSpace(getenv("CPAMP_NATIVE_HOME"))
		}
		if opts.HomeDir == "" && opts.Mode == LauncherModeNativeUser {
			opts.HomeDir = strings.TrimSpace(getenv("CPAMP_HOME"))
		}
		if opts.HomeDir == "" {
			if opts.Mode == LauncherModeNativeUser {
				return LauncherCLIOptions{}, errors.New("--home is required for --mode=native-user")
			}
			opts.HomeDir = DefaultNativeHome
		}
		absHome, err := filepath.Abs(opts.HomeDir)
		if err != nil {
			return LauncherCLIOptions{}, fmt.Errorf("invalid --home %q: %w", opts.HomeDir, err)
		}
		if resolved, evalErr := filepath.EvalSymlinks(absHome); evalErr == nil {
			absHome = resolved
		}
		opts.HomeDir = filepath.Clean(absHome)
	}
	return opts, nil
}
