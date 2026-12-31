package credentiallineage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const historyFileIndex = "idx_usage_events_latest_request_auth_file"

func historyFileIndexReady(ctx context.Context, q HistoryReader) (bool, error) {
	var ready bool
	err := q.QueryRowContext(ctx, `select exists(select 1 from sqlite_master
		where type='index' and tbl_name='usage_events' and name=?)`, historyFileIndex).Scan(&ready)
	return ready, err
}

func historyHighID(ctx context.Context, q HistoryReader) (int64, error) {
	var id int64
	// Keep the fence monotone across deletion of the highest live rows.
	err := q.QueryRowContext(ctx, `select max(coalesce((select seq from sqlite_sequence where name='usage_events'),0),
		coalesce((select max(id) from usage_events),0))`).Scan(&id)
	return id, err
}

// Select the boundary before filtering by file; an absent or rare file must
// not turn LIMIT into a seek over an unbounded range of unrelated raw rows.
func historyRowIDPage(ctx context.Context, q HistoryReader, after, through int64, limit int) (int64, int, error) {
	query := `select coalesce(max(id),?),count(*) from (select id from usage_events not indexed where id>?`
	args := []any{after, after}
	if through > 0 {
		query += ` and id<=?`
		args = append(args, through)
	}
	query += ` order by id limit ?)`
	args = append(args, limit)
	var end int64
	var n int
	err := q.QueryRowContext(ctx, query, args...).Scan(&end, &n)
	return end, n, err
}

func (f *HistoryScanFile) readPage(ctx context.Context, q HistoryReader) (bool, error) {
	if f.tailLimited || f.HighID == 0 {
		return true, nil
	}
	if f.indexed {
		ready, err := historyFileIndexReady(ctx, q)
		if err != nil {
			return false, err
		}
		if ready {
			done, fallback, err := f.readIndexedPage(ctx, q)
			if err != nil || !fallback {
				return done, err
			}
		}
		// Maintenance can remove an index, or a case-variant row used
		// only as a seek key can change. Restart on the bounded PK path.
		f.indexed, f.Cursor, f.indexKeyHash = false, 0, ""
		f.Groups, f.Overflow = nil, false
		return false, nil
	}
	if f.Cursor >= f.HighID {
		return true, nil
	}
	limit := historyPageSize
	if f.chasing {
		limit = min(limit, f.tailLeft)
		if limit <= 0 {
			f.tailLimited = true
			return true, nil
		}
	}
	end, n, err := historyRowIDPage(ctx, q, f.Cursor, f.HighID, limit)
	if err != nil {
		return false, err
	}
	if f.chasing && n > 0 {
		// Count only the file's own events against its chase budget. The
		// physical page remains bounded even without the derived index.
		var matched int
		if err := q.QueryRowContext(ctx, `select count(*) from usage_events not indexed
			where id>? and id<=? and auth_file_snapshot collate binary=?`, f.Cursor, end, f.File).Scan(&matched); err != nil {
			return false, err
		}
		f.tailLeft -= matched
	}
	if n != 0 {
		rows, err := q.QueryContext(ctx, `select `+historyEventColumns+` from usage_events not indexed
			where id>? and id<=? and auth_file_snapshot=? order by id`, f.Cursor, end, f.File)
		if err != nil {
			return false, err
		}
		if err := f.collectEvents(rows); err != nil {
			return false, err
		}
	}
	f.Cursor = end
	if n < limit {
		f.Cursor = f.HighID
	}
	if f.chasing {
		if f.Cursor < f.HighID && f.tailLeft == 0 {
			f.tailLimited = true
		}
	}
	return f.Cursor >= f.HighID || f.tailLimited, nil
}

const historyIndexedFile = ` from usage_events indexed by ` + historyFileIndex + ` where auth_file_snapshot collate nocase=?`

type historyIndexKey struct {
	Index sql.NullString
	MS    int64
	ID    int64
}

