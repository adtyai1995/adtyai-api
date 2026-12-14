package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
)

// OfficialSample is a vendor observation. Only an explicit vendor ratio sets Uptime.
type OfficialSample struct {
	Time       int64    `json:"time"`
	ValidUntil int64    `json:"validUntil,omitempty"` // Exclusive Unix second. Zero means no vendor deadline.
	FreshUntil int64    `json:"freshUntil,omitempty"` // Exclusive freshness bound at collection. Zero for legacy samples.
	Status     string   `json:"status"`
	Uptime     *float64 `json:"uptime,omitempty"`

	// Retain at most one deadline per severity, only for overlapping events.
	Impacts        officialImpacts `json:"impacts,omitempty"`
	PeakStatus     string          `json:"peakStatus,omitempty"` // Stronger observation in the same second.
	failureVersion int64           // Redis metadata, never part of the series.
}

var officialSyncs sync.Map
var errOfficialRegion = common.NewMessage("Specify a region for this official status source")

func missingOfficialRegion(source console_setting.OfficialSource) bool {
	return source.RequiresRegion() && strings.TrimSpace(source.Region) == ""
}

func fetchOfficialStatus(ctx context.Context, batch []console_setting.OfficialSource) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, batch[0].URL, nil)
	if err != nil {
		return nil, errors.New("Invalid official status URL")
	}
	client := getAdtyStrictNoRedirectSSRFClient(10 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		// Transport errors may include URLs, proxy details or addresses.
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("Official status request timed out")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Official status request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Official status returned HTTP %d", resp.StatusCode)
	}
	limit := 4 << 20
	for _, source := range batch {
		if source.Format == "cloud" {
			// Cloud incident archives include all historical updates and regions.
			limit = 16 << 20
			break
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, errors.New("Could not read official status response")
	}
	if len(body) > limit {
		return nil, errors.New("Official status response is too large")
	}
	return body, nil
}

// TestOfficialStatus also accepts a disabled draft. It never updates history or the next poll.
func TestOfficialStatus(ctx context.Context, source console_setting.OfficialSource) (OfficialSample, error) {
	if err := console_setting.ValidateOfficialSource(source); err != nil {
		return OfficialSample{}, err
	}
	if missingOfficialRegion(source) {
		return OfficialSample{}, errOfficialRegion
	}
	body, err := fetchOfficialStatus(ctx, []console_setting.OfficialSource{source})
	if err != nil {
		return OfficialSample{}, err
	}
	document := officialDocument{body: body}
	sample, err := document.sample(source, time.Now().Unix())
	if err != nil {
		return OfficialSample{}, err
	}
	sample.FreshUntil = sample.Time + int64(console_setting.GetConsoleSetting().StatusStaleMinutes)*60
	return sample, nil
}

func startOfficialStatusTask() {
	if !common.IsMasterNode {
		return
	}
	runAdtyTickerTaskWithOptions("official_status", 0, time.Minute, true, runOfficialStatusTask)
}

func runOfficialStatusTask(ctx context.Context) {
	settings := console_setting.GetConsoleSetting()
	if !settings.UptimeKumaEnabled || !settings.OfficialStatusEnabled {
		return
	}
	bound := make(map[string]bool)
	for _, group := range console_setting.ParseMonitorGroups(settings.UptimeKumaGroups, settings.OfficialStatusSources) {
		if group.IsEnabled() && (group.MonitorMode == "official" || group.MonitorMode == "hybrid") && group.SourceID != "" {
			bound[group.SourceID] = true
		}
	}
	if len(bound) == 0 {
		return
	}
	sources := slices.DeleteFunc(console_setting.OfficialSources(settings.OfficialStatusSources), func(source console_setting.OfficialSource) bool {
		return !source.Enabled || !bound[source.ID]
	})
	if err := syncOfficialSources(ctx, sources, max(1, settings.OfficialStatusIntervalMinutes)); err != nil && ctx.Err() == nil {
		common.SysError(common.LogText("official status sync failed: %s", err.Error()))
	}
}

// SyncOfficialStatus immediately polls enabled sources, regardless of their next due time.
func SyncOfficialStatus(ctx context.Context, sources []console_setting.OfficialSource) error {
	settings := console_setting.GetConsoleSetting()
	if !settings.UptimeKumaEnabled || !settings.OfficialStatusEnabled {
		return errors.New("Official status synchronization is disabled")
	}
	return syncOfficialSources(ctx, sources, 0)
}

