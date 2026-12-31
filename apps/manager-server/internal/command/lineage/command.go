package lineage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/processlock"
	credentiallineagerepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	credentiallineagesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
	_ "modernc.org/sqlite"
)

// ErrUsage marks invalid CLI usage (missing subcommand, conflicting flags, or invalid arguments).
var ErrUsage = errors.New("lineage: usage")

// ErrPartialFailure means a batch report was written, but some candidates failed.
var ErrPartialFailure = errors.New("lineage: batch partially failed")

var errIneligibleDB = errors.New("lineage: database is ineligible")

// ExitCode distinguishes operator refusals from usage and environment failures.
func ExitCode(err error) int {
	if err == nil || IsHelp(err) {
		return 0
	}
	if errors.Is(err, ErrUsage) {
		return 2
	}
	for _, refusal := range []error{
		ErrPartialFailure, errIneligibleDB, processlock.ErrLocked,
		domain.ErrInvalidLineage, domain.ErrSelfLink, domain.ErrLineageCycle,
		domain.ErrLineageConflict, domain.ErrLineageAmbiguous, domain.ErrLineageNotFound,
		domain.ErrCandidateIneligible,
	} {
		if errors.Is(err, refusal) {
			return 1
		}
	}
	return 2
}

// IsHelp reports whether err was produced by -h / --help flag parsing.
func IsHelp(err error) bool {
	return errors.Is(err, flag.ErrHelp)
}

// Run executes cpamp lineage subcommands.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) (runErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	output := &lineageOutputWriter{Writer: stdout}
	stdout = output
	defer func() {
		if output.err != nil {
			runErr = fmt.Errorf("write lineage output: %w", output.err)
		}
	}()
	if len(args) == 0 {
		writeUsage(stderr)
		return fmt.Errorf("%w: subcommand is required (discover, link, list, rebind, unlink, history)", ErrUsage)
	}

	switch args[0] {
	case "history":
		return runHistory(ctx, args[1:], stdout, stderr)
	case "discover":
		return runDiscover(ctx, args[1:], stdout, stderr)
	case "link":
		return runLink(ctx, args[1:], stdout, stderr)
	case "list":
		return runList(ctx, args[1:], stdout, stderr)
	case "rebind":
		return runRebind(ctx, args[1:], stdout, stderr)
	case "unlink":
		return runUnlink(ctx, args[1:], stdout, stderr)
	case "help":
		return runHelp(args[1:], stdout, stderr)
	default:
		if strings.HasPrefix(args[0], "-") {
			fs := flag.NewFlagSet("lineage", flag.ContinueOnError)
			fs.SetOutput(stderr)
			fs.Usage = func() { writeUsage(stderr) }
			if err := parseFlags(fs, args); err != nil {
				return err
			}
			writeUsage(stderr)
			return fmt.Errorf("%w: subcommand is required (discover, link, list, rebind, unlink, history)", ErrUsage)
		}
		writeUsage(stderr)
		return fmt.Errorf("%w: unknown subcommand %q", ErrUsage, args[0])
	}
}

// Preserve write failures even when a text renderer writes multiple lines.
type lineageOutputWriter struct {
	io.Writer
	err error
}

func (w *lineageOutputWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.Writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, err
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if err == nil || IsHelp(err) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUsage, err)
}

func runHelp(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		writeUsage(stdout)
		return nil
	}
	if len(args) > 1 {
		writeUsage(stderr)
		return fmt.Errorf("%w: help accepts at most one subcommand name", ErrUsage)
	}
	switch args[0] {
	case "history":
		writeHistoryUsage(stdout)
		return nil
	case "discover":
		writeDiscoverUsage(stdout)
		return nil
	case "link":
		writeLinkUsage(stdout)
		return nil
	case "list":
		writeListUsage(stdout)
		return nil
	case "rebind":
		writeRebindUsage(stdout)
		return nil
	case "unlink":
		writeUnlinkUsage(stdout)
		return nil
	default:
		writeUsage(stderr)
		return fmt.Errorf("%w: unknown subcommand %q", ErrUsage, args[0])
	}
}

func writeUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: cpamp lineage <subcommand> [flags]")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  history  List history-only candidates or revoke a decision offline (--revoke ID --revision N).")
	_, _ = fmt.Fprintln(w, "  discover [--db-path PATH | --target DIR] [--provider P] [--file NAME] [--include-ineligible] [--json]")
	_, _ = fmt.Fprintln(w, "           Inspect credential lineage candidates read-only (safe while Manager Server is running).")
	_, _ = fmt.Fprintln(w, "  link     [--db-path PATH | --target DIR] [--provider P --old-auth-index IDX --old-file NAME --new-auth-index IDX --new-file NAME]")
	_, _ = fmt.Fprintln(w, "           [--all-eligible --yes [--min-confidence high|medium]] [--reason CODE] [--json]")
	_, _ = fmt.Fprintln(w, "           Confirm one candidate pair or all eligible candidates (requires stopped Manager Server).")
	_, _ = fmt.Fprintln(w, "  list     [--db-path PATH | --target DIR] [--status active|revoked|all] [--provider P] [--provenance upgrade_verified|operator_confirmed] [--json]")
	_, _ = fmt.Fprintln(w, "           List recorded credential lineage links read-only (safe while Manager Server is running).")
	_, _ = fmt.Fprintln(w, "  rebind   [--db-path PATH | --target DIR] [--dry-run] [--json]")
	_, _ = fmt.Fprintln(w, "           Preview runtime state changes read-only, or apply them with Manager Server stopped.")
	_, _ = fmt.Fprintln(w, "  unlink   [--db-path PATH | --target DIR] --key LINEAGE_KEY [--reason CODE] [--json]")
	_, _ = fmt.Fprintln(w, "           Revoke an active credential lineage link (requires stopped Manager Server).")
}

func writeDiscoverUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: cpamp lineage discover [--db-path PATH | --target DIR] [--provider P] [--file NAME] [--include-ineligible] [--json]")
	_, _ = fmt.Fprintln(w, "Inspect historical/new credential lineage candidates strictly read-only.")
}

func writeLinkUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: cpamp lineage link [--db-path PATH | --target DIR] [--provider P --old-auth-index IDX --old-file NAME --new-auth-index IDX --new-file NAME] [--all-eligible --yes [--min-confidence high|medium]] [--reason CODE] [--json]")
	_, _ = fmt.Fprintln(w, "Stop Manager Server before running this write command.")
}

func writeListUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: cpamp lineage list [--db-path PATH | --target DIR] [--status active|revoked|all] [--provider P] [--provenance upgrade_verified|operator_confirmed] [--json]")
	_, _ = fmt.Fprintln(w, "List recorded credential lineage links strictly read-only.")
}
func writeRebindUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: cpamp lineage rebind [--db-path PATH | --target DIR] [--dry-run] [--json]")
	_, _ = fmt.Fprintln(w, "Preview read-only with --dry-run; stop Manager Server before applying changes.")
}

func writeUnlinkUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: cpamp lineage unlink [--db-path PATH | --target DIR] --key LINEAGE_KEY [--reason CODE] [--json]")
	_, _ = fmt.Fprintln(w, "Stop Manager Server before running this write command.")
}

type discoverCandidateJSON struct {
	domain.DiscoveryCandidate
	OldFirstSeenUTC     string `json:"oldFirstSeenUtc,omitempty"`
	OldLastSeenUTC      string `json:"oldLastSeenUtc,omitempty"`
	NewFirstSeenUTC     string `json:"newFirstSeenUtc,omitempty"`
	NewLastSeenUTC      string `json:"newLastSeenUtc,omitempty"`
	BindingFirstSeenUTC string `json:"bindingFirstSeenUtc,omitempty"`
}

type discoverOutput struct {
	DatabasePath       string                  `json:"databasePath"`
	SchemaInitialized  bool                    `json:"schemaInitialized"`
	IncludeIneligible  bool                    `json:"includeIneligible"`
	TotalCount         int                     `json:"totalCount"`
	EligibleCount      int                     `json:"eligibleCount"`
	IneligibleCount    int                     `json:"ineligibleCount"`
	AlreadyLinkedCount int                     `json:"alreadyLinkedCount"`
	Candidates         []discoverCandidateJSON `json:"candidates"`
}

type lineageLinkJSON struct {
	domain.LineageLink
	ValidFromUTC  string `json:"validFromUtc,omitempty"`
	ValidUntilUTC string `json:"validUntilUtc,omitempty"`
	CreatedAtUTC  string `json:"createdAtUtc,omitempty"`
	UpdatedAtUTC  string `json:"updatedAtUtc,omitempty"`
	RevokedAtUTC  string `json:"revokedAtUtc,omitempty"`
}

type listOutput struct {
	DatabasePath      string            `json:"databasePath"`
	StatusFilter      string            `json:"statusFilter"`
	SchemaInitialized bool              `json:"schemaInitialized"`
	Count             int               `json:"count"`
	Links             []lineageLinkJSON `json:"links"`
}

type linkSingleOutput struct {
	Mode         string          `json:"mode"`
	DatabasePath string          `json:"databasePath"`
	Created      bool            `json:"created"`
	Link         lineageLinkJSON `json:"link"`
}

type linkBatchOutput struct {
	Mode          string `json:"mode"`
	DatabasePath  string `json:"databasePath"`
	MinConfidence string `json:"minConfidence"`
	domain.ConfirmAllReport
}

type unlinkOutput struct {
	DatabasePath string          `json:"databasePath"`
	Link         lineageLinkJSON `json:"link"`
}
type rebindOutput struct {
	DatabasePath string `json:"databasePath"`
	Status       string `json:"status"`
	domain.RebindRuntimeStateReport
}

func runDiscover(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lineage discover", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPathFlag := fs.String("db-path", "", "SQLite database path; defaults to Manager Server config")
	targetFlag := fs.String("target", "", "v2 data directory containing usage.sqlite")
	providerFlag := fs.String("provider", "", "filter by provider (e.g. antigravity, codex, workbuddy)")
	fileFlag := fs.String("file", "", "filter by physical auth filename")
	includeIneligible := fs.Bool("include-ineligible", true, "include blocked/ineligible candidates with block reasons")
	asJSON := fs.Bool("json", false, "output structured JSON")
	fs.Usage = func() {
		writeDiscoverUsage(stderr)
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: unexpected positional argument %q", ErrUsage, fs.Arg(0))
	}

	dbPath, err := resolveDBTarget(fs, *dbPathFlag, *targetFlag)
	if err != nil {
		return err
	}

	opts := domain.DiscoveryOptions{
		Provider:     strings.TrimSpace(*providerFlag),
		FileName:     strings.TrimSpace(*fileFlag),
		OnlyEligible: !*includeIneligible,
	}

	var candidates []domain.DiscoveryCandidate
	var schemaInitialized bool
	if err := withReadOnlyDB(ctx, dbPath, func(db *sql.DB) error {
		if err := validateV2ManagerDB(ctx, db, dbPath); err != nil {
			return err
		}
		var err error
		schemaInitialized, err = tableExists(ctx, db, "upgrade_credential_lineage_links")
		if err != nil {
			return err
		}
		svc := credentiallineagesvc.New(credentiallineagerepo.New(db), nil)
		found, discoverErr := svc.Discover(ctx, opts)
		if discoverErr != nil {
			return discoverErr
		}
		candidates = found
		return nil
	}); err != nil {
		return err
	}

	out := buildDiscoverOutput(dbPath, *includeIneligible, candidates)
	out.SchemaInitialized = schemaInitialized
	if *asJSON {
		return writeJSON(stdout, out)
	}
	return writeDiscoverText(stdout, out)
}

