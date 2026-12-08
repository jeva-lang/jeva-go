package jeva

import (
	"context"
	"errors"
	"sync"
)

// errDrained is returned by the built-in queue's Take once the app is
// stopping and the queue is empty.
var errDrained = errors.New("jeva: queue drained")

// memQueue is the built-in queue: a buffered channel.
type memQueue struct {
	ch        chan Queued
	closed    chan struct{} // no more Puts
	drain     chan struct{} // Take returns errDrained when empty
	closeOnce sync.Once
	drainOnce sync.Once
}

func newMemQueue(size int) *memQueue {
	return &memQueue{ch: make(chan Queued, size), closed: make(chan struct{}), drain: make(chan struct{})}
}

func (m *memQueue) Put(ctx context.Context, q Queued) error {
	select {
	case <-m.closed:
		return ErrClosed
	default:
	}
	select {
	case m.ch <- q:
		return nil
	case <-m.closed:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *memQueue) TryPut(q Queued) error {
	select {
	case <-m.closed:
		return ErrClosed
	default:
	}
	select {
	case m.ch <- q:
		return nil
	default:
		return ErrQueueFull
	}
}

func (m *memQueue) Take(ctx context.Context) (Queued, error) {
	select {
	case q := <-m.ch:
		return q, nil
	case <-m.drain:
		select {
		case q := <-m.ch:
			return q, nil
		default:
			return Queued{}, errDrained
		}
	case <-ctx.Done():
		return Queued{}, ctx.Err()
	}
}

func (m *memQueue) Done(context.Context, Queued) error { return nil }

func (m *memQueue) close()      { m.closeOnce.Do(func() { close(m.closed) }) }
func (m *memQueue) startDrain() { m.drainOnce.Do(func() { close(m.drain) }) }

// signal is a broadcast: waiters take the current channel, and every
// change closes it and makes a new one. Callers hold the owner's mutex.
type signal struct{ ch chan struct{} }

func (s *signal) wait() <-chan struct{} {
	if s.ch == nil {
		s.ch = make(chan struct{})
	}
	return s.ch
}

func (s *signal) broadcast() {
	if s.ch != nil {
		close(s.ch)
		s.ch = nil
	}
}

// slots counts the workers in use: messages running, and messages taken
// from the queue that wait for an earlier message with the same key.
type slots struct {
	mu      sync.Mutex
	used    int
	max     int
	changed signal
}

func (s *slots) acquire(ctx context.Context) error {
	s.mu.Lock()
	for s.used >= s.max {
		ch := s.changed.wait()
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
	}
	s.used++
	s.mu.Unlock()
	return nil
}

func (s *slots) release() {
	s.mu.Lock()
	s.used--
	s.changed.broadcast()
	s.mu.Unlock()
}

func (s *slots) setMax(n int) {
	s.mu.Lock()
	s.max = n
	s.changed.broadcast()
	s.mu.Unlock()
}

// gate lets runs enter while no switch is in progress, and lets a switch
// happen once every run inside has left (api.md §11.1, guarantee 3). A
// waiting switch keeps new runs out, so it cannot be starved.
type gate struct {
	mu        sync.Mutex
	inside    int
	switching bool
	changed   signal
}

func (g *gate) enter() {
	g.mu.Lock()
	for g.switching {
		ch := g.changed.wait()
		g.mu.Unlock()
		<-ch
		g.mu.Lock()
	}
	g.inside++
	g.mu.Unlock()
}

func (g *gate) leave() {
	g.mu.Lock()
	g.inside--
	g.changed.broadcast()
	g.mu.Unlock()
}

// switchTo waits until no run is inside, then calls f. If ctx ends first it
// gives up and lets runs enter again.
func (g *gate) switchTo(ctx context.Context, f func()) error {
	g.mu.Lock()
	for g.switching {
		ch := g.changed.wait()
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		g.mu.Lock()
	}
	g.switching = true
	for g.inside > 0 {
		ch := g.changed.wait()
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			g.mu.Lock()
			g.switching = false
			g.changed.broadcast()
			g.mu.Unlock()
			return ctx.Err()
		}
		g.mu.Lock()
	}
	f()
	g.switching = false
	g.changed.broadcast()
	g.mu.Unlock()
	return nil
}
