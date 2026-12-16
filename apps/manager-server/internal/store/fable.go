package store

import (
	"context"
	"database/sql"
	"errors"
)

// FableResponse reads one local observation via the account/date index.
// Never return the request, key, user content or provider error message.
type FableResponse struct {
	At        int64
	Status    int
	Headers   []byte
	ErrorCode string
}

func (s *Store) LatestFableResponse(ctx context.Context, name, index string, since, now int64) (FableResponse, error) {
	var r FableResponse
	err := s.db.QueryRowContext(ctx, `
 SELECT timestamp_ms, coalesce(fail_status_code,0),
 CASE WHEN json_valid(raw_json) THEN coalesce(json_extract(raw_json,'$.response_headers'),'{}') ELSE '{}' END,
 CASE WHEN json_valid(fail_body) THEN coalesce(json_extract(fail_body,'$.error.details.error_code'),'') ELSE '' END
 FROM usage_events
 WHERE auth_file_snapshot = ? COLLATE NOCASE AND auth_index = ? COLLATE NOCASE
 AND timestamp_ms BETWEEN ? AND ? AND provider='claude'
 AND (model='claude-fable' OR model GLOB 'claude-fable-*')
 AND (failed=0 OR fail_status_code=429)
 ORDER BY timestamp_ms DESC,id DESC LIMIT 1`, name, index, since, now).Scan(&r.At, &r.Status, &r.Headers, &r.ErrorCode)
	if errors.Is(err, sql.ErrNoRows) {
		return FableResponse{}, nil
	}
	return r, err
}
