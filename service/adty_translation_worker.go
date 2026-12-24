package service

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func executeAdtyReservedTranslation(objectKey, source string, siteId, version int, hash string, expectedLeaseUntil int64) (*AdtyTranslationResult, error) {
	return executeAdtyReservedTranslationWithGuard(objectKey, source, siteId, version, hash, 0, 0, expectedLeaseUntil)
}

func executeAdtyReservedTranslationWithGuard(objectKey, source string, siteId, version int, hash string, notifPubID int, notifRevision int64, expectedLeaseUntil int64) (*AdtyTranslationResult, error) {
	if adtyTextHasOutboundSecret(source) {
		return fallbackAdtyTranslationWithGuard(objectKey, source, siteId, version, hash, "", notifPubID, notifRevision, expectedLeaseUntil)
	}
	cfg, err := loadAdtyTranslationConfig()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fallbackAdtyTranslationWithGuard(objectKey, source, siteId, version, hash, "", notifPubID, notifRevision, expectedLeaseUntil)
		}
		return nil, err
	}
	if !cfg.Enabled {
		return fallbackAdtyTranslationWithGuard(objectKey, source, siteId, version, hash, "", notifPubID, notifRevision, expectedLeaseUntil)
	}
	if cfg.MaxChars > 0 && len([]rune(source)) > cfg.MaxChars {
		return fallbackAdtyTranslationWithGuard(objectKey, source, siteId, version, hash, "", notifPubID, notifRevision, expectedLeaseUntil)
	}
	if cfg.DailyQuota > 0 {
		usage, err := AdtyTranslationUsageToday()
		if err != nil {
			return nil, err
		}
		if usage.Calls >= cfg.DailyQuota {
			return fallbackAdtyTranslationWithGuard(objectKey, source, siteId, version, hash, "", notifPubID, notifRevision, expectedLeaseUntil)
		}
		if siteId > 0 {
			siteCalls, err := adtyTranslationSiteUsageToday(siteId, usage.Calls)
			if err != nil {
				return nil, err
			}
			if siteCalls >= adtyTranslationSiteDailyQuota(cfg.DailyQuota) {
				return fallbackAdtyTranslationWithGuard(objectKey, source, siteId, version, hash, "", notifPubID, notifRevision, expectedLeaseUntil)
			}
		}
	}

	english, modelName, callErr := translateWithBackupForSite(cfg, source, siteId)
	if callErr == nil {
		isHTML, htmlErr := adtyIsHTMLTranslation(model.DB, objectKey, source)
		if htmlErr != nil {
			return nil, htmlErr
		}
		if isHTML {
			english = SanitizeAdtyNotificationHTML(english)
		}
	}
	if callErr != nil || !adtyTranslationKeepsFacts(source, english) {
		return fallbackAdtyTranslationWithGuard(objectKey, source, siteId, version, hash, modelName, notifPubID, notifRevision, expectedLeaseUntil)
	}

	var saved model.AdtyTranslationHead
	var superseded bool
	err = withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var current model.AdtyTranslationHead
		found := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).Limit(1).Find(&current)
		if found.Error != nil {
			return found.Error
		}
		if notifPubID > 0 {
			ok, checkErr := adtyNotificationRevisionMatchesTx(tx, notifPubID, notifRevision)
			if checkErr != nil {
				return checkErr
			}
			if !ok {
				if found.RowsAffected > 0 && !current.HumanEdited && current.Version == version &&
					current.Status == model.AdtyTranslationPending &&
					(current.SourceHash == "" || current.SourceHash == hash) &&
					(expectedLeaseUntil <= 0 || current.LeaseUntil == expectedLeaseUntil) {
					if err := tx.Model(&current).Updates(map[string]any{
						"status":      model.AdtyTranslationFailed,
						"notice":      AdtyTranslationNotReady,
						"model_name":  modelName,
						"lease_until": 0,
					}).Error; err != nil {
						return err
					}
					if err := upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
						ObjectKey:  objectKey,
						Version:    version,
						SourceHash: hash,
						Status:     model.AdtyTranslationFailed,
						ModelName:  modelName,
						FinishedAt: time.Now().Unix(),
					}); err != nil {
						return err
					}
					current.Status = model.AdtyTranslationFailed
					current.Notice = AdtyTranslationNotReady
					current.ModelName = modelName
					current.LeaseUntil = 0
				}
				superseded = true
				saved = current
				return nil
			}
		}
		// A retention cleanup or another worker may have completed the same
		// ticket translation while the provider was running.
		if strings.HasPrefix(objectKey, "ticket-reply:") && (found.RowsAffected == 0 || current.Status != model.AdtyTranslationPending) {
			saved = current
			superseded = found.RowsAffected == 0 || current.Status != model.AdtyTranslationReady
			return nil
		}
		if found.RowsAffected > 0 && (current.HumanEdited || current.Status == model.AdtyTranslationReady) && current.Version == version && (current.SourceHash == "" || current.SourceHash == hash) {
			if current.HumanEdited {
				_ = upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
					ObjectKey:  objectKey,
					Version:    version,
					SourceHash: hash,
					Status:     model.AdtyTranslationReady,
					ModelName:  modelName,
					FinishedAt: time.Now().Unix(),
				})
			}
			saved = current
			return nil
		}
		if found.RowsAffected > 0 && expectedLeaseUntil > 0 && current.LeaseUntil != expectedLeaseUntil {
			superseded = true
			saved = current
			return nil
		}
		if found.RowsAffected == 0 || current.HumanEdited || current.Version != version || current.SourceHash != hash || current.Status != model.AdtyTranslationPending {
			_ = upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
				ObjectKey:  objectKey,
				Version:    version,
				SourceHash: hash,
				Status:     model.AdtyTranslationFailed,
				ModelName:  modelName,
				FinishedAt: time.Now().Unix(),
			})
			superseded = true
			saved = current
			return nil
		}
		oldEnglish := strings.TrimSpace(current.English)
		var pub model.AdtyNotificationPublication
		hasPub := false
		if notifPubID == 0 {
			var pubErr error
			pub, hasPub, pubErr = lockAdtyNotificationPublicationForTranslationTx(tx, objectKey)
			if pubErr != nil {
				return pubErr
			}
		}
		commitEnglish := strings.TrimSpace(english)
		if hasPub && strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html") {
			commitEnglish = SanitizeAdtyNotificationHTML(commitEnglish)
			if strings.TrimSpace(commitEnglish) == "" {
				current.SiteId = siteId
				current.Version = version
				current.SourceHash = hash
				current.Source = source
				current.English = ""
				current.Status = model.AdtyTranslationFailed
				current.ModelName = modelName
				current.Notice = AdtyTranslationNotReady
				current.LeaseUntil = 0
				if err := tx.Save(&current).Error; err != nil {
					return err
				}
				if err := upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
					ObjectKey:  objectKey,
					Version:    version,
					SourceHash: hash,
					Status:     model.AdtyTranslationFailed,
					ModelName:  modelName,
					FinishedAt: time.Now().Unix(),
				}); err != nil {
					return err
				}
				saved = current
				return nil
			}
		}
		current.SiteId = siteId
		current.Version = version
		current.SourceHash = hash
		current.Source = source
		current.English = commitEnglish
		current.Status = model.AdtyTranslationReady
		current.ModelName = modelName
		current.Notice = ""
		current.LeaseUntil = 0
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		if err := upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
			ObjectKey:  objectKey,
			Version:    version,
			SourceHash: hash,
			Status:     model.AdtyTranslationReady,
			ModelName:  modelName,
			FinishedAt: time.Now().Unix(),
		}); err != nil {
			return err
		}
		if hasPub && pub.Status == "published" {
			if err := syncAdtyNotificationBodyWithTranslationTx(tx, &pub, current, oldEnglish, commitEnglish); err != nil {
				return err
			}
		}
		saved = current
		return model.UpdateAdtyTranslationConfigTimestamp(tx, "translated_at", time.Now().Unix())
	})
	if err != nil {
		return nil, err
	}
	if superseded {
		return &AdtyTranslationResult{
			ObjectKey: objectKey,
			Source:    source,
			Status:    model.AdtyTranslationFailed,
			Notice:    AdtyTranslationNotReady,
			Version:   version,
		}, nil
	}
	return &AdtyTranslationResult{
		ObjectKey: objectKey,
		Source:    saved.Source,
		English:   saved.English,
		Status:    saved.Status,
		Notice:    saved.Notice,
		Version:   saved.Version,
	}, nil
}