func runLink(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lineage link", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPathFlag := fs.String("db-path", "", "SQLite database path; defaults to Manager Server config")
	targetFlag := fs.String("target", "", "v2 data directory containing usage.sqlite")
	providerFlag := fs.String("provider", "", "provider name for single-pair confirmation")
	oldAuthIdxFlag := fs.String("old-auth-index", "", "historical auth_index for single-pair confirmation")
	oldFileFlag := fs.String("old-file", "", "historical auth_file_snapshot for single-pair confirmation")
	newAuthIdxFlag := fs.String("new-auth-index", "", "active v2 auth_index for single-pair confirmation")
	newFileFlag := fs.String("new-file", "", "active v2 physical filename for single-pair confirmation")
	allEligible := fs.Bool("all-eligible", false, "confirm all currently eligible unlinked candidates")
	yesFlag := fs.Bool("yes", false, "explicit confirmation required with --all-eligible")
	minConfidenceFlag := fs.String("min-confidence", domain.ConfidenceHigh, "minimum confidence threshold for --all-eligible: high or medium")
	reasonFlag := fs.String("reason", "operator_confirmed", "confirmation reason code (lowercase letters, digits, underscores, dots, or hyphens)")
	asJSON := fs.Bool("json", false, "output structured JSON")
	fs.Usage = func() {
		writeLinkUsage(stderr)
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: unexpected positional argument %q", ErrUsage, fs.Arg(0))
	}

	dbPath, err := resolveDBTarget(fs, *dbPathFlag, *targetFlag)
	if err != nil {
		return err
	}

	singleFlagsSet := flagWasSet(fs, "provider") ||
		flagWasSet(fs, "old-auth-index") ||
		flagWasSet(fs, "old-file") ||
		flagWasSet(fs, "new-auth-index") ||
		flagWasSet(fs, "new-file")

	reason := *reasonFlag

	if *allEligible {
		if singleFlagsSet {
			return fmt.Errorf("%w: cannot mix single-pair flags (--provider, --old-auth-index, --old-file, --new-auth-index, --new-file) with --all-eligible", ErrUsage)
		}
		if !*yesFlag {
			return fmt.Errorf("%w: refusing --all-eligible without --yes; re-run with --all-eligible --yes", ErrUsage)
		}
		minConf := strings.ToLower(strings.TrimSpace(*minConfidenceFlag))
		if minConf == "" {
			minConf = domain.ConfidenceHigh
		}
		if minConf != domain.ConfidenceHigh && minConf != domain.ConfidenceMedium {
			return fmt.Errorf("%w: --min-confidence must be %q or %q (got %q)", ErrUsage, domain.ConfidenceHigh, domain.ConfidenceMedium, *minConfidenceFlag)
		}

		var report domain.ConfirmAllReport
		var lockedPath string
		if err := withWritableDB(ctx, dbPath, "lineage link", func(db *sql.DB, canonicalPath string) error {
			lockedPath = canonicalPath
			svc := credentiallineagesvc.New(credentiallineagerepo.New(db), nil)
			var confirmErr error
			report, confirmErr = svc.ConfirmAllEligible(ctx, domain.DiscoveryOptions{}, minConf, reason)
			return confirmErr
		}); err != nil {
			return err
		}

		out := linkBatchOutput{
			Mode:             "batch",
			DatabasePath:     lockedPath,
			MinConfidence:    minConf,
			ConfirmAllReport: report,
		}
		return writeLinkBatchReport(stdout, *asJSON, out)
	}

	if flagWasSet(fs, "yes") {
		return fmt.Errorf("%w: --yes is only valid with --all-eligible", ErrUsage)
	}
	if flagWasSet(fs, "min-confidence") {
		return fmt.Errorf("%w: --min-confidence is only valid with --all-eligible", ErrUsage)
	}

	req := domain.ConfirmLinkRequest{
		Provider:     strings.TrimSpace(*providerFlag),
		OldAuthIndex: strings.TrimSpace(*oldAuthIdxFlag),
		OldFileName:  strings.TrimSpace(*oldFileFlag),
		NewAuthIndex: strings.TrimSpace(*newAuthIdxFlag),
		NewFileName:  strings.TrimSpace(*newFileFlag),
		Reason:       reason,
	}
	if !singleFlagsSet {
		return fmt.Errorf("%w: specify either single-pair flags (--provider, --old-auth-index, --old-file, --new-auth-index, --new-file) or --all-eligible --yes", ErrUsage)
	}
	var missing []string
	if req.Provider == "" {
		missing = append(missing, "--provider")
	}
	if req.OldAuthIndex == "" {
		missing = append(missing, "--old-auth-index")
	}
	if req.OldFileName == "" {
		missing = append(missing, "--old-file")
	}
	if req.NewAuthIndex == "" {
		missing = append(missing, "--new-auth-index")
	}
	if req.NewFileName == "" {
		missing = append(missing, "--new-file")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: single-pair mode requires %s", ErrUsage, strings.Join(missing, ", "))
	}

	var saved domain.LineageLink
	var created bool
	var lockedPath string
	if err := withWritableDB(ctx, dbPath, "lineage link", func(db *sql.DB, canonicalPath string) error {
		lockedPath = canonicalPath
		svc := credentiallineagesvc.New(credentiallineagerepo.New(db), nil)
		var confirmErr error
		saved, created, confirmErr = svc.ConfirmLink(ctx, req)
		return confirmErr
	}); err != nil {
		return err
	}

	out := linkSingleOutput{
		Mode:         "single",
		DatabasePath: lockedPath,
		Created:      created,
		Link:         toLineageLinkJSON(saved),
	}
	if *asJSON {
		return writeJSON(stdout, out)
	}
	return writeLinkSingleText(stdout, out)
}

