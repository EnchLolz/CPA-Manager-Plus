package credentiallineage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

const historyPageSize = 2000

// A growing tail is chased in frozen rowid windows with a per-file budget.
// Exhaustion means incomplete evidence, never a match.
const historyTailBudget = 8 * historyPageSize

type historyGate struct {
	state       string
	reason      string
	cutoff      int64
	fingerprint string
}

func readHistoryGate(ctx context.Context, q HistoryReader) (historyGate, error) {
	g := historyGate{state: "idle"}
	// Without migrated provenance tables we cannot distinguish missing evidence
	// from an absent capture, External binding or deferred backfill.
	var hasProvenanceSchema bool
	err := q.QueryRowContext(ctx, `select
		(select count(*) from main.sqlite_schema where type='table' and name in
		('upgrade_operations','upgrade_source_credential_captures','upgrade_external_connect','upgrade_historical_backfill')) = 4
		and exists(select 1 from pragma_table_info('upgrade_operations') where name='verification')`).Scan(&hasProvenanceSchema)
	if err != nil || !hasProvenanceSchema {
		return g, err
	}
	var source, version, stage, before, after, manifest string
	var domains, reconciliation, verification string
	var revision, created int64
	var captured, externalBinding bool
	err = q.QueryRowContext(ctx, `select coalesce(source_kind,''), coalesce(source_version,''), stage,
		coalesce(source_fingerprint_before,''), coalesce(source_fingerprint_after,''), coalesce(backup_manifest_sha256,''),
		domains_done, reconciliation, coalesce(verification,''), revision, created_at_ms,
		exists(select 1 from upgrade_source_credential_captures where upgrade_operation_id = upgrade_operations.id),
		exists(select 1 from upgrade_external_connect where id=1)
		from upgrade_operations where id=1`).Scan(&source, &version, &stage, &before, &after, &manifest,
		&domains, &reconciliation, &verification, &revision, &created, &captured, &externalBinding)
	if errors.Is(err, sql.ErrNoRows) {
		return g, nil
	}
	if err != nil {
		return g, err
	}
	// Copy-in deliberately records "unknown" when a proven 1.x source has
	// no exact release declaration. The durable provenance below still applies.
	if source != "upgraded-legacy" || (version != "unknown" && !strings.HasPrefix(strings.TrimPrefix(version, "v"), "1.")) || captured || externalBinding {
		return g, nil
	}
	g.state = "waiting"
	g.reason = d.HistoryGateUpgradeIncomplete
	if stage != string(model.UpgradeStageComplete) || strings.TrimSpace(before) == "" || strings.TrimSpace(after) == "" || strings.TrimSpace(manifest) == "" {
		return g, nil
	}
	op := model.UpgradeOperation{Verification: json.RawMessage(verification)}
	ev, err := op.VerificationEvidence()
	if err == nil && ev.TargetMode == model.UpgradeTargetExternal {
		g.state = "idle"
		g.reason = ""
		return g, nil
	}
	if err != nil || ev.TargetMode != model.UpgradeTargetManaged || !ev.Complete() || strings.TrimSpace(ev.SourceFingerprint) != strings.TrimSpace(after) ||
		!slices.Contains(ev.Domains, model.UpgradeDomainSourceCopy) || !slices.Contains(ev.Domains, model.UpgradeDomainCPAConfig) {
		return g, nil
	}
	if json.Unmarshal([]byte(domains), &op.DomainsDone) != nil {
		return g, nil
	}
	for _, domain := range ev.Domains {
		if !op.HasDomain(domain) {
			return g, nil
		}
	}
	var report struct {
		HistoryMode             string `json:"historyMode"`
		DeferredHistoryBeforeMS int64  `json:"deferredHistoryBeforeMs"`
	}
	if json.Unmarshal([]byte(reconciliation), &report) != nil {
		return g, nil
	}
	var status, backfillFingerprint string
	var verified, completed, backfillCutoff int64
	err = q.QueryRowContext(ctx, `select status,coalesce(verified_at_ms,0),coalesce(completed_at_ms,0),hot_cutoff_timestamp_ms,source_fingerprint
		from upgrade_historical_backfill where id=1`).Scan(&status, &verified, &completed, &backfillCutoff, &backfillFingerprint)
	switch {
	case err == nil:
		if status != "completed" || verified <= 0 || completed <= 0 || backfillCutoff <= 0 || backfillFingerprint != before ||
			report.HistoryMode == "full" || (report.DeferredHistoryBeforeMS > 0 && report.DeferredHistoryBeforeMS != backfillCutoff) {
			g.reason = d.HistoryGateBackfillIncomplete
			return g, nil
		}
	case errors.Is(err, sql.ErrNoRows):
		if report.HistoryMode == "deferred" || report.DeferredHistoryBeforeMS > 0 {
			g.reason = d.HistoryGateBackfillIncomplete
			return g, nil
		}
	default:
		return g, err
	}
	// Full and deferred copy-in record the operation in the copied store before
	// publishing it. Preflight is read-only; later stages change updated_at_ms,
	// not this initial durable timestamp.
	g.cutoff = created
	if g.cutoff <= 0 {
		return g, nil
	}
	g.fingerprint = historyDigest([]any{revision, source, version, before, after, manifest, g.cutoff, status, verified, completed, backfillCutoff})
	g.state = "ready"
	g.reason = ""
	return g, nil
}

