package cpaexport

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

const usageText = `Usage: cpamp export-cpa-management-key (--output PATH | --stdout) [--db-path PATH] [--data-key-path PATH]

Offline, read-only export of the built-in Managed CPA Management Key for disaster
recovery, troubleshooting, migration, or exiting CPAMP management.

Requirements:
  - Stop CPAMP Manager Server before running; this command acquires the Manager
    process lock and refuses to run while the service is active.
  - Specify exactly one output destination: --output PATH (recommended, writes a
    new mode 0600 file atomically) or --stdout (prints only the raw key).
  - Supports only v2 Managed (built-in CPA) installations; External CPA mode,
    uninitialized stores, inconsistent records, and missing/invalid data.key fail closed.
`

type options struct {
	DBPath          string
	DataKeyPath     string
	OutputPath      string
	Stdout          bool
	DBPathSet       bool
	DataKeyPathSet  bool
	OutputFlagSet   bool
}

type dataKeySource struct {
	inlineValue string
	filePath    string
	// secretFileEnv names an explicit *_DATA_KEY_FILE env var whose missing/unreadable
	// file must fail closed rather than silently falling back to data.key.
	secretFileEnv  string
	secretFilePath string
}

// Run executes the offline, read-only `export-cpa-management-key` CLI command.
func Run(ctx context.Context, args []string, stdout io.Writer, stderr io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	opts, err := parseArgs(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if opts.OutputFlagSet {
		if err := validateOutputTargetPreFlight(opts.OutputPath); err != nil {
			return err
		}
	}

	cfg, err := config.LoadForInspection()
	if err != nil {
		return fmt.Errorf("load inspection config: %w", err)
	}

	dbPath := opts.DBPath
	if dbPath == "" {
		dbPath = strings.TrimSpace(cfg.DBPath)
	}
	if dbPath == "" {
		return errors.New("SQLite database path is empty; pass --db-path")
	}

	// Refuse a missing database before touching any lock path so this read-only
	// command never creates parent directories or an empty .manager.lock file.
	if _, statErr := os.Lstat(dbPath); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("SQLite database not found at %s", dbPath)
		}
		return fmt.Errorf("inspect SQLite database %s: %w", dbPath, statErr)
	}

	databaseLock, err := acquireExportLock(dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = databaseLock.Close() }()
	lockedDBPath := databaseLock.DatabasePath()

	keySrc := resolveDataKeySource(cfg, opts, lockedDBPath)
	preservedDataKey := keySrc.filePath
	if preservedDataKey == "" && keySrc.secretFilePath != "" {
		preservedDataKey = keySrc.secretFilePath
	}

	if err := upgradeservice.ValidatePreservedScratchDir("", upgradeservice.PreservedSource{
		Database: lockedDBPath,
		DataKey:  preservedDataKey,
	}); err != nil {
		return fmt.Errorf("validate read-only snapshot scratch directory: %w", err)
	}

	snap, err := upgradeservice.OpenFencedSnapshot(ctx, lockedDBPath, "", databaseLock)
	if err != nil {
		return fmt.Errorf("open read-only SQLite snapshot: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = snap.Close()
		}
	}()

	var cachedProtector *security.Protector
	loadProtector := func() (*security.Protector, error) {
		if cachedProtector != nil {
			return cachedProtector, nil
		}
		p, loadErr := keySrc.loadProtector()
		if loadErr != nil {
			return nil, loadErr
		}
		cachedProtector = p
		return p, nil
	}

	managementKey, err := extractManagedKey(ctx, snap.DB(), loadProtector)
	if err != nil {
		return err
	}

	closed = true
	if closeErr := snap.Close(); closeErr != nil {
		return fmt.Errorf("verify read-only SQLite snapshot stability: %w", closeErr)
	}
	if lockErr := databaseLock.Validate(); lockErr != nil {
		return fmt.Errorf("verify Manager process lock stability: %w", lockErr)
	}

	if opts.Stdout {
		if _, err := fmt.Fprintf(stdout, "%s\n", managementKey); err != nil {
			return fmt.Errorf("write CPA management key to stdout: %w", err)
		}
		return nil
	}

	payload := []byte(managementKey + "\n")
	defer zeroBytes(payload)

	if err := writePrivateOutputFile(opts.OutputPath, payload); err != nil {
		return err
	}

	preservedDirs := []string{filepath.Dir(lockedDBPath)}
	if preservedDataKey != "" {
		preservedDirs = append(preservedDirs, filepath.Dir(preservedDataKey))
	}
	if outputInsidePreservedDir(opts.OutputPath, preservedDirs...) {
		_, _ = fmt.Fprintln(stderr, "Warning: output file is inside the Manager data or data.key directory; move or remove it promptly so plaintext credentials are not captured by directory backups.")
	}
	_, _ = fmt.Fprintf(stdout, "Exported Managed CPA Management Key to %s (%s).\n", opts.OutputPath, exportedFileSecurityLabel())
	return nil
}

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var opts options
	fs := flag.NewFlagSet("export-cpa-management-key", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opts.DBPath, "db-path", "", "SQLite database path")
	fs.StringVar(&opts.DataKeyPath, "data-key-path", "", "data.key file path (overrides environment data key variables)")
	fs.StringVar(&opts.OutputPath, "output", "", "write exported key to a new mode 0600 private file (mutually exclusive with --stdout)")
	fs.BoolVar(&opts.Stdout, "stdout", false, "write only the raw exported key to stdout (mutually exclusive with --output)")
	fs.Usage = func() {
		_, _ = io.WriteString(stderr, usageText)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "db-path":
			opts.DBPathSet = true
		case "data-key-path":
			opts.DataKeyPathSet = true
		case "output":
			opts.OutputFlagSet = true
		}
	})

	opts.DBPath = strings.TrimSpace(opts.DBPath)
	opts.DataKeyPath = strings.TrimSpace(opts.DataKeyPath)
	opts.OutputPath = strings.TrimSpace(opts.OutputPath)

	if opts.DBPathSet && opts.DBPath == "" {
		return options{}, errors.New("--db-path cannot be empty")
	}
	if opts.DataKeyPathSet && opts.DataKeyPath == "" {
		return options{}, errors.New("--data-key-path cannot be empty")
	}
	if opts.OutputFlagSet && opts.OutputPath == "" {
		return options{}, errors.New("--output path cannot be empty")
	}
	if opts.OutputFlagSet && opts.Stdout {
		return options{}, errors.New("--output and --stdout are mutually exclusive; specify exactly one")
	}
	if !opts.OutputFlagSet && !opts.Stdout {
		return options{}, errors.New("an explicit output destination is required: specify either --output PATH or --stdout")
	}
	return opts, nil
}

