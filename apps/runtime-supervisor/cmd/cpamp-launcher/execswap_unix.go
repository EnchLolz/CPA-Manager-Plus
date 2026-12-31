//go:build unix

package main

import (
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// ExecTransition describes an in-place unix.Exec replacement of cpamp-launcher.
type ExecTransition struct {
	Path string
	Args []string
	Env  []string
}

// ExecuteProcessReplacement replaces the current process image via unix.Exec.
func ExecuteProcessReplacement(tr *ExecTransition) error {
	if tr == nil || strings.TrimSpace(tr.Path) == "" {
		return fmt.Errorf("invalid exec transition target")
	}
	args := tr.Args
	if len(args) == 0 {
		args = []string{tr.Path}
	}
	return unix.Exec(tr.Path, args, tr.Env)
}
