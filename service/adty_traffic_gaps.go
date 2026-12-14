package service

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// A Redis failure can lose both the counters and their matching events. Keep
// loss notices independent of Redis and scoped to the affected model and rollup.
// SQL stores coalesced outage deadlines and the identity of each observed
// Redis index. Counts, individual requests and latencies remain in Redis.
const trafficGapsKey = model.AdtyStoreOptionPrefix + "traffic_gaps_v3"

const trafficGapWriteTimeout = 2 * time.Second

var errTrafficIncomplete = errors.New("traffic monitor window has missing samples")

type trafficGapTracker struct {
	mu       sync.Mutex
	until    map[string]int64
	dirty    bool
	flushing chan struct{}
	wake     chan struct{}
}

var trafficLoss trafficGapTracker

const trafficWitnessPrefix = "index:"

// A new generation cannot erase the previous generation's evidence, including
// after a complete Redis flush. Markers expire with the last covered minute.
func (g *trafficGapTracker) observe(pairs []string, minute int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := 0; i < len(pairs); i += 2 {
		g.extend(trafficWitnessPrefix+pairs[i+1]+":"+pairs[i], minute+trafficMinuteRetention)
	}
	g.startFlushLocked()
}

func (g *trafficGapTracker) extend(key string, until int64) {
	if g.until == nil {
		g.until = make(map[string]int64)
	}
	if until > g.until[key] {
		g.until[key] = until
		g.dirty = true
	}
}

func (g *trafficGapTracker) markSeries(key string, until int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.extend(key, until)
	g.startFlushLocked()
}

func (g *trafficGapTracker) mark(samples ...trafficSample) {
	warnTrafficDropped()
	g.mu.Lock()
	defer g.mu.Unlock()
	// Round outwards so a prolonged outage costs at most one update per
	// affected series per minute. Never re-enable an incomplete minute early.
	for _, sample := range samples {
		deadline := sample.at.Truncate(time.Minute).Unix() + trafficMinuteRetention
		for _, series := range []trafficSeries{sample.trafficSeries, {site: sample.site, group: sample.group}} {
			g.extend(series.key(), deadline)
		}
	}
	g.startFlushLocked()
}

func (g *trafficGapTracker) startFlushLocked() {
	if !g.dirty || g.flushing != nil || model.DB == nil {
		return
	}
	g.flushing = make(chan struct{})
	g.wake = make(chan struct{}, 1)
	go g.flush(model.DB)
}

func (g *trafficGapTracker) flush(db *gorm.DB) {
	g.mu.Lock()
	defer func() { close(g.flushing); g.flushing = nil; g.wake = nil; g.mu.Unlock() }()
	backoff := 250 * time.Millisecond
	for g.dirty {
		now := time.Now().Unix()
		expired := func(_ string, until int64) bool { return until <= now }
		maps.DeleteFunc(g.until, expired)
		local := maps.Clone(g.until)
		g.dirty = false
		g.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), trafficGapWriteTimeout)
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			merged := make(map[string]int64)
			if _, err := model.ReadOptionStoreJSONForUpdate(tx, trafficGapsKey, &merged); err != nil {
				return err
			}
			if merged == nil {
				return errTrafficIncomplete
			}
			maps.DeleteFunc(merged, expired)
			for key, until := range local {
				merged[key] = max(merged[key], until)
			}
			return model.WriteOptionStoreJSON(tx, trafficGapsKey, merged)
		})
		cancel()
		g.mu.Lock()
		if err == nil {
			backoff = 250 * time.Millisecond
			if g.dirty {
				// Coalesce the burst of new keys at a minute boundary. Do
				// not hold the producer lock while waiting or writing SQL.
				wake := g.wake
				g.mu.Unlock()
				select {
				case <-time.After(100 * time.Millisecond):
				case <-wake:
				}
				g.mu.Lock()
			}
			continue
		}
		// A write-only node may never receive a dashboard request. Keep
		// ownership of the watermark until SQL recovers, coalescing any
		// further loss notices while waiting. Shutdown interrupts the wait.
		g.dirty = true
		wake := g.wake
		g.mu.Unlock()
		warnTrafficDropped()
		select {
		case <-time.After(backoff):
		case <-wake:
		}
		backoff = min(2*backoff, 30*time.Second)
		g.mu.Lock()
	}
}

func (g *trafficGapTracker) drain(ctx context.Context) {
	g.mu.Lock()
	g.startFlushLocked()
	done := g.flushing
	if done != nil {
		select {
		case g.wake <- struct{}{}:
		default:
		}
	}
	g.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			warnTrafficDropped()
		}
	}
}

// MonitorTrafficReader reads the shared outage ledger once per status
// request, not once per model. Local notices apply even before SQL commits.
type MonitorTrafficReader struct {
	gaps      map[string]int64
	witnesses map[string][]trafficWitness
	err       error
}

type trafficWitness struct {
	generation string
	until      int64
}

func NewMonitorTrafficReader(ctx context.Context) MonitorTrafficReader {
	var r MonitorTrafficReader
	if !common.RedisEnabled {
		return r
	}
	r.gaps = make(map[string]int64)
	if model.DB != nil {
		_, r.err = model.ReadOptionStoreJSON(model.DB.WithContext(ctx), trafficGapsKey, &r.gaps)
		if r.err != nil {
			return r
		}
		if r.gaps == nil {
			r.err = errTrafficIncomplete
			return r
		}
	}
	trafficLoss.mu.Lock()
	for key, until := range trafficLoss.until {
		r.gaps[key] = max(r.gaps[key], until)
	}
	trafficLoss.mu.Unlock()
	r.witnesses = make(map[string][]trafficWitness)
	for k, until := range r.gaps {
		if value, ok := strings.CutPrefix(k, trafficWitnessPrefix); ok {
			generation, key, _ := strings.Cut(value, ":")
			r.witnesses[key] = append(r.witnesses[key], trafficWitness{generation, until})
		}
	}
	return r
}

func (r MonitorTrafficReader) check(key trafficSeries, now int64) error {
	if r.err != nil {
		return r.err
	}
	k := key.key()
	trafficLoss.mu.Lock()
	until := trafficLoss.until[k]
	trafficLoss.mu.Unlock()
	if max(until, r.gaps[k]) > now {
		return errTrafficIncomplete
	}
	return nil
}