func resolveDataKeySource(cfg config.Config, opts options, lockedDBPath string) dataKeySource {
	if opts.DataKeyPathSet {
		return dataKeySource{filePath: opts.DataKeyPath}
	}
	if val := strings.TrimSpace(os.Getenv("CPAMP_DATA_KEY")); val != "" {
		return dataKeySource{inlineValue: val}
	}
	if path := strings.TrimSpace(os.Getenv("CPAMP_DATA_KEY_FILE")); path != "" {
		return dataKeySource{secretFileEnv: "CPAMP_DATA_KEY_FILE", secretFilePath: path}
	}
	if val := strings.TrimSpace(os.Getenv("CPA_MANAGER_DATA_KEY")); val != "" {
		return dataKeySource{inlineValue: val}
	}
	if path := strings.TrimSpace(os.Getenv("CPA_MANAGER_DATA_KEY_FILE")); path != "" {
		return dataKeySource{secretFileEnv: "CPA_MANAGER_DATA_KEY_FILE", secretFilePath: path}
	}
	if val := strings.TrimSpace(cfg.DataKey); val != "" {
		return dataKeySource{
			inlineValue:    val,
			secretFilePath: strings.TrimSpace(cfg.DataKeySourceFile),
		}
	}
	if envPath := strings.TrimSpace(config.EnvDataKeyPath()); envPath != "" {
		return dataKeySource{filePath: envPath}
	}
	if opts.DBPathSet {
		return dataKeySource{filePath: filepath.Join(filepath.Dir(lockedDBPath), "data.key")}
	}
	if cfgPath := strings.TrimSpace(cfg.DataKeyPath); cfgPath != "" {
		return dataKeySource{filePath: cfgPath}
	}
	return dataKeySource{filePath: filepath.Join(filepath.Dir(lockedDBPath), "data.key")}
}

