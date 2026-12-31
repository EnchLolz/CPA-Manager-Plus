//go:build unix

package backfillreader

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
	"golang.org/x/sys/unix"
)

type peerState struct {
	enforced bool
	allowed  bool
}

type peerContextKey struct{}

func withSocketPeerEnforcement(ctx context.Context, allowed bool) context.Context {
	return context.WithValue(ctx, peerContextKey{}, peerState{enforced: true, allowed: allowed})
}

func connectionContextFor(identity ManagerIdentity) func(context.Context, net.Conn) context.Context {
	return func(ctx context.Context, conn net.Conn) context.Context {
		unixConn, ok := conn.(*net.UnixConn)
		if !ok {
			return withSocketPeerEnforcement(ctx, false)
		}
		allowed := evaluateUnixPeer(unixConn, identity)
		return withSocketPeerEnforcement(ctx, allowed)
	}
}

const (
	backfillReaderReadHeaderTimeout = 10 * time.Second
	backfillReaderReadTimeout       = 30 * time.Second
	backfillReaderWriteTimeout      = 15 * time.Minute
	backfillReaderIdleTimeout       = 2 * time.Minute
	backfillReaderMaxHeaderBytes    = 16 * 1024
)

func newBackfillReaderHTTPServer(svc *Service, identity ManagerIdentity) *http.Server {
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if state, ok := r.Context().Value(peerContextKey{}).(peerState); !ok || !state.enforced || !state.allowed {
			svc.writeError(w, http.StatusForbidden, worker.BackfillReaderCodeSourceUnavailable, "peer credentials not permitted")
			return
		}
		svc.ServeHTTP(w, r)
	})

	return &http.Server{
		Handler:           wrapped,
		ConnContext:       connectionContextFor(identity),
		ReadHeaderTimeout: backfillReaderReadHeaderTimeout,
		ReadTimeout:       backfillReaderReadTimeout,
		WriteTimeout:      backfillReaderWriteTimeout,
		IdleTimeout:       backfillReaderIdleTimeout,
		MaxHeaderBytes:    backfillReaderMaxHeaderBytes,
	}
}

// Serve binds a Unix domain socket at socketPath, enforces peer credentials and
// filesystem permissions for identity, and serves svc until ctx is canceled or
// /v1/retire initiates graceful shutdown.
func Serve(ctx context.Context, socketPath string, svc *Service, identity ManagerIdentity) error {
	if svc == nil {
		return errors.New("backfill_reader_service_required")
	}
	if err := identity.Validate(); err != nil {
		return err
	}
	euid := os.Geteuid()
	egid := os.Getegid()
	isRoot := euid == 0
	if !isRoot && (identity.UID != euid || identity.GID != egid) {
		return errors.New("backfill_reader_requires_root")
	}

	cleaned := filepath.Clean(strings.TrimSpace(socketPath))
	if !filepath.IsAbs(cleaned) {
		return errors.New("backfill_reader_socket_invalid")
	}
	svc.SetSocketPath(cleaned)

	dirMode, sockMode := socketPermissionsForGID(identity.GID)
	if !isRoot {
		dirMode, sockMode = 0o700, 0o600
	}
	dir := filepath.Dir(cleaned)
	if err := validateSocketParentDir(dir); err != nil {
		return err
	}
	if err := checkExistingSocketNotActive(cleaned); err != nil {
		return err
	}
	dirFD, err := ensureSocketDirFor(dir, isRoot)
	if err != nil {
		return err
	}
	defer func() {
		if dirFD >= 0 {
			_ = unix.Close(dirFD)
		}
	}()
	if err := removeStaleSocketIfInactive(cleaned); err != nil {
		return err
	}

	listener, err := net.Listen("unix", cleaned)
	if err != nil {
		return err
	}
	if ul, ok := listener.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	sockID := statSocketIdentity(cleaned)
	defer func() {
		_ = listener.Close()
		removeOwnedSocket(cleaned, sockID)
		_ = svc.Close()
	}()
	if isRoot {
		if err := os.Chown(cleaned, 0, identity.GID); err != nil {
			return err
		}
	}
	if err := os.Chmod(cleaned, sockMode); err != nil {
		return err
	}
	if err := publishSocketDirFD(dirFD, identity.GID, dirMode, isRoot); err != nil {
		return err
	}
	_ = unix.Close(dirFD)
	dirFD = -1

	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()

	var retireOnce sync.Once
	svc.SetOnRetire(func() {
		retireOnce.Do(cancelServe)
	})

	server := newBackfillReaderHTTPServer(svc, identity)
	return serveHTTPOnListener(serveCtx, listener, server)
}

