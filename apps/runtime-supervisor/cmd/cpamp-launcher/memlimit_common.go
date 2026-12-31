package main

import (
	"strconv"
	"strings"
)

const (
	memKiB uint64 = 1024
	memMiB uint64 = 1024 * memKiB
	memGiB uint64 = 1024 * memMiB

	smallHostMemoryCeilingBytes uint64 = 2 * memGiB
	maxCgroupSentinelBytes      uint64 = 1 << 60
)

// AdaptiveMemoryBudget holds per-process GOMEMLIMIT targets derived from a
// host or container memory ceiling.
type AdaptiveMemoryBudget struct {
	CPA        string
	Manager    string
	Supervisor string
	Ingress    string
}

// ComputeAdaptiveMemoryBudget splits effective memory across the four Go
// processes when a cgroup limit or small-host ceiling applies:
//   - CPA:        40% (min 64MiB)
//   - Manager:    30% (min 64MiB)
//   - Supervisor:  7% (min 32MiB, max 128MiB)
//   - Ingress:     7% (min 32MiB, max 128MiB)
func ComputeAdaptiveMemoryBudget(limitBytes uint64) AdaptiveMemoryBudget {
	if limitBytes == 0 {
		return AdaptiveMemoryBudget{}
	}
	return AdaptiveMemoryBudget{
		CPA:        formatAdaptiveMemLimitMiB(limitBytes, 40, 64, 0),
		Manager:    formatAdaptiveMemLimitMiB(limitBytes, 30, 64, 0),
		Supervisor: formatAdaptiveMemLimitMiB(limitBytes, 7, 32, 128),
		Ingress:    formatAdaptiveMemLimitMiB(limitBytes, 7, 32, 128),
	}
}

func formatAdaptiveMemLimitMiB(limitBytes, percent, minMiB, maxMiB uint64) string {
	targetMiB := ((limitBytes * percent) / 100) / memMiB
	if targetMiB < minMiB {
		targetMiB = minMiB
	}
	if maxMiB > 0 && targetMiB > maxMiB {
		targetMiB = maxMiB
	}
	return strconv.FormatUint(targetMiB, 10) + "MiB"
}

func cloneEnvMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src)+4)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func applyAdaptiveMemoryBudgetToMaps(
	containerEnv map[string]string,
	limitBytes uint64,
) (supLimit, cpaLimit string, mgrEnv, ingEnv map[string]string) {
	mgrEnv = cloneEnvMap(containerEnv)
	ingEnv = cloneEnvMap(containerEnv)
	if strings.TrimSpace(containerEnv["GOMEMLIMIT"]) != "" {
		return "", "", mgrEnv, ingEnv
	}
	budget := ComputeAdaptiveMemoryBudget(limitBytes)
	if budget == (AdaptiveMemoryBudget{}) {
		return "", "", mgrEnv, ingEnv
	}
	supLimit = budget.Supervisor
	if budget.CPA != "" && strings.TrimSpace(containerEnv["CPAMP_RUNTIME_CPA_GOMEMLIMIT"]) == "" {
		cpaLimit = budget.CPA
	}
	if budget.Manager != "" {
		mgrEnv["GOMEMLIMIT"] = budget.Manager
	}
	if budget.Ingress != "" {
		ingEnv["GOMEMLIMIT"] = budget.Ingress
	}
	return supLimit, cpaLimit, mgrEnv, ingEnv
}

func detectEffectiveMemoryLimitBytesWithReader(readFile func(string) ([]byte, error)) uint64 {
	if readFile == nil {
		return 0
	}
	hostTotal := parseProcMeminfoTotalBytes(readFile)
	cgroupLimit := detectLinuxCgroupMemoryLimitBytes(readFile)

	if cgroupLimit > 0 {
		if hostTotal > 0 && cgroupLimit >= hostTotal {
			if hostTotal <= smallHostMemoryCeilingBytes {
				return hostTotal
			}
			return 0
		}
		return cgroupLimit
	}
	if hostTotal > 0 && hostTotal <= smallHostMemoryCeilingBytes {
		return hostTotal
	}
	return 0
}

func detectLinuxCgroupMemoryLimitBytes(readFile func(string) ([]byte, error)) uint64 {
	var best uint64
	consider := func(raw []byte) {
		limit, ok := parseCgroupMemoryLimitBytes(string(raw))
		if !ok {
			return
		}
		if best == 0 || limit < best {
			best = limit
		}
	}

	if data, err := readFile("/sys/fs/cgroup/memory.max"); err == nil {
		consider(data)
	}
	if selfCG, err := readFile("/proc/self/cgroup"); err == nil {
		if relPath, ok := parseCgroupV2RelativePath(string(selfCG)); ok {
			if data, err := readFile("/sys/fs/cgroup" + relPath + "/memory.max"); err == nil {
				consider(data)
			}
		}
	}
	if best > 0 {
		return best
	}
	if data, err := readFile("/sys/fs/cgroup/memory/memory.limit_in_bytes"); err == nil {
		consider(data)
	}
	return best
}

func parseCgroupMemoryLimitBytes(raw string) (uint64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "max" {
		return 0, false
	}
	val, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil || val == 0 || val >= maxCgroupSentinelBytes {
		return 0, false
	}
	return val, true
}

func parseCgroupV2RelativePath(raw string) (string, bool) {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "0::") {
			continue
		}
		rel := strings.TrimSpace(strings.TrimPrefix(line, "0::"))
		if rel == "" || rel == "/" || !strings.HasPrefix(rel, "/") {
			return "", false
		}
		return strings.TrimRight(rel, "/"), true
	}
	return "", false
}

func parseProcMeminfoTotalBytes(readFile func(string) ([]byte, error)) uint64 {
	data, err := readFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "MemTotal:"))
		if len(fields) == 0 {
			return 0
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil || kb == 0 {
			return 0
		}
		return kb * memKiB
	}
	return 0
}
