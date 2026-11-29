package jsplugin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
	"github.com/QuantumNous/new-api/logger"
)

// runtimeWatchdog interrupts a runtime with timeoutError once it has run for
// its timeout, or with the context's cause once ctx ends. utils.fetch pauses
// it, so the timeout counts JavaScript time only. A timeout callback must
// finish before its runtime can be reused: merely stopping a timer does not
// wait for an already-started Interrupt call.
type runtimeWatchdog struct {
	runtime      *moejs.Runtime
	ctx          context.Context
	timeoutError error
	remaining    time.Duration
	started      time.Time
	watch        context.Context
	stopWatch    func() bool
	cancel       context.CancelFunc
	interrupted  chan struct{}
	paused       bool
}

func watchRuntimeContext(runtime *moejs.Runtime, ctx context.Context, timeout time.Duration, timeoutError error) *runtimeWatchdog {
	watchdog := &runtimeWatchdog{runtime: runtime, ctx: ctx, timeoutError: timeoutError, remaining: timeout}
	watchdog.start()
	return watchdog
}

func (w *runtimeWatchdog) start() {
	watch, cancel := context.WithTimeoutCause(w.ctx, w.remaining, w.timeoutError)
	interrupted := make(chan struct{})
	w.stopWatch = context.AfterFunc(watch, func() {
		w.runtime.Interrupt(context.Cause(watch))
		close(interrupted)
	})
	w.watch, w.cancel, w.interrupted = watch, cancel, interrupted
	w.started, w.paused = time.Now(), false
}

func (w *runtimeWatchdog) stop() {
	if w.paused {
		return
	}
	if !w.stopWatch() {
		<-w.interrupted
	}
	w.cancel()
}

// pause stops the clock while a host function waits. It reports false when
// the watchdog already fired: its interrupt is then ending the call, and the
// host function must return instead of waiting.
func (w *runtimeWatchdog) pause() bool {
	if !w.stopWatch() {
		<-w.interrupted
		return false
	}
	w.cancel()
	w.remaining -= time.Since(w.started)
	w.paused = true
	return true
}

// resume restarts the clock with the time left at pause and the same timeout
// cause. When the time is up or ctx ended meanwhile, it waits for the
// interrupt that follows, so the host function can return it.
func (w *runtimeWatchdog) resume() {
	w.start()
	if w.watch.Err() != nil {
		<-w.interrupted
	}
}

func (e *Engine) newRuntime(ctx context.Context) (*runtimeInstance, error) {
	// Code compiled from strings would bypass the upload-time syntax checks,
	// so eval and the Function constructors throw an EvalError.
	runtime := moejs.NewRuntime(moejs.Options{
		DisableDynamicCode: true,
		MemoryLimit:        e.memoryLimit,
	})
	logContext := &runtimeLogContext{context: ctx}
	instance := &runtimeInstance{runtime: runtime, logContext: logContext}
	logOutput := e.log
	if logOutput == nil {
		logOutput = func(message string) {
			logger.LogDebug(logContext.context, "task_plugin subsystem=runtime event=console message=%q", message)
		}
	}
	if err := injectGlobals(runtime, func() string {
		return fmt.Sprintf("[plugin:%s@%s]", e.key, e.version)
	}, e.now, logOutput, func() *runtimeCall { return instance.call }); err != nil {
		return nil, fmt.Errorf("inject plugin utils: %w", err)
	}
	hardenRuntimeGlobals(runtime.Realm())
	timedOut := errors.New("plugin initialization timed out")
	watchdog := watchRuntimeContext(runtime, ctx, e.timeout, timedOut)
	err := runtime.Load(e.module)
	watchdog.stop()
	runtime.ClearInterrupt()
	var interrupted *moejs.InterruptedError
	if errors.As(err, &interrupted) {
		return nil, fmt.Errorf("initialize plugin %s@%s: %w", e.key, e.version, interruptCause(interrupted))
	}
	if err != nil {
		return nil, fmt.Errorf("evaluate plugin: %w", err)
	}
	instance.globalBaseline = captureGlobalState(runtime.Realm())
	runtime.ReleaseCallData()
	return instance, nil
}

