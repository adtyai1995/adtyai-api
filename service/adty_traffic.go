package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	trafficWindowSeconds   = 48 * 60 * 60
	trafficMinuteRetention = 24*60*60 + 60
	TrafficHealthSeconds   = 10 * 60
)

// TrafficMinute contains terminal outcomes, with successful latency samples only.
// Streak holds the complete ordered health window only. Keeping the counters
// separate lets older history expire the per-event detail after ten minutes.
type TrafficMinute struct {
	Time             int64
	FirstAt          int64 `json:",omitempty"`
	Success, Failure int64
	LatencySumMs     float64
	LatencyCount     int64
	LatencyKind      string
	Streak           []bool `json:"-"`
	LastAt           int64  `json:"-"`
	seconds          []uint8
}

// OutcomeTime returns the actual completion second, not the time a worker
// processed the write. A one-second burst needs no separate offset slice.
func (m TrafficMinute) OutcomeTime(i int) int64 {
	if len(m.seconds) > 0 {
		return m.Time + int64(m.seconds[i])
	}
	return max(m.LastAt, m.Time)
}

type trafficSeries struct {
	site         int
	group, model string
}

func (s trafficSeries) key() string {
	// A shared hash tag keeps the group rollup and its model in one Redis slot.
	enc := base64.RawURLEncoding
	return fmt.Sprintf("adty:traffic:v3:{%d:%s}:%s", s.site, enc.EncodeToString([]byte(s.group)), enc.EncodeToString([]byte(s.model)))
}

type trafficSample struct {
	trafficSeries
	at      time.Time
	success bool
	kind    string
	ms      float64
}

// Within-minute nanoseconds fit exactly in Lua numbers. Sign encodes success,
// and the one-based offset keeps a failure at the minute boundary unambiguous.
func (s trafficSample) stamp() int64 {
	offset := int64(s.at.Sub(s.at.Truncate(time.Minute))) + 1
	if !s.success {
		return -offset
	}
	return offset
}

type trafficBucket struct {
	TrafficMinute
	Tail     []int64
	bySecond map[int64]*TrafficMinute
}

func (m *TrafficMinute) appendOutcome(offset int64, success bool, now int64) {
	second := m.Time + (offset-1)/int64(time.Second)
	if second > now-TrafficHealthSeconds && second <= now {
		if m.seconds == nil && len(m.Streak) > 0 && m.LastAt != second {
			m.seconds = make([]uint8, len(m.Streak))
			for i := range m.seconds {
				m.seconds[i] = uint8(m.LastAt - m.Time)
			}
		}
		if m.seconds != nil {
			m.seconds = append(m.seconds, uint8(second-m.Time))
		}
		m.Streak = append(m.Streak, success)
		m.LastAt = second
	}
}

// The current minute can already contain later completions from another
// worker. Use the same cutoff for counters, latency and recovery evidence.
func (m *TrafficMinute) includeSecond(row TrafficMinute) {
	if m.FirstAt == 0 || row.Time < m.FirstAt {
		m.FirstAt = row.Time
	}
	m.Success += row.Success
	m.Failure += row.Failure
	if row.LatencyCount == 0 {
		return
	}
	if m.LatencyCount == 0 {
		m.LatencyKind = row.LatencyKind
	} else if m.LatencyKind != row.LatencyKind {
		m.LatencyKind = "mixed"
	}
	m.LatencySumMs += row.LatencySumMs
	m.LatencyCount += row.LatencyCount
}

func (b trafficBucket) result(now int64) TrafficMinute {
	if b.Time == now-now%60 {
		b.TrafficMinute = TrafficMinute{Time: b.Time}
		for second := b.Time; second <= now; second++ {
			if row := b.bySecond[second]; row != nil {
				b.includeSecond(*row)
			}
		}
	}
	for _, stamp := range b.Tail {
		b.appendOutcome(absTrafficStamp(stamp), stamp > 0, now)
	}
	return b.TrafficMinute
}

