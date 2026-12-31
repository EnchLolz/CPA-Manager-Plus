package main

import (
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type spyCloser struct {
	closed int
}

func (s *spyCloser) Close() error {
	s.closed++
	return nil
}

func TestPrepareWindowsPrivateDirsUnderLockExecutionOrder(t *testing.T) {
	runDir := filepath.Join("C:", "cpamp", "run")
	dataDir := filepath.Join("C:", "cpamp", "data")
	logDir := filepath.Join("C:", "cpamp", "logs")
	privateDirs := []string{
		dataDir,
		runDir,
		logDir,
	}
	var events []string
	spies := map[string]*spyCloser{}

	lock, err := prepareWindowsPrivateDirsUnderLock(
		runDir,
		dataDir,
		[]string{logDir, filepath.Join(dataDir, "runtime"), filepath.Join(dataDir, "runtime", "supervisor")},
		privateDirs,
		windowsStartupLockOps{
			BootstrapLockDir: func(dir string) error {
				events = append(events, "bootstrap:"+dir)
				return nil
			},
			AcquireLock: func(lockPath string) (io.Closer, error) {
				events = append(events, "lock:"+lockPath)
				spy := &spyCloser{}
				spies[lockPath] = spy
				return spy, nil
			},
			EnsurePrivateDir: func(dir string) error {
				events = append(events, "acl:"+dir)
				return nil
			},
		},
	)
	if err != nil {
		t.Fatalf("prepareWindowsPrivateDirsUnderLock: %v", err)
	}
	if lock == nil {
		t.Fatalf("expected returned multi-lock closer")
	}
	for lp, spy := range spies {
		if spy.closed != 0 {
			t.Fatalf("expected held lock %s to remain open on success, got closed=%d", lp, spy.closed)
		}
	}

	// Sorted deterministically by canonical full lock path; every directory in
	// privateDirs and extraLockDirs acquires its own .cpamp-dir.lock without
	// descendant skipping or parent collapsing, while bootstrap runs once per
	// distinct directory.
	runtimeDir := filepath.Join(dataDir, "runtime")
	supervisorDir := filepath.Join(runtimeDir, "supervisor")
	want := []string{
		"bootstrap:" + dataDir,
		"bootstrap:" + runtimeDir,
		"bootstrap:" + supervisorDir,
		"bootstrap:" + logDir,
		"bootstrap:" + runDir,
		"lock:" + filepath.Join(dataDir, ".cpamp-data.lock"),
		"lock:" + filepath.Join(dataDir, ".cpamp-dir.lock"),
		"lock:" + filepath.Join(runtimeDir, ".cpamp-dir.lock"),
		"lock:" + filepath.Join(supervisorDir, ".cpamp-dir.lock"),
		"lock:" + filepath.Join(logDir, ".cpamp-dir.lock"),
		"lock:" + filepath.Join(runDir, ".cpamp-dir.lock"),
		"lock:" + filepath.Join(runDir, "launcher.lock"),
		"acl:" + privateDirs[0],
		"acl:" + privateDirs[1],
		"acl:" + privateDirs[2],
	}
	if !slices.Equal(events, want) {
		t.Fatalf("unexpected startup lock/ACL order:\ngot:  %v\nwant: %v", events, want)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close returned multi-lock: %v", err)
	}
	for lp, spy := range spies {
		if spy.closed != 1 {
			t.Fatalf("expected lock %s closed once on Close(), got %d", lp, spy.closed)
		}
	}
}

func TestPrepareWindowsPrivateDirsUnderLockDifferentRunDirSameDataDirContentionReleasesEarlierLock(t *testing.T) {
	// Deliberately choose runDir sorting BEFORE dataDir so launcher.lock is
	// acquired first and .cpamp-data.lock contends second.
	runDir := filepath.Join("C:", "cpamp", "aaa-run")
	dataDir := filepath.Join("C:", "cpamp", "zzz-data")
	privateDirs := []string{dataDir, runDir}
	var events []string
	var aclCalls int
	runDirSpy := &spyCloser{}
	runLauncherSpy := &spyCloser{}
	dataLockErr := errors.New("data lock held by another launcher")

	lock, err := prepareWindowsPrivateDirsUnderLock(runDir, dataDir, nil, privateDirs, windowsStartupLockOps{
		BootstrapLockDir: func(dir string) error {
			events = append(events, "bootstrap:"+dir)
			return nil
		},
		AcquireLock: func(lockPath string) (io.Closer, error) {
			events = append(events, "lock:"+lockPath)
			if lockPath == filepath.Join(dataDir, ".cpamp-data.lock") {
				return nil, dataLockErr
			}
			if lockPath == filepath.Join(runDir, ".cpamp-dir.lock") {
				return runDirSpy, nil
			}
			return runLauncherSpy, nil
		},
		EnsurePrivateDir: func(string) error {
			aclCalls++
			return nil
		},
	})
	if err == nil || !errors.Is(err, dataLockErr) || lock != nil {
		t.Fatalf("expected wrapped data-lock contention error, got lock=%v err=%v", lock, err)
	}
	if aclCalls != 0 {
		t.Fatalf("contending instance must execute zero EnsurePrivateDir calls, got %d", aclCalls)
	}
	if runDirSpy.closed != 1 || runLauncherSpy.closed != 1 {
		t.Fatalf("expected already-acquired runDir locks to be released on .cpamp-data.lock contention, got dirClosed=%d launcherClosed=%d", runDirSpy.closed, runLauncherSpy.closed)
	}
	want := []string{
		"bootstrap:" + runDir,
		"bootstrap:" + dataDir,
		"lock:" + filepath.Join(runDir, ".cpamp-dir.lock"),
		"lock:" + filepath.Join(runDir, "launcher.lock"),
		"lock:" + filepath.Join(dataDir, ".cpamp-data.lock"),
	}
	if !slices.Equal(events, want) {
		t.Fatalf("unexpected events on data-lock contention:\ngot:  %v\nwant: %v", events, want)
	}
}

func TestPrepareWindowsPrivateDirsUnderLockSameRunAndDataDirAcquiresBothLocks(t *testing.T) {
	runDir := filepath.Join("C:", "cpamp", "Shared")
	dataDir := filepath.Join("C:", "CPAMP", "shared")
	var events []string
	spies := map[string]*spyCloser{}

	lock, err := prepareWindowsPrivateDirsUnderLock(runDir, dataDir, nil, []string{runDir}, windowsStartupLockOps{
		BootstrapLockDir: func(dir string) error {
			events = append(events, "bootstrap:"+dir)
			return nil
		},
		AcquireLock: func(lockPath string) (io.Closer, error) {
			events = append(events, "lock:"+lockPath)
			spy := &spyCloser{}
			spies[lockPath] = spy
			return spy, nil
		},
		EnsurePrivateDir: func(dir string) error {
			events = append(events, "acl:"+dir)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("prepareWindowsPrivateDirsUnderLock: %v", err)
	}
	if lock == nil {
		t.Fatalf("expected returned multi-lock closer")
	}
	// Bootstrap runs ONCE for the shared directory, while .cpamp-data.lock,
	// .cpamp-dir.lock, and launcher.lock are all acquired in deterministic
	// sorted full-lock-path order.
	want := []string{
		"bootstrap:" + dataDir,
		"lock:" + filepath.Join(dataDir, ".cpamp-data.lock"),
		"lock:" + filepath.Join(runDir, ".cpamp-dir.lock"),
		"lock:" + filepath.Join(runDir, "launcher.lock"),
		"acl:" + runDir,
	}
	if !slices.Equal(events, want) {
		t.Fatalf("expected all shared-dir locks acquired when runDir == dataDir:\ngot:  %v\nwant: %v", events, want)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close returned multi-lock: %v", err)
	}
	for lp, spy := range spies {
		if spy.closed != 1 {
			t.Fatalf("expected lock %s closed once, got %d", lp, spy.closed)
		}
	}
}

func TestPrepareWindowsPrivateDirsUnderLockSameRunAndDataDirIntersectsWithOtherDataDirAndStorageCheck(t *testing.T) {
	sharedDir := filepath.Join("C:", "cpamp", "shared")
	runDirB := filepath.Join("C:", "cpamp", "run-b")

	// Shared in-memory lock table keyed by canonical Windows lock path.
	heldLocks := map[string]bool{}
	makeOps := func(aclCalls *int) windowsStartupLockOps {
		return windowsStartupLockOps{
			BootstrapLockDir: func(string) error { return nil },
			AcquireLock: func(lockPath string) (io.Closer, error) {
				key := canonicalWindowsLockKey(lockPath)
				if heldLocks[key] {
					return nil, errors.New("already locked: " + lockPath)
				}
				heldLocks[key] = true
				return closerFunc(func() error {
					delete(heldLocks, key)
					return nil
				}), nil
			},
			EnsurePrivateDir: func(string) error {
				*aclCalls++
				return nil
			},
		}
	}

	// Instance A: RunDir == DataDir == sharedDir -> holds BOTH launcher.lock and .cpamp-data.lock.
	aclA := 0
	lockA, err := prepareWindowsPrivateDirsUnderLock(sharedDir, sharedDir, nil, []string{sharedDir}, makeOps(&aclA))
	if err != nil {
		t.Fatalf("instance A acquire: %v", err)
	}
	defer func() { _ = lockA.Close() }()

	// 1. Instance B: RunDir = run-b, DataDir = sharedDir -> must intersect on shared/.cpamp-data.lock with ZERO ACL calls!
	aclB := 0
	lockB, errB := prepareWindowsPrivateDirsUnderLock(runDirB, sharedDir, nil, []string{sharedDir, runDirB}, makeOps(&aclB))
	if errB == nil || lockB != nil {
		t.Fatalf("expected instance B to contend with instance A on shared/.cpamp-data.lock, got lock=%v err=%v", lockB, errB)
	}
	if aclB != 0 {
		t.Fatalf("instance B must perform zero EnsurePrivateDir calls on contention, got %d", aclB)
	}
	if heldLocks[canonicalWindowsLockKey(filepath.Join(runDirB, "launcher.lock"))] {
		t.Fatalf("expected instance B to release run-b/launcher.lock after contention")
	}

	// 2. storage-check targets shared/.cpamp-data.lock -> must intersect with Instance A!
	storageKey := canonicalWindowsLockKey(filepath.Join(sharedDir, ".cpamp-data.lock"))
	if !heldLocks[storageKey] {
		t.Fatalf("expected instance A (RunDir == DataDir) to hold %s so storage-check intersects", storageKey)
	}
}

func TestPrepareWindowsPrivateDirsUnderLockExternalSharedRuntimeOrLogDirContention(t *testing.T) {
	runDirA := filepath.Join("C:", "cpamp", "inst-a", "run")
	dataDirA := filepath.Join("C:", "cpamp", "inst-a", "data")
	runDirB := filepath.Join("C:", "cpamp", "inst-b", "run")
	dataDirB := filepath.Join("C:", "cpamp", "inst-b", "data")
	sharedRuntimeRoot := filepath.Join("C:", "cpamp", "shared-runtime")
	sharedSupervisorDir := filepath.Join(sharedRuntimeRoot, "supervisor")
	sharedLogDir := filepath.Join("C:", "cpamp", "shared-logs")

	heldLocks := map[string]bool{}
	makeOps := func(aclCalls *int) windowsStartupLockOps {
		return windowsStartupLockOps{
			BootstrapLockDir: func(string) error { return nil },
			AcquireLock: func(lockPath string) (io.Closer, error) {
				key := canonicalWindowsLockKey(lockPath)
				if heldLocks[key] {
					return nil, errors.New("already locked: " + lockPath)
				}
				heldLocks[key] = true
				return closerFunc(func() error {
					delete(heldLocks, key)
					return nil
				}), nil
			},
			EnsurePrivateDir: func(string) error {
				*aclCalls++
				return nil
			},
		}
	}

	// Sub-case 1: Different RunDir and DataDir, shared external RuntimeRoot.
	aclA := 0
	lockA, err := prepareWindowsPrivateDirsUnderLock(
		runDirA,
		dataDirA,
		[]string{sharedRuntimeRoot, sharedSupervisorDir},
		[]string{dataDirA, runDirA, sharedRuntimeRoot, sharedSupervisorDir},
		makeOps(&aclA),
	)
	if err != nil {
		t.Fatalf("instance A acquire with shared RuntimeRoot: %v", err)
	}
	if !heldLocks[canonicalWindowsLockKey(filepath.Join(sharedRuntimeRoot, ".cpamp-dir.lock"))] {
		t.Fatalf("expected sharedRuntimeRoot/.cpamp-dir.lock to be held")
	}
	if !heldLocks[canonicalWindowsLockKey(filepath.Join(sharedSupervisorDir, ".cpamp-dir.lock"))] {
		t.Fatalf("expected child sharedSupervisorDir/.cpamp-dir.lock to ALSO be held without collapsing")
	}
	aclB := 0
	lockB, errB := prepareWindowsPrivateDirsUnderLock(
		runDirB,
		dataDirB,
		[]string{sharedRuntimeRoot, sharedSupervisorDir},
		[]string{dataDirB, runDirB, sharedRuntimeRoot, sharedSupervisorDir},
		makeOps(&aclB),
	)
	if errB == nil || lockB != nil {
		t.Fatalf("expected instance B to contend on sharedRuntimeRoot/.cpamp-dir.lock, got lock=%v err=%v", lockB, errB)
	}
	if aclB != 0 {
		t.Fatalf("expected zero EnsurePrivateDir calls on loser sharing RuntimeRoot, got %d", aclB)
	}
	_ = lockA.Close()

	// Sub-case 2: Different RunDir and DataDir, shared external LogDir.
	aclA2 := 0
	lockA2, err := prepareWindowsPrivateDirsUnderLock(
		runDirA,
		dataDirA,
		[]string{sharedLogDir},
		[]string{dataDirA, runDirA, sharedLogDir},
		makeOps(&aclA2),
	)
	if err != nil {
		t.Fatalf("instance A acquire with shared LogDir: %v", err)
	}
	defer func() { _ = lockA2.Close() }()

	aclB2 := 0
	lockB2, errB2 := prepareWindowsPrivateDirsUnderLock(
		runDirB,
		dataDirB,
		[]string{sharedLogDir},
		[]string{dataDirB, runDirB, sharedLogDir},
		makeOps(&aclB2),
	)
	if errB2 == nil || lockB2 != nil {
		t.Fatalf("expected instance B to contend on sharedLogDir/.cpamp-dir.lock, got lock=%v err=%v", lockB2, errB2)
	}
	if aclB2 != 0 {
		t.Fatalf("expected zero EnsurePrivateDir calls on loser sharing LogDir, got %d", aclB2)
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestPrepareWindowsPrivateDirsUnderLockContentionSkipsAllACLCalls(t *testing.T) {
	runDir := filepath.Join("C:", "cpamp", "run")
	dataDir := filepath.Join("C:", "cpamp", "data")
	privateDirs := []string{dataDir, runDir}
	var aclCalls int
	lockErr := errors.New("lock held by another process")

	lock, err := prepareWindowsPrivateDirsUnderLock(runDir, dataDir, nil, privateDirs, windowsStartupLockOps{
		BootstrapLockDir: func(string) error { return nil },
		AcquireLock:      func(string) (io.Closer, error) { return nil, lockErr },
		EnsurePrivateDir: func(string) error {
			aclCalls++
			return nil
		},
	})
	if err == nil || !errors.Is(err, lockErr) {
		t.Fatalf("expected wrapped lock contention error, got lock=%v err=%v", lock, err)
	}
	if aclCalls != 0 {
		t.Fatalf("contending instance must execute zero EnsurePrivateDir calls, got %d", aclCalls)
	}
}

func TestPrepareWindowsPrivateDirsUnderLockBootstrapFailureStopsBeforeLockAndACL(t *testing.T) {
	runDir := filepath.Join("C:", "cpamp", "run")
	dataDir := filepath.Join("C:", "cpamp", "data")
	bootErr := errors.New("refusing reparse point")
	var lockCalls, aclCalls int

	lock, err := prepareWindowsPrivateDirsUnderLock(runDir, dataDir, nil, []string{dataDir, runDir}, windowsStartupLockOps{
		BootstrapLockDir: func(string) error { return bootErr },
		AcquireLock: func(string) (io.Closer, error) {
			lockCalls++
			return &spyCloser{}, nil
		},
		EnsurePrivateDir: func(string) error {
			aclCalls++
			return nil
		},
	})
	if !errors.Is(err, bootErr) || lock != nil {
		t.Fatalf("expected bootstrap error, got lock=%v err=%v", lock, err)
	}
	if lockCalls != 0 || aclCalls != 0 {
		t.Fatalf("expected zero lock and ACL calls after bootstrap failure, got lock=%d acl=%d", lockCalls, aclCalls)
	}
}

func TestPrepareWindowsPrivateDirsUnderLockClosesLockOnEnsurePrivateDirFailure(t *testing.T) {
	runDir := filepath.Join("C:", "cpamp", "run")
	dataDir := filepath.Join("C:", "cpamp", "data")
	aclErr := errors.New("set ACL failed")
	spies := []*spyCloser{}

	lock, err := prepareWindowsPrivateDirsUnderLock(runDir, dataDir, nil, []string{dataDir, runDir}, windowsStartupLockOps{
		BootstrapLockDir: func(string) error { return nil },
		AcquireLock: func(string) (io.Closer, error) {
			s := &spyCloser{}
			spies = append(spies, s)
			return s, nil
		},
		EnsurePrivateDir: func(dir string) error {
			if dir == runDir {
				return aclErr
			}
			return nil
		},
	})
	if !errors.Is(err, aclErr) || lock != nil {
		t.Fatalf("expected ACL error, got lock=%v err=%v", lock, err)
	}
	if len(spies) != 4 {
		t.Fatalf("expected 4 locks acquired before EnsurePrivateDir failure, got %d", len(spies))
	}
	for idx, s := range spies {
		if s.closed != 1 {
			t.Fatalf("expected acquired lock[%d] to be closed once on EnsurePrivateDir failure, got %d", idx, s.closed)
		}
	}
}

func TestPrepareWindowsPrivateDirsUnderLockAsymmetricAndNestedSharedDirContention(t *testing.T) {
	heldLocks := map[string]bool{}
	makeOps := func(aclCalls *int) windowsStartupLockOps {
		return windowsStartupLockOps{
			BootstrapLockDir: func(string) error { return nil },
			AcquireLock: func(lockPath string) (io.Closer, error) {
				key := canonicalWindowsLockKey(lockPath)
				if heldLocks[key] {
					return nil, errors.New("already locked: " + lockPath)
				}
				heldLocks[key] = true
				return closerFunc(func() error {
					delete(heldLocks, key)
					return nil
				}), nil
			},
			EnsurePrivateDir: func(string) error {
				*aclCalls++
				return nil
			},
		}
	}

	t.Run("asymmetric_default_descendant_vs_external_runtime_root", func(t *testing.T) {
		runA := filepath.Join("C:", "inst-a", "run")
		dataA := filepath.Join("C:", "inst-a", "data")
		rtA := filepath.Join(dataA, "runtime")
		runB := filepath.Join("C:", "inst-b", "run")
		dataB := filepath.Join("C:", "inst-b", "data")

		aclA := 0
		lockA, err := prepareWindowsPrivateDirsUnderLock(
			runA, dataA,
			[]string{rtA},
			[]string{dataA, runA, rtA},
			makeOps(&aclA),
		)
		if err != nil {
			t.Fatalf("instance A acquire: %v", err)
		}
		defer func() { _ = lockA.Close() }()

		if !heldLocks[canonicalWindowsLockKey(filepath.Join(rtA, ".cpamp-dir.lock"))] {
			t.Fatalf("expected instance A to hold %s", filepath.Join(rtA, ".cpamp-dir.lock"))
		}

		aclB := 0
		lockB, errB := prepareWindowsPrivateDirsUnderLock(
			runB, dataB,
			[]string{rtA},
			[]string{dataB, runB, rtA},
			makeOps(&aclB),
		)
		if errB == nil || lockB != nil {
			t.Fatalf("expected instance B with external RuntimeRoot=A/data/runtime to contend on .cpamp-dir.lock, got lock=%v err=%v", lockB, errB)
		}
		if aclB != 0 {
			t.Fatalf("contending instance B must execute zero EnsurePrivateDir calls, got %d", aclB)
		}
	})

	t.Run("nested_external_roots_intersect_on_child_lock", func(t *testing.T) {
		sharedParent := filepath.Join("C:", "shared-ext")
		sharedChild := filepath.Join(sharedParent, "sub")
		runA := filepath.Join("C:", "nest-a", "run")
		dataA := filepath.Join("C:", "nest-a", "data")
		runB := filepath.Join("C:", "nest-b", "run")
		dataB := filepath.Join("C:", "nest-b", "data")

		aclA := 0
		lockA, err := prepareWindowsPrivateDirsUnderLock(
			runA, dataA,
			[]string{sharedParent, sharedChild},
			[]string{dataA, runA, sharedParent, sharedChild},
			makeOps(&aclA),
		)
		if err != nil {
			t.Fatalf("instance A acquire: %v", err)
		}
		defer func() { _ = lockA.Close() }()

		aclB := 0
		lockB, errB := prepareWindowsPrivateDirsUnderLock(
			runB, dataB,
			[]string{sharedChild},
			[]string{dataB, runB, sharedChild},
			makeOps(&aclB),
		)
		if errB == nil || lockB != nil {
			t.Fatalf("expected nested instance B on %s to contend on child .cpamp-dir.lock, got lock=%v err=%v", sharedChild, lockB, errB)
		}
		if aclB != 0 {
			t.Fatalf("nested contending instance B must execute zero EnsurePrivateDir calls, got %d", aclB)
		}
	})

	t.Run("shared_custom_pid_log_errlog_token_and_run_log_overlap", func(t *testing.T) {
		cases := []struct {
			name      string
			sharedDir string
		}{
			{name: "shared_pid_parent", sharedDir: filepath.Join("C:", "shared-pid-parent")},
			{name: "shared_log_parent", sharedDir: filepath.Join("C:", "shared-log-parent")},
			{name: "shared_err_log_parent", sharedDir: filepath.Join("C:", "shared-err-log-parent")},
			{name: "shared_token_parent", sharedDir: filepath.Join("C:", "shared-token-parent")},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				runA := filepath.Join("C:", tc.name, "a-run")
				dataA := filepath.Join("C:", tc.name, "a-data")
				runB := filepath.Join("C:", tc.name, "b-run")
				dataB := filepath.Join("C:", tc.name, "b-data")

				aclA := 0
				lockA, err := prepareWindowsPrivateDirsUnderLock(
					runA, dataA,
					[]string{tc.sharedDir},
					[]string{dataA, runA},
					makeOps(&aclA),
				)
				if err != nil {
					t.Fatalf("instance A acquire (%s): %v", tc.name, err)
				}
				defer func() { _ = lockA.Close() }()

				aclB := 0
				lockB, errB := prepareWindowsPrivateDirsUnderLock(
					runB, dataB,
					[]string{tc.sharedDir},
					[]string{dataB, runB},
					makeOps(&aclB),
				)
				if errB == nil || lockB != nil {
					t.Fatalf("expected instance B to contend on %s/.cpamp-dir.lock, got lock=%v err=%v", tc.sharedDir, lockB, errB)
				}
				if aclB != 0 {
					t.Fatalf("contending instance B (%s) must execute zero EnsurePrivateDir calls, got %d", tc.name, aclB)
				}
			})
		}

		// RunDir of instance A overlapping LogDir of instance B intersects on A/run/.cpamp-dir.lock.
		overlapDir := filepath.Join("C:", "overlap-run-log")
		dataA := filepath.Join("C:", "overlap-a", "data")
		runB := filepath.Join("C:", "overlap-b", "run")
		dataB := filepath.Join("C:", "overlap-b", "data")

		aclA := 0
		lockA, err := prepareWindowsPrivateDirsUnderLock(overlapDir, dataA, nil, []string{dataA, overlapDir}, makeOps(&aclA))
		if err != nil {
			t.Fatalf("instance A acquire overlap: %v", err)
		}
		defer func() { _ = lockA.Close() }()

		aclB := 0
		lockB, errB := prepareWindowsPrivateDirsUnderLock(runB, dataB, []string{overlapDir}, []string{dataB, runB, overlapDir}, makeOps(&aclB))
		if errB == nil || lockB != nil {
			t.Fatalf("expected instance B (LogDir == instance A RunDir) to contend on .cpamp-dir.lock, got lock=%v err=%v", lockB, errB)
		}
		if aclB != 0 {
			t.Fatalf("expected zero EnsurePrivateDir calls on RunDir/LogDir overlap contention, got %d", aclB)
		}

		// storage-check dual lock (dataDir/.cpamp-data.lock + dataDir/.cpamp-dir.lock)
		// intersects even when another instance only uses overlapDir as a privateDir/RunDir.
		aclSC := 0
		lockSC, errSC := prepareWindowsPrivateDirsUnderLock("", overlapDir, nil, []string{overlapDir}, makeOps(&aclSC))
		if errSC == nil || lockSC != nil {
			t.Fatalf("expected storage-check on %s to contend with instance A holding .cpamp-dir.lock, got lock=%v err=%v", overlapDir, lockSC, errSC)
		}
		if aclSC != 0 {
			t.Fatalf("expected zero EnsurePrivateDir calls on storage-check contention, got %d", aclSC)
		}
	})
}

func TestNormalizeWindowsLockInputsWithAbsDeduplicatesRelativeAndAbsoluteAliases(t *testing.T) {
	const homeDir = `C:\cpamp`
	fakeAbs := func(raw string) (string, error) {
		trimmed := strings.TrimSpace(raw)
		replaced := strings.ReplaceAll(trimmed, "/", "\\")
		if len(replaced) >= 2 && replaced[1] == ':' {
			return filepath.Clean(trimmed), nil
		}
		return filepath.Clean(filepath.Join(homeDir, trimmed)), nil
	}

	absRun, absData, absExtra, absPrivate, err := normalizeWindowsLockInputsWithAbs(
		filepath.Join(homeDir, "run"),
		filepath.Join(homeDir, "data"),
		[]string{"run", filepath.Join(".", "data", "runtime"), filepath.Join("logs")},
		[]string{
			filepath.Join(homeDir, "data"),
			filepath.Join(homeDir, "run"),
			filepath.Join(homeDir, "logs"),
			filepath.Join("data", "runtime"),
		},
		fakeAbs,
	)
	if err != nil {
		t.Fatalf("normalizeWindowsLockInputsWithAbs failed: %v", err)
	}

	heldLocks := map[string]bool{}
	aclCount := 0
	lock, err := prepareWindowsPrivateDirsUnderLock(
		absRun,
		absData,
		absExtra,
		absPrivate,
		windowsStartupLockOps{
			BootstrapLockDir: func(string) error { return nil },
			AcquireLock: func(lockPath string) (io.Closer, error) {
				key := canonicalWindowsLockKey(lockPath)
				if heldLocks[key] {
					return nil, errors.New("self-contention duplicate lock: " + lockPath)
				}
				heldLocks[key] = true
				return closerFunc(func() error {
					delete(heldLocks, key)
					return nil
				}), nil
			},
			EnsurePrivateDir: func(string) error {
				aclCount++
				return nil
			},
		},
	)
	if err != nil {
		t.Fatalf("expected relative-vs-absolute aliases to deduplicate without self-contention, got %v", err)
	}
	defer func() { _ = lock.Close() }()
	if aclCount != len(absPrivate) {
		t.Fatalf("expected %d EnsurePrivateDir calls, got %d", len(absPrivate), aclCount)
	}
}
