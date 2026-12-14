package service

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const officialRetention = 48 * time.Hour

type officialHistory struct {
	attempt   int64
	lastError string
	samples   []OfficialSample
}

var (
	officialMemory = cachex.NewLRUCache[string, officialHistory](512, officialRetention)
	// Suppress older verdicts locally even if the failure cannot be shared.
	officialWriteFailures = cachex.NewLRUCache[string, int64](512, officialRetention)
	errOfficialCache      = errors.New("Official status history is unavailable")
)

// Editing a label or cadence keeps history. Rebinding an ID to a different
// component, region, endpoint or field mapping must start a new time series.
func officialHistoryKey(source console_setting.OfficialSource) string {
	source.Name, source.PageURL, source.IntervalMinutes, source.Enabled = "", "", 0, false
	source.URL = console_setting.OfficialURLKey(source.URL)
	if len(source.StatusMap) == 0 {
		source.StatusMap = nil
	}
	data, _ := common.Marshal(source)
	return "adty:official:" + common.Sha1(data)
}

// A read-only Redis can still return a healthy result after refusing even
// the URL lease. Share per-component failure generations independently of
// Redis. Only a new observation can acknowledge a generation. Do not clear
// the ledger on success: a concurrent failure may already have advanced it.
const officialFailuresKey = model.AdtyStoreOptionPrefix + "official_sync_failures"

func markOfficialCacheFailure(keys ...string) error {
	stamp := time.Now().UnixNano()
	for _, key := range keys {
		officialWriteFailures.Set(key, stamp)
	}
	if model.DB != nil && len(keys) > 0 {
		// The sync context may have expired during the failed Redis operation.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			versions := make(map[string]int64)
			if _, err := model.ReadOptionStoreJSONForUpdate(tx, officialFailuresKey, &versions); err != nil {
				return err
			}
			maps.DeleteFunc(versions, func(_ string, at int64) bool { return at <= stamp-int64(officialRetention) })
			for _, key := range keys {
				versions[key] = max(stamp, versions[key]+1)
			}
			return model.WriteOptionStoreJSON(tx, officialFailuresKey, versions)
		})
		if err != nil {
			return errors.Join(errOfficialCache, errors.New("Could not share official status cache failure"))
		}
	}
	return errOfficialCache
}

// Snapshot the failures known before polling. A result already in flight
// cannot acknowledge a newer failure on another instance.
func officialFailureVersions(ctx context.Context, sources []console_setting.OfficialSource) (map[string]int64, error) {
	versions := make(map[string]int64)
	if model.DB != nil {
		if _, err := model.ReadOptionStoreJSON(model.DB.WithContext(ctx), officialFailuresKey, &versions); err != nil {
			return nil, errOfficialCache
		}
	}
	for _, source := range sources {
		key := officialHistoryKey(source)
		if local, ok := officialWriteFailures.Get(key); ok {
			versions[key] = max(local, versions[key])
		}
	}
	return versions, nil
}

func officialLastAttempt(ctx context.Context, source console_setting.OfficialSource) (int64, error) {
	key := officialHistoryKey(source)
	if !common.RedisEnabled {
		h, _ := officialMemory.Get(key)
		return h.attempt, nil
	}
	last, err := common.RDB.HGet(ctx, key, "attempt").Int64()
	if (err != nil && !errors.Is(err, redis.Nil)) || last < 0 {
		return 0, errOfficialCache
	}
	return last, nil
}

func (h *officialHistory) prune(now int64) {
	cutoff := now - int64(officialRetention/time.Second)
	for len(h.samples) > 0 && h.samples[0].Time <= cutoff {
		h.samples = h.samples[1:]
	}
}

// The URL lease covers the read-modify-write. A failed attempt updates only
// diagnostics and scheduling, never the last good sample or its timestamp.
func saveOfficialResult(ctx context.Context, source console_setting.OfficialSource, now int64, sample OfficialSample, failure error) error {
	key := officialHistoryKey(source)
	var message string
	if failure != nil {
		message = failure.Error()
	}
	if !common.RedisEnabled {
		h, _ := officialMemory.Get(key)
		h.attempt, h.lastError = now, message
		h.prune(now)
		if failure == nil {
			// Publish an immutable slice. The latest poll controls current
			// health, but it cannot erase a stronger impact in the same second.
			i, found := slices.BinarySearchFunc(h.samples, sample.Time, func(s OfficialSample, ts int64) int {
				return cmp.Compare(s.Time, ts)
			})
			h.samples = slices.Clone(h.samples)
			if found {
				sample.retainPeak(h.samples[i])
				h.samples[i] = sample
			} else {
				h.samples = slices.Insert(h.samples, i, sample)
			}
		}
		officialMemory.Set(key, h)
		return nil
	}
	var data []byte
	history := key + ":samples"
	second := strconv.FormatInt(sample.Time, 10)
	if failure == nil {
		// The URL lease serializes this lookup and the replacement below.
		previous, err := common.RDB.ZRangeByScore(ctx, history, &redis.ZRangeBy{Min: second, Max: second}).Result()
		if err != nil {
			return markOfficialCacheFailure(key)
		}
		for _, raw := range previous {
			var prior OfficialSample
			if common.UnmarshalJsonStr(raw, &prior) != nil {
				return markOfficialCacheFailure(key)
			}
			sample.retainPeak(prior)
		}
		data, err = common.Marshal(sample)
		if err != nil {
			return markOfficialCacheFailure(key)
		}
	}
	_, err := common.RDB.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(ctx, key, "attempt", now, "error", message, "failureVersion", sample.failureVersion)
		pipe.Expire(ctx, key, officialRetention)
		if failure == nil {
			pipe.ZRemRangeByScore(ctx, history, "-inf", strconv.FormatInt(now-int64(officialRetention/time.Second), 10))
			pipe.ZRemRangeByScore(ctx, history, second, second)
			pipe.ZAdd(ctx, history, redis.Z{Score: float64(sample.Time), Member: data})
			pipe.Expire(ctx, history, officialRetention)
		}
		return nil
	})
	if err != nil {
		return markOfficialCacheFailure(key)
	}
	return nil
}

