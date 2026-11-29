package queries

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5"
)

// WriteBatcher groups independent write sets into one transaction so a single
// WAL fsync covers many requests.
//
// Why: every /api/send used to commit on its own, and the measured ceiling of
// this PostgreSQL is ~900 single-row commits/s (dbbench, 30 connections, fsync
// on). The send path therefore could not exceed roughly that rate no matter how
// fast the Go code was. One transaction per *batch* of requests amortises the
// fsync while keeping the visible semantics: a request's handler still returns
// only after its rows are committed, so read-your-writes holds exactly as before.
//
// Failure handling preserves per-request semantics: if the batch commit fails,
// each job is retried in a transaction of its own so only the genuinely failing
// request reports an error.
type WriteBatcher struct {
	store    *Store
	flushers int
	jobs     chan *writeJob
	wg       sync.WaitGroup
}

type writeJob struct {
	fn   func(pgx.Tx) error
	done chan error
	ctx  context.Context
}

// NewWriteBatcher starts flushers background workers. Call Close to stop them.
func NewWriteBatcher(store *Store, flushers int) *WriteBatcher {
	if flushers < 1 {
		flushers = 1
	}
	b := &WriteBatcher{store: store, flushers: flushers, jobs: make(chan *writeJob, 1024)}
	for i := 0; i < flushers; i++ {
		b.wg.Add(1)
		go b.run()
	}
	return b
}

func (b *WriteBatcher) run() {
	defer b.wg.Done()
	for job := range b.jobs {
		batch := []*writeJob{job}
	drain:
		for len(batch) < b.maxBatch() {
			select {
			case j, ok := <-b.jobs:
				if !ok {
					break drain
				}
				batch = append(batch, j)
			default:
				break drain
			}
		}
		b.commit(batch)
	}
}

func (b *WriteBatcher) maxBatch() int { return 32 }

func (b *WriteBatcher) commit(batch []*writeJob) {
	err := b.store.Tx(context.Background(), func(tx pgx.Tx) error {
		for _, job := range batch {
			if err := job.fn(tx); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		for _, job := range batch {
			job.done <- nil
		}
		return
	}
	// Attribute the failure: rerun each job on its own.
	for _, job := range batch {
		jer := err
		if len(batch) > 1 {
			jer = b.store.Tx(job.ctx, job.fn)
		}
		job.done <- jer
	}
}

// Do submits one write set and blocks until it is committed.
func (b *WriteBatcher) Do(ctx context.Context, fn func(pgx.Tx) error) error {
	job := &writeJob{fn: fn, done: make(chan error, 1), ctx: ctx}
	select {
	case b.jobs <- job:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-job.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops accepting work and waits for the flushers.
func (b *WriteBatcher) Close() {
	close(b.jobs)
	b.wg.Wait()
}
