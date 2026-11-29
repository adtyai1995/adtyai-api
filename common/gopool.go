package common

import (
	"context"
	"runtime/debug"
)

const (
	defaultGoPoolCapacity = 1024
	relayGoPoolCapacity   = 16384
)

type boundedGoPool struct {
	name         string
	sem          chan struct{}
	panicHandler func(ctx context.Context, r any)
}

func newBoundedGoPool(name string, capacity int, panicHandler func(ctx context.Context, r any)) *boundedGoPool {
	if capacity <= 0 {
		capacity = defaultGoPoolCapacity
	}
	return &boundedGoPool{
		name:         name,
		sem:          make(chan struct{}, capacity),
		panicHandler: panicHandler,
	}
}

func (p *boundedGoPool) Go(f func()) {
	p.CtxGo(context.Background(), f)
}

func (p *boundedGoPool) CtxGo(ctx context.Context, f func()) {
	if f == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.sem <- struct{}{}
	go func() {
		defer func() {
			<-p.sem
		}()
		defer func() {
			if r := recover(); r != nil {
				if p.panicHandler != nil {
					p.panicHandler(ctx, r)
				} else {
					SysError(LogText("panic in %s: %v\n%s", p.name, r, string(debug.Stack())))
				}
			}
		}()
		f()
	}()
}

var (
	defaultGoPool = newBoundedGoPool("common.GoPool", defaultGoPoolCapacity, nil)
	relayGoPool   = newBoundedGoPool("gopool.RelayPool", relayGoPoolCapacity, func(ctx context.Context, r any) {
		if stopChan, ok := ctx.Value("stop_chan").(chan bool); ok {
			SafeSendBool(stopChan, true)
		}
		SysError(LogText("panic in gopool.RelayPool: %v", r))
	})
)

// Go runs f asynchronously in the bounded default pool with panic recovery.
func Go(f func()) {
	defaultGoPool.Go(f)
}

// SafeGo runs f asynchronously in the bounded default pool with panic recovery.
func SafeGo(f func()) {
	defaultGoPool.Go(f)
}

// CtxGo runs f asynchronously in the bounded default pool with ctx and panic recovery.
func CtxGo(ctx context.Context, f func()) {
	defaultGoPool.CtxGo(ctx, f)
}

// RelayGo runs f asynchronously in the bounded relay pool with panic recovery.
func RelayGo(f func()) {
	relayGoPool.Go(f)
}

// RelayCtxGo runs f asynchronously in the bounded relay pool with stop_chan panic notification.
func RelayCtxGo(ctx context.Context, f func()) {
	relayGoPool.CtxGo(ctx, f)
}
