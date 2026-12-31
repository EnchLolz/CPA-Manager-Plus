package store

import (
	"context"
	"database/sql"
)

// RequestSpan is when one request ran. Personal fork addition.
type RequestSpan struct {
	StartMS   int64
	LatencyMS int64
	// FirstTokenMS is negative when it was not measured.
	FirstTokenMS int64
}

// EachRequestSpan visits requests by start time. It only touches columns of the
// timestamp/latency covering index, so months of requests stay cheap.
func (s *Store) EachRequestSpan(ctx context.Context, fromMS, toMS int64, visit func(RequestSpan)) error {
	rows, err := s.db.QueryContext(ctx, `
 SELECT timestamp_ms, coalesce(latency_ms,0), coalesce(ttft_ms,-1) FROM usage_events
 WHERE timestamp_ms>=? AND timestamp_ms<? ORDER BY timestamp_ms`, fromMS, toMS)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var span RequestSpan
		if err := rows.Scan(&span.StartMS, &span.LatencyMS, &span.FirstTokenMS); err != nil {
			return err
		}
		visit(span)
	}
	return rows.Err()
}

// FailureCount is how often requests failed with one HTTP status in one hour.
type FailureCount struct {
	HourMS int64
	Status int
	Count  int64
}

func (s *Store) FailureCountsByHour(ctx context.Context, fromMS, toMS int64) ([]FailureCount, error) {
	rows, err := s.db.QueryContext(ctx, `
 SELECT timestamp_ms/3600000*3600000, coalesce(fail_status_code,0), count(*) FROM usage_events
 WHERE timestamp_ms>=? AND timestamp_ms<? AND failed=1 GROUP BY 1,2`, fromMS, toMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := []FailureCount{}
	for rows.Next() {
		var count FailureCount
		if err := rows.Scan(&count.HourMS, &count.Status, &count.Count); err != nil {
			return nil, err
		}
		counts = append(counts, count)
	}
	return counts, rows.Err()
}

// LatestUsageScopes reads the newest rate-limit headers of an account that list
// its model-scoped allowances, whichever model was asked. Only recent requests
// are searched, so an account without such headers costs no more than one with.
func (s *Store) LatestUsageScopes(ctx context.Context, name, index string, since, now int64) (FableResponse, error) {
	var r FableResponse
	err := s.db.QueryRowContext(ctx, `
 SELECT timestamp_ms, headers FROM (
  SELECT id, timestamp_ms,
  CASE WHEN json_valid(raw_json) THEN coalesce(json_extract(raw_json,'$.response_headers'),'{}') ELSE '{}' END AS headers
  FROM usage_events
  WHERE auth_file_snapshot = ? COLLATE NOCASE AND auth_index = ? COLLATE NOCASE
  AND timestamp_ms BETWEEN ? AND ? AND provider='claude'
  ORDER BY timestamp_ms DESC,id DESC LIMIT 50
 ) WHERE instr(lower(headers),'unified-usage-scopes')>0
 ORDER BY timestamp_ms DESC,id DESC LIMIT 1`, name, index, since, now).Scan(&r.At, &r.Headers)
	if err == sql.ErrNoRows {
		return FableResponse{}, nil
	}
	return r, err
}