func writeLinkBatchReport(w io.Writer, asJSON bool, out linkBatchOutput) error {
	var err error
	if asJSON {
		err = writeJSON(w, out)
	} else {
		err = writeLinkBatchText(w, out)
	}
	if err != nil {
		return err
	}
	if out.FailedCount > 0 {
		return fmt.Errorf("%w: %d candidate(s) failed", ErrPartialFailure, out.FailedCount)
	}
	return nil
}

func runList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lineage list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPathFlag := fs.String("db-path", "", "SQLite database path; defaults to Manager Server config")
	targetFlag := fs.String("target", "", "v2 data directory containing usage.sqlite")
	statusFlag := fs.String("status", "all", "filter by status: active, revoked, or all")
	providerFlag := fs.String("provider", "", "filter by provider")
	provenanceFlag := fs.String("provenance", "", "filter by provenance: upgrade_verified or operator_confirmed")
	asJSON := fs.Bool("json", false, "output structured JSON")
	fs.Usage = func() {
		writeListUsage(stderr)
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: unexpected positional argument %q", ErrUsage, fs.Arg(0))
	}

	dbPath, err := resolveDBTarget(fs, *dbPathFlag, *targetFlag)
	if err != nil {
		return err
	}

	rawStatus := strings.ToLower(strings.TrimSpace(*statusFlag))
	var statusFilter domain.LinkStatus
	switch rawStatus {
	case "", "all":
		rawStatus = "all"
		statusFilter = ""
	case string(domain.LinkStatusActive):
		statusFilter = domain.LinkStatusActive
	case string(domain.LinkStatusRevoked):
		statusFilter = domain.LinkStatusRevoked
	default:
		return fmt.Errorf("%w: --status must be active, revoked, or all (got %q)", ErrUsage, *statusFlag)
	}

	rawProv := strings.ToLower(strings.TrimSpace(*provenanceFlag))
	var provFilter domain.ProvenanceKind
	switch rawProv {
	case "":
		provFilter = ""
	case string(domain.ProvenanceUpgradeVerified):
		provFilter = domain.ProvenanceUpgradeVerified
	case string(domain.ProvenanceOperatorConfirmed):
		provFilter = domain.ProvenanceOperatorConfirmed
	default:
		return fmt.Errorf("%w: --provenance must be %s or %s (got %q)",
			ErrUsage, domain.ProvenanceUpgradeVerified, domain.ProvenanceOperatorConfirmed, *provenanceFlag)
	}

	filter := domain.ListFilter{
		Provider:       strings.TrimSpace(*providerFlag),
		Status:         statusFilter,
		ProvenanceKind: provFilter,
	}

	var links []domain.LineageLink
	schemaInitialized := true
	if err := withReadOnlyDB(ctx, dbPath, func(db *sql.DB) error {
		if err := validateManagerDB(ctx, db, dbPath); err != nil {
			return err
		}
		exists, existsErr := tableExists(ctx, db, "upgrade_credential_lineage_links")
		if existsErr != nil {
			return existsErr
		}
		if !exists {
			schemaInitialized = false
			links = nil
			return nil
		}
		svc := credentiallineagesvc.New(credentiallineagerepo.New(db), nil)
		found, listErr := svc.List(ctx, filter)
		if listErr != nil {
			return listErr
		}
		links = found
		return nil
	}); err != nil {
		return err
	}

	linkViews := make([]lineageLinkJSON, 0, len(links))
	for _, link := range links {
		linkViews = append(linkViews, toLineageLinkJSON(link))
	}
	out := listOutput{
		DatabasePath:      dbPath,
		StatusFilter:      rawStatus,
		SchemaInitialized: schemaInitialized,
		Count:             len(linkViews),
		Links:             linkViews,
	}
	if *asJSON {
		return writeJSON(stdout, out)
	}
	return writeListText(stdout, out)
}