func translateWithBackupForSite(cfg *model.AdtyTranslationConfig, source string, siteID int) (string, string, error) {
	primary := strings.TrimSpace(cfg.ModelName)
	backup := strings.TrimSpace(cfg.BackupModel)
	if backup == "" {
		backup = primary
	}

	english, err := callAdtyTranslatorForSite(primary, source, siteID)
	if err == nil {
		return english, primary, nil
	}
	lastModel := primary
	for retry := 1; retry <= cfg.RetryLimit; retry++ {
		if errors.Is(err, ErrAdtyTranslationQuota) || errors.Is(err, ErrAdtyTranslationDisabled) || errors.Is(err, ErrAdtyTranslationSelf) {
			break
		}
		if delay := AdtyTranslationBackoffFunc(retry); delay > 0 {
			time.Sleep(delay)
		}
		targetModel := backup
		if targetModel == "" {
			targetModel = primary
		}
		lastModel = targetModel
		english, err = callAdtyTranslatorForSite(targetModel, source, siteID)
		if err == nil {
			return english, targetModel, nil
		}
	}
	return "", lastModel, err
}

func callAdtyTranslatorForSite(modelName, text string, siteID int) (string, error) {
	return callAdtyTranslatorWithOptions(modelName, text, false, siteID)
}