func (b *TrafficMinute) count(s trafficSample) {
	if b.FirstAt == 0 || s.at.Unix() < b.FirstAt {
		b.FirstAt = s.at.Unix()
	}
	if s.success {
		b.Success++
		if s.ms > 0 {
			if b.LatencyCount == 0 {
				b.LatencyKind = s.kind
			} else if b.LatencyKind != s.kind {
				b.LatencyKind = "mixed"
			}
			b.LatencySumMs += s.ms
			b.LatencyCount++
		}
	} else {
		b.Failure++
	}
}

func (b *trafficBucket) add(s trafficSample, age int64) {
	b.count(s)
	if age > 86400 {
		return
	}
	second := s.at.Unix()
	if b.bySecond == nil {
		b.bySecond = make(map[int64]*TrafficMinute)
	}
	if b.bySecond[second] == nil {
		b.bySecond[second] = &TrafficMinute{Time: second}
	}
	b.bySecond[second].count(s)
	if age > TrafficHealthSeconds {
		return
	}
	stamp := s.stamp()
	pos := len(b.Tail)
	for pos > 0 && absTrafficStamp(b.Tail[pos-1]) > absTrafficStamp(stamp) {
		pos--
	}
	b.Tail = slices.Insert(b.Tail, pos, stamp)
}

