package postgres

import (
	"context"
	"github.com/agent-continuity/agent-continuity-master/internal/license"
	"github.com/jackc/pgx/v5"
)

const installationSQL = `SELECT deployment_id,started_at,signed_lease FROM deployment_license WHERE singleton`

func installation(row pgx.Row) (license.Installation, error) {
	var i license.Installation
	err := row.Scan(&i.ID, &i.Started, &i.Token)
	return i, err
}
func (s *Store) Installation(ctx context.Context) (license.Installation, error) {
	return installation(s.pool.QueryRow(ctx, installationSQL))
}
func (s *Store) StoreLicense(ctx context.Context, token string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	i, err := installation(tx.QueryRow(ctx, installationSQL+" FOR UPDATE"))
	if err != nil {
		return err
	}
	if err = i.Accept(token, s.now()); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE deployment_license SET signed_lease=$1 WHERE singleton`, token); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
