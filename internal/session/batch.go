package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"traffic-studio/internal/scenario"

	"traffic-studio/internal/model"
)

// Batch runner (SIM-06): queued headless runs over seeds and control
// variants, BatchWorkers at a time. Every variant uses the same seeds, so
// demand and randomness are identical across variants (common random
// numbers, SCN-06).

type batchRunner struct {
	mu      sync.Mutex
	workers int
	running map[string]bool // run IDs started by the runner
	wake    chan struct{}
}

// Batch states.
const (
	BatchQueued    = "queued"
	BatchRunning   = "running"
	BatchCompleted = "completed"
	BatchCancelled = "cancelled"
)

// MaxBatchItems bounds a batch.
const MaxBatchItems = 200

// StartBatches starts the batch runner and requeues items a previous
// process left running.
func (m *Manager) StartBatches(ctx context.Context, workers int) error {
	if workers < 1 {
		workers = 1
	}
	m.batches = &batchRunner{workers: workers, running: map[string]bool{}, wake: make(chan struct{}, 1)}
	list, err := m.Store.ListBatches(ctx, "", "", "")
	if err != nil {
		return err
	}
	for i := range list {
		b := &list[i]
		changed := false
		for j := range b.Items {
			if b.Items[j].State == model.RunRunning {
				b.Items[j].State, b.Items[j].RunID, b.Items[j].Progress = BatchQueued, "", 0
				changed = true
			}
		}
		if changed {
			m.Store.SaveBatch(ctx, b)
		}
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.batchLoop(ctx)
	}()
	return nil
}

func (m *Manager) wakeBatches() {
	if m.batches == nil {
		return
	}
	select {
	case m.batches.wake <- struct{}{}:
	default:
	}
}

// QueueBatch validates and queues a batch.
func (m *Manager) QueueBatch(ctx context.Context, b *model.Batch) error {
	if m.batches == nil {
		return errors.New("the batch runner is not running")
	}
	if len(b.Items) == 0 || len(b.Items) > MaxBatchItems {
		return fmt.Errorf("a batch needs 1 to %d runs", MaxBatchItems)
	}
	b.State = BatchQueued
	for i := range b.Items {
		b.Items[i].State = BatchQueued
	}
	m.batches.mu.Lock()
	err := m.Store.SaveBatch(ctx, b)
	m.batches.mu.Unlock()
	m.wakeBatches()
	return err
}

// CancelBatch stops a batch's running items and cancels the queued ones.
func (m *Manager) CancelBatch(ctx context.Context, tenant, scope, id, actor string) (*model.Batch, error) {
	if m.batches == nil {
		return nil, errors.New("the batch runner is not running")
	}
	m.batches.mu.Lock()
	b, err := m.Store.GetBatch(ctx, tenant, scope, id)
	if err != nil {
		m.batches.mu.Unlock()
		return nil, err
	}
	var stop []string
	for i := range b.Items {
		switch b.Items[i].State {
		case BatchQueued:
			b.Items[i].State = BatchCancelled
		case model.RunRunning:
			stop = append(stop, b.Items[i].RunID)
		}
	}
	if b.State == BatchQueued || b.State == BatchRunning {
		b.State = BatchCancelled
		now := time.Now().UTC()
		b.EndedAt = &now
	}
	err = m.Store.SaveBatch(ctx, b)
	m.batches.mu.Unlock()
	for _, runID := range stop {
		m.Control(ctx, tenant, scope, runID, "stop", 0, actor)
	}
	return b, err
}