func serveHTTPOnListener(ctx context.Context, listener net.Listener, server *http.Server) error {
	serveDone := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := server.Shutdown(shutdownCtx); err != nil {
				_ = server.Close()
			}
		case <-serveDone:
			return
		}
	}()
	err := server.Serve(listener)
	close(serveDone)
	<-shutdownDone
	if errors.Is(err, http.ErrServerClosed) && ctx.Err() != nil {
		return nil
	}
	return err
}

type socketIdentity struct {
	valid bool
	dev   uint64
	ino   uint64
}

func statSocketIdentity(path string) socketIdentity {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return socketIdentity{}
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return socketIdentity{}
	}
	return socketIdentity{
		valid: true,
		dev:   uint64(st.Dev),
		ino:   uint64(st.Ino),
	}
}

func removeOwnedSocket(path string, expected socketIdentity) {
	if !expected.valid {
		return
	}
	current := statSocketIdentity(path)
	if !current.valid || current.dev != expected.dev || current.ino != expected.ino {
		return
	}
	_ = os.Remove(path)
}

func validateSocketParentDir(dir string) error {
	parent := filepath.Dir(dir)
	if info, err := os.Lstat(parent); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("backfill_reader_socket_parent_invalid")
	}
	return nil
}

func checkExistingSocketNotActive(cleaned string) error {
	dir := filepath.Dir(cleaned)
	dirInfo, dirErr := os.Lstat(dir)
	if dirErr != nil {
		if errors.Is(dirErr, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("backfill_reader_socket_dir_invalid: %w", dirErr)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return errors.New("backfill_reader_socket_dir_invalid")
	}
	info, err := os.Lstat(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New("backfill_reader_socket_occupied")
	}
	if conn, dialErr := net.DialTimeout("unix", cleaned, 100*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		return errors.New("backfill_reader_socket_active")
	}
	return nil
}

func removeStaleSocketIfInactive(cleaned string) error {
	info, err := os.Lstat(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New("backfill_reader_socket_occupied")
	}
	if conn, dialErr := net.DialTimeout("unix", cleaned, 100*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		return errors.New("backfill_reader_socket_active")
	}
	return os.Remove(cleaned)
}

func ensureSocketDirFor(dir string, isRoot bool) (int, error) {
	if err := validateSocketParentDir(dir); err != nil {
		return -1, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return -1, err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("backfill_reader_socket_dir_invalid: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFDIR {
		_ = unix.Close(fd)
		return -1, errors.New("backfill_reader_socket_dir_invalid")
	}
	if isRoot {
		if st.Uid != 0 {
			_ = unix.Close(fd)
			return -1, errors.New("backfill_reader_socket_dir_invalid")
		}
		if err := unix.Fchown(fd, 0, 0); err != nil {
			_ = unix.Close(fd)
			return -1, err
		}
	} else if st.Uid != uint32(os.Geteuid()) {
		_ = unix.Close(fd)
		return -1, errors.New("backfill_reader_socket_dir_invalid")
	}
	if err := unix.Fchmod(fd, 0o700); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func publishSocketDirFD(fd int, managerGID int, dirMode os.FileMode, isRoot bool) error {
	if isRoot {
		if err := unix.Fchown(fd, 0, managerGID); err != nil {
			return err
		}
	}
	return unix.Fchmod(fd, uint32(dirMode.Perm()))
}