func absTrafficStamp(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

type localTrafficStore struct {
	mu      sync.RWMutex
	latest  int64
	minutes map[int64]map[trafficSeries]*trafficBucket
}

var localTraffic localTrafficStore

func (l *localTrafficStore) add(s trafficSample) {
	minute := s.at.Truncate(time.Minute).Unix()
	l.mu.Lock()
	defer l.mu.Unlock()
	if minute > l.latest {
		for old := range l.minutes {
			if old <= minute-trafficWindowSeconds {
				delete(l.minutes, old)
			} else if old < minute-86400 && old >= l.latest-86400 {
				for _, b := range l.minutes[old] {
					b.Tail = nil
					b.bySecond = nil
				}
			} else if old < minute-TrafficHealthSeconds && old >= l.latest-TrafficHealthSeconds {
				for _, b := range l.minutes[old] {
					b.Tail = nil
				}
			}
		}
	}
	l.latest = max(l.latest, minute)
	if minute <= l.latest-trafficWindowSeconds {
		return
	}
	if l.minutes == nil {
		l.minutes = make(map[int64]map[trafficSeries]*trafficBucket)
	}
	if l.minutes[minute] == nil {
		l.minutes[minute] = make(map[trafficSeries]*trafficBucket)
	}
	buckets := l.minutes[minute]
	for _, key := range []trafficSeries{s.trafficSeries, {site: s.site, group: s.group}} {
		b := buckets[key]
		if b == nil {
			b = &trafficBucket{TrafficMinute: TrafficMinute{Time: minute}}
			buckets[key] = b
		}
		b.add(s, l.latest-minute)
	}
}

// One sorted-set member per minute. Replacing a minute and updating both
// dimensions in one script avoids lost increments and cross-model read scans.
var addTrafficMinute = redis.NewScript(`
local minute, stamp, ms = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
local ttl = tonumber(ARGV[5])
local indexTTL = tonumber(ARGV[8])
-- The member ID is fixed for the lifetime of a write, including a retry
-- after a lost reply. Its score orders completions independent of workers.
if redis.call('ZADD', KEYS[3], 'NX', math.abs(stamp), ARGV[6]) == 0 then
    -- The initial reply may have been lost before its witnesses were saved.
    local model = redis.call('ZRANGEBYSCORE', KEYS[7], 0, 0)[1]
    local group = redis.call('ZRANGEBYSCORE', KEYS[8], 0, 0)[1]
    if not model or not group then return redis.error_reply('traffic monitor missing index') end
    return {KEYS[1], model, KEYS[2], group}
end
redis.call('ZADD', KEYS[4], math.abs(stamp), ARGV[6])
redis.call('EXPIRE', KEYS[3], ARGV[7])
redis.call('EXPIRE', KEYS[4], ARGV[7])
local second = minute + math.floor((math.abs(stamp)-1)/1000000000)
local function increment(old, at)
    local b = old and cjson.decode(old) or {Time=at, Success=0, Failure=0, LatencySumMs=0, LatencyCount=0, LatencyKind=''}
    -- Pre-index v3 rows may not have a first second. Their minute is a
    -- conservative lower bound until those observations leave the window.
    b.FirstAt = math.min(b.FirstAt or (old and at or second), second)
    if stamp > 0 then
        b.Success = b.Success + 1
        if ms > 0 then
            if b.LatencyCount == 0 then b.LatencyKind = ARGV[4]
            elseif b.LatencyKind ~= ARGV[4] then b.LatencyKind = 'mixed' end
            b.LatencyCount = b.LatencyCount + 1
            b.LatencySumMs = b.LatencySumMs + ms
        end
    else b.Failure = b.Failure + 1 end
    return cjson.encode(b)
end
local witnesses = {}
for i=1,2 do
    local key = KEYS[i]
    local old = redis.call('ZRANGEBYSCORE', key, minute, minute)[1]
    -- An independent minute index survives eviction of the counters. Never
    -- replace a lost minute with only the requests received after eviction.
    local coverage = KEYS[i+6]
    if not old and redis.call('ZSCORE', coverage, minute) then
        return redis.error_reply('traffic monitor missing minute')
    end
    -- Score zero is the identity of this index, outside the data range.
    -- Report it only on the first observation in each minute. Losing both
    -- the summaries and the index then cannot start an apparently clean run.
    local created = redis.call('ZADD', coverage, minute, minute)
    local generation = redis.call('ZRANGEBYSCORE', coverage, 0, 0)[1]
    if created == 1 or not generation then
        if not generation then
            generation = 'g' .. string.sub(ARGV[6], 1, -2)
            redis.call('ZADD', coverage, 0, generation)
        end
        table.insert(witnesses, key)
        table.insert(witnesses, generation)
    end
    redis.call('ZREMRANGEBYSCORE', coverage, 1, minute - indexTTL)
    redis.call('EXPIRE', coverage, indexTTL)
    local nextRow = increment(old, minute)
    local seconds = KEYS[i+4]
    redis.call('HSET', seconds, second, increment(redis.call('HGET', seconds, second), second))
    redis.call('EXPIRE', seconds, 86460)
    if old then redis.call('ZREM', key, old) end
    redis.call('ZADD', key, minute, nextRow)
    redis.call('ZREMRANGEBYSCORE', key, '-inf', minute - ttl)
    redis.call('EXPIRE', key, ttl)
end
return witnesses`)

func (s trafficSeries) eventsKey(minute int64) string {
	return s.key() + ":events:" + strconv.FormatInt(minute, 10)
}

func (s trafficSeries) secondsKey(minute int64) string {
	return s.key() + ":seconds:" + strconv.FormatInt(minute, 10)
}

func (s trafficSample) writeRedis(ctx context.Context, client *redis.Client, eventID string) error {
	group := trafficSeries{site: s.site, group: s.group}
	minute := s.at.Truncate(time.Minute).Unix()
	keys := []string{s.key(), group.key(), s.eventsKey(minute), group.eventsKey(minute), s.secondsKey(minute), group.secondsKey(minute), s.key() + ":minutes", group.key() + ":minutes"}
	member := eventID + "0"
	if s.success {
		member = eventID + "1"
	}
	witnesses, err := addTrafficMinute.Run(ctx, client, keys, minute, s.stamp(), s.ms, s.kind, trafficWindowSeconds, member, TrafficHealthSeconds+120, trafficMinuteRetention).StringSlice()
	if err != nil {
		return err
	}
	if len(witnesses) > 0 {
		trafficLoss.observe(witnesses, minute)
	}
	return nil
}

// Keep Redis round trips off the request path. Bound both the queue and the
// number of shared pool connections used during an outage. No Gin context,
// credentials or task payload is retained in the queue.
type trafficWrite struct {
	sample   trafficSample
	client   *redis.Client
	lookup   *gorm.DB
	resolved chan struct{}
}

type trafficQueue struct {
	mu      sync.Mutex
	jobs    chan *trafficWrite
	pending map[*trafficWrite]struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool
	workers sync.WaitGroup
}

var trafficWrites trafficQueue
var trafficErrorAt atomic.Int64

func warnTrafficDropped() {
	now, last := time.Now().Unix(), trafficErrorAt.Load()
	if now-last >= 60 && trafficErrorAt.CompareAndSwap(last, now) {
		common.SysError(common.LogText("Traffic monitor unavailable, dropping samples"))
	}
}

func (q *trafficQueue) run() {
	for job := range q.jobs {
		if q.ctx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(q.ctx, time.Second)
		err := job.store(ctx)
		cancel()
		if err != nil {
			trafficLoss.mark(job.sample)
		}
		q.mu.Lock()
		delete(q.pending, job)
		if job.resolved != nil {
			close(job.resolved)
		}
		q.mu.Unlock()
	}
}

func (job *trafficWrite) store(ctx context.Context) error {
	if job.lookup != nil {
		assigned, err := model.GroupModelAssigned(job.lookup.WithContext(ctx), job.sample.group, job.sample.model)
		if err != nil || !assigned {
			return err
		}
		if job.client == nil {
			localTraffic.add(job.sample)
			return nil
		}
	}
	return job.sample.writeRedis(ctx, job.client, common.GetUUID())
}

func (series trafficSeries) recordRouteMiss(at time.Time) {
	if !series.enabled() {
		return
	}
	s := trafficSample{trafficSeries: series, at: at}
	if assigned, known := model.CachedModelAssignment(series.group, series.model); known {
		if assigned {
			s.record()
		}
		return
	}
	// Uncached routing and strict affinity misses have no published catalog.
	// Bound those lookups by the same worker and shutdown budgets as writes.
	job := trafficWrite{sample: s, lookup: model.DB, resolved: make(chan struct{})}
	if common.RedisEnabled {
		job.client = common.RDB
	}
	if job.lookup == nil || common.RedisEnabled && job.client == nil || !trafficWrites.enqueue(job) {
		trafficLoss.mark(s)
	}
}

// Keep local reads consistent with already returned routing errors. Only the
// status reader waits for pending classification, never the customer request.
func (q *trafficQueue) waitForAssignments(ctx context.Context, series trafficSeries) error {
	q.mu.Lock()
	var wait []chan struct{}
	for job := range q.pending {
		if job.resolved != nil && job.client == nil && job.sample.site == series.site && job.sample.group == series.group && (series.model == "" || job.sample.model == series.model) {
			wait = append(wait, job.resolved)
		}
	}
	q.mu.Unlock()
	if len(wait) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for _, done := range wait {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s trafficSample) record() {
	if !common.RedisEnabled {
		localTraffic.add(s)
		return
	}
	if common.RDB == nil || !trafficWrites.enqueue(trafficWrite{sample: s, client: common.RDB}) {
		trafficLoss.mark(s)
	}
}

func (q *trafficQueue) enqueue(job trafficWrite) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped {
		return false
	}
	if q.jobs == nil {
		q.jobs = make(chan *trafficWrite, 1024)
		q.pending = make(map[*trafficWrite]struct{})
		q.ctx, q.cancel = context.WithCancel(context.Background())
		for range 2 {
			q.workers.Go(q.run)
		}
	}
	select {
	case q.jobs <- &job:
		q.pending[&job] = struct{}{}
		return true
	default:
		return false
	}
}

func (q *trafficQueue) drain(ctx context.Context) error {
	q.mu.Lock()
	if !q.stopped {
		q.stopped = true
		if q.jobs != nil {
			close(q.jobs)
		}
		q.done = make(chan struct{})
		go func() {
			q.workers.Wait()
			if q.cancel != nil {
				q.cancel()
			}
			close(q.done)
		}()
	}
	q.mu.Unlock()
	select {
	case <-q.done:
		return nil
	case <-ctx.Done():
		// Both queued and in-flight writes can disappear on process exit.
		// The set is populated under the enqueue lock before a worker may
		// acknowledge a write, so there is no gap during handoff.
		q.mu.Lock()
		if q.cancel != nil {
			q.cancel()
		}
		unwritten := make([]trafficSample, 0, len(q.pending))
		for job := range q.pending {
			unwritten = append(unwritten, job.sample)
		}
		q.mu.Unlock()
		if len(unwritten) > 0 {
			trafficLoss.mark(unwritten...)
		}
		return ctx.Err()
	}
}

// ShutdownMonitorTraffic runs after HTTP requests and background task producers stop.
func ShutdownMonitorTraffic(ctx context.Context) {
	// Leave time for an independent SQL write even when Redis never responds.
	writes := ctx
	if end, ok := ctx.Deadline(); ok {
		reserve := min(trafficGapWriteTimeout+250*time.Millisecond, time.Until(end)/2)
		var cancel context.CancelFunc
		writes, cancel = context.WithDeadline(ctx, end.Add(-reserve))
		defer cancel()
	}
	if err := trafficWrites.drain(writes); err != nil {
		warnTrafficDropped()
	}
	trafficLoss.drain(ctx)
}

// Only these 24 minutes can straddle a rolling display boundary. Retain
// per-second totals there, without storing 24 hours of individual events.
func atHourBoundary(minute, last int64) bool {
	age := last - minute
	return age > 0 && age <= 86400 && age%3600 == 0
}

// ReadMonitorTraffic returns up to 48 hours of non-empty buckets in ascending
// order. An empty modelName reads the whole group within the specified site.
func ReadMonitorTraffic(ctx context.Context, siteID int, groupID, modelName string, now int64) ([]TrafficMinute, error) {
	return NewMonitorTrafficReader(ctx).Read(ctx, siteID, groupID, modelName, now)
}

func (r MonitorTrafficReader) Read(ctx context.Context, siteID int, groupID, modelName string, now int64) ([]TrafficMinute, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := trafficSeries{siteID, groupID, modelName}
	if !common.RedisEnabled {
		if err := trafficWrites.waitForAssignments(ctx, key); err != nil {
			return nil, err
		}
	}
	if err := r.check(key, now); err != nil {
		return nil, err
	}
	last := now - now%60
	first := last - trafficWindowSeconds + 60
	var out []TrafficMinute
	if !common.RedisEnabled {
		localTraffic.mu.RLock()
		defer localTraffic.mu.RUnlock()
		for minute := first; minute <= last; minute += 60 {
			if b := localTraffic.minutes[minute][key]; b != nil {
				if atHourBoundary(minute, last) {
					for second := minute; second < minute+60; second++ {
						if row := b.bySecond[second]; row != nil {
							out = append(out, *row)
						}
					}
				} else if row := b.result(now); row.Success+row.Failure > 0 {
					out = append(out, row)
				}
			}
		}
		return out, nil
	}
	if common.RDB == nil {
		return nil, errors.New("traffic monitor Redis unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// Read the counters and all live event minutes in one snapshot. A write
	// cannot become visible in the streak but remain absent from the rate.
	pipe := common.RDB.TxPipeline()
	rows := pipe.ZRangeByScore(ctx, key.key(), &redis.ZRangeBy{Min: strconv.FormatInt(first, 10), Max: strconv.FormatInt(last, 10)})
	window := last - 86400
	index := key.key() + ":minutes"
	generation := pipe.ZRangeByScore(ctx, index, &redis.ZRangeBy{Min: "0", Max: "0"})
	coverage := pipe.ZRangeByScore(ctx, index, &redis.ZRangeBy{Min: strconv.FormatInt(window, 10), Max: strconv.FormatInt(last, 10)})
	edges := make(map[int64]*redis.StringSliceCmd, 25)
	for h := 0; h <= 24; h++ {
		minute := last - int64(h)*3600
		edges[minute] = pipe.HVals(ctx, key.secondsKey(minute))
	}
	events := make(map[int64]*redis.ZSliceCmd)
	for minute := last - TrafficHealthSeconds; minute <= last; minute += 60 {
		events[minute] = pipe.ZRangeWithScores(ctx, key.eventsKey(minute), 0, -1)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	for _, prior := range r.witnesses[key.key()] {
		if prior.until <= now {
			continue
		}
		// A promoted replica may still have the same index identity but
		// lack the last minute acknowledged by the old primary.
		minute := prior.until - trafficMinuteRetention
		if len(generation.Val()) != 1 || generation.Val()[0] != prior.generation ||
			minute <= last && !slices.Contains(coverage.Val(), strconv.FormatInt(minute, 10)) {
			trafficLoss.markSeries(key.key(), prior.until)
			return nil, errTrafficIncomplete
		}
	}
	// Compare identities, not only counts. A lost minute must remain visible
	// even after the hour edge moves away from the surviving second records.
	missing := func(minute int64) error {
		trafficLoss.markSeries(key.key(), minute+trafficMinuteRetention)
		return errTrafficIncomplete
	}
	var indexed int
	for _, row := range rows.Val() {
		var m TrafficMinute
		if err := common.UnmarshalJsonStr(row, &m); err != nil {
			return nil, err
		}
		if m.Time >= window && m.FirstAt != 0 {
			if indexed >= len(coverage.Val()) {
				return nil, missing(m.Time)
			}
			expected, err := strconv.ParseInt(coverage.Val()[indexed], 10, 64)
			if err != nil {
				return nil, missing(last)
			}
			if m.Time != expected {
				return nil, missing(min(m.Time, expected))
			}
			indexed++
		}
		if edge := edges[m.Time]; edge != nil {
			delete(edges, m.Time)
			start := len(out)
			var successes, failures int64
			current := TrafficMinute{Time: m.Time}
			for _, value := range edge.Val() {
				var part TrafficMinute
				if err := common.UnmarshalJsonStr(value, &part); err != nil {
					return nil, err
				}
				if part.Time < m.Time || part.Time >= m.Time+60 {
					return nil, missing(m.Time)
				}
				successes += part.Success
				failures += part.Failure
				if m.Time != last {
					out = append(out, part)
				} else if part.Time <= now {
					current.includeSecond(part)
				}
			}
			if successes != m.Success || failures != m.Failure {
				return nil, missing(m.Time)
			}
			if m.Time != last {
				slices.SortFunc(out[start:], func(a, b TrafficMinute) int { return int(a.Time - b.Time) })
				continue
			}
			m = current
		}
		if recent := events[m.Time]; recent != nil {
			delete(events, m.Time)
			var successes, failures int64
			for _, e := range recent.Val() {
				member, ok := e.Member.(string)
				if !ok || len(member) < 2 || e.Score < 1 || e.Score > float64(time.Minute) {
					return nil, missing(m.Time)
				}
				if m.Time+(int64(e.Score)-1)/int64(time.Second) > now {
					continue
				}
				switch member[len(member)-1] {
				case '1':
					successes++
				case '0':
					failures++
				default:
					return nil, missing(m.Time)
				}
				m.appendOutcome(int64(e.Score), member[len(member)-1] == '1', now)
			}
			if successes != m.Success || failures != m.Failure {
				return nil, missing(m.Time)
			}
		}
		if m.Success+m.Failure > 0 {
			out = append(out, m)
		}
	}
	// Check in both directions, including v3 data written before the index
	// existed. A whole missing summary must not silently erase a failure run.
	if indexed < len(coverage.Val()) {
		minute, err := strconv.ParseInt(coverage.Val()[len(coverage.Val())-1], 10, 64)
		if err != nil {
			return nil, missing(last)
		}
		return nil, missing(minute)
	}
	for minute, edge := range edges {
		if len(edge.Val()) != 0 {
			return nil, missing(minute)
		}
	}
	for minute, recent := range events {
		if len(recent.Val()) != 0 {
			return nil, missing(minute)
		}
	}
	return out, nil
}