func (r *Repository) HistoryRunSnapshot(ctx context.Context) (string, string, string, *d.HistoryScanSummary, error) {
	g, err := readHistoryGate(ctx, r.db)
	if err != nil {
		return "failed", "", "", nil, err
	}
	if g.state != "ready" {
		if g.state == "waiting" {
			return "waiting", d.HistoryWaitingUpgradeVerification, g.reason, nil, nil
		}
		return g.state, "", "", nil, nil
	}
	summary, err := historyWorkSummary(ctx, r.db)
	if err != nil {
		return "failed", "", "", nil, err
	}
	if summary.Discovering || summary.PendingFiles > 0 {
		return "scanning", "", "", &summary, nil
	}
	if summary.WaitingUsageFiles > 0 {
		return "waiting", d.HistoryWaitingNewUsage, "", &summary, nil
	}
	return "complete", "", "", &summary, nil
}

func (r *Repository) HistoryRunProgress(ctx context.Context) (string, string, error) {
	g, err := readHistoryGate(ctx, r.db)
	if err != nil {
		return "failed", "", err
	}
	if g.state != "ready" {
		if g.state == "waiting" {
			return "waiting", d.HistoryWaitingUpgradeVerification, nil
		}
		return g.state, "", nil
	}
	discover, pending, waiting, err := historyWork(ctx, r.db)
	if err != nil {
		return "failed", "", err
	}
	if discover || pending {
		return "scanning", "", nil
	}
	if waiting {
		return "waiting", d.HistoryWaitingNewUsage, nil
	}
	return "complete", "", nil
}

func (r *Repository) HistoryRunState(ctx context.Context) (string, error) {
	state, _, err := r.HistoryRunProgress(ctx)
	return state, err
}

func historyWork(ctx context.Context, q HistoryReader) (discover, pending, waiting bool, err error) {
	err = q.QueryRowContext(ctx, `select
		exists(select 1 from gateway_credential_source_bindings where binding_id > coalesce(
			(select binding_cursor from upgrade_credential_autolink_runs where file=''),0)),
		exists(select 1 from upgrade_credential_autolink_runs where file <> '' and pending=1),
		exists(select 1 from upgrade_credential_autolink_runs where waiting_index <> '')`).Scan(&discover, &pending, &waiting)
	return
}

