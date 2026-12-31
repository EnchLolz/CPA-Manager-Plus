package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/routing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshrouting"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

const accessShowUsage = "Usage: cpamp access show [--db-path PATH] [--origin URL] [--ingress-control-url URL]"

var (
	accessShowOpenSnapshot    = upgradeservice.OpenSnapshot
	accessShowReadSavedRoutes = readSavedAccessRoutes
)

// defaultAccessIngressControlURLs covers the Docker loopback control listener
// first and the Native launcher listener second.
var defaultAccessIngressControlURLs = []string{"http://127.0.0.1:9082", "http://127.0.0.1:18320"}

type savedAccessRoutes struct {
	control, inference, externalURL string
	external                        bool
	committed                       *freshrouting.State
}

func runAccess(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(stdout, accessShowUsage)
		return err
	}
	if len(args) == 0 || args[0] != "show" {
		return errors.New(accessShowUsage)
	}
	flags := flag.NewFlagSet("access show", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, accessShowUsage); flags.PrintDefaults() }
	database := flags.String("db-path", "", "Manager SQLite path; defaults to the Manager configuration")
	origin := flags.String("origin", "", "public HTTP(S) origin; defaults to CPAMP_PUBLIC_ORIGIN")
	ingressControlURL := flags.String("ingress-control-url", "", "Ingress control base URL; defaults to CPAMP_INGRESS_CONTROL_URL / CPAMP_INGRESS_CONTROL_ADDR, then loopback defaults")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(accessShowUsage)
	}
	*origin = strings.TrimSpace(*origin)
	if *origin == "" {
		*origin = strings.TrimSpace(os.Getenv("CPAMP_PUBLIC_ORIGIN"))
	}
	if *origin != "" {
		canonical, err := normalizeAccessOrigin(*origin)
		if err != nil {
			return err
		}
		*origin = canonical
	}
	ingressControlURLSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "ingress-control-url" {
			ingressControlURLSet = true
		}
	})
	explicitControlURL, err := resolveAccessIngressControlURL(*ingressControlURL, ingressControlURLSet)
	if err != nil {
		return err
	}
	if *database == "" {
		cfg, err := config.LoadForInspection()
		if err != nil {
			return errors.New("cannot load Manager configuration; check the deployment or specify --db-path")
		}
		*database = cfg.DBPath
	}
	// Use a controlled read-only direct open only when an active same-UID Manager holds a writable WAL database; otherwise inspect a private snapshot.
	if _, lstatErr := os.Lstat(*database); lstatErr != nil && errors.Is(lstatErr, os.ErrNotExist) {
		return fmt.Errorf("no Manager database found at %s; run \"cpamp initialize\" to start a new installation or specify --db-path", *database)
	}
	if err := upgradeservice.ValidateScratchDir("", "", filepath.Dir(*database)); err != nil {
		return errors.New("the system temporary directory must be outside the Manager database directory")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var (
		saved     savedAccessRoutes
		errVerify = errors.New("cannot verify the saved routing record")
	)
	err = upgradeservice.WithLiveReadOrSnapshotRetry(ctx, accessShowOpenSnapshot, *database, "", func(snapshot *upgradeservice.Snapshot) error {
		saved = savedAccessRoutes{}
		candidate, readErr := accessShowReadSavedRoutes(ctx, snapshot.DB())
		if readErr != nil {
			return fmt.Errorf("%w: %w", errVerify, readErr)
		}
		saved = candidate
		return nil
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if errors.Is(err, errVerify) {
			return errVerify
		}
		switch {
		case errors.Is(err, upgradeservice.ErrSourceChanged):
			return errors.New("cannot read a consistent Manager database snapshot: database changed during snapshot retries; retry when the Manager writer is quieter")
		case errors.Is(err, upgradeservice.ErrSnapshotFailed):
			detail := strings.TrimPrefix(err.Error(), upgradeservice.ErrSnapshotFailed.Error()+": ")
			return fmt.Errorf("cannot read a consistent Manager database snapshot: temporary snapshot setup failed (%s); check permissions and temporary space", detail)
		default:
			return errors.New("cannot read a consistent Manager database snapshot; check the database path, permissions and temporary space")
		}
	}
	if saved.control == "" {
		_, err = fmt.Fprintln(stdout, "Routing: no saved management prefix; finish installation or upgrade first.")
		return err
	}
	var active, probeFailed bool
	if saved.committed != nil {
		requireToken := freshrouting.IngressControlTokenRequiredFromEnv()
		candidates := defaultAccessIngressControlURLs
		controlToken := ""
		if explicitControlURL != "" {
			candidates = []string{explicitControlURL}
			controlToken = freshrouting.IngressControlTokenFromEnv()
		}
		if requireToken {
			if explicitControlURL == "" {
				return errors.New("ingress control URL is required when control token authentication is enforced; pass --ingress-control-url or set CPAMP_INGRESS_CONTROL_URL")
			}
			if controlToken == "" {
				return errors.New("ingress control token is required when control token authentication is enforced; set CPAMP_INGRESS_CONTROL_TOKEN_FILE or CPAMP_INGRESS_CONTROL_TOKEN")
			}
		}
		probed := false
		responded := false
		for _, candidate := range candidates {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			driver, driverErr := freshrouting.NewHTTPDriver(freshrouting.HTTPConfig{
				IngressControlURL: candidate,
				ControlToken:      controlToken,
			})
			if driverErr != nil {
				continue
			}
			probed = true
			// A DB override may name an offline copy; equality includes owner and revision,
			// so a route from another installation cannot confirm this snapshot.
			liveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			live, inspectErr := driver.Inspect(liveCtx)
			cancel()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if inspectErr != nil {
				continue
			}
			responded = true
			if live == *saved.committed {
				active = true
				break
			}
		}
		probeFailed = probed && !responded
	}
	return writeSavedAccessRoutes(stdout, saved, *origin, active, probeFailed)
}

const errInvalidAccessOriginMessage = "public origin must be an HTTP(S) origin without a path, query, fragment or credentials"

const errInvalidAccessIngressControlURLMessage = "ingress control URL must be an HTTP base URL without a path, query, fragment or credentials"

// resolveAccessIngressControlURL returns the explicit Ingress control target,
// or an empty string to probe the loopback defaults. Only the flag fails closed:
// an invalid environment override keeps the previous no-probe behavior.
func resolveAccessIngressControlURL(flagValue string, flagSet bool) (string, error) {
	if flagSet {
		value := strings.TrimSpace(flagValue)
		if value == "" {
			return "", errors.New(errInvalidAccessIngressControlURLMessage)
		}
		if _, err := freshrouting.NewHTTPDriver(freshrouting.HTTPConfig{IngressControlURL: value}); err != nil {
			return "", errors.New(errInvalidAccessIngressControlURLMessage)
		}
		return value, nil
	}
	if value := strings.TrimSpace(os.Getenv("CPAMP_INGRESS_CONTROL_URL")); value != "" {
		return value, nil
	}
	addr := strings.TrimSpace(os.Getenv("CPAMP_INGRESS_CONTROL_ADDR"))
	if addr == "" {
		return "", nil
	}
	lower := strings.ToLower(addr)
	if strings.HasPrefix(lower, "http://") {
		return "http://" + addr[len("http://"):], nil
	}
	if strings.HasPrefix(lower, "https://") {
		return "https://" + addr[len("https://"):], nil
	}
	return "http://" + addr, nil
}

func normalizeAccessOrigin(raw string) (string, error) {
	canonical, err := cpa.NormalizeV8BaseURL(raw)
	if err != nil || strings.Count(canonical, "/") != 2 {
		return "", errors.New(errInvalidAccessOriginMessage)
	}
	parsed, err := url.Parse(canonical)
	if err != nil || parsed.Host == "" {
		return "", errors.New(errInvalidAccessOriginMessage)
	}
	hasExplicitPort := false
	if strings.HasPrefix(parsed.Host, "[") {
		hasExplicitPort = !strings.HasSuffix(parsed.Host, "]")
	} else {
		hasExplicitPort = strings.ContainsRune(parsed.Host, ':')
	}
	if hasExplicitPort {
		host, port, splitErr := net.SplitHostPort(parsed.Host)
		if splitErr != nil || host == "" || !validOriginPortNumber(port) {
			return "", errors.New(errInvalidAccessOriginMessage)
		}
	}
	return canonical, nil
}

func validOriginPortNumber(port string) bool {
	if len(port) == 0 || len(port) > 5 {
		return false
	}
	for i := range len(port) {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func readSavedAccessRoutes(ctx context.Context, db *sql.DB) (savedAccessRoutes, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return savedAccessRoutes{}, err
	}
	defer func() { _ = tx.Rollback() }()

	op, found, err := upgradeservice.ReadRecordFromTx(ctx, tx)
	if err != nil {
		return savedAccessRoutes{}, err
	}
	if found {
		binding, bound, err := upgradeoperation.ExternalBindingTx(ctx, tx)
		if err != nil {
			return savedAccessRoutes{}, err
		}
		mode := upgradeservice.ObserveTargetMode(op, bound)
		saved := savedAccessRoutes{control: op.ControlBasePath, inference: op.InferenceBasePath, external: mode == model.UpgradeTargetExternal}
		if op.Stage == model.UpgradeStageComplete && upgradeOperationHasRoutingFields(op) {
			evidence, ok, err := verifyCompletedUpgradeOperation(op, bound)
			if err != nil {
				return savedAccessRoutes{}, err
			}
			if !ok || validateCompletedUpgradeRoutingRow(op, evidence.TargetMode) != nil {
				return savedAccessRoutes{}, errors.New("invalid completed upgrade routing")
			}
			projector := upgradeCanonicalServer{targetMode: evidence.TargetMode, sourceFingerprint: strings.TrimSpace(evidence.SourceFingerprint)}
			state := projector.stateFor(op)
			saved.committed = &state
		}
		if saved.external {
			extURL, extErr := fencedUpgradeExternalBaseURL(ctx, tx, op, binding, bound)
			if extErr != nil {
				return savedAccessRoutes{}, extErr
			}
			saved.externalURL = extURL
		}
		return saved, nil
	}
	// Release the read transaction before freshstore.Load opens its own read
	// transaction on a SetMaxOpenConns(1) pool.
	_ = tx.Rollback()

	r, err := freshstore.New(db).Load(ctx)
	if errors.Is(err, freshstore.ErrNotFresh) {
		return savedAccessRoutes{}, nil
	}
	if err != nil {
		return savedAccessRoutes{}, err
	}
	checkpoint := r.Operation.Routing
	saved := savedAccessRoutes{control: checkpoint.Target, inference: checkpoint.InferenceTarget, external: r.Operation.Strategy.Strategy == bootstrap.ConnectExternal}
	if saved.control == "" {
		saved.control, saved.inference = checkpoint.DraftControlBasePath, checkpoint.DraftInferenceBasePath
	}
	if checkpoint.Committed {
		state := freshrouting.StateFor(r.Operation)
		saved.committed = &state
	}
	if saved.external && isCommittedExternalStrategy(r.Operation.Strategy) && r.Connection != nil &&
		security.IsValidProtectedEnvelope(strings.TrimSpace(r.Connection.ManagementKey)) {
		base, err := cpa.NormalizeV8BaseURL(r.Connection.CPABaseURL)
		if err == nil && base == strings.TrimRight(r.Connection.CPABaseURL, "/") &&
			freshkeyapply.ExternalIdentity(base) == r.Operation.Strategy.TargetIdentity {
			saved.externalURL = base
		}
	}
	return saved, nil
}

func verifyCompletedUpgradeOperation(
	op model.UpgradeOperation,
	hasExternalBinding bool,
) (model.UpgradeVerification, bool, error) {
	if op.Stage != model.UpgradeStageComplete {
		return model.UpgradeVerification{}, false, nil
	}
	if op.SourceKind != legacypreflight.SourceKindUpgradedLegacy ||
		strings.TrimSpace(op.SourceFingerprintBefore) == "" ||
		strings.TrimSpace(op.SourceFingerprintAfter) == "" ||
		strings.TrimSpace(op.BackupManifestSHA256) == "" ||
		len(op.DomainsDone) == 0 {
		return model.UpgradeVerification{}, false, nil
	}
	ev, err := op.VerificationEvidence()
	if err != nil {
		return model.UpgradeVerification{}, false, err
	}
	if !ev.Complete() {
		return model.UpgradeVerification{}, false, nil
	}
	if strings.TrimSpace(ev.SourceFingerprint) != strings.TrimSpace(op.SourceFingerprintAfter) {
		return model.UpgradeVerification{}, false, nil
	}
	for _, domain := range ev.Domains {
		if !op.HasDomain(domain) {
			return model.UpgradeVerification{}, false, nil
		}
	}
	if !slices.Contains(ev.Domains, model.UpgradeDomainSourceCopy) ||
		!slices.Contains(ev.Domains, model.UpgradeDomainCPAConfig) {
		return model.UpgradeVerification{}, false, nil
	}
	switch ev.TargetMode {
	case model.UpgradeTargetManaged:
		if hasExternalBinding {
			return model.UpgradeVerification{}, false, nil
		}
	case model.UpgradeTargetExternal:
		if !slices.Contains(ev.Domains, model.UpgradeDomainIdentity) {
			return model.UpgradeVerification{}, false, nil
		}
	default:
		return model.UpgradeVerification{}, false, nil
	}
	return ev, true, nil
}

func fencedUpgradeExternalBaseURL(
	ctx context.Context,
	q upgradeservice.SQLQueryer,
	op model.UpgradeOperation,
	binding upgradeoperation.ExternalBinding,
	bound bool,
) (string, error) {
	canonical := upgradeservice.FencedExternalBaseURL(op, binding, bound)
	if canonical == "" {
		return "", nil
	}
	if q == nil {
		return "", nil
	}
	settings, err := upgradeservice.LoadStoredSettingsConnection(ctx, q)
	if err != nil {
		return "", err
	}
	canonical, err = upgradeservice.FencedExternalBaseURLForStoredSettings(nil, op, binding, bound, settings)
	if err != nil {
		return "", err
	}
	if canonical == "" || !settings.SettingsTablePresent || settings.ManagerConfigInvalid || settings.SetupInvalid {
		return "", nil
	}
	resolution, err := managerconfig.ResolveLegacyConnectionAuthority(
		settings.ManagerConfig,
		settings.ManagerConfigPresent,
		settings.Setup,
		settings.SetupPresent,
	)
	if err != nil || resolution.Authority == managerconfig.LegacyConnectionAuthorityNone {
		return "", nil
	}
	if !security.IsValidProtectedEnvelope(strings.TrimSpace(resolution.Connection.ManagementKey)) {
		return "", nil
	}
	storedNorm, err := cpa.NormalizeV8BaseURL(strings.TrimSpace(resolution.Connection.BaseURL))
	if err != nil {
		return "", nil
	}
	storedCanon, err := identity.CanonicalExternalURL(storedNorm)
	if err != nil || storedCanon != canonical {
		return "", nil
	}
	return canonical, nil
}

func writeSavedAccessRoutes(w io.Writer, saved savedAccessRoutes, origin string, active, probeFailed bool) error {
	if !bootstrap.ValidControlBasePath(saved.control) || routing.ReservedNamespaceCollision(saved.control) ||
		(saved.inference != "" && (!bootstrap.ValidInferenceBasePath(saved.inference) || routing.ReservedNamespaceCollision(saved.inference))) {
		return errors.New("saved access prefix is invalid")
	}
	// Raw paths are useful when the reverse proxy's public origin is not configured.
	var out strings.Builder
	status := "saved; not confirmed active"
	if active {
		status = "active in Ingress"
	}
	fmt.Fprintf(&out, "Management routing: %s\nManagement console: %s%s\nManagement API base: %s%s/api/v2\n", status, origin, saved.control, origin, saved.control)
	if saved.external {
		if saved.externalURL != "" {
			fmt.Fprintf(&out, "Configured External CPA base (direct): %s\n", saved.externalURL)
		} else {
			fmt.Fprintln(&out, "External CPA: use the directly reachable CPA address; no local inference prefix.")
		}
	} else if saved.inference != "" {
		inferenceStatus := "saved; not confirmed active"
		if active && saved.committed != nil && saved.committed.InferenceCommitted {
			inferenceStatus = "active in Ingress"
		}
		fmt.Fprintf(&out, "Inference routing: %s\nInference base: %s%s\n", inferenceStatus, origin, saved.inference)
	}
	if origin == "" {
		fmt.Fprintln(&out, "These are paths. Prepend your public origin or pass --origin.")
	}
	if saved.committed != nil && !active && probeFailed {
		fmt.Fprintln(&out, "Ingress control endpoint could not be queried; check that the service is running or pass --ingress-control-url (or CPAMP_INGRESS_CONTROL_URL).")
	}
	_, err := io.WriteString(w, out.String())
	return err
}