func callAdtyTranslatorForTest(modelName, text string) (string, error) {
	return callAdtyTranslatorWithOptions(modelName, text, true, 0)
}

var (
	adtyTranslateProviderCall  = adtyTranslateViaProviderWithOptions
	adtyFinishTranslationUsage = finishAdtyTranslationCall
)

const translationLeasesKey = "adty:translation:inflight:leases"

// Each member expires at its own deadline. Redis time keeps all replicas on
// the same clock, and the key TTL also removes abandoned leases when idle.
var acquireTranslationLease = redis.NewScript(`
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
local ttl = tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZSCORE', KEYS[1], ARGV[1]) then return 1 end
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then return 0 end
redis.call('ZADD', KEYS[1], now + ttl, ARGV[1])
if redis.call('PTTL', KEYS[1]) < ttl then redis.call('PEXPIRE', KEYS[1], ttl) end
return 1`)

func acquireAdtyTranslationSlot(client *redis.Client, limit int, ttl time.Duration) (release func(), err error) {
	token := common.GetUUID()
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	ok, err := acquireTranslationLease.Run(ctx, client, []string{translationLeasesKey}, token, limit, ttl.Milliseconds()).Int()
	if err != nil || ok == 0 {
		return nil, err
	}
	return func() {
		ctx, cancel := common.RedisOpContext()
		defer cancel()
		_ = client.ZRem(ctx, translationLeasesKey, token).Err()
	}, nil
}