func syncOfficialSources(ctx context.Context, sources []console_setting.OfficialSource, interval int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if common.RedisEnabled && common.RDB == nil {
		var keys []string
		for _, source := range sources {
			if source.Enabled && !missingOfficialRegion(source) {
				keys = append(keys, officialHistoryKey(source))
			}
		}
		return markOfficialCacheFailure(keys...)
	}
	byURL := make(map[string][]console_setting.OfficialSource)
	var skippedTemplate bool
	var failures []error
	for _, source := range sources {
		if !source.Enabled {
			continue
		}
		if err := console_setting.ValidateOfficialSource(source); err != nil {
			// An allowed host can be revoked after the catalog was saved.
			failures = append(failures, err, saveOfficialResult(ctx, source, time.Now().Unix(), OfficialSample{}, err))
			continue
		}
		// Manual sync includes every sibling on the same URL. An unbound
		// template must not prevent a configured region from being synced.
		if missingOfficialRegion(source) {
			skippedTemplate = true
			continue
		}
		endpoint := console_setting.OfficialURLKey(source.URL)
		byURL[endpoint] = append(byURL[endpoint], source)
	}
	if interval == 0 && skippedTemplate && len(byURL) == 0 {
		failures = append(failures, errOfficialRegion)
	}
	// Keep independent vendors running when another fails. Each URL has one
	// bounded request and each component has its own result and retry cadence.
	var group sync.WaitGroup
	workers := make(chan struct{}, 6)
	var mu sync.Mutex
	for endpoint, batch := range byURL {
		workers <- struct{}{}
		group.Go(func() {
			defer func() { <-workers }()
			if err := syncOfficialURL(ctx, endpoint, batch, interval); err != nil {
				mu.Lock()
				failures = append(failures, err)
				mu.Unlock()
			}
		})
	}
	group.Wait()
	return errors.Join(failures...)
}

func officialSourceDue(ctx context.Context, source console_setting.OfficialSource, interval int, now int64) (bool, error) {
	if interval == 0 {
		return true, nil
	}
	last, err := officialLastAttempt(ctx, source)
	if err != nil {
		return false, err
	}
	minutes := cmp.Or(source.IntervalMinutes, interval)
	return now-last >= int64(minutes)*60, nil
}

func syncOfficialURL(ctx context.Context, endpoint string, batch []console_setting.OfficialSource, interval int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Serialize manual and scheduled writes for this URL across nodes. Check
	// due times under the lease so a second master observes the first result.
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	lockKey := "adty:official:sync:" + common.Sha1([]byte(endpoint))
	var acquired bool
	if common.RedisEnabled {
		client, owner := common.RDB, common.GetUUID()
		var err error
		acquired, err = client.SetNX(ctx, lockKey, owner, 30*time.Second).Result()
		if err != nil {
			// The lease is per URL, but slower siblings may not be due.
			var keys []string
			now := time.Now().Unix()
			for _, source := range batch {
				if due, err := officialSourceDue(ctx, source, interval, now); err != nil || due {
					keys = append(keys, officialHistoryKey(source))
				}
			}
			return markOfficialCacheFailure(keys...)
		}
		if acquired {
			defer func() {
				release, cancel := common.RedisOpContext()
				defer cancel()
				_ = client.Eval(release, `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`, []string{lockKey}, owner).Err()
			}()
		}
	} else {
		_, busy := officialSyncs.LoadOrStore(lockKey, true)
		acquired = !busy
		if acquired {
			defer officialSyncs.Delete(lockKey)
		}
	}
	if !acquired {
		if interval == 0 {
			return errors.New("Official status sync already in progress")
		}
		return nil
	}
	now := time.Now().Unix()
	var failures []error
	due := batch[:0]
	for _, source := range batch {
		ready, err := officialSourceDue(ctx, source, interval, now)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", source.ID, markOfficialCacheFailure(officialHistoryKey(source))))
			continue
		}
		if !ready {
			continue
		}
		// Invalidate the previous verdict on every reader before making an
		// observation that might not be writable after the HTTP request.
		if common.RedisEnabled {
			if err := saveOfficialResult(ctx, source, now, OfficialSample{}, errOfficialCache); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", source.ID, err))
				continue
			}
		}
		due = append(due, source)
	}
	if len(due) == 0 {
		return errors.Join(failures...)
	}
	var versions map[string]int64
	if common.RedisEnabled {
		var err error
		versions, err = officialFailureVersions(ctx, due)
		if err != nil {
			// Each due component already has a shared unavailable marker.
			return errors.Join(append(failures, err)...)
		}
	}
	freshUntil := now + int64(console_setting.GetConsoleSetting().StatusStaleMinutes)*60
	body, fetchErr := fetchOfficialStatus(ctx, due)
	document := officialDocument{body: body}
	if err := ctx.Err(); err != nil {
		// Redis already contains the pre-fetch marker.
		if !common.RedisEnabled {
			for _, source := range due {
				_ = saveOfficialResult(ctx, source, now, OfficialSample{}, err)
			}
		}
		return errors.Join(append(failures, err)...)
	}
	for _, source := range due {
		var sample OfficialSample
		err := fetchErr
		if err == nil {
			sample, err = document.sample(source, now)
			sample.FreshUntil = freshUntil
			if versions != nil {
				sample.failureVersion = versions[officialHistoryKey(source)]
			}
		}
		if saveErr := saveOfficialResult(ctx, source, now, sample, err); saveErr != nil {
			failures = append(failures, fmt.Errorf("%s: %w", source.ID, saveErr))
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", source.ID, err))
		}
	}
	return errors.Join(failures...)
}
