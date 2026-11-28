package service

import (
	"context"
	"runtime/debug"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var (
	adtyBgMu     sync.Mutex
	adtyBgCtx    context.Context
	adtyBgCancel context.CancelFunc
	adtyBgWG     sync.WaitGroup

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
	adtyBgWG.Add(1)
	go func() {
		defer adtyBgWG.Done()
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

// StopAdtyBackgroundTasks cancels the shared ADTY background context, stops
// auxiliary loops, and waits for tracked background goroutines to exit cleanly.
func StopAdtyBackgroundTasks() {
	adtyBgMu.Lock()
	cancel := adtyBgCancel
	adtyBgCtx, adtyBgCancel = context.WithCancel(context.Background())
	adtyBgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	stopAdtyTelegramDeliveryTask()
	adtyBgWG.Wait()
}