func callAdtyTranslatorWithOptions(modelName, text string, allowDisabled bool, siteID int) (string, error) {
	// S05-P2-01 / GAP-P2-12: Read concurrency and daily quota outside the in-flight mutex,
	// and aggregate in-flight concurrency via Redis across replicas when Redis is enabled.
	cfg, err := loadAdtyTranslationConfig()
	if err != nil {
		return "", err
	}
	if cfg.Concurrency < 1 || cfg.DailyQuota < 1 {
		return "", ErrAdtyTranslationInvalid
	}
	if common.RedisEnabled {
		if common.RDB == nil {
			return "", ErrAdtyTranslationInvalid
		}
		release, err := acquireAdtyTranslationSlot(common.RDB, cfg.Concurrency, adtyTranslationTimeout(cfg.TimeoutSec)+30*time.Second)
		if err != nil {
			return "", fmt.Errorf("reserve shared translation concurrency: %w", err)
		}
		if release == nil {
			return "", ErrAdtyTranslationInvalid
		}
		defer release()
	}
	adtyTranslationFlight.Lock()
	if adtyTranslationInflight >= cfg.Concurrency {
		adtyTranslationFlight.Unlock()
		return "", ErrAdtyTranslationInvalid
	}
	adtyTranslationInflight++
	adtyTranslationFlight.Unlock()
	defer func() {
		adtyTranslationFlight.Lock()
		adtyTranslationInflight--
		adtyTranslationFlight.Unlock()
	}()

	day := model.AdtyTranslationDay(time.Now())
	if err := reserveAdtyTranslationCallForSite(day, cfg.DailyQuota, siteID); err != nil {
		return "", err
	}

	started := time.Now()
	english, callErr := adtyTranslateProviderCall(modelName, text, allowDisabled)
	latency := time.Since(started).Milliseconds()
	cost := calculateAdtyTranslationCostUSD(modelName, text, english)
	if usageErr := adtyFinishTranslationUsage(day, callErr != nil, latency, cost); usageErr != nil {
		// Once upstream already returned a valid translation, never turn a local
		// usage/cost write failure into an upstream retry or backup-model switch.
		common.SysError(common.LogText("record translation usage failed (day=%s, model=%s): %s", day, modelName, usageErr.Error()))
	}
	return english, callErr
}

func reserveAdtyTranslationCallForSite(day string, dailyQuota, siteID int) error {
	if common.RedisEnabled && common.RDB == nil {
		return ErrAdtyTranslationInvalid
	}
	now := time.Now()
	if day == "" {
		day = model.AdtyTranslationDay(now)
	}
	siteQuota := adtyTranslationSiteDailyQuota(dailyQuota)
	adtyTranslationUsageMu.Lock()
	defer adtyTranslationUsageMu.Unlock()

	usage, err := model.GetAdtyTranslationUsage(day)
	if err != nil {
		return err
	}
	if adtyTranslationSiteUsageDay != day || adtyTranslationSiteUsageDB != model.DB || usage.Calls == 0 {
		adtyTranslationSiteUsageDay = day
		adtyTranslationSiteUsageDB = model.DB
		adtyTranslationSiteCalls = make(map[int]int)
	}
	memSiteCalls := adtyTranslationSiteCalls[siteID]

	if dailyQuota > 0 && usage.Calls >= dailyQuota {
		return ErrAdtyTranslationQuota
	}
	nextSiteCalls := 0
	redisSiteKey := ""
	redisSiteIncremented := false
	decrSiteKey := func() {
		if redisSiteIncremented && redisSiteKey != "" {
			ctx, cancel := common.RedisOpContext()
			_, _ = common.RDB.Decr(ctx, redisSiteKey).Result()
			cancel()
		}
	}
	if siteID > 0 && siteQuota > 0 {
		dbCalls, err := adtyTranslationSiteCallsTodayWithDB(model.DB, siteID, now)
		if err != nil {
			return err
		}
		used := max(dbCalls, memSiteCalls)
		// GAP-P2-12: Aggregate per-site 25% daily quota across replicas via Redis when enabled.
		if common.RedisEnabled && common.RDB != nil {
			redisSiteKey = "adty:translation:site_calls:" + day + ":" + strconv.Itoa(siteID)
			ctx, cancel := common.RedisOpContext()
			rCount, rErr := common.RDB.Incr(ctx, redisSiteKey).Result()
			if rErr == nil {
				_ = common.RDB.Expire(ctx, redisSiteKey, 48*time.Hour).Err()
			}
			cancel()
			if rErr != nil {
				return fmt.Errorf("reserve shared translation site quota: %w", rErr)
			}
			redisSiteIncremented = true
			if int(rCount) > siteQuota || used >= siteQuota {
				decrSiteKey()
				return ErrAdtyTranslationQuota
			}
			used = max(used, int(rCount)-1)
		}
		if used >= siteQuota {
			decrSiteKey()
			return ErrAdtyTranslationQuota
		}
		nextSiteCalls = used + 1
	}
	_, allowed, err := model.ReserveAdtyTranslationUsageCall(day, dailyQuota)
	if err != nil {
		decrSiteKey()
		return err
	}
	if !allowed {
		decrSiteKey()
		return ErrAdtyTranslationQuota
	}
	if siteID > 0 && siteQuota > 0 {
		if adtyTranslationSiteCalls == nil {
			adtyTranslationSiteCalls = make(map[int]int)
		}
		if nextSiteCalls > adtyTranslationSiteCalls[siteID] {
			adtyTranslationSiteCalls[siteID] = nextSiteCalls
		}
	}
	return nil
}

