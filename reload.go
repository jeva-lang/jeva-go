package jeva

import (
	"context"
	"time"
)

// Reload recompiles the program from the app's sources and, if it is valid,
// puts it live without losing or breaking any message (api.md §11). On
// failure the current version keeps running and the error is returned.
// Reloading unchanged sources does nothing.
//
// The switch waits until every run of the current version has finished.
// When Reload is called from inside one of the app's own runs, with that
// run's context (a service that edits the program, say), it returns once
// the new version is valid, and the switch happens after the run ends.
func (a *App) Reload(ctx context.Context) error {
	return a.apply(ctx, nil)
}

// Update is Reload with a new configuration: new sources, bindings,
// workers, timeouts, limits or callbacks. The same guarantees apply. Queue
// and QueueSize are fixed when the app is loaded; Update ignores them.
func (a *App) Update(ctx context.Context, cfg AppConfig) error {
	cfg = normalize(cfg)
	return a.apply(ctx, &cfg)
}

func (a *App) apply(ctx context.Context, update *AppConfig) error {
	inRun := ctx.Value(runKey{}) == a
	if !inRun {
		a.reloadMu.Lock()
		defer a.reloadMu.Unlock()
		return a.applyLocked(ctx, update, nil)
	}
	// Called from inside a run: building can happen now, but the switch
	// must wait for this run, so it happens in the background.
	built := make(chan error, 1)
	go func() {
		a.reloadMu.Lock()
		defer a.reloadMu.Unlock()
		a.applyLocked(context.WithoutCancel(a.ctx), update, built)
	}()
	select {
	case err := <-built:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// applyLocked builds a new version and switches to it. When built is not
// nil, the outcome of building is sent on it before the switch.
func (a *App) applyLocked(ctx context.Context, update *AppConfig, built chan<- error) error {
	cfg := a.cfg
	if update != nil {
		cfg = *update
		cfg.Queue, cfg.QueueSize = a.cfg.Queue, a.cfg.QueueSize
	}
	old := a.live.Load()
	nv, snap, err := a.build(cfg)
	a.stamps = snap.stamps()
	ev := ReloadEvent{App: a.name, From: old.prog.version}
	if err == nil && update == nil && nv.prog.version == old.prog.version {
		if built != nil {
			built <- nil
		}
		return nil // unchanged
	}
	if err != nil {
		ev.Err = err
		a.failedReloads.Add(1)
		a.report(old, cfg, ev)
		if built != nil {
			built <- err
		}
		return err
	}
	if built != nil {
		built <- nil
	}
	ev.Changed = nv.prog.changed(old.prog)
	start := time.Now()
	err = a.gate.switchTo(ctx, func() {
		a.live.Store(nv)
		if update != nil {
			a.cfg = cfg
			a.slots.setMax(cfg.Workers)
		}
	})
	ev.Wait = time.Since(start)
	if err != nil {
		ev.Err = err
		a.failedReloads.Add(1)
		a.report(old, cfg, ev)
		return err
	}
	ev.To = nv.prog.version
	a.reloads.Add(1)
	for _, w := range nv.prog.warnings {
		nv.log.Warn("jeva: "+w.Message, "pos", w.Pos.String(), "code", w.Code)
	}
	a.report(nv, cfg, ev)
	return nil
}

func (a *App) report(v *version, cfg AppConfig, ev ReloadEvent) {
	if ev.Err != nil {
		v.log.Error("jeva: reload failed; the current version keeps running",
			"version", ev.From, "err", ev.Err.Error())
	} else {
		v.log.Info("jeva: reloaded", "from", ev.From, "to", ev.To, "changed", ev.Changed, "wait", ev.Wait)
	}
	if cfg.OnReload != nil {
		callback(v.log, "OnReload", func() { cfg.OnReload(ev) })
	}
}

// watch checks the sizes and modification times of the files the last
// build read, and reloads when one changes, appears or disappears. A build
// that fails is not retried until the files change again.
func (a *App) watch(every time.Duration) {
	defer close(a.watching)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
		}
		a.reloadMu.Lock()
		changed := false
		for name, s := range a.stamps {
			if !stampOf(a.cfg.Sources, name).same(s) {
				changed = true
				break
			}
		}
		if changed {
			a.applyLocked(a.ctx, nil, nil)
		}
		a.reloadMu.Unlock()
	}
}