func (s dataKeySource) loadProtector() (*security.Protector, error) {
	if s.secretFileEnv != "" {
		data, err := os.ReadFile(s.secretFilePath)
		if err != nil {
			return nil, fmt.Errorf("read data key from %s (%s): %w", s.secretFileEnv, s.secretFilePath, err)
		}
		raw := strings.TrimSpace(string(data))
		zeroBytes(data)
		if raw == "" {
			return nil, fmt.Errorf("data key file configured by %s (%s) is empty", s.secretFileEnv, s.secretFilePath)
		}
		key, err := security.LoadExistingDataKey(raw, "")
		if err != nil {
			return nil, fmt.Errorf("parse data key from %s: %w", s.secretFileEnv, err)
		}
		defer zeroBytes(key)
		return security.NewProtector(key)
	}
	if s.inlineValue != "" {
		key, err := security.LoadExistingDataKey(s.inlineValue, "")
		if err != nil {
			return nil, fmt.Errorf("load data key from environment/config: %w", err)
		}
		defer zeroBytes(key)
		return security.NewProtector(key)
	}
	if s.filePath == "" {
		return nil, errors.New("data key path is empty; pass --data-key-path or configure CPAMP_DATA_KEY")
	}
	key, err := security.LoadExistingDataKey("", s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("data key file not found at %s (offline export never generates a new key): %w", s.filePath, err)
		}
		return nil, fmt.Errorf("load existing data key: %w", err)
	}
	defer zeroBytes(key)
	return security.NewProtector(key)
}

// acquireExportLock takes the exclusive Manager process lock. When an existing
// .manager.lock marker is present (normal stopped v2 deployments), it acquires
// the exclusive lock through a read-only descriptor so even read-only mounts
// work without modifying /data. When no lock marker exists (such as a standalone
// restored snapshot directory), it falls back to processlock.Acquire so concurrent
// Manager startup is still fenced and read-only filesystem errors are classified
// accurately.
func acquireExportLock(dbPath string) (*processlock.Lock, error) {
	lock, err := processlock.AcquireExistingReadOnly(dbPath)
	if err == nil {
		return lock, nil
	}
	if errors.Is(err, processlock.ErrNoExistingLock) {
		lock, err = processlock.Acquire(dbPath)
		if err == nil {
			return lock, nil
		}
	}
	return nil, classifyLockError(err)
}

func classifyLockError(err error) error {
	if errors.Is(err, processlock.ErrLocked) {
		return fmt.Errorf("acquire CPA management key export lock; stop Manager Server and retry: %w", err)
	}
	return fmt.Errorf("acquire CPA management key export lock (%s): %w", offlineLockFault(err), err)
}

func offlineLockFault(err error) string {
	switch processlock.ClassifyError(err) {
	case processlock.LockErrorPermissionDenied:
		return "permission denied opening the database or its ownership lock file"
	case processlock.LockErrorInvalid:
		return "the database or its ownership lock file failed symlink, hardlink, or regular-file validation"
	case processlock.LockErrorReadOnly:
		return "the data filesystem is read-only"
	case processlock.LockErrorUnsupported:
		return "the data filesystem does not support advisory file locking"
	case processlock.LockErrorNotFound:
		return "the database ownership lock file is missing"
	default:
		return "database ownership lock error"
	}
}

func zeroBytes(buf []byte) {
	for i := range buf {
		buf[i] = 0
	}
}