func finishAdtyTranslationCall(day string, failed bool, latency int64, callCost decimal.Decimal) error {
	return model.FinishAdtyTranslationUsageCall(day, failed, latency, callCost)
}

func calculateAdtyTranslationCostUSD(modelName, source, english string) decimal.Decimal {
	inTokens := (len([]rune(adtyTranslationSystemPrompt)) + len([]rune(source)) + 3) / 4
	if inTokens <= 0 {
		inTokens = 1
	}
	outTokens := 0
	if strings.TrimSpace(english) != "" {
		outTokens = (len([]rune(english)) + 3) / 4
		if outTokens <= 0 {
			outTokens = 1
		}
	}

	minCost := decimal.RequireFromString("0.000001")
	if exprStr, ok := billing_setting.GetBillingExpr(modelName); ok {
		_, trace, err := billingexpr.RunExpr(exprStr, billingexpr.TokenParams{
			P:   float64(inTokens),
			C:   float64(outTokens),
			Len: float64(inTokens),
		})
		if err == nil && !trace.CostDec.IsNegative() {
			cost := trace.CostDec.Div(decimal.NewFromInt(1_000_000))
			if cost.IsZero() && trace.BillingUnit == billingexpr.BillingUnitRequest {
				return decimal.Zero
			}
			if cost.LessThan(minCost) {
				return minCost
			}
			return cost
		}
	}
	cost := decimal.NewFromInt(int64(inTokens + outTokens)).Mul(decimal.NewFromInt(2)).Div(decimal.NewFromInt(1_000_000))
	if cost.LessThan(minCost) {
		cost = minCost
	}
	return cost
}

func withAdtyTranslationHeadLock(fn func(tx *gorm.DB) error) error {
	return model.DB.Transaction(fn)
}

func upsertAdtyTranslationJobTx(tx *gorm.DB, job *model.AdtyTranslationJob) error {
	if tx == nil || job == nil || job.ObjectKey == "" {
		return nil
	}
	updates := map[string]any{
		"finished_at": job.FinishedAt,
	}
	if job.ModelName != "" {
		updates["model_name"] = job.ModelName
	}
	return tx.Model(&model.AdtyTranslationHead{}).
		Where("object_key = ? AND version = ?", job.ObjectKey, job.Version).
		Updates(updates).Error
}

