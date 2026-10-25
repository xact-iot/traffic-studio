package api

import (
	"context"
	"time"

	"traffic-studio/internal/model"
)

// jobStep updates a job step and saves the job.
type jobStep func(name, state, detail string)

// startJob saves a running job with the given steps and runs fn in the
// background. fn's error (and log tail) fails the job; otherwise it
// completes. done runs after the job ends, for auditing.
func (s *Service) startJob(ctx context.Context, c Caller, networkID, kind string, steps [][2]string, timeout time.Duration,
	fn func(ctx context.Context, job *model.Job, step jobStep) (string, error), done func(ctx context.Context, job *model.Job, err error)) (*model.Job, error) {
	job := &model.Job{Tenant: c.Tenant, Scope: c.Scope, NetworkID: networkID, Kind: kind, State: "running", CreatedBy: c.UserID}
	for _, st := range steps {
		job.Steps = append(job.Steps, model.JobStep{Name: st[0], Label: st[1], State: "pending"})
	}
	if err := s.Store.SaveJob(ctx, job); err != nil {
		return nil, err
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		step := func(name, state, detail string) {
			now := time.Now().UTC()
			for i := range job.Steps {
				if job.Steps[i].Name == name {
					job.Steps[i].State, job.Steps[i].Detail = state, detail
					if state == "running" {
						job.Steps[i].StartedAt = &now
					} else {
						job.Steps[i].EndedAt = &now
					}
				}
			}
			s.Store.SaveJob(bg, job)
		}
		logTail, err := fn(bg, job, step)
		if err != nil {
			job.State, job.Error, job.LogExcerpt = "failed", editErr(err).Error(), logTail
			for i := range job.Steps {
				if job.Steps[i].State == "running" {
					job.Steps[i].State = "failed"
				}
			}
		} else {
			job.State = "completed"
		}
		s.Store.SaveJob(bg, job)
		if done != nil {
			done(bg, job, err)
		}
	}()
	return job, nil
}
