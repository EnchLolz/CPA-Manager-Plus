//go:build linux

package main

import "os"

// DetectEffectiveMemoryLimitBytes detects the container cgroup v2/v1 memory
// limit on Linux, or host RAM when <= 2 GiB. Unconstrained > 2 GiB hosts
// return 0 (no forced cap).
func DetectEffectiveMemoryLimitBytes() uint64 {
	return detectEffectiveMemoryLimitBytesWithReader(os.ReadFile)
}