func fallbackAdtyTranslationWithGuard(objectKey, source string, siteId, version int, hash, modelName string, notifPubID int, notifRevision int64, expectedLeaseUntil int64) (*AdtyTranslationResult, error) {
	head := model.AdtyTranslationHead{
		ObjectKey: objectKey, SiteId: siteId, Version: version, SourceHash: hash, Source: source,
		Status: model.AdtyTranslationFailed, Notice: AdtyTranslationNotReady, ModelName: modelName,
	}
	preserved := false
	err := withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var current model.AdtyTranslationHead
		found := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).Limit(1).Find(&current)
		if found.Error != nil {
			return found.Error
		}
		if notifPubID > 0 {
			ok, checkErr := adtyNotificationRevisionMatchesTx(tx, notifPubID, notifRevision)
			if checkErr != nil {
				return checkErr
			}
			if !ok {
				if found.RowsAffected > 0 && !current.HumanEdited && current.Version == version &&
					current.Status == model.AdtyTranslationPending &&
					(current.SourceHash == "" || current.SourceHash == hash) &&
					(expectedLeaseUntil <= 0 || current.LeaseUntil == expectedLeaseUntil) {
					if err := upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
						ObjectKey:  objectKey,
						Version:    version,
						SourceHash: hash,
						Status:     model.AdtyTranslationFailed,
						ModelName:  modelName,
						FinishedAt: time.Now().Unix(),
					}); err != nil {
						return err
					}
					if err := tx.Model(&current).Updates(map[string]any{
						"status":      model.AdtyTranslationFailed,
						"notice":      AdtyTranslationNotReady,
						"model_name":  modelName,
						"lease_until": 0,
					}).Error; err != nil {
						return err
					}
					current.Status = model.AdtyTranslationFailed
					current.Notice = AdtyTranslationNotReady
					current.ModelName = modelName
					current.LeaseUntil = 0
				}
				head = current
				preserved = found.RowsAffected > 0
				return nil
			}
		}
		if found.RowsAffected > 0 && expectedLeaseUntil > 0 && current.LeaseUntil != expectedLeaseUntil {
			head = current
			preserved = true
			return nil
		}
		if (strings.HasPrefix(objectKey, "ticket-reply:") || strings.HasPrefix(objectKey, "notification:") || strings.HasPrefix(objectKey, "notification-title:")) &&
			(found.RowsAffected == 0 || current.Status != model.AdtyTranslationPending || current.Version != version || current.SourceHash != hash) {
			head = current
			preserved = found.RowsAffected > 0
			return nil
		}
		if found.RowsAffected > 0 && (current.Status != model.AdtyTranslationPending || current.HumanEdited || current.Version != version || (current.SourceHash != "" && current.SourceHash != hash)) {
			head = current
			preserved = true
			return nil
		}
		if err := upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
			ObjectKey:  objectKey,
			Version:    version,
			SourceHash: hash,
			Status:     model.AdtyTranslationFailed,
			ModelName:  modelName,
			FinishedAt: time.Now().Unix(),
		}); err != nil {
			return err
		}
		head.Id = current.Id
		if found.RowsAffected == 0 {
			return tx.Create(&head).Error
		}
		// GAP-P2-09: On failure for the same source hash, keep existing valid English;
		// if source text changed, clear stale English so pre-edit copy can never leak.
		failUpdates := map[string]any{
			"version":     version,
			"source_hash": hash,
			"source":      source,
			"status":      model.AdtyTranslationFailed,
			"notice":      AdtyTranslationNotReady,
			"model_name":  modelName,
			"lease_until": 0,
		}
		if current.SourceHash == hash {
			head.English = current.English
		} else {
			head.English = ""
			failUpdates["english"] = ""
		}
		return tx.Model(&current).Updates(failUpdates).Error
	})
	if err != nil {
		return nil, err
	}
	if preserved && head.Status == model.AdtyTranslationReady && strings.TrimSpace(head.English) != "" &&
		(head.SourceHash == "" || head.SourceHash == hash) &&
		(head.HumanEdited || head.Version == version) {
		return &AdtyTranslationResult{
			ObjectKey: objectKey,
			Source:    head.Source,
			English:   head.English,
			Status:    model.AdtyTranslationReady,
			Notice:    head.Notice,
			Version:   head.Version,
		}, nil
	}
	return &AdtyTranslationResult{
		ObjectKey: objectKey,
		Source:    source,
		Status:    model.AdtyTranslationFailed,
		Notice:    AdtyTranslationNotReady,
		Version:   version,
	}, nil
}