func runRebind(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lineage rebind", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPathFlag := fs.String("db-path", "", "SQLite database path; defaults to Manager Server config")
	targetFlag := fs.String("target", "", "v2 data directory containing usage.sqlite")
	dryRun := fs.Bool("dry-run", false, "preview changes read-only")
	asJSON := fs.Bool("json", false, "output structured JSON")
	fs.Usage = func() {
		writeRebindUsage(stderr)
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: unexpected positional argument %q", ErrUsage, fs.Arg(0))
	}
	dbPath, err := resolveDBTarget(fs, *dbPathFlag, *targetFlag)
	if err != nil {
		return err
	}
	var report domain.RebindRuntimeStateReport
	run := func(db *sql.DB) error {
		svc := credentiallineagesvc.New(credentiallineagerepo.New(db), nil)
		var rebindErr error
		report, rebindErr = svc.RebindRuntimeState(ctx, domain.RebindRuntimeStateOptions{DryRun: *dryRun})
		return rebindErr
	}
	if *dryRun {
		err = withReadOnlyDB(ctx, dbPath, func(db *sql.DB) error {
			if err := validateV2ManagerDB(ctx, db, dbPath); err != nil {
				return err
			}
			return run(db)
		})
	} else {
		err = withWritableDB(ctx, dbPath, "lineage rebind", func(db *sql.DB, canonicalPath string) error {
			dbPath = canonicalPath
			return run(db)
		})
	}
	if err != nil {
		return err
	}
	if report.Items == nil {
		report.Items = []domain.RuntimeRebindItem{}
	}
	out := rebindOutput{DatabasePath: dbPath, Status: report.Status(), RebindRuntimeStateReport: report}
	if *asJSON {
		return writeJSON(stdout, out)
	}
	return writeRebindText(stdout, out)
}

func writeRebindText(w io.Writer, out rebindOutput) error {
	if _, err := fmt.Fprintf(w, "Database: %s\n", out.DatabasePath); err != nil {
		return err
	}
	mode := "apply"
	if out.DryRun {
		mode = "dry-run"
	}
	if _, err := fmt.Fprintf(w, "Status: %s | Mode: %s | Schema initialized: %t\nLinks evaluated: %d | Rebound: %d | Merged: %d | Skipped: %d (pending delete: %d, conflict: %d, legacy index: %d, identity mismatch: %d)\n", out.Status, mode, out.SchemaInitialized, out.EvaluatedLinks, out.ReboundCount, out.MergedCount, out.SkippedCount, out.SkippedPendingDeleteCount, out.SkippedConflictCount, out.SkippedLegacyIndexCount, out.SkippedIdentityMismatchCount); err != nil {
		return err
	}
	if len(out.Items) == 0 {
		_, err := fmt.Fprintln(w, "No runtime state changes.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "LINEAGE\tTABLE\tOUTCOME\tPROVIDER\tOLD_INDEX\tNEW_INDEX\tROWS\tREASON")
	for _, item := range out.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", item.LineageKey, item.TargetTable, item.Outcome, item.Provider, item.OldAuthIndex, item.NewAuthIndex, item.AffectedRows, dashIfEmpty(item.Reason))
	}
	return tw.Flush()
}

func runUnlink(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lineage unlink", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPathFlag := fs.String("db-path", "", "SQLite database path; defaults to Manager Server config")
	targetFlag := fs.String("target", "", "v2 data directory containing usage.sqlite")
	keyFlag := fs.String("key", "", "lineage_key of the credential lineage link to revoke (required)")
	reasonFlag := fs.String("reason", "operator_revoked", "revocation reason code (lowercase letters, digits, underscores, dots, or hyphens)")
	asJSON := fs.Bool("json", false, "output structured JSON")
	fs.Usage = func() {
		writeUnlinkUsage(stderr)
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: unexpected positional argument %q", ErrUsage, fs.Arg(0))
	}

	dbPath, err := resolveDBTarget(fs, *dbPathFlag, *targetFlag)
	if err != nil {
		return err
	}

	key := strings.TrimSpace(*keyFlag)
	if key == "" {
		return fmt.Errorf("%w: --key is required", ErrUsage)
	}
	reason := *reasonFlag

	var revoked domain.LineageLink
	var lockedPath string
	if err := withWritableDB(ctx, dbPath, "lineage unlink", func(db *sql.DB, canonicalPath string) error {
		lockedPath = canonicalPath
		svc := credentiallineagesvc.New(credentiallineagerepo.New(db), nil)
		var unlinkErr error
		revoked, unlinkErr = svc.Unlink(ctx, key, reason)
		return unlinkErr
	}); err != nil {
		return err
	}

	out := unlinkOutput{
		DatabasePath: lockedPath,
		Link:         toLineageLinkJSON(revoked),
	}
	if *asJSON {
		return writeJSON(stdout, out)
	}
	return writeUnlinkText(stdout, out)
}

func resolveDBTarget(fs *flag.FlagSet, dbPathFlag, targetFlag string) (string, error) {
	dbSet := flagWasSet(fs, "db-path")
	targetSet := flagWasSet(fs, "target")
	if dbSet && targetSet {
		return "", fmt.Errorf("%w: --db-path and --target cannot both be set", ErrUsage)
	}
	if dbSet {
		trimmed := strings.TrimSpace(dbPathFlag)
		if trimmed == "" {
			return "", fmt.Errorf("%w: --db-path must not be empty", ErrUsage)
		}
		return trimmed, nil
	}
	if targetSet {
		trimmed := strings.TrimSpace(targetFlag)
		if trimmed == "" {
			return "", fmt.Errorf("%w: --target must not be empty", ErrUsage)
		}
		if info, err := os.Stat(trimmed); err == nil && !info.IsDir() {
			return "", fmt.Errorf("%w: --target %q is not a directory", ErrUsage, trimmed)
		}
		return filepath.Join(trimmed, "usage.sqlite"), nil
	}
	cfg, err := config.LoadWithoutCreatingDefault()
	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}
	trimmed := strings.TrimSpace(cfg.DBPath)
	if trimmed == "" {
		return "", fmt.Errorf("%w: SQLite database path is empty; pass --db-path or --target", ErrUsage)
	}
	return trimmed, nil
}

