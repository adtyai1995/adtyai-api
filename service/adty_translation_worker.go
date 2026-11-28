package service

import (
	"errors"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
		return tx.Model(&model.AdtyTranslationConfig{}).Where("id = ?", 1).Update("translated_at", time.Now().Unix()).Error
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
		if delay := AdtyTranslationBackoffFunc(retry); delay > 0 && adtyTranslationSleep != nil {
			adtyTranslationSleep(delay)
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

func callAdtyTranslatorWithOptions(modelName, text string, allowDisabled bool, siteID int) (string, error) {
	// S05-P2-01: Read concurrency and daily quota outside the in-flight mutex.
	cfgConcurrency := 0
	dailyQuota := 0
	var cfg model.AdtyTranslationConfig
	if err := model.DB.Select("concurrency, daily_quota").First(&cfg, 1).Error; err == nil {
		cfgConcurrency = cfg.Concurrency
		dailyQuota = cfg.DailyQuota
	}
	adtyTranslationFlight.Lock()
	if cfgConcurrency > 0 && adtyTranslationInflight >= cfgConcurrency {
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

	day := time.Now().UTC().Format("2006-01-02")
	if err := reserveAdtyTranslationCallForSite(day, dailyQuota, siteID); err != nil {
		return "", err
	}

	started := time.Now()
	var (
		english string
		callErr error
	)
	if allowDisabled && AdtyTranslateFunc != nil && reflect.ValueOf(AdtyTranslateFunc).Pointer() == reflect.ValueOf(adtyTranslateViaProvider).Pointer() {
		english, callErr = adtyTranslateViaProviderWithOptions(modelName, text, true)
	} else {
		english, callErr = AdtyTranslateFunc(modelName, text)
	}
	latency := time.Since(started).Milliseconds()
	cost := calculateAdtyTranslationCostUSD(modelName, text, english)
	if usageErr := finishAdtyTranslationCall(day, callErr != nil, latency, cost); usageErr != nil && callErr == nil {
		return "", usageErr
	}
	return english, callErr
}

func reserveAdtyTranslationCallForSite(day string, dailyQuota, siteID int) error {
	now := time.Now().UTC()
	if day == "" {
		day = now.Format("2006-01-02")
	}
	siteQuota := adtyTranslationSiteDailyQuota(dailyQuota)
	var nextSiteCalls int
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		seed := model.AdtyTranslationUsage{Day: day, CostUSD: "0.000000"}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "day"}}, DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		var row model.AdtyTranslationUsage
		lookup := model.AdtyLockForUpdate(tx).Where("day = ?", day).Limit(1).Find(&row)
		if lookup.Error != nil {
			return lookup.Error
		}
		adtyTranslationUsageMu.Lock()
		if adtyTranslationSiteUsageDay != day || adtyTranslationSiteUsageDB != model.DB || lookup.RowsAffected == 0 || row.Calls == 0 {
			adtyTranslationSiteUsageDay = day
			adtyTranslationSiteUsageDB = model.DB
			adtyTranslationSiteCalls = make(map[int]int)
		}
		memSiteCalls := adtyTranslationSiteCalls[siteID]
		adtyTranslationUsageMu.Unlock()

		if dailyQuota > 0 && row.Calls >= dailyQuota {
			return ErrAdtyTranslationQuota
		}
		if siteID > 0 && siteQuota > 0 {
			dbCalls, err := adtyTranslationSiteCallsTodayWithDB(tx, siteID, now)
			if err != nil {
				return err
			}
			used := max(dbCalls, memSiteCalls)
			if used >= siteQuota {
				return ErrAdtyTranslationQuota
			}
			nextSiteCalls = used + 1
		}
		row.Day = day
		row.Calls++
		if strings.TrimSpace(row.CostUSD) == "" {
			row.CostUSD = "0.000000"
		}
		if lookup.RowsAffected == 0 {
			return tx.Create(&row).Error
		}
		return tx.Save(&row).Error
	})
	if err != nil {
		return err
	}
	if siteID > 0 && siteQuota > 0 {
		adtyTranslationUsageMu.Lock()
		if adtyTranslationSiteUsageDay == day && adtyTranslationSiteUsageDB == model.DB {
			if adtyTranslationSiteCalls == nil {
				adtyTranslationSiteCalls = make(map[int]int)
			}
			if nextSiteCalls > adtyTranslationSiteCalls[siteID] {
				adtyTranslationSiteCalls[siteID] = nextSiteCalls
			}
		}
		adtyTranslationUsageMu.Unlock()
	}
	return nil
}