// historyWorkSummary computes aggregate file counts strictly for operator status
// and CLI reads; background scan scheduling keeps using indexed EXISTS checks.
func historyWorkSummary(ctx context.Context, q HistoryReader) (d.HistoryScanSummary, error) {
	var s d.HistoryScanSummary
	err := q.QueryRowContext(ctx, `select
		exists(select 1 from gateway_credential_source_bindings where binding_id > coalesce(
			(select binding_cursor from upgrade_credential_autolink_runs where file=''),0)),
		count(*),
		coalesce(sum(case when pending = 1 then 1 else 0 end), 0),
		coalesce(sum(case when pending = 0 and waiting_index <> '' then 1 else 0 end), 0),
		coalesce(sum(case when pending = 0 and waiting_index = '' then 1 else 0 end), 0)
		from upgrade_credential_autolink_runs where file <> ''`).Scan(
		&s.Discovering, &s.TotalFiles, &s.PendingFiles, &s.WaitingUsageFiles, &s.CompletedFiles)
	return s, err
}

func (r *Repository) RequestHistoryScan(ctx context.Context) error {
	return withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		g, err := readHistoryGate(ctx, conn)
		if err != nil {
			return err
		}
		if g.state != "ready" {
			return d.ErrHistoryStale
		}
		_, err = conn.ExecContext(ctx, `insert into upgrade_credential_autolink_runs(file,epoch) values('',1)
			on conflict(file) do update set epoch=epoch+1,binding_cursor=0,last_file=''`)
		return err
	})
}

// Discover one bounded batch of binding IDs. Binding-side triggers enqueue any
// subsequent semantic change, including retirements behind this cursor.
func seedHistoryFiles(ctx context.Context, conn *sql.Conn) error {
	// The global cursor row has already been initialized by nextHistoryFile.
	_, err := conn.ExecContext(ctx, `insert into upgrade_credential_autolink_runs(file,epoch)
		select distinct physical_name,(select epoch from upgrade_credential_autolink_runs where file='') from (
			select physical_name,retired_at_ms from gateway_credential_source_bindings
			where binding_id > (select binding_cursor from upgrade_credential_autolink_runs where file='')
			order by binding_id limit 2000
		) where retired_at_ms is null and physical_name <> ''
		on conflict(file) do update set epoch=excluded.epoch,pending=1,waiting_index='',checkpoint=''
		where upgrade_credential_autolink_runs.epoch<>excluded.epoch`)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `update upgrade_credential_autolink_runs set binding_cursor=coalesce((
		select max(binding_id) from (select binding_id from gateway_credential_source_bindings
			where binding_id > upgrade_credential_autolink_runs.binding_cursor order by binding_id limit 2000)
	),binding_cursor) where file=''`)
	return err
}

func nextHistoryFile(ctx context.Context, conn *sql.Conn) (string, error) {
	discover, pending, _, err := historyWork(ctx, conn)
	if err != nil || (!discover && !pending) {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, `insert or ignore into upgrade_credential_autolink_runs(file) values('')`); err != nil {
		return "", err
	}
	if discover {
		if err := seedHistoryFiles(ctx, conn); err != nil {
			return "", err
		}
	}
	var file string
	err = conn.QueryRowContext(ctx, `select coalesce((select file from upgrade_credential_autolink_runs
		where pending=1 and file > (select last_file from upgrade_credential_autolink_runs where file='')
		order by file limit 1),(select file from upgrade_credential_autolink_runs
		where pending=1 and file<>'' order by file limit 1),'')`).Scan(&file)
	if err != nil || file == "" {
		return file, err
	}
	_, err = conn.ExecContext(ctx, `update upgrade_credential_autolink_runs set last_file=? where file='' and last_file<>?`, file, file)
	return file, err
}

type HistoryScanFile struct {
	File                                                  string
	Cutoff                                                int64
	Bindings                                              []ActiveCredentialBinding
	Groups                                                []*HistoryUsageGroup
	Overflow, EvidenceIncomplete                          bool
	Gate                                                  string
	Epoch, BindingRevision, UsageRevision, Cursor, HighID int64
	Original                                              string
	indexed, chasing, tailLimited                         bool
	indexKeyHash                                          string
	indexOmitted, tailLeft                                int
}