func validateDatabaseReadable(dbPath string) error {
	info, err := os.Lstat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("SQLite database not found at %s; pass --db-path or --target", dbPath)
		}
		return fmt.Errorf("stat sqlite %s: %w", dbPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("SQLite database at %s is a directory", dbPath)
	}
	if info.Size() == 0 && info.Mode()&os.ModeSymlink == 0 {
		walInfo, walErr := os.Lstat(dbPath + "-wal")
		if walErr != nil || walInfo.Size() == 0 {
			return fmt.Errorf("SQLite database at %s is empty", dbPath)
		}
	}
	return nil
}

func validateDatabaseWritable(dbPath string) error {
	info, err := os.Lstat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("SQLite database not found at %s; pass --db-path or --target", dbPath)
		}
		return fmt.Errorf("stat sqlite %s: %w", dbPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("SQLite database at %s is a directory", dbPath)
	}
	if info.Size() == 0 && info.Mode()&os.ModeSymlink == 0 {
		walInfo, walErr := os.Lstat(dbPath + "-wal")
		if walErr != nil || walInfo.Size() == 0 {
			return fmt.Errorf("SQLite database at %s is not a non-empty file", dbPath)
		}
	}
	return nil
}

func withReadOnlyDB(ctx context.Context, dbPath string, fn func(*sql.DB) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateDatabaseReadable(dbPath); err != nil {
		return err
	}
	if err := upgradeservice.ValidateScratchRoots("", upgradeservice.ScratchRoot{
		Label: "the target root",
		Dir:   filepath.Dir(dbPath),
	}); err != nil {
		return err
	}
	return upgradeservice.WithLiveReadOrSnapshotRetry(ctx, upgradeservice.OpenSnapshot, dbPath, "", func(snap *upgradeservice.Snapshot) error {
		return fn(snap.DB())
	})
}

func withWritableDB(ctx context.Context, dbPath, opLabel string, fn func(db *sql.DB, canonicalPath string) error) (runErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateDatabaseWritable(dbPath); err != nil {
		return err
	}
	if err := withReadOnlyDB(ctx, dbPath, func(db *sql.DB) error {
		return validateV2ManagerDB(ctx, db, dbPath)
	}); err != nil {
		return err
	}
	databaseLock, err := acquireOfflineLock(dbPath, opLabel)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := databaseLock.Close(); closeErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("release %s lock: %w", opLabel, closeErr))
		}
	}()
	lockedPath := databaseLock.DatabasePath()

	snap, err := upgradeservice.OpenFencedSnapshot(ctx, lockedPath, "", databaseLock)
	if err != nil {
		return err
	}
	if err := errors.Join(validateV2ManagerDB(ctx, snap.DB(), lockedPath), snap.Close()); err != nil {
		return err
	}

	db, err := managersqlite.OpenUpgradeOperations(lockedPath)
	if err != nil {
		return fmt.Errorf("open sqlite %s: %w", lockedPath, err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close sqlite %s: %w", lockedPath, closeErr))
		}
	}()

	return fn(db, lockedPath)
}

func validateV2ManagerDB(ctx context.Context, db *sql.DB, dbPath string) error {
	if err := validateManagerDB(ctx, db, dbPath); err != nil {
		return err
	}
	exists, err := tableExists(ctx, db, "gateway_credential_source_bindings")
	if err != nil || exists {
		return err
	}
	hasUpgradeOperations, err := tableExists(ctx, db, "upgrade_operations")
	if err != nil {
		return err
	}
	action := "use a v2 Manager Server database with credential source bindings initialized"
	if hasUpgradeOperations {
		var copyInRecorded bool
		if err := db.QueryRowContext(ctx, "select exists(select 1 from upgrade_operations where id = 1)").Scan(&copyInRecorded); err != nil {
			return err
		}
		if copyInRecorded {
			action = "start the updated v2 Manager Server or run cpamp upgrade migrate on this copy-in store"
		}
	}
	return fmt.Errorf("%w: database at %s is missing table gateway_credential_source_bindings; %s", errIneligibleDB, dbPath, action)
}

func validateManagerDB(ctx context.Context, db *sql.DB, dbPath string) error {
	var count int
	if err := db.QueryRowContext(ctx, `select count(*) from sqlite_schema
		where type = 'table' and name in ('settings', 'usage_events')`).Scan(&count); err != nil {
		return fmt.Errorf("validate sqlite %s: %w", dbPath, err)
	}
	if count != 2 {
		return fmt.Errorf("%w: SQLite database at %s does not look like a CPAMP Manager Server database", errIneligibleDB, dbPath)
	}
	return nil
}

func tableExists(ctx context.Context, db *sql.DB, tableName string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx, `select count(*) from sqlite_schema where type = 'table' and name = ?`, tableName).Scan(&count); err != nil {
		return false, fmt.Errorf("inspect sqlite table %s: %w", tableName, err)
	}
	return count > 0, nil
}

