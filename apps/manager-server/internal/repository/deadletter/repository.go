package deadletter

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrCommitUncertain marks a failed commit, unlike failures before the
// transaction has attempted to commit. The caller must not blindly replay a
// dead letter: this table has no durable receipt identity.
var ErrCommitUncertain = errors.New("dead letter commit outcome uncertain")

type Repository interface {
	Insert(ctx context.Context, payload string, errText string) error
	ExistsSince(ctx context.Context, payload string, errText string, sinceMS int64) (bool, error)
	Count(ctx context.Context) (int64, error)
}

type repository struct {
	db *sql.DB
}

func New(db *sql.DB) Repository {
	return &repository{db: db}
}

func (r *repository) Insert(ctx context.Context, payload string, errText string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(
		ctx,
		`insert into dead_letter_events(payload, error, created_at_ms) values(?, ?, ?)`,
		payload,
		errText,
		time.Now().UnixMilli(),
	); err != nil {
		return err
	}
	// A cancellation before Commit is still a rollback, not an unknown
	// commit outcome. Once Commit has been attempted, fail closed on error.
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.Join(ErrCommitUncertain, err)
	}
	return nil
}

func (r *repository) ExistsSince(ctx context.Context, payload string, errText string, sinceMS int64) (bool, error) {
	var exists int
	err := r.db.QueryRowContext(
		ctx,
		`select exists(select 1 from dead_letter_events where payload = ? and error = ? and created_at_ms >= ?)`,
		payload,
		errText,
		sinceMS,
	).Scan(&exists)
	return exists == 1, err
}

func (r *repository) Count(ctx context.Context) (int64, error) {
	var count int64
	if err := r.db.QueryRowContext(ctx, `select count(*) from dead_letter_events`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}