// The existing index sorts by raw auth_index, then by timestamp and ID. Seek
// within one raw index at a time, then advance strictly to its next NOCASE
// key. Count even case aliases and newer rows against the per-step budget;
// only exact filenames at or below the frozen high-water enter the proof.
func (f *HistoryScanFile) readIndexedPage(ctx context.Context, q HistoryReader) (done, fallback bool, err error) {
	key := historyIndexKey{ID: f.Cursor}
	if key.ID != 0 {
		err := q.QueryRowContext(ctx, `select auth_index,timestamp_ms from usage_events where id=?`, key.ID).Scan(&key.Index, &key.MS)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && historyDigest(key) != f.indexKeyHash) {
			return false, true, nil
		}
		if err != nil {
			return false, false, err
		}
	}
	var ids []int64
	left := historyPageSize
	consume := func(key *historyIndexKey, predicate string, bounds ...any) (bool, error) {
		query := `select id,timestamp_ms,auth_file_snapshot,auth_index` + historyIndexedFile + ` and auth_index collate nocase is ?`
		args := []any{f.File, key.Index}
		args = append(args, bounds...)
		rows, err := q.QueryContext(ctx, query+predicate+` order by timestamp_ms desc,id desc limit ?`, append(args, left)...)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var file string
			if err := rows.Scan(&key.ID, &key.MS, &file, &key.Index); err != nil {
				return false, err
			}
			if key.ID <= 0 {
				return true, nil
			}
			left--
			if file == f.File && key.ID <= f.HighID {
				ids = append(ids, key.ID)
			} else {
				f.indexOmitted++
				if f.indexOmitted >= historyPageSize {
					return true, nil
				}
			}
		}
		return false, rows.Err()
	}
	// Keep a fragmented locator from monopolizing a step. Resume within the
	// same timestamp first, then move past it: both ranges are index seeks
	// even when a large import gave thousands of rows identical timestamps.
	for range 32 {
		if key.ID != 0 {
			before := key.MS
			if fallback, err := consume(&key, ` and timestamp_ms=? and id<?`, before, key.ID); fallback || err != nil {
				return false, fallback, err
			}
			if left > 0 {
				if fallback, err := consume(&key, ` and timestamp_ms<?`, before); fallback || err != nil {
					return false, fallback, err
				}
			}
		} else if fallback, err := consume(&key, ""); fallback || err != nil {
			return false, fallback, err
		}
		if key.ID != 0 {
			f.Cursor, f.indexKeyHash = key.ID, historyDigest(key)
		}
		if left == 0 {
			break
		}
		next := `select auth_index` + historyIndexedFile + ` and auth_index collate nocase is not null`
		nextArgs := []any{f.File}
		if key.Index.Valid {
			next += ` and auth_index collate nocase > ?`
			nextArgs = append(nextArgs, key.Index.String)
		}
		key = historyIndexKey{}
		err = q.QueryRowContext(ctx, next+` order by auth_index collate nocase limit 1`, nextArgs...).Scan(&key.Index)
		if errors.Is(err, sql.ErrNoRows) {
			done = true
			break
		}
		if err != nil {
			return false, false, err
		}
	}
	if len(ids) > 0 {
		encoded, err := json.Marshal(ids)
		if err != nil {
			return false, false, err
		}
		rows, err := q.QueryContext(ctx, `select `+historyEventColumns+` from usage_events
			where id in (select cast(value as integer) from json_each(?)) order by id`, string(encoded))
		if err != nil {
			return false, false, err
		}
		if err := f.collectEvents(rows); err != nil {
			return false, false, err
		}
	}
	return done, false, nil
}

// Archive summaries and the legacy seal are cheap durable indications that
// raw file/identity evidence may be missing. They cannot prove the deleted
// rows belong to a different file, so do not authorize a new link from a
// partial raw history. This check does not read archive payloads or the ledger.
func historyHasRawGap(ctx context.Context, q HistoryReader) (bool, error) {
	var missing bool
	err := q.QueryRowContext(ctx, `select
		exists(select 1 from upgrade_operations where id=1 and legacy_archive_gap_state='sealed') or
		exists(select 1 from gateway_usage_identity_legacy_archive_gap where id=1) or
		exists(select 1 from usage_archive_deleted_coverage_daily where deleted_event_count>0) or
		exists(select 1 from usage_archive_runs where deleted_event_count>0) or
		exists(select 1 from usage_events not indexed where id<=0)`).Scan(&missing)
	return missing, err
}
