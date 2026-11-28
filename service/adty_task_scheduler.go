package service

import (
	"context"
	"runtime/debug"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/authz"
)

var (
	adtyBgMu     sync.Mutex
	adtyBgCtx    context.Context
	adtyBgCancel context.CancelFunc
	adtyBgWG     = &sync.WaitGroup{}

	adtyMasterTasksOnce sync.Once
)

func adtyBackgroundContext() context.Context {
	adtyBgMu.Lock()
	defer adtyBgMu.Unlock()
	if adtyBgCtx == nil {
		adtyBgCtx, adtyBgCancel = context.WithCancel(context.Background())
	}
	return adtyBgCtx
}

// AdtyBackgroundContext returns the shared cancellable context for background loops.
func AdtyBackgroundContext() context.Context {
	return adtyBackgroundContext()
}

func runAdtyTaskStep(name string, ctx context.Context, fn func(context.Context)) {
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			common.SysError(common.LogText("adty background task panic name=%s: %v\n%s", name, r, string(debug.Stack())))
		}
	}()
	fn(ctx)
}

// GoAdtySafe launches a tracked background goroutine protected by panic recovery
// and stack logging so an unhandled panic never crashes the server process.
func GoAdtySafe(name string, fn func()) {
	if fn == nil {
		return
	}
	adtyBgMu.Lock()
	if adtyBgWG == nil {
		adtyBgWG = &sync.WaitGroup{}
	}
	wg := adtyBgWG
	wg.Add(1)
	adtyBgMu.Unlock()
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				common.SysError(common.LogText("adty background goroutine panic name=%s: %v\n%s", name, r, string(debug.Stack())))
			}
		}()
		fn()
	}()
}

// RunAdtyTickerTask launches a periodic background task bound to the shared
// ADTY background context. Each tick runs inside panic recovery so a single
// failing iteration neither crashes the process nor terminates the worker loop.
func RunAdtyTickerTask(name string, interval time.Duration, fn func(context.Context)) {
	runAdtyTickerTaskWithOptions(name, 0, interval, false, fn)
}

func runAdtyTickerTaskWithOptions(name string, initialDelay, interval time.Duration, runImmediate bool, fn func(context.Context)) {
	if fn == nil || interval <= 0 {
		return
	}
	ctx := adtyBackgroundContext()
	GoAdtySafe(name, func() {
		if initialDelay > 0 {
			timer := time.NewTimer(initialDelay)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-timer.C:
			}
		}
		if runImmediate {
			if ctx.Err() != nil {
				return
			}
			runAdtyTaskStep(name, ctx, fn)
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if ctx.Err() != nil {
					return
				}
				runAdtyTaskStep(name, ctx, fn)
			}
		}
	})
}

// StopAdtyBackgroundTasksWithContext cancels the shared ADTY background context,
// stops authz policy sync, swaps in a fresh WaitGroup/context for future starts
// (preventing WaitGroup reuse panic if a timed-out Wait is still pending), and
// waits up to ctx's deadline for the stopped generation's goroutines to exit.
func StopAdtyBackgroundTasksWithContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	adtyBgMu.Lock()
	cancel := adtyBgCancel
	wg := adtyBgWG
	adtyBgCtx, adtyBgCancel = context.WithCancel(context.Background())
	adtyBgWG = &sync.WaitGroup{}
	adtyBgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	authz.StopPolicySync()

	if wg == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// StopAdtyBackgroundTasks cancels the shared ADTY background context and waits
// for tracked background goroutines to exit cleanly.
func StopAdtyBackgroundTasks() {
	_ = StopAdtyBackgroundTasksWithContext(context.Background())
}