// BatchView adds live progress to a batch.
func (m *Manager) BatchView(b *model.Batch) {
	for i := range b.Items {
		it := &b.Items[i]
		if it.State != model.RunRunning || it.RunID == "" {
			continue
		}
		if st, ok := m.Status(b.Tenant, b.Scope, it.RunID); ok && st.EndS > st.BeginS {
			it.Progress = clamp01((st.SimTime - float64(st.BeginS)) / float64(st.EndS-st.BeginS))
		}
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (m *Manager) batchLoop(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		m.mu.Lock()
		closing := m.closing
		m.mu.Unlock()
		if closing {
			return
		}
		m.scheduleBatches(ctx)
		select {
		case <-ctx.Done():
			return
		case <-m.batches.wake:
		case <-tick.C:
		}
	}
}

// scheduleBatches starts queued items, oldest batch first, while workers
// are free.
func (m *Manager) scheduleBatches(ctx context.Context) {
	r := m.batches
	r.mu.Lock()
	defer r.mu.Unlock()
	free := r.workers - len(r.running)
	if free <= 0 {
		return
	}
	list, err := m.Store.ListBatches(ctx, "", "", "")
	if err != nil {
		m.Log.Warn("batch queue", "err", err)
		return
	}
	for bi := range list {
		b := &list[bi]
		for i := range b.Items {
			if free <= 0 {
				return
			}
			it := &b.Items[i]
			if it.State != BatchQueued {
				continue
			}
			opt := StartOptions{Headless: true, BatchID: b.ID, Variant: it.Variant, Seed: &it.Seed}
			if it.Variant != "" {
				variants := b.Variants
				if sc, err := m.Store.GetScenario(ctx, b.Tenant, b.Scope, b.ScenarioID); err == nil {
					if eff, _, err := scenario.Resolve(ctx, m.Store, sc); err == nil {
						variants = append(variants, eff.Variants...)
					}
				}
				for _, v := range variants {
					if v.Name == it.Variant && opt.Control == nil && opt.Plans == nil {
						if v.Control.Default != "" || len(v.Control.Assignments) > 0 {
							c := v.Control
							opt.Control = &c
						}
						opt.Plans = v.Plans
						if opt.Control == nil && opt.Plans == nil {
							opt.Control = &model.ControlSettings{}
						}
					}
				}
				if opt.Control == nil && opt.Plans == nil {
					it.State, it.Error = model.RunFailed, "variant "+it.Variant+" no longer exists"
					m.Store.SaveBatch(ctx, b)
					continue
				}
			}
			run, err := m.Start(ctx, b.Tenant, b.Scope, b.ScenarioID, b.CreatedBy, opt)
			if err != nil {
				it.State, it.Error = model.RunFailed, err.Error()
				if run != nil {
					it.RunID = run.ID
				}
			} else {
				it.State, it.RunID = model.RunRunning, run.ID
				r.running[run.ID] = true
				free--
				go m.watchBatchRun(b.Tenant, b.Scope, b.ID, run.ID)
			}
			if b.State == BatchQueued {
				b.State = BatchRunning
			}
			m.finishBatchIfDone(b)
			if err := m.Store.SaveBatch(ctx, b); err != nil {
				m.Log.Warn("save batch", "err", err)
			}
		}
	}
}

func (m *Manager) finishBatchIfDone(b *model.Batch) {
	for _, it := range b.Items {
		if it.State == BatchQueued || it.State == model.RunRunning {
			return
		}
	}
	if b.State != BatchCancelled {
		b.State = BatchCompleted
	}
	if b.EndedAt == nil {
		now := time.Now().UTC()
		b.EndedAt = &now
	}
}

// watchBatchRun records a batch run's outcome when its session ends.
func (m *Manager) watchBatchRun(tenant, scope, batchID, runID string) {
	m.mu.Lock()
	s := m.sessions[runID]
	m.mu.Unlock()
	if s != nil {
		<-s.done
	}
	m.mu.Lock()
	closing := m.closing
	m.mu.Unlock()
	r := m.batches
	r.mu.Lock()
	defer func() {
		r.mu.Unlock()
		m.wakeBatches()
	}()
	delete(r.running, runID)
	if closing {
		return // requeued at the next start
	}
	ctx := context.Background()
	run, err := m.Store.GetRun(ctx, tenant, scope, runID)
	if err != nil {
		return
	}
	b, err := m.Store.GetBatch(ctx, tenant, scope, batchID)
	if err != nil {
		return
	}
	for i := range b.Items {
		it := &b.Items[i]
		if it.RunID != runID {
			continue
		}
		it.State, it.Error, it.Progress = run.State, run.Error, 1
		if run.State == model.RunCompleted && run.Summary != nil && run.Summary.Partial && b.State == BatchCancelled {
			it.State = BatchCancelled
		}
		if run.Summary != nil {
			it.WallS = run.Summary.WallS
		}
	}
	m.finishBatchIfDone(b)
	if err := m.Store.SaveBatch(ctx, b); err != nil {
		m.Log.Warn("save batch", "err", err)
	}
}