// coreBuiltinGlobals names every built-in constructor/namespace whose object
// and prototype must be pre-resolved, frozen, and snapshotted so plugin code
// cannot tamper with realm intrinsics or lazily materialize cold globals mid-call.
var coreBuiltinGlobals = []string{
	"Object",
	"Function",
	"Array",
	"Date",
	"String",
	"Number",
	"Boolean",
	"RegExp",
	"Error",
	"TypeError",
	"RangeError",
	"SyntaxError",
	"ReferenceError",
	"URIError",
	"EvalError",
	"JSON",
	"Math",
	"Map",
	"Set",
	"WeakMap",
	"WeakSet",
	"Promise",
	"Reflect",
	"Proxy",
	"Uint8Array",
	"Uint8ClampedArray",
	"Int8Array",
	"Uint16Array",
	"Int16Array",
	"Uint32Array",
	"Int32Array",
	"Float32Array",
	"Float64Array",
	"BigInt64Array",
	"BigUint64Array",
	"ArrayBuffer",
	"DataView",
	"Symbol",
	"BigInt",
}

func freezeProtoChain(realm *jsengine.Realm, obj *jsengine.Object) {
	for cur, depth := obj, 0; cur != nil && depth < 8; cur, depth = cur.Proto(), depth+1 {
		cur.Freeze(realm)
	}
}

func freezeObjectTree(realm *jsengine.Realm, obj *jsengine.Object, seen map[*jsengine.Object]struct{}, depth int) {
	if realm == nil || obj == nil || depth > 8 {
		return
	}
	if _, exists := seen[obj]; exists {
		return
	}
	seen[obj] = struct{}{}
	for _, key := range obj.OwnPropertyKeys() {
		if val, ok := obj.GetOwnDataValue(key); ok && val.IsObject() {
			freezeObjectTree(realm, val.AsObject(), seen, depth+1)
		}
	}
	obj.Freeze(realm)
}

func hardenRuntimeGlobals(realm *jsengine.Realm) {
	if realm == nil || realm.Global == nil {
		return
	}
	seen := make(map[*jsengine.Object]struct{}, 64)
	for _, hostName := range []string{"utils", "console"} {
		if val, ok := realm.Global.GetOwnDataValue(realm.KeyFromGoString(hostName)); ok && val.IsObject() {
			freezeObjectTree(realm, val.AsObject(), seen, 0)
		}
	}
	protoKey := realm.KeyFromGoString("prototype")
	for _, name := range coreBuiltinGlobals {
		val, err := realm.Global.GetProp(realm, realm.KeyFromGoString(name))
		if err != nil || !val.IsObject() {
			continue
		}
		obj := val.AsObject()
		freezeProtoChain(realm, obj)
		if protoVal, pErr := obj.GetProp(realm, protoKey); pErr == nil && protoVal.IsObject() {
			freezeProtoChain(realm, protoVal.AsObject())
		}
	}
	if realm.Intrinsics != nil {
		for _, intrinsic := range []*jsengine.Object{
			realm.ObjectPrototype,
			realm.FunctionPrototype,
			realm.ArrayPrototype,
			realm.StringPrototype,
			realm.NumberPrototype,
			realm.BooleanPrototype,
			realm.ErrorPrototype,
			realm.RegExpPrototype,
			realm.DatePrototype,
			realm.BigIntPrototype,
			realm.ArrayIteratorPrototype,
			realm.IteratorPrototype,
			realm.StringIteratorPrototype,
			realm.MapIteratorPrototype,
			realm.SetIteratorPrototype,
			realm.RegExpStringIteratorPrototype,
			realm.ObjectCtor,
			realm.FunctionCtor,
			realm.ArrayCtor,
			realm.StringCtor,
			realm.NumberCtor,
			realm.BooleanCtor,
			realm.RegExpCtor,
			realm.DateCtor,
			realm.JSON,
			realm.Math,
		} {
			if intrinsic != nil {
				freezeProtoChain(realm, intrinsic)
			}
		}
	}
}

type objectStateSnapshot struct {
	obj   *jsengine.Object
	proto *jsengine.Object
	props map[jsengine.PropertyKey]jsengine.PropertyDescriptor
}

type globalStateSnapshot struct {
	protoEpoch uint32
	objects    []objectStateSnapshot
}