// HistoricalStatus returns the peak for the observation second, including
// incidents which have ended since collection.
func (s OfficialSample) HistoricalStatus() string {
	if OfficialStatusSeverity(s.PeakStatus) > OfficialStatusSeverity(s.Status) {
		return s.PeakStatus
	}
	return s.Status
}

func (s *OfficialSample) retainPeak(previous OfficialSample) {
	if peak := previous.HistoricalStatus(); OfficialStatusSeverity(peak) > OfficialStatusSeverity(s.HistoricalStatus()) {
		s.PeakStatus = peak
	}
}

// Only the last observation supplies a current verdict. Do not manufacture
// another poll or extend freshness when falling back to a surviving incident.
func projectOfficialStatus(samples []OfficialSample) {
	if len(samples) == 0 {
		return
	}
	latest := &samples[len(samples)-1]
	now := time.Now().Unix()
	if latest.ValidUntil > 0 && now >= latest.ValidUntil {
		if status, until := latest.Impacts.current(now); status != "unknown" {
			latest.PeakStatus = latest.HistoricalStatus()
			latest.Status, latest.ValidUntil = status, until
		}
	}
}

// OfficialStatusReader shares one SQL snapshot between the components of a
// single status request. A new request always rechecks remote failures.
type OfficialStatusReader struct {
	versions map[string]int64
	err      error
}

// ReadOfficialStatus returns up to 48 hours of observations, oldest first,
// with a separate diagnostic for the latest attempt. Reading never polls.
func ReadOfficialStatus(ctx context.Context, source console_setting.OfficialSource) ([]OfficialSample, string) {
	var reader OfficialStatusReader
	return reader.Read(ctx, source)
}

func (r *OfficialStatusReader) Read(ctx context.Context, source console_setting.OfficialSource) ([]OfficialSample, string) {
	// Never re-expose observations collected before region checks were enforced.
	if missingOfficialRegion(source) {
		return nil, ""
	}
	if err := console_setting.ValidateOfficialSource(source); err != nil {
		return nil, err.Error()
	}
	key := officialHistoryKey(source)
	now := time.Now().Unix()
	if !common.RedisEnabled {
		h, _ := officialMemory.Get(key)
		h.prune(now)
		samples := slices.Clone(h.samples)
		for i, sample := range samples {
			samples[i].Impacts = maps.Clone(sample.Impacts)
			if sample.Uptime != nil {
				uptime := *sample.Uptime
				samples[i].Uptime = &uptime
			}
		}
		projectOfficialStatus(samples)
		return samples, h.lastError
	}
	// A failed read must invalidate the component across readers. An
	// abandoned HTTP request says nothing about the health of the cache.
	parent := ctx
	readFailure := func() ([]OfficialSample, string) {
		if !errors.Is(parent.Err(), context.Canceled) {
			return nil, markOfficialCacheFailure(key).Error()
		}
		return nil, errOfficialCache.Error()
	}
	if common.RDB == nil {
		return readFailure()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pipe := common.RDB.TxPipeline()
	metadata := pipe.HGetAll(ctx, key)
	rows := pipe.ZRangeByScore(ctx, key+":samples", &redis.ZRangeBy{
		Min: "(" + strconv.FormatInt(now-int64(officialRetention/time.Second), 10), Max: "+inf",
	})
	if _, err := pipe.Exec(ctx); err != nil {
		return readFailure()
	}
	// Redis can evict the diagnostics and the samples independently. Only
	// a fully empty history means the component has never been observed.
	fields := metadata.Val()
	if r.versions == nil && r.err == nil {
		r.versions, r.err = officialFailureVersions(ctx, nil)
	}
	if r.err != nil {
		return readFailure()
	}
	local, _ := officialWriteFailures.Get(key)
	version := max(local, r.versions[key])
	if len(fields) == 0 && len(rows.Val()) == 0 {
		if version != 0 {
			return nil, errOfficialCache.Error()
		}
		return nil, ""
	}
	attempt, err := strconv.ParseInt(fields["attempt"], 10, 64)
	lastError, ok := fields["error"]
	if err != nil || attempt <= 0 || !ok {
		return readFailure()
	}
	if version > 0 && lastError == "" && fields["failureVersion"] != strconv.FormatInt(version, 10) {
		lastError = errOfficialCache.Error()
	}
	samples := make([]OfficialSample, len(rows.Val()))
	for i, raw := range rows.Val() {
		if err := common.UnmarshalJsonStr(raw, &samples[i]); err != nil {
			return readFailure()
		}
	}
	if lastError == "" && (len(samples) == 0 || samples[len(samples)-1].Time != attempt) {
		return readFailure()
	}
	projectOfficialStatus(samples)
	return samples, lastError
}