func acquireOfflineLock(dbPath, command string) (*processlock.Lock, error) {
	lock, err := processlock.Acquire(dbPath)
	if err == nil {
		return lock, nil
	}
	if errors.Is(err, processlock.ErrLocked) {
		return nil, fmt.Errorf("acquire %s lock; stop Manager Server and retry: %w", command, err)
	}
	return nil, fmt.Errorf("acquire %s lock (%s): %w", command, offlineLockFault(err), err)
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
		return "environment or filesystem error"
	}
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func buildDiscoverOutput(dbPath string, includeIneligible bool, candidates []domain.DiscoveryCandidate) discoverOutput {
	views := make([]discoverCandidateJSON, 0, len(candidates))
	eligibleCount := 0
	ineligibleCount := 0
	alreadyLinkedCount := 0
	for _, c := range candidates {
		if c.Eligible {
			eligibleCount++
		} else {
			ineligibleCount++
		}
		if c.AlreadyLinked {
			alreadyLinkedCount++
		}
		views = append(views, discoverCandidateJSON{
			DiscoveryCandidate:  c,
			OldFirstSeenUTC:     formatUTC(c.OldFirstSeenMS),
			OldLastSeenUTC:      formatUTC(c.OldLastSeenMS),
			NewFirstSeenUTC:     formatUTC(c.NewFirstSeenMS),
			NewLastSeenUTC:      formatUTC(c.NewLastSeenMS),
			BindingFirstSeenUTC: formatUTC(c.BindingFirstSeenMS),
		})
	}
	return discoverOutput{
		DatabasePath:       dbPath,
		IncludeIneligible:  includeIneligible,
		TotalCount:         len(views),
		EligibleCount:      eligibleCount,
		IneligibleCount:    ineligibleCount,
		AlreadyLinkedCount: alreadyLinkedCount,
		Candidates:         views,
	}
}

func toLineageLinkJSON(link domain.LineageLink) lineageLinkJSON {
	var revokedUTC string
	if link.RevokedAtMS != nil {
		revokedUTC = formatUTC(*link.RevokedAtMS)
	}
	return lineageLinkJSON{
		LineageLink:   link,
		ValidFromUTC:  formatUTC(link.ValidFromMS),
		ValidUntilUTC: formatUTC(link.ValidUntilMS),
		CreatedAtUTC:  formatUTC(link.CreatedAtMS),
		UpdatedAtUTC:  formatUTC(link.UpdatedAtMS),
		RevokedAtUTC:  revokedUTC,
	}
}