func adtyLooksLikeHTML(text string) bool {
	return strings.TrimSpace(text) != "" && adtyHTMLTagPattern.MatchString(text)
}

func adtyIsHTMLTranslation(db *gorm.DB, objectKey, source string) (bool, error) {
	if adtyLooksLikeHTML(source) {
		return true, nil
	}
	if suffix, ok := strings.CutPrefix(strings.TrimSpace(objectKey), "notification:"); ok && !strings.Contains(suffix, ":") {
		if pubID, err := strconv.Atoi(suffix); err == nil && pubID > 0 && db != nil {
			hasPubTable, err := model.AdtyTableExists(db, &model.AdtyNotificationPublication{})
			if err != nil {
				return false, err
			}
			if hasPubTable {
				var pub model.AdtyNotificationPublication
				res := db.Select("content_format").Where("id = ?", pubID).Limit(1).Find(&pub)
				if res.Error != nil {
					return false, res.Error
				}
				if res.RowsAffected > 0 {
					return strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html"), nil
				}
			}
		}
	}
	return false, nil
}

func adtyTranslationKeepsFacts(source, english string) bool {
	return adtyTranslationKeepsFactsWithDB(model.DB, source, english)
}

func adtyTranslationKeepsFactsWithDB(db *gorm.DB, source, english string) bool {
	if strings.TrimSpace(english) == "" {
		return false
	}
	sourceCheck := source
	englishCheck := english
	if adtyLooksLikeHTML(source) {
		sourceCheck = AdtyNotificationHTMLToPlainText(source)
	}
	if adtyLooksLikeHTML(english) {
		englishCheck = AdtyNotificationHTMLToPlainText(english)
	}
	if strings.TrimSpace(englishCheck) == "" {
		return false
	}
	if adtyContainsChinese(sourceCheck) {
		if adtyContainsChinese(englishCheck) || !adtyContainsASCIILatin(englishCheck) {
			return false
		}
		normSource := strings.Join(strings.Fields(strings.TrimSpace(sourceCheck)), " ")
		normEnglish := strings.Join(strings.Fields(strings.TrimSpace(englishCheck)), " ")
		if strings.EqualFold(normSource, normEnglish) {
			return false
		}
	}
	if !adtyEqualTokenCounts(adtyURLToken.FindAllString(sourceCheck, -1), adtyURLToken.FindAllString(englishCheck, -1)) {
		return false
	}
	if !adtyEqualTokenCounts(adtyPlaceholderToken.FindAllString(sourceCheck, -1), adtyPlaceholderToken.FindAllString(englishCheck, -1)) {
		return false
	}

	cleanSource := adtyStripProtectedSpans(sourceCheck, adtyURLToken, adtyPlaceholderToken)
	cleanEnglish := adtyStripProtectedSpans(englishCheck, adtyURLToken, adtyPlaceholderToken)

	if !adtyEqualTokenCounts(adtyOrderToken.FindAllString(cleanSource, -1), adtyOrderToken.FindAllString(cleanEnglish, -1)) {
		return false
	}

	// Long amounts also match the historical order-number pattern. Keep them
	// in the numeric/currency checks so a sign or percent cannot disappear.
	if !adtyEqualTokenCounts(adtyExtractNumberPercentTokens(cleanSource), adtyExtractNumberPercentTokens(cleanEnglish)) {
		return false
	}
	if !adtyEqualTokenCounts(adtyExtractCurrencyTokens(cleanSource), adtyExtractCurrencyTokens(cleanEnglish)) {
		return false
	}

	sourcePolarity := adtyTranslationSentencePolarity(cleanSource)
	targetPolarity := adtyTranslationSentencePolarity(cleanEnglish)
	if len(sourcePolarity) != len(targetPolarity) {
		// Adjacent statements with the same polarity may be merged or split in translation.
		sourcePolarity = slices.Compact(sourcePolarity)
		targetPolarity = slices.Compact(targetPolarity)
	}
	if !slices.Equal(sourcePolarity, targetPolarity) {
		return false
	}
	return adtyTranslationKeepsGlossaryWithDB(db, sourceCheck, englishCheck)
}