func finishAdtyTranslationCall(day string, failed bool, latency int64, callCost decimal.Decimal) error {
	return model.DB.Transaction(func(tx *gorm.DB) error {
		seed := model.AdtyTranslationUsage{Day: day, CostUSD: "0.000000"}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "day"}}, DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		var row model.AdtyTranslationUsage
		lookup := model.AdtyLockForUpdate(tx).Where("day = ?", day).Limit(1).Find(&row)
		if lookup.Error != nil {
			return lookup.Error
		}
		row.Day = day
		if lookup.RowsAffected == 0 {
			row.Calls = 1
		}
		row.LatencyMs += latency
		if failed {
			row.Failures++
		}
		prevCost, err := decimal.NewFromString(strings.TrimSpace(row.CostUSD))
		if err != nil {
			prevCost = decimal.Zero
		}
		if callCost.GreaterThan(decimal.Zero) {
			prevCost = prevCost.Add(callCost)
		}
		row.CostUSD = prevCost.StringFixed(6)
		if lookup.RowsAffected == 0 {
			return tx.Create(&row).Error
		}
		return tx.Save(&row).Error
	})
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

	if modelPrice, ok := ratio_setting.GetModelPriceDecimal(modelName, false); ok && modelPrice.GreaterThan(decimal.Zero) {
		return modelPrice
	}
	modelRatio, _, _ := ratio_setting.GetModelRatioDecimal(modelName)
	if modelRatio.LessThanOrEqual(decimal.Zero) {
		modelRatio = decimal.NewFromInt(1)
	}
	compRatio := ratio_setting.GetCompletionRatioDecimal(modelName)
	if compRatio.LessThanOrEqual(decimal.Zero) {
		compRatio = decimal.NewFromInt(1)
	}
	perUnit := common.QuotaPerUnitDecimal()
	if perUnit.LessThanOrEqual(decimal.Zero) {
		perUnit = decimal.NewFromInt(500000)
	}
	quotaUnits := decimal.NewFromInt(int64(inTokens)).Add(decimal.NewFromInt(int64(outTokens)).Mul(compRatio)).Mul(modelRatio)
	cost := quotaUnits.Div(perUnit)
	if cost.LessThan(decimal.RequireFromString("0.000001")) {
		cost = decimal.RequireFromString("0.000001")
	}
	return cost
}

func withAdtyTranslationHeadLock(fn func(tx *gorm.DB) error) error {
	return model.DB.Transaction(fn)
}

func upsertAdtyTranslationJobTx(tx *gorm.DB, job *model.AdtyTranslationJob) error {
	var existing model.AdtyTranslationJob
	lookup := tx.Where("object_key = ? AND version = ?", job.ObjectKey, job.Version).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return tx.Create(job).Error
	}
	updates := map[string]any{
		"source_hash": job.SourceHash,
		"status":      job.Status,
		"model_name":  job.ModelName,
		"finished_at": job.FinishedAt,
	}
	return tx.Model(&existing).Updates(updates).Error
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
		return tx.Model(&current).Updates(map[string]any{
			"version":     version,
			"source_hash": hash,
			"source":      source,
			"english":     "",
			"status":      model.AdtyTranslationFailed,
			"notice":      AdtyTranslationNotReady,
			"model_name":  modelName,
			"lease_until": 0,
		}).Error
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

	numSource := adtyStripProtectedSpans(cleanSource, adtyOrderToken)
	numEnglish := adtyStripProtectedSpans(cleanEnglish, adtyOrderToken)

	if !adtyEqualTokenCounts(adtyExtractNumberPercentTokens(numSource), adtyExtractNumberPercentTokens(numEnglish)) {
		return false
	}
	if !adtyEqualTokenCounts(adtyExtractCurrencyTokens(numSource), adtyExtractCurrencyTokens(numEnglish)) {
		return false
	}

	if adtyNegationSource.MatchString(sourceCheck) && !adtyNegationTarget.MatchString(englishCheck) {
		return false
	}
	return adtyTranslationKeepsGlossaryWithDB(db, sourceCheck, englishCheck)
}

func adtyStripProtectedSpans(input string, patterns ...*regexp.Regexp) string {
	out := input
	for _, p := range patterns {
		out = p.ReplaceAllString(out, " ")
	}
	return out
}

func adtyExtractNumberPercentTokens(s string) []string {
	indices := adtyAmountToken.FindAllStringIndex(s, -1)
	if len(indices) == 0 {
		return nil
	}
	out := make([]string, 0, len(indices))
	for _, loc := range indices {
		start, end := loc[0], loc[1]
		sign := ""
		if start > 0 && (s[start-1] == '-' || s[start-1] == '+') {
			if start == 1 || !adtyIsASCIIAlphaNum(s[start-2]) {
				if s[start-1] == '-' {
					sign = "-"
				} else {
					sign = "+"
				}
			}
		}
		suffix := ""
		if end < len(s) && s[end] == '%' {
			suffix = "%"
		}
		out = append(out, sign+s[start:end]+suffix)
	}
	return out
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
