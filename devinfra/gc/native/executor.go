package main

import (
	"context"
	"sync"
)

// Producers and workers apply each result under one lock. A callback may
// schedule dependent work before the producer or worker leaves the group.
type executor struct {
	ctx   context.Context
	mu    sync.Mutex
	tasks sync.WaitGroup
}

func (e *executor) apply(f func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f()
}

// An inspector can abandon a blocked filesystem read. A producer that may
// still be sending after cancellation must instead drain through channel close.
func observe[T any](e *executor, input <-chan T, abandon <-chan struct{}, receive func(T), closed func()) {
	if input == nil {
		return
	}
	e.tasks.Go(func() {
		if closed != nil {
			defer e.apply(closed)
		}
		for {
			select {
			case item, ok := <-input:
				if !ok {
					return
				}
				e.apply(func() {
					if e.ctx.Err() == nil {
						receive(item)
					}
				})
			case <-abandon:
				return
			}
		}
	})
}

// submit runs within apply. Each work function owns a resource slot across
// jobs, e.g. one persistent git merge-tree process. Only its idle→busy
// transition starts a goroutine, including when there are many queued jobs.
type workQueue[T, R any] struct {
	executor *executor
	idle     []func(T) R
	waiting  []T
	finish   func(T, R)
}

func (q *workQueue[T, R]) submit(job T) {
	e := q.executor
	if e.ctx.Err() != nil {
		return
	}
	if len(q.idle) == 0 {
		q.waiting = append(q.waiting, job)
		return
	}
	last := len(q.idle) - 1
	work := q.idle[last]
	q.idle = q.idle[:last]
	e.tasks.Go(func() {
		for {
			result := work(job)
			e.mu.Lock()
			q.finish(job, result)
			if e.ctx.Err() != nil || len(q.waiting) == 0 {
				q.waiting = nil
				q.idle = append(q.idle, work)
				e.mu.Unlock()
				return
			}
			job = q.waiting[0]
			var zero T
			q.waiting[0] = zero
			q.waiting = q.waiting[1:]
			e.mu.Unlock()
		}
	})
}