func adtyTranslationSentencePolarity(text string) []bool {
	// "No." before an order or ticket number is an abbreviation for "number".
	text = adtyNumberLabel.ReplaceAllString(text, "#")
	var negated []bool
	for _, sentence := range adtySentenceBreak.Split(text, -1) {
		if strings.TrimSpace(sentence) != "" {
			negated = append(negated, adtyNegationSource.MatchString(sentence) || adtyNegationTarget.MatchString(sentence))
		}
	}
	return negated
}

func adtyStripProtectedSpans(input string, patterns ...*regexp.Regexp) string {
	out := input
	for _, p := range patterns {
		out = p.ReplaceAllString(out, " ")
	}
	return out
}

// Keep a sign and its adjacent currency attached to each amount. Comparing
// just the multisets of numbers and currencies allows two prices to swap units.
func adtyExtractNumberPercentTokens(s string) []string {
	var out []string
	for _, loc := range adtyAmountToken.FindAllStringIndex(s, -1) {
		start, end := loc[0], loc[1]
		prefix := strings.TrimRight(s[:start], " \t")
		// Codes have at most four letters. Include a boundary byte to reject longer words.
		prefix = prefix[max(0, len(prefix)-12):]
		prefix, sign := adtyAmountSign(prefix)
		currency := ""
		if match := adtyAmountPrefix.FindString(prefix); match != "" {
			currency = adtyAmountCurrency(match)
			if currency != "" && sign == "" {
				_, sign = adtyAmountSign(strings.TrimRight(prefix[:len(prefix)-len(match)], " \t"))
			}
		}
		suffix := strings.TrimLeft(s[end:], " \t")
		if strings.HasPrefix(suffix, "%") {
			currency += "%"
		} else if currency == "" {
			currency = adtyAmountCurrency(adtyAmountSuffix.FindString(suffix))
		}
		out = append(out, sign+s[start:end]+currency)
	}
	return out
}

func adtyAmountSign(prefix string) (string, string) {
	last := len(prefix) - 1
	if last >= 0 && (prefix[last] == '+' || prefix[last] == '-') && (last == 0 || !adtyIsASCIIAlphaNum(prefix[last-1]) || adtyAmountCurrency(adtyAmountPrefix.FindString(prefix[:last])) != "") {
		return strings.TrimRight(prefix[:last], " \t"), prefix[last:]
	}
	return prefix, ""
}

func adtyAmountCurrency(token string) string {
	if token == "￥" {
		return "¥"
	}
	upper := strings.ToUpper(token)
	if _, ok := adtyProtectedCurrencies[upper]; ok || adtyCurrencySymbolToken.MatchString(token) {
		return upper
	}
	return ""
}

func adtyIsASCIIAlphaNum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func adtyExtractCurrencyTokens(s string) []string {
	var out []string
	for _, sym := range adtyCurrencySymbolToken.FindAllString(s, -1) {
		if sym == "￥" {
			sym = "¥"
		}
		out = append(out, sym)
	}
	for _, word := range adtyWordRunToken.FindAllString(s, -1) {
		upper := strings.ToUpper(word)
		if _, ok := adtyProtectedCurrencies[upper]; ok {
			out = append(out, upper)
		}
	}
	return out
}

func adtyEqualTokenCounts(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	counts := make(map[string]int, len(a))
	for _, item := range a {
		counts[item]++
	}
	for _, item := range b {
		counts[item]--
		if counts[item] < 0 {
			return false
		}
	}
	for _, v := range counts {
		if v != 0 {
			return false
		}
	}
	return true
}