func captureGlobalState(realm *jsengine.Realm) *globalStateSnapshot {
	if realm == nil || realm.Global == nil {
		return nil
	}
	seen := make(map[*jsengine.Object]struct{}, 64)
	objects := make([]objectStateSnapshot, 0, 64)
	addObject := func(obj *jsengine.Object) {
		if obj == nil {
			return
		}
		if _, exists := seen[obj]; exists {
			return
		}
		seen[obj] = struct{}{}
		keys := obj.OwnPropertyKeys()
		props := make(map[jsengine.PropertyKey]jsengine.PropertyDescriptor, len(keys))
		for _, key := range keys {
			if desc, ok := obj.GetOwnProperty(key); ok {
				props[key] = desc
			}
		}
		objects = append(objects, objectStateSnapshot{
			obj:   obj,
			proto: obj.Proto(),
			props: props,
		})
	}

	addObject(realm.Global)
	if utilsVal, ok := realm.Global.GetOwnDataValue(realm.KeyFromGoString("utils")); ok && utilsVal.IsObject() {
		utilsObj := utilsVal.AsObject()
		addObject(utilsObj)
		if jsonVal, ok := utilsObj.GetOwnDataValue(realm.KeyFromGoString("json")); ok && jsonVal.IsObject() {
			addObject(jsonVal.AsObject())
		}
		if protoVal, ok := utilsObj.GetOwnDataValue(realm.KeyFromGoString("protocol")); ok && protoVal.IsObject() {
			addObject(protoVal.AsObject())
		}
	}
	if consoleVal, ok := realm.Global.GetOwnDataValue(realm.KeyFromGoString("console")); ok && consoleVal.IsObject() {
		addObject(consoleVal.AsObject())
	}
	addProtoChain := func(obj *jsengine.Object) {
		for cur, depth := obj, 0; cur != nil && depth < 8; cur, depth = cur.Proto(), depth+1 {
			addObject(cur)
		}
	}
	protoKey := realm.KeyFromGoString("prototype")
	for _, name := range coreBuiltinGlobals {
		if val, ok := realm.Global.GetOwnDataValue(realm.KeyFromGoString(name)); ok && val.IsObject() {
			obj := val.AsObject()
			addProtoChain(obj)
			if protoVal, ok := obj.GetOwnDataValue(protoKey); ok && protoVal.IsObject() {
				addProtoChain(protoVal.AsObject())
			}
		}
	}
	if realm.Intrinsics != nil {
		for _, intrinsic := range []*jsengine.Object{
			realm.ObjectPrototype,
			realm.FunctionPrototype,
			realm.ArrayPrototype,
			realm.StringPrototype,
			realm.NumberPrototype,
			realm.BooleanPrototype,
			realm.ErrorPrototype,
			realm.RegExpPrototype,
			realm.DatePrototype,
			realm.BigIntPrototype,
			realm.ArrayIteratorPrototype,
			realm.IteratorPrototype,
			realm.StringIteratorPrototype,
			realm.MapIteratorPrototype,
			realm.SetIteratorPrototype,
			realm.RegExpStringIteratorPrototype,
			realm.ObjectCtor,
			realm.FunctionCtor,
			realm.ArrayCtor,
			realm.StringCtor,
			realm.NumberCtor,
			realm.BooleanCtor,
			realm.RegExpCtor,
			realm.DateCtor,
			realm.JSON,
			realm.Math,
		} {
			addProtoChain(intrinsic)
		}
	}
	return &globalStateSnapshot{
		protoEpoch: realm.ProtoEpoch(),
		objects:    objects,
	}
}

func (i *runtimeInstance) isGlobalDirty() bool {
	if i == nil || i.runtime == nil || i.globalBaseline == nil {
		return false
	}
	realm := i.runtime.Realm()
	if realm == nil {
		return true
	}
	if realm.ProtoEpoch() != i.globalBaseline.protoEpoch {
		return true
	}
	for _, snap := range i.globalBaseline.objects {
		if snap.obj.Proto() != snap.proto {
			return true
		}
		keys := snap.obj.OwnPropertyKeys()
		if len(keys) != len(snap.props) {
			return true
		}
		for _, key := range keys {
			orig, exists := snap.props[key]
			if !exists {
				return true
			}
			cur, ok := snap.obj.GetOwnProperty(key)
			if !ok || cur != orig {
				return true
			}
		}
	}
	return false
}