func formatUTC(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func writeJSON(w io.Writer, v any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(v); err != nil {
		return fmt.Errorf("encode JSON output: %w", err)
	}
	return nil
}

func writeDiscoverText(w io.Writer, out discoverOutput) error {
	_, _ = fmt.Fprintf(w, "Database: %s\n", out.DatabasePath)
	_, _ = fmt.Fprintf(w, "Lineage schema initialized: %t\n", out.SchemaInitialized)
	_, _ = fmt.Fprintf(w, "Candidates: total=%d eligible=%d already_linked=%d blocked=%d (include_ineligible=%t)\n",
		out.TotalCount, out.EligibleCount, out.AlreadyLinkedCount, out.IneligibleCount, out.IncludeIneligible)
	if len(out.Candidates) == 0 {
		_, _ = fmt.Fprintln(w, "No credential lineage candidates found.")
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "STATE\tCONFIDENCE\tPROVIDER\tOLD_FILE -> NEW_FILE\tOLD_AUTH_INDEX -> NEW_AUTH_INDEX\tOLD_EVENTS (UTC)\tNEW_EVENTS (UTC)\tDETAIL")
	for _, c := range out.Candidates {
		state := "ELIGIBLE"
		if !c.Eligible {
			state = "BLOCKED"
		} else if c.AlreadyLinked {
			state = "LINKED"
		}
		fileFlow := c.OldFileName
		if c.OldFileName != c.NewFileName {
			fileFlow = c.OldFileName + " -> " + c.NewFileName
		}
		idxFlow := c.OldAuthIndex + " -> " + c.NewAuthIndex
		oldWindow := fmt.Sprintf("%d [%s..%s]", c.OldEventCount, dashIfEmpty(c.OldFirstSeenUTC), dashIfEmpty(c.OldLastSeenUTC))
		newWindow := fmt.Sprintf("%d [%s..%s]", c.NewEventCount, dashIfEmpty(c.NewFirstSeenUTC), dashIfEmpty(c.NewLastSeenUTC))
		var details []string
		if c.AccountSnapshot != "" {
			details = append(details, "acct="+c.AccountSnapshot)
		}
		if c.AccountIDSnapshot != "" {
			details = append(details, "acct_id="+c.AccountIDSnapshot)
		}
		if c.ProjectIDSnapshot != "" {
			details = append(details, "proj_id="+c.ProjectIDSnapshot)
		}
		if c.BindingFirstSeenUTC != "" {
			details = append(details, "binding_first_seen="+c.BindingFirstSeenUTC)
		}
		if c.AlreadyLinked && c.ExistingLineageKey != "" {
			details = append(details, "key="+c.ExistingLineageKey)
		}
		if len(c.Warnings) > 0 {
			details = append(details, "warnings="+strings.Join(c.Warnings, ","))
		}
		if len(c.BlockReasons) > 0 {
			details = append(details, "blocked="+strings.Join(c.BlockReasons, ","))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			state, c.Confidence, c.Provider, fileFlow, idxFlow, oldWindow, newWindow, strings.Join(details, " "))
	}
	return tw.Flush()
}

func writeLinkSingleText(w io.Writer, out linkSingleOutput) error {
	action := "Confirmed (already active)"
	if out.Created {
		action = "Linked"
	}
	_, _ = fmt.Fprintf(w, "%s credential lineage link:\n", action)
	_, _ = fmt.Fprintf(w, "  key: %s\n", out.Link.LineageKey)
	_, _ = fmt.Fprintf(w, "  provider: %s\n", out.Link.Provider)
	_, _ = fmt.Fprintf(w, "  kind: %s\n", out.Link.CredentialKind)
	_, _ = fmt.Fprintf(w, "  provenance: %s\n", out.Link.ProvenanceKind)
	_, _ = fmt.Fprintf(w, "  status: %s\n", out.Link.Status)
	_, _ = fmt.Fprintf(w, "  mapping: %s (%s) -> %s (%s)\n",
		out.Link.OldAuthIndex, out.Link.OldFileName, out.Link.NewAuthIndex, out.Link.NewFileName)
	if out.Link.ValidFromUTC != "" || out.Link.ValidUntilUTC != "" {
		_, _ = fmt.Fprintf(w, "  valid_utc: %s .. %s\n", dashIfEmpty(out.Link.ValidFromUTC), dashIfEmpty(out.Link.ValidUntilUTC))
	}
	if out.Link.EvidenceSummary != "" {
		_, _ = fmt.Fprintf(w, "  evidence: %s\n", out.Link.EvidenceSummary)
	}
	return nil
}

func writeLinkBatchText(w io.Writer, out linkBatchOutput) error {
	_, _ = fmt.Fprintf(w, "Database: %s\n", out.DatabasePath)
	_, _ = fmt.Fprintf(w, "Batch confirmation (min_confidence=%s): scanned=%d eligible=%d confirmed=%d skipped=%d failed=%d\n",
		out.MinConfidence, out.ScannedCount, out.EligibleCount, out.ConfirmedCount, out.SkippedCount, out.FailedCount)
	if len(out.Links) > 0 {
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KEY\tPROVIDER\tOLD_AUTH_INDEX -> NEW_AUTH_INDEX\tOLD_FILE -> NEW_FILE\tPROVENANCE")
		for _, link := range out.Links {
			fileFlow := link.OldFileName
			if link.OldFileName != link.NewFileName {
				fileFlow = link.OldFileName + " -> " + link.NewFileName
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s -> %s\t%s\t%s\n",
				link.LineageKey, link.Provider, link.OldAuthIndex, link.NewAuthIndex, fileFlow, link.ProvenanceKind)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func writeListText(w io.Writer, out listOutput) error {
	_, _ = fmt.Fprintf(w, "Database: %s\n", out.DatabasePath)
	if !out.SchemaInitialized {
		_, _ = fmt.Fprintln(w, "No credential lineage links found (upgrade_credential_lineage_links table is not initialized in this database yet).")
		return nil
	}
	_, _ = fmt.Fprintf(w, "Lineage links (status=%s): count=%d\n", out.StatusFilter, out.Count)
	if len(out.Links) == 0 {
		_, _ = fmt.Fprintln(w, "No credential lineage links found.")
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "STATUS\tPROVENANCE\tPROVIDER\tOLD_FILE -> NEW_FILE\tOLD_AUTH_INDEX -> NEW_AUTH_INDEX\tVALID_UTC\tUPDATED_UTC\tKEY\tDETAIL")
	for _, link := range out.Links {
		fileFlow := link.OldFileName
		if link.OldFileName != link.NewFileName {
			fileFlow = link.OldFileName + " -> " + link.NewFileName
		}
		idxFlow := link.OldAuthIndex + " -> " + link.NewAuthIndex
		validWindow := dashIfEmpty(link.ValidFromUTC) + ".." + dashIfEmpty(link.ValidUntilUTC)
		var details []string
		if link.AccountSnapshot != "" {
			details = append(details, "acct="+link.AccountSnapshot)
		}
		if link.AccountIDSnapshot != "" {
			details = append(details, "acct_id="+link.AccountIDSnapshot)
		}
		if link.ProjectIDSnapshot != "" {
			details = append(details, "proj_id="+link.ProjectIDSnapshot)
		}
		if link.Status == domain.LinkStatusRevoked {
			if link.RevokedAtUTC != "" {
				details = append(details, "revoked_at="+link.RevokedAtUTC)
			}
			if link.RevokeReason != "" {
				details = append(details, "revoke_reason="+link.RevokeReason)
			}
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			link.Status, link.ProvenanceKind, link.Provider, fileFlow, idxFlow, validWindow, dashIfEmpty(link.UpdatedAtUTC), link.LineageKey, strings.Join(details, " "))
	}
	return tw.Flush()
}

func writeUnlinkText(w io.Writer, out unlinkOutput) error {
	_, _ = fmt.Fprintf(w, "Revoked credential lineage link:\n")
	_, _ = fmt.Fprintf(w, "  key: %s\n", out.Link.LineageKey)
	_, _ = fmt.Fprintf(w, "  provider: %s\n", out.Link.Provider)
	_, _ = fmt.Fprintf(w, "  status: %s\n", out.Link.Status)
	_, _ = fmt.Fprintf(w, "  mapping: %s (%s) -> %s (%s)\n",
		out.Link.OldAuthIndex, out.Link.OldFileName, out.Link.NewAuthIndex, out.Link.NewFileName)
	if out.Link.RevokedAtUTC != "" {
		_, _ = fmt.Fprintf(w, "  revoked_at_utc: %s\n", out.Link.RevokedAtUTC)
	}
	if out.Link.RevokeReason != "" {
		_, _ = fmt.Fprintf(w, "  revoke_reason: %s\n", out.Link.RevokeReason)
	}
	return nil
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
