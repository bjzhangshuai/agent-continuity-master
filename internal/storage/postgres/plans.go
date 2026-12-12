package postgres

import (
	"context"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
	"github.com/jackc/pgx/v5"
)

func (s *Store) ConfigurePlans(ctx context.Context, p plans.Policy) error {
	_, err := s.pool.Exec(ctx, `UPDATE plan_policy SET free=$1,test_mode=$2 WHERE singleton`, operations.Encode(p.Free), p.TestMode)
	return err
}

func projectGrant(ctx context.Context, tx pgx.Tx, d protocol.BillingDocument) error {
	if d.Invoice.SourceKind != "plan" {
		return nil
	}
	g, ok := plans.Grant(d)
	if !ok {
		_, e := tx.Exec(ctx, `UPDATE plan_grants SET active=false WHERE invoice_id=$1`, d.Invoice.ID)
		return e
	}
	_, e := tx.Exec(ctx, `INSERT INTO plan_grants(invoice_id,scope,test_mode,active,starts_at,expires_at,snapshot)
 VALUES($1,$2,$3,true,$4,$5,$6) ON CONFLICT(invoice_id) DO UPDATE SET active=true`, g.InvoiceID, plans.Scope(d.Invoice.AccountID, d.Invoice.OrganizationID), d.Invoice.TestMode, g.Starts, g.Ends, operations.Encode(g))
	return e
}

type quotaQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func limits(ctx context.Context, q quotaQuery, k string, now time.Time) (protocol.PlanStatus, error) {
	var f protocol.Benefits
	var grants []protocol.PlanGrant
	var used, replies, reserved, tokens, cost int64
	var v protocol.PlanStatus
	e := q.QueryRow(ctx, `SELECT p.free,COALESCE((
 SELECT jsonb_agg(snapshot||jsonb_build_object('credits_spent',spent)) FROM plan_grants g
 WHERE g.scope=$1 AND g.active AND g.test_mode=p.test_mode AND g.starts_at<=$2 AND g.expires_at>$2),'[]'::jsonb),
 COALESCE(d.messages,0),COALESCE(d.replies,0),COALESCE(s.reserved,0),COALESCE(d.model_tokens,0),COALESCE(d.cost_micros,0)
 FROM plan_policy p LEFT JOIN plan_daily d ON d.scope=$1 AND d.day=($2::timestamptz AT TIME ZONE 'UTC')::date
 LEFT JOIN plan_storage s ON s.scope=$1 WHERE p.singleton`, k, now).Scan(&f, &grants, &used, &replies, &reserved, &tokens, &cost)
	if e != nil {
		return v, e
	}
	v = plans.Resolve(f, grants, now)
	v.Tokens, v.Cost = tokens, cost
	v.Used, v.Replies, v.Reserved = used, replies, reserved
	return v, nil
}

func (s *Store) PlanStatus(ctx context.Context, a, o string) (protocol.PlanStatus, error) {
	return limits(ctx, s.pool, plans.Scope(a, o), s.now())
}

// Called after idempotency checks, in the event or bot intent transaction.
// Conditional writes protect the shared allowance even across API replicas.
func charge(ctx context.Context, tx pgx.Tx, k string, now time.Time, bot *plans.BotUse) error {
	v, e := limits(ctx, tx, k, now)
	if e != nil {
		return e
	}
	day := now.UTC().Format("2006-01-02")
	if bot != nil {
		if e = plans.CheckBot(v, *bot); e != nil {
			return e
		}
		tag, e := tx.Exec(ctx, `INSERT INTO plan_daily(scope,day,replies) VALUES($1,$2,1)
 ON CONFLICT(scope,day) DO UPDATE SET replies=plan_daily.replies+1 WHERE plan_daily.replies<$3`, k, day, v.Effective.DailyReplies)
		if e == nil && tag.RowsAffected() == 0 {
			return plans.ErrReplies
		}
		return e
	}
	if v.Used < v.Effective.DailyMessages {
		tag, e := tx.Exec(ctx, `INSERT INTO plan_daily(scope,day,messages) VALUES($1,$2,1)
 ON CONFLICT(scope,day) DO UPDATE SET messages=plan_daily.messages+1 WHERE plan_daily.messages<$3`, k, day, v.Effective.DailyMessages)
		if e != nil || tag.RowsAffected() == 1 {
			return e
		}
	}
	for _, g := range v.Grants {
		if g.Spent >= g.Benefits.Credits {
			continue
		}
		tag, e := tx.Exec(ctx, `UPDATE plan_grants SET spent=spent+1 WHERE invoice_id=$1 AND active AND spent<$2`, g.InvoiceID, g.Benefits.Credits)
		if e != nil || tag.RowsAffected() == 1 {
			return e
		}
	}
	return plans.ErrMessages
}

func (s *Store) ReserveTransfer(ctx context.Context, a, o string, n int64) (time.Duration, error) {
	var us int64
	err := s.pool.QueryRow(ctx, `WITH rate AS (
 SELECT greatest((free->>'bytes_per_second')::bigint,
 (SELECT max((snapshot->'benefits'->>'bytes_per_second')::bigint) FROM plan_grants g
 WHERE g.scope=$1 AND g.active AND g.test_mode=p.test_mode AND g.starts_at<=now() AND g.expires_at>now())) AS bps FROM plan_policy p WHERE singleton),
 cost AS (SELECT ($2::float8/bps)*interval '1 second' AS duration FROM rate)
 INSERT INTO plan_transfer(scope,next_at) SELECT $1,clock_timestamp()+duration FROM cost
 ON CONFLICT(scope) DO UPDATE SET next_at=greatest(plan_transfer.next_at,clock_timestamp())+(SELECT duration FROM cost)
 RETURNING greatest(0,extract(epoch FROM(next_at-clock_timestamp()))*1000000)::bigint`, plans.Scope(a, o), n).Scan(&us)
	return time.Duration(us) * time.Microsecond, err
}

func (s *Store) ListBotTurns(ctx context.Context, task string, limit int) ([]operations.Record, error) {
	rows, e := s.pool.Query(ctx, `SELECT `+operationColumns+` FROM workflow_operations WHERE kind='bot' AND status='completed' AND resource_id=$1 ORDER BY updated_at DESC,operation_id DESC LIMIT NULLIF($2,0)`, task, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []operations.Record
	for rows.Next() {
		r, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
