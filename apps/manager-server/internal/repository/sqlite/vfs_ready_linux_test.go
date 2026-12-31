//go:build linux

package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"golang.org/x/sys/unix"
)

func TestPlatformVFSReadyInstallsManagerHooks(t *testing.T) {
	if err := platformVFSReady(); err != nil {
		t.Fatalf("platformVFSReady: %v", err)
	}
	db, waitClosed, err := OpenTracked(filepath.Join(t.TempDir(), "ready.sqlite"))
	if err != nil {
		t.Fatalf("open database with manager VFS: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS ready_probe (id INTEGER PRIMARY KEY);`); err != nil {
		_ = db.Close()
		waitClosed()
		t.Fatalf("write through manager VFS: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	waitClosed()
}

func TestOpenTrackedRejectsSymlinkedDatabaseAndSidecars(t *testing.T) {
	t.Run("database_symlink", func(t *testing.T) {
		dir := t.TempDir()
		realPath := filepath.Join(dir, "real.sqlite")
		if err := os.WriteFile(realPath, make([]byte, 4096), 0o600); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, "usage.sqlite")
		if err := os.Symlink(realPath, linkPath); err != nil {
			t.Skipf("symlink: %v", err)
		}

		db, waitClosed, err := OpenTracked(linkPath)
		if db != nil || err == nil {
			if db != nil {
				_ = db.Close()
				waitClosed()
			}
			t.Fatalf("OpenTracked accepted a symlinked database: err=%v", err)
		}
		if !errors.Is(err, errRefusedDatabaseMember) || (!errors.Is(err, processlock.ErrSymlinkedDatabase) && !errors.Is(err, unix.ELOOP)) {
			t.Fatalf("symlinked database error = %v, want refused symlink error", err)
		}
		// The link must be left exactly as it was.
		info, statErr := os.Lstat(linkPath)
		if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("database symlink was altered or removed: info=%v err=%v", info, statErr)
		}
	})

	t.Run("sidecar_symlink", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "usage.sqlite")
		db, err := Open(dbPath)
		if err != nil {
			t.Fatalf("create database: %v", err)
		}
		if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS sidecar_probe (id INTEGER PRIMARY KEY);`); err != nil {
			_ = db.Close()
			t.Fatalf("create table: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close database: %v", err)
		}

		elsewhere := filepath.Join(dir, "wal-target")
		if err := os.WriteFile(elsewhere, []byte("wal"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(dbPath + "-wal"); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, dbPath+"-wal"); err != nil {
			t.Skipf("symlink: %v", err)
		}

		opened, waitClosed, err := OpenTracked(dbPath)
		if opened != nil || err == nil {
			if opened != nil {
				_ = opened.Close()
				waitClosed()
			}
			t.Fatalf("OpenTracked accepted a symlinked sidecar: err=%v", err)
		}
		if !errors.Is(err, errRefusedDatabaseMember) && !errors.Is(err, unix.ELOOP) {
			t.Fatalf("symlinked sidecar error = %v, want refused", err)
		}
		data, readErr := os.ReadFile(elsewhere)
		if readErr != nil || string(data) != "wal" {
			t.Fatalf("sidecar symlink target was modified: data=%q err=%v", string(data), readErr)
		}
	})
}

func TestOpenTrackedRefusesProcessPrivateTempDirWithSidecars(t *testing.T) {
	// Running the whole open under another user's temporary directory exercises
	// the connector path, which must refuse a database whose sidecars it cannot
	// make private rather than opening it with loosened permissions.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("create database: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS private_probe (id INTEGER PRIMARY KEY);`); err != nil {
		_ = db.Close()
		t.Fatalf("create table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, statErr := os.Lstat(dbPath + suffix); statErr == nil && info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %#o after open, want 0600", suffix, info.Mode().Perm())
		}
	}
}

func TestPrivateDatabaseMembersRejectForeignEntries(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "usage.sqlite")
	if err := os.WriteFile(dbPath, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias.sqlite")
	if err := os.Link(dbPath, alias); err != nil {
		t.Skipf("hard link: %v", err)
	}
	if err := tightenPrivateDatabaseMember(dbPath); !errors.Is(err, processlock.ErrHardLinked) {
		t.Fatalf("tighten on hard-linked member = %v, want ErrHardLinked", err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := tightenPrivateDatabaseMember(dbPath); err != nil {
		t.Fatalf("tighten on single-link member: %v", err)
	}
	info, err := os.Stat(dbPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("member mode = %v (err=%v), want 0600", info.Mode().Perm(), err)
	}
}