type historyCheckpoint struct {
	Gate                                                  string
	Epoch, BindingRevision, UsageRevision, Cursor, HighID int64
	Groups                                                []historyGroupCheckpoint
	Overflow                                              bool
	Indexed, Chasing, TailLimited                         bool
	IndexKeyHash                                          string
	IndexOmitted, TailLeft                                int
}

// HistoryScanPage consumes at most 2,000 new raw rows of one queued file. Until
// it reaches the frozen high-water, each page is checkpointed independently.
// A complete snapshot is returned without advancing the file job; the service
// can safely retry its idempotent candidate writes after process restart.
func (r *Repository) HistoryScanPage(ctx context.Context) (*HistoryScanFile, bool, error) {
	gate, err := readHistoryGate(ctx, r.db)
	if err != nil || gate.state != "ready" {
		return nil, false, err
	}
	discover, pending, _, err := historyWork(ctx, r.db)
	if err != nil || (!discover && !pending) {
		return nil, false, err
	}
	var file string
	if err := withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		var err error
		file, err = nextHistoryFile(ctx, conn)
		return err
	}); err != nil {
		return nil, false, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	gate, err = readHistoryGate(ctx, tx)
	if err != nil || gate.state != "ready" {
		return nil, false, err
	}
	f := &HistoryScanFile{Cutoff: gate.cutoff, Gate: gate.fingerprint}
	err = tx.QueryRowContext(ctx, `select file,binding_revision,usage_revision,checkpoint,
		(select epoch from upgrade_credential_autolink_runs where file='') from upgrade_credential_autolink_runs
		where pending=1 and file<>'' and file=?`, file).Scan(&f.File, &f.BindingRevision, &f.UsageRevision, &f.Original, &f.Epoch)
	if errors.Is(err, sql.ErrNoRows) {
		var more bool
		err = tx.QueryRowContext(ctx, `select exists(select 1 from gateway_credential_source_bindings where binding_id >
			(select binding_cursor from upgrade_credential_autolink_runs where file=''))`).Scan(&more)
		return nil, more, err
	}
	if err != nil {
		return nil, false, err
	}
	if !validHistoryFile(f.File) {
		return f, true, nil
	}
	f.Bindings, err = historyBindings(ctx, tx, f.File)
	if err != nil {
		return nil, false, err
	}
	usable := false
	for _, binding := range f.Bindings {
		usable = usable || (binding.SourceAuthID == f.File && validHistoryProvider(binding.Provider) && validHistoryAuthIndex(binding.AuthIndex))
	}
	if !usable {
		// No pair can be stored for this job; leave it eligible for a
		// later semantic binding change rather than paging raw usage now.
		f.Bindings = nil
		return f, true, nil
	}
	var checkpoint historyCheckpoint
	if f.Original != "" {
		if err := json.Unmarshal([]byte(f.Original), &checkpoint); err != nil {
			return nil, false, fmt.Errorf("decode history scan checkpoint: %w", err)
		}
	}
	if checkpoint.Gate == f.Gate && checkpoint.Epoch == f.Epoch && checkpoint.BindingRevision == f.BindingRevision && checkpoint.UsageRevision == f.UsageRevision {
		if err := f.restoreCheckpoint(ctx, tx, checkpoint); err != nil {
			return nil, false, err
		}
	} else {
		f.tailLeft = historyTailBudget
		if f.HighID, err = historyHighID(ctx, tx); err != nil {
			return nil, false, err
		}
		if f.indexed, err = historyFileIndexReady(ctx, tx); err != nil {
			return nil, false, err
		}
	}
	done, err := f.readPage(ctx, tx)
	if err != nil {
		return nil, false, err
	}
	if done {
		missingRaw, err := historyHasRawGap(ctx, tx)
		if err != nil {
			return nil, false, err
		}
		f.EvidenceIncomplete = f.tailLimited || missingRaw
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	if done {
		return f, true, nil
	}
	data, err := f.encodeCheckpoint(f.HighID)
	if err != nil {
		return nil, false, err
	}
	err = withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		if err := f.Check(ctx, conn); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, `update upgrade_credential_autolink_runs set checkpoint=? where file=?`, string(data), f.File)
		return err
	})
	return nil, true, err
}

