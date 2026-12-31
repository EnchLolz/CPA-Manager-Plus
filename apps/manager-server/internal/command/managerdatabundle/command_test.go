package managerdatabundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/maintenancebundle"
	_ "modernc.org/sqlite"
)

func source(t *testing.T) (maintenancebundle.Layout, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "source")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	l := maintenancebundle.BundleLayout(data)
	seedPath := filepath.Join(root, "seed.sqlite")
	seed, err := sql.Open("sqlite", seedPath)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	if _, err := seed.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE test_cmd (id INTEGER PRIMARY KEY, secret TEXT); INSERT INTO test_cmd VALUES (1, 'private-fixture-secret-db');"); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(seedPath + suffix)
		if err == nil {
			if err := os.WriteFile(l.DatabasePath+suffix, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = seed.Close()
	if _, _, err := security.LoadOrCreateDataKey("", l.DataKeyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.ConfigPath, []byte(`{"secret":"private-fixture-secret-config"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(l.ArchivesPath, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.ArchivesPath, "history.gz"), []byte("opaque archive private-fixture-secret-archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := processlock.Acquire(l.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	return l, root
}

func createArgs(l maintenancebundle.Layout, bundle string) []string {
	return []string{"create", "--db", l.DatabasePath, "--data-key", l.DataKeyPath, "--config", l.ConfigPath, "--archives", l.ArchivesPath, "--bundle", bundle, "--source-stopped"}
}

type witness struct {
	Mode   os.FileMode
	Digest [32]byte
}

func sourceWitness(t *testing.T, root string) map[string]witness {
	t.Helper()
	out := map[string]witness{}
	if err := filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		r, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		item := witness{Mode: info.Mode()}
		if !e.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			item.Digest = sha256.Sum256(data)
		}
		out[r] = item
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func run(t *testing.T, args []string, status string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), args, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	var got summary
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != status || got.Fence != maintenancebundle.CooperatingFence || got.Files != 6 || got.UpgradeAuthorized {
		t.Fatalf("unexpected summary: %+v", got)
	}
	if strings.Contains(stdout.String(), "private-fixture-secret") || strings.Contains(stdout.String(), "sha256") || stderr.Len() != 0 {
		t.Fatal("sensitive output")
	}
}

func TestCommandCreateVerifyRestorePreservesSource(t *testing.T) {
	l, root := source(t)
	bundle := filepath.Join(root, "bundle")
	before := sourceWitness(t, filepath.Dir(l.DatabasePath))
	run(t, createArgs(l, bundle), "created")
	run(t, []string{"verify", "--bundle", bundle}, "verified")
	dest := filepath.Join(root, "restored")
	run(t, []string{"restore-new", "--bundle", bundle, "--target", dest}, "restored")
	if after := sourceWitness(t, filepath.Dir(l.DatabasePath)); !reflect.DeepEqual(before, after) {
		t.Fatal("command modified source files/bytes/modes")
	}
	manifest, err := maintenancebundle.Inspect(context.Background(), l)
	if err != nil {
		t.Fatal(err)
	}
	if err := maintenancebundle.Revalidate(context.Background(), maintenancebundle.BundleLayout(dest), manifest); err != nil {
		t.Fatal(err)
	}
}

func TestCommandRejectsLegacyBundleFormat(t *testing.T) {
	l, root := source(t)
	bundle := filepath.Join(root, "bundle")
	run(t, createArgs(l, bundle), "created")
	m, err := maintenancebundle.Verify(context.Background(), bundle)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != 2 || m.SourceRevision == "" {
		t.Fatal("CLI must create format v2 with a source revision")
	}
	m.Version, m.SourceRevision = 1, ""
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	before := sourceWitness(t, bundle)
	dest := filepath.Join(root, "restored")
	for _, args := range [][]string{
		{"verify", "--bundle", bundle},
		{"restore-new", "--bundle", bundle, "--target", dest},
	} {
		var stdout, stderr bytes.Buffer
		if err := Run(context.Background(), args, &stdout, &stderr); err == nil || stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("legacy format must fail without success output: %v", err)
		}
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("legacy format published a restore root: %v", err)
	}
	if after := sourceWitness(t, bundle); !reflect.DeepEqual(before, after) {
		t.Fatal("format rejection modified bundle")
	}
}

func TestCommandFailsWithoutOwnershipAndNeverCreatesSourceMarker(t *testing.T) {
	for _, kind := range []string{"marker-missing", "lock-held", "database-missing"} {
		t.Run(kind, func(t *testing.T) {
			l, root := source(t)
			var heldLock *processlock.Lock
			var before map[string]witness
			switch kind {
			case "marker-missing":
				if err := os.Remove(l.DatabasePath + ".manager.lock"); err != nil {
					t.Fatal(err)
				}
			case "lock-held":
				// Windows byte-range locks also block a second reader of the
				// marker. Capture the source witness before taking the fence and
				// release it before reading the post-operation witness below.
				before = sourceWitness(t, filepath.Dir(l.DatabasePath))
				lock, err := processlock.Acquire(l.DatabasePath)
				if err != nil {
					t.Fatal(err)
				}
				heldLock = lock
				defer heldLock.Close()
			case "database-missing":
				if err := os.Remove(l.DatabasePath); err != nil {
					t.Fatal(err)
				}
			}
			if before == nil {
				before = sourceWitness(t, filepath.Dir(l.DatabasePath))
			}
			var stdout, stderr bytes.Buffer
			err := Run(context.Background(), createArgs(l, filepath.Join(root, "bundle")), &stdout, &stderr)
			if err == nil || stdout.Len() != 0 || stderr.Len() != 0 {
				t.Fatalf("failure reported success: %v %s %s", err, stdout.String(), stderr.String())
			}
			if heldLock != nil {
				if err := heldLock.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if after := sourceWitness(t, filepath.Dir(l.DatabasePath)); !reflect.DeepEqual(before, after) {
				t.Fatal("failure changed source")
			}
			if strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "private-fixture-secret") {
				t.Fatal("failure leaked source")
			}
		})
	}
}

func TestCommandRequiresCompleteExplicitArguments(t *testing.T) {
	l, root := source(t)
	args := createArgs(l, filepath.Join(root, "bundle"))
	for _, flagName := range []string{"--db", "--data-key", "--config", "--archives", "--bundle", "--source-stopped"} {
		t.Run(flagName, func(t *testing.T) {
			var modified []string
			for i := 0; i < len(args); i++ {
				if args[i] == flagName {
					if flagName != "--source-stopped" {
						i++
					}
					continue
				}
				modified = append(modified, args[i])
			}
			var stdout, stderr bytes.Buffer
			if err := Run(context.Background(), modified, &stdout, &stderr); err == nil || stdout.Len() != 0 {
				t.Fatal("incomplete command accepted")
			}
		})
	}
	for _, invalid := range [][]string{{"verify", "--bundle", "x", "--timeout", "0"}, {"verify", "--bundle", "x", "--timeout", "-1s"}, {"restore-new", "--bundle", "x"}, {"verify", "--bundle", "x", "unexpected-private-fixture-secret"}, {"verify", "--private-fixture-secret", "secret"}, {"create", "--timeout", "private-fixture-secret"}} {
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), invalid, &stdout, &stderr)
		if err == nil || strings.Contains(err.Error(), "private-fixture-secret") || strings.Contains(stderr.String(), "private-fixture-secret") {
			t.Fatal("invalid command leaked or accepted")
		}
	}
}

func TestCommandMissingOptionalRootsRequireExplicitOverride(t *testing.T) {
	l, root := source(t)
	if err := os.Remove(l.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(l.ArchivesPath); err != nil {
		t.Fatal(err)
	}
	before := sourceWitness(t, filepath.Dir(l.DatabasePath))
	args := createArgs(l, filepath.Join(root, "bundle"))
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), args, &stdout, &stderr); err == nil || stdout.Len() != 0 {
		t.Fatal("missing required config/archive accepted")
	}
	args = append(args, "--require-config=false", "--require-archives=false")
	if err := Run(context.Background(), args, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	m, err := maintenancebundle.Verify(context.Background(), filepath.Join(root, "bundle"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Entries["config"].Present || m.Entries["usage-archives"].Present {
		t.Fatal("absence not recorded")
	}
	if after := sourceWitness(t, filepath.Dir(l.DatabasePath)); !reflect.DeepEqual(before, after) {
		t.Fatal("optional source changed")
	}
}

func TestCommandCorruptionAndExistingRestoreRootFailWithoutMutations(t *testing.T) {
	l, root := source(t)
	bundle := filepath.Join(root, "bundle")
	run(t, createArgs(l, bundle), "created")
	before := sourceWitness(t, filepath.Dir(l.DatabasePath))
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"restore-new", "--bundle", bundle, "--target", filepath.Dir(l.DatabasePath)}, &stdout, &stderr); err == nil || stdout.Len() != 0 {
		t.Fatal("live-root restore accepted")
	}
	if err := os.WriteFile(filepath.Join(bundle, "data-key"), []byte("tamper-private-fixture-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"verify", "--bundle", bundle}, {"restore-new", "--bundle", bundle, "--target", filepath.Join(root, "restored")}} {
		err := Run(context.Background(), args, &stdout, &stderr)
		if err == nil || stdout.Len() != 0 || strings.Contains(err.Error(), root) {
			t.Fatal("corrupted bundle accepted/leaked")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "restored")); !os.IsNotExist(err) {
		t.Fatal("partial restore published")
	}
	if after := sourceWitness(t, filepath.Dir(l.DatabasePath)); !reflect.DeepEqual(before, after) {
		t.Fatal("failed restore modified source")
	}
}

func TestCommandCancellationAndHelp(t *testing.T) {
	l, root := source(t)
	before := sourceWitness(t, filepath.Dir(l.DatabasePath))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	if err := Run(ctx, createArgs(l, filepath.Join(root, "bundle")), &stdout, &stderr); !errors.Is(err, context.Canceled) {
		t.Fatalf("wrong cancellation: %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatal("cancellation emitted success")
	}
	args := append(createArgs(l, filepath.Join(root, "bundle")), "--timeout", "1ns")
	if err := Run(context.Background(), args, &stdout, &stderr); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wrong timeout: %v", err)
	}
	if err := Run(context.Background(), []string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "not proof of external writer quiescence") {
		t.Fatal("help obscures assertion boundary")
	}
	if after := sourceWitness(t, filepath.Dir(l.DatabasePath)); !reflect.DeepEqual(before, after) {
		t.Fatal("cancellation/help changed source")
	}
}

func TestCommandJournalWriter(t *testing.T) {
	path := os.Getenv("CPAMP_COMMAND_JOURNAL_DB")
	if path == "" {
		return
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=DELETE; PRAGMA synchronous=FULL;
		PRAGMA cache_size=2; PRAGMA cache_spill=ON; BEGIN IMMEDIATE;
		UPDATE command_recovery SET note=CAST(hex(zeroblob(2000)) AS BLOB)`); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func TestCommandRecoverCreateAndPublication(t *testing.T) {
	l, root := source(t)
	db, err := sql.Open("sqlite", l.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=DELETE; CREATE TABLE command_recovery(id INTEGER PRIMARY KEY,note BLOB);
		WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<64)
		INSERT INTO command_recovery SELECT n,zeroblob(4000) FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	writer := exec.Command(os.Args[0], "-test.run=^TestCommandJournalWriter$")
	writer.Env = append(os.Environ(), "CPAMP_COMMAND_JOURNAL_DB="+l.DatabasePath)
	if output, err := writer.CombinedOutput(); err != nil {
		t.Fatalf("writer/reap: %v %s", err, output)
	}
	before := sourceWitness(t, filepath.Dir(l.DatabasePath))
	bundle := filepath.Join(root, "recovered")
	args := createArgs(l, bundle)
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), args, &stdout, &stderr); err == nil || stdout.Len() != 0 {
		t.Fatal("ordinary create accepted hot journal")
	}
	args[0] = "recover-create"
	if err := Run(context.Background(), args, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	var got summary
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "recovered-created" || got.UpgradeAuthorized || got.Fence != maintenancebundle.CooperatingFence {
		t.Fatalf("recovery summary: %+v", got)
	}
	m, err := maintenancebundle.Verify(context.Background(), bundle)
	if err != nil {
		t.Fatal(err)
	}
	if m.Recovery == nil {
		t.Fatal("missing recovery metadata")
	}
	stdout.Reset()
	if err := Run(context.Background(), []string{"recover-publication", "--bundle", bundle}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "publication-committed" || got.UpgradeAuthorized {
		t.Fatalf("publication recovery summary: %+v", got)
	}
	if after := sourceWitness(t, filepath.Dir(l.DatabasePath)); !reflect.DeepEqual(before, after) {
		t.Fatal("CLI recovery changed source")
	}
	if strings.Contains(stdout.String(), root) || strings.Contains(stdout.String(), "private-fixture-secret") || stderr.Len() != 0 {
		t.Fatal("recovery leaked source")
	}
	unknown := filepath.Join(root, "unknown")
	stdout.Reset()
	err = Run(context.Background(), []string{"recover-publication", "--bundle", unknown}, &stdout, &stderr)
	if err == nil || stdout.Len() != 0 || strings.Contains(err.Error(), root) {
		t.Fatal("unknown recovery accepted or leaked path")
	}
}

func TestCommandRecoveryArgumentAndUncertainOutcome(t *testing.T) {
	l, root := source(t)
	for _, flagName := range []string{"--db", "--data-key", "--config", "--archives", "--source-stopped"} {
		args := createArgs(l, filepath.Join(root, "recovered"))
		args[0] = "recover-create"
		for i, v := range args {
			if v == flagName {
				if flagName == "--source-stopped" {
					args = append(args[:i], args[i+1:]...)
				} else {
					args = append(args[:i], args[i+2:]...)
				}
				break
			}
		}
		var stdout, stderr bytes.Buffer
		if err := Run(context.Background(), args, &stdout, &stderr); err == nil || stdout.Len() != 0 {
			t.Fatalf("recover-create accepted missing %s", flagName)
		}
	}
	redacted := operationError{errors.Join(maintenancebundle.ErrPublicationUncertain, errors.New("private-fixture-secret"))}
	if !strings.Contains(redacted.Error(), "recover-publication") || strings.Contains(redacted.Error(), "private-fixture-secret") {
		t.Fatal("uncertain outcome is misleading or leaks input")
	}
}

func TestCommandRejectsThinUpgradeReferenceBundle(t *testing.T) {
	l, root := source(t)
	v1Root := filepath.Join(root, "v1-source")
	if err := os.MkdirAll(v1Root, 0o700); err != nil {
		t.Fatalf("mkdir v1 source: %v", err)
	}
	keyBytes, err := os.ReadFile(l.DataKeyPath)
	if err != nil {
		t.Fatalf("read fixture data key: %v", err)
	}
	if err := os.WriteFile(filepath.Join(v1Root, "data.key"), keyBytes, 0o600); err != nil {
		t.Fatalf("write v1 data.key: %v", err)
	}
	dbBytes, err := os.ReadFile(l.DatabasePath)
	if err != nil {
		t.Fatalf("read fixture db: %v", err)
	}
	if err := os.WriteFile(filepath.Join(v1Root, "usage.sqlite"), dbBytes, 0o600); err != nil {
		t.Fatalf("write v1 usage.sqlite: %v", err)
	}
	thinBundle := filepath.Join(root, "thin-bundle")
	ref := upgrade.ThinDatabaseRef{
		SizeBytes:   int64(len(dbBytes)),
		SHA256:      strings.Repeat("a", 64),
		MinEventID:  1,
		MaxEventID:  1,
		TotalEvents: 1,
		RetainedCounts: map[string]int64{
			"usage event": 1,
		},
	}
	if _, _, err := upgrade.CreateThinReferenceBackup(context.Background(), v1Root, thinBundle, ref); err != nil {
		t.Fatalf("CreateThinReferenceBackup: %v", err)
	}
	dest := filepath.Join(root, "restored-from-thin")
	for _, args := range [][]string{
		{"verify", "--bundle", thinBundle},
		{"restore-new", "--bundle", thinBundle, "--target", dest},
	} {
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), args, &stdout, &stderr)
		if err == nil {
			t.Fatalf("%v unexpectedly succeeded on thin upgrade reference bundle", args)
		}
		if stdout.Len() != 0 {
			t.Fatalf("%v produced stdout on failure: %s", args, stdout.String())
		}
		if !strings.Contains(err.Error(), "thin upgrade reference") || !strings.Contains(err.Error(), "not a standalone database restore bundle") {
			t.Fatalf("%v error = %q, want thin upgrade reference explanation", args, err.Error())
		}
		if strings.Contains(err.Error(), root) {
			t.Fatalf("%v error leaked source root path: %q", args, err.Error())
		}
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("thin bundle restore-new unexpectedly created target dir: %v", err)
	}
}
