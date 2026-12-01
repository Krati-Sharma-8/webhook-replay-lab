package main

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"time"
)

//go:embed sql/001.sql
var migration string

//go:embed sql/claim.sql
var claimQuery string

//go:embed sql/state.sql
var snapshotQuery string

var errConflict = errors.New("event ID already has different bytes")
var errLimit = errors.New("demo limit reached")
var errState = errors.New("operation unavailable")

type store struct {
	db    *sql.DB
	lease time.Duration
}
type job struct {
	id, event, sid, token string
	raw                   []byte
	n                     int
}

func (s store) accept(ctx context.Context, sid, external, mode string, raw []byte) (string, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	// Serialize the per-session record budgets, including concurrent duplicate acknowledgements.
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT 1 FROM sessions WHERE id=$1 AND created>now()-interval '1 day' FOR UPDATE", sid).Scan(&count); err != nil {
		return "", 0, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM acks a JOIN events e ON e.id=a.event_id WHERE e.session_id=$1", sid).Scan(&count); err != nil {
		return "", 0, err
	}
	if count >= 64 {
		return "", 0, errLimit
	}
	var id string
	err = tx.QueryRowContext(ctx, "INSERT INTO events(session_id,external_id,raw,mode) VALUES($1,$2,$3,$4) ON CONFLICT(session_id,source,external_id) DO NOTHING RETURNING id", sid, external, raw, mode).Scan(&id)
	status := 202
	if errors.Is(err, sql.ErrNoRows) {
		var old []byte
		err = tx.QueryRowContext(ctx, "SELECT id,raw FROM events WHERE session_id=$1 AND source='store' AND external_id=$2", sid, external).Scan(&id, &old)
		if err != nil {
			return "", 0, err
		}
		if !bytes.Equal(old, raw) {
			return "", 0, errConflict
		}
		status = 200
	} else if err != nil {
		return "", 0, err
	} else {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE session_id=$1", sid).Scan(&count); err != nil {
			return "", 0, err
		}
		if count > 24 {
			return "", 0, errLimit
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO deliveries(event_id) VALUES($1)", id); err != nil {
			return "", 0, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO acks(event_id,status) VALUES($1,$2)", id, status); err != nil {
		return "", 0, err
	}
	return id, status, tx.Commit()
}

func (s store) claim(ctx context.Context) (job, error) {
	var j job
	var state string
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, claimQuery).Scan(&j.id, &j.event, &j.sid, &j.raw, &state, &j.n); err != nil {
		return j, err
	}
	if state == "running" {
		_, err = tx.ExecContext(ctx, "UPDATE attempts SET finished=clock_timestamp(),outcome='abandoned',detail='Lease expired before a result was recorded' WHERE delivery_id=$1 AND n=$2", j.id, j.n)
		if err != nil {
			return j, err
		}
		if j.n >= 3 {
			_, err = tx.ExecContext(ctx, "UPDATE deliveries SET state='unknown',claim=NULL,lease=NULL WHERE id=$1", j.id)
			if err != nil {
				return j, err
			}
			if err = tx.Commit(); err != nil {
				return j, err
			}
			return job{}, sql.ErrNoRows
		}
	}
	j.n++
	if err = tx.QueryRowContext(ctx, "UPDATE deliveries SET state='running',claim=gen_random_uuid(),lease=clock_timestamp()+$2*interval '1 millisecond' WHERE id=$1 RETURNING claim", j.id, s.lease.Milliseconds()).Scan(&j.token); err != nil {
		return j, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO attempts(delivery_id,n) VALUES($1,$2)", j.id, j.n); err != nil {
		return j, err
	}
	return j, tx.Commit()
}

type result struct {
	state, outcome, detail string
	status                 int
}

func (s store) finish(ctx context.Context, j job, r result, delay time.Duration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock first, then evaluate the deadline against the database wall clock.
	var active bool
	if err = tx.QueryRowContext(ctx, "SELECT true FROM deliveries WHERE id=$1 FOR UPDATE", j.id).Scan(&active); err != nil {
		return err
	}
	state := r.state
	if state == "retry" && j.n >= 3 {
		var ambiguous bool
		err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM attempts WHERE delivery_id=$1 AND outcome IN ('abandoned','ambiguous'))", j.id).Scan(&ambiguous)
		if err != nil {
			return err
		}
		state = "exhausted"
		if ambiguous || r.outcome == "ambiguous" {
			state = "unknown"
		}
	}
	var due time.Time
	err = tx.QueryRowContext(ctx, "UPDATE deliveries SET state=$3,claim=NULL,lease=NULL,due=clock_timestamp()+$4*interval '1 millisecond' WHERE id=$1 AND claim=$2 AND lease>clock_timestamp() RETURNING due", j.id, j.token, state, delay.Milliseconds()).Scan(&due)
	if err != nil {
		return err
	}
	var next any
	if state == "retry" {
		next = due
	}
	_, err = tx.ExecContext(ctx, "UPDATE attempts SET finished=clock_timestamp(),status=NULLIF($3,0),outcome=$4,detail=$5,next_retry=$6 WHERE delivery_id=$1 AND n=$2", j.id, j.n, r.status, r.outcome, r.detail, next)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s store) replay(ctx context.Context, sid, id, key string) (string, error) {
	// The guided flow offers one recovery operation per known failure.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var event string
	err = tx.QueryRowContext(ctx, "SELECT e.id FROM deliveries d JOIN events e ON e.id=d.event_id WHERE d.id=$1 AND e.session_id=$2 AND d.state='exhausted' AND e.mode='restored' AND d.parent IS NULL FOR UPDATE OF d", id, sid).Scan(&event)
	if err != nil {
		return "", err
	}
	var child, oldKey string
	err = tx.QueryRowContext(ctx, "SELECT id,operation FROM deliveries WHERE parent=$1", id).Scan(&child, &oldKey)
	if err == nil {
		if oldKey != key {
			return "", errState
		}
		return child, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	err = tx.QueryRowContext(ctx, "INSERT INTO deliveries(event_id,parent,operation) VALUES($1,$2,$3) RETURNING id", event, id, key).Scan(&child)
	if err != nil {
		return "", err
	}
	return child, tx.Commit()
}