// RefreshHistoryScanFile preserves the evaluated prefix when a fresh tail made
// the final snapshot stale. A concurrent epoch or mutation discards that prefix
// instead, through the normal checkpoint validation on the next step.
func (r *Repository) RefreshHistoryScanFile(ctx context.Context, f *HistoryScanFile) error {
	return withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		if err := f.Check(ctx, conn); err != nil {
			return err
		}
		return checkpointHistoryTail(ctx, conn, f)
	})
}

func historyLastAppend(ctx context.Context, q HistoryReader, file string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `select last_append_id from upgrade_credential_autolink_runs where file=?`, file).Scan(&id)
	return id, err
}

func checkpointHistoryTail(ctx context.Context, conn *sql.Conn, f *HistoryScanFile) error {
	high, err := historyLastAppend(ctx, conn, f.File)
	if err != nil {
		return err
	}
	// Preserve the evaluated prefix. With no newer row to explain a
	// stale verdict, do not retry the same proof indefinitely.
	next := *f
	next.indexed, next.chasing, next.Cursor = false, true, f.HighID
	if high <= f.HighID || f.tailLeft <= 0 {
		next.tailLimited = true
		high = f.HighID
	}
	data, err := next.encodeCheckpoint(high)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `update upgrade_credential_autolink_runs set checkpoint=? where file=?`, string(data), f.File)
	return err
}

func (f *HistoryScanFile) Check(ctx context.Context, q HistoryReader) error {
	gate, err := readHistoryGate(ctx, q)
	if err != nil {
		return err
	}
	if gate.fingerprint != f.Gate {
		return d.ErrHistoryStale
	}
	var match bool
	err = q.QueryRowContext(ctx, `select exists(select 1 from upgrade_credential_autolink_runs where file=?
		and binding_revision=? and usage_revision=? and pending=1 and checkpoint=?
		and (select epoch from upgrade_credential_autolink_runs where file='')=?)`, f.File, f.BindingRevision, f.UsageRevision, f.Original, f.Epoch).Scan(&match)
	if err != nil {
		return err
	}
	if !match {
		return d.ErrHistoryStale
	}
	return nil
}

func (r *Repository) FinishHistoryScanFile(ctx context.Context, f *HistoryScanFile, waitingIndex string) error {
	return withImmediateTx(ctx, r.db, func(conn *sql.Conn) error {
		if err := f.Check(ctx, conn); err != nil {
			return err
		}
		if err := retireOrphanedHistory(ctx, conn, f.File, "", time.Now().UnixMilli()); err != nil {
			return err
		}
		// Close the race with the first event arriving between the frozen page
		// and parking a deferred destination. The insert trigger handles later arrivals.
		var ready bool
		if waitingIndex != "" {
			high, err := historyLastAppend(ctx, conn, f.File)
			if err != nil {
				return err
			}
			end, n, err := historyRowIDPage(ctx, conn, f.HighID, max(high, f.HighID, 1), historyPageSize+1)
			if err != nil {
				return err
			}
			ready = n > historyPageSize
			if !ready {
				if err := conn.QueryRowContext(ctx, `select exists(select 1 from usage_events not indexed
					where id>? and id<=? and auth_file_snapshot=? and lower(trim(auth_index))=?)`,
					f.HighID, end, f.File, waitingIndex).Scan(&ready); err != nil {
					return err
				}
			}
		}
		if ready {
			return checkpointHistoryTail(ctx, conn, f)
		}
		_, err := conn.ExecContext(ctx, `update upgrade_credential_autolink_runs set epoch=?,pending=0,waiting_index=?,checkpoint='' where file=?`, f.Epoch, waitingIndex, f.File)
		return err
	})
}
