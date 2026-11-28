package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func adtyTranslationSourceHash(source string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(source)))
	return hex.EncodeToString(sum[:])
}

func adtyTranslationHeadMatchesSource(head model.AdtyTranslationHead, currentSource string) bool {
	norm := strings.TrimSpace(currentSource)
	if norm == "" {
		return false
	}
	if storedHash := strings.TrimSpace(head.SourceHash); storedHash != "" {
		return storedHash == adtyTranslationSourceHash(norm)
	}
	return strings.TrimSpace(head.Source) == norm
}

func invalidateAdtyTranslationHeadOnSecret(objectKey, sourceHash string, siteId, notifPubID int, notifRevision int64) error {
	if objectKey == "" || model.DB == nil {
		return nil
	}
	hasHeadTable, err := model.AdtyTableExists(model.DB, &model.AdtyTranslationHead{})
	if err != nil {
		return err
	}
	if !hasHeadTable {
		return nil
	}
	return withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var head model.AdtyTranslationHead
		lookup := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).Limit(1).Find(&head)
		if lookup.Error != nil || lookup.RowsAffected == 0 {
			return lookup.Error
		}
		if notifPubID > 0 {
			ok, checkErr := adtyNotificationRevisionMatchesTx(tx, notifPubID, notifRevision)
			if checkErr != nil || !ok {
				return checkErr
			}
		}
		return tx.Model(&model.AdtyTranslationHead{}).Where("id = ?", head.Id).Updates(map[string]any{
			"site_id":      siteId,
			"version":      head.Version + 1,
			"source_hash":  sourceHash,
			"source":       "",
			"english":      "",
			"status":       model.AdtyTranslationFailed,
			"human_edited": false,
			"model_name":   "",
			"notice":       AdtyTranslationNotReady,
			"lease_until":  0,
		}).Error
	})
}

func adtyNotificationRevisionMatchesTx(tx *gorm.DB, pubID int, revision int64) (bool, error) {
	if tx == nil || pubID <= 0 {
		return true, nil
	}
	hasPubTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
	if err != nil {
		return false, err
	}
	if !hasPubTable {
		return true, nil
	}
	var pub model.AdtyNotificationPublication
	lookup := model.AdtyLockForUpdate(tx).Select("id", "status", "revision").Where("id = ?", pubID).Limit(1).Find(&pub)
	if lookup.Error != nil {
		return false, lookup.Error
	}
	if lookup.RowsAffected == 0 || pub.Status != "published" {
		return false, nil
	}
	if revision > 0 && pub.Revision != revision {
		return false, nil
	}
	return true, nil
}

// deleteAdtyNotificationTranslationHeadIfCurrent deletes a notification translation
// head only while holding the head + publication locks and confirming the live
// publication is still published at the expected revision (R10-035).
func deleteAdtyNotificationTranslationHeadIfCurrent(pubID int, revision int64, objectKey string) error {
	if objectKey == "" || model.DB == nil {
		return nil
	}
	hasHeadTable, err := model.AdtyTableExists(model.DB, &model.AdtyTranslationHead{})
	if err != nil {
		return err
	}
	if !hasHeadTable {
		return nil
	}
	return withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var head model.AdtyTranslationHead
		lookup := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).Limit(1).Find(&head)
		if lookup.Error != nil || lookup.RowsAffected == 0 {
			return lookup.Error
		}
		ok, err := adtyNotificationRevisionMatchesTx(tx, pubID, revision)
		if err != nil || !ok {
			return err
		}
		return tx.Where("id = ?", head.Id).Delete(&model.AdtyTranslationHead{}).Error
	})
}

// translateAdtyNotificationDynamic runs TranslateAdtyDynamic while verifying
// under lock that the target notification is still published at revision (R10-035).
func translateAdtyNotificationDynamic(pubID int, revision int64, objectKey, source string, siteId int) (*AdtyTranslationResult, error) {
	return translateAdtyDynamicInternal(objectKey, source, siteId, pubID, revision)
}

func TranslateAdtyDynamic(objectKey, source string, siteId int) (*AdtyTranslationResult, error) {
	return translateAdtyDynamicInternal(objectKey, source, siteId, 0, 0)
}

func nextAdtyTranslationLeaseUntil(prevLeaseUntil int64) int64 {
	return max(time.Now().Add(adtyTranslationLeaseDuration).Unix(), prevLeaseUntil+1)
}

func adtyTranslationSiteDailyQuota(dailyQuota int) int {
	if dailyQuota <= 0 {
		return 0
	}
	return max(1, dailyQuota/4)
}

func adtyTranslationUTCDayBounds(now time.Time) (string, int64, int64) {
	utc := now.UTC()
	start := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	return start.Format("2006-01-02"), start.Unix(), start.Add(24 * time.Hour).Unix()
}

func adtyTranslationSiteCallsTodayWithDB(db *gorm.DB, siteID int, now time.Time) (int, error) {
	if siteID <= 0 || db == nil {
		return 0, nil
	}
	hasJobTable, err := model.AdtyTableExists(db, &model.AdtyTranslationJob{})
	if err != nil {
		return 0, err
	}
	hasHeadTable, err := model.AdtyTableExists(db, &model.AdtyTranslationHead{})
	if err != nil {
		return 0, err
	}
	if !hasJobTable || !hasHeadTable {
		return 0, nil
	}
	_, dayStart, dayEnd := adtyTranslationUTCDayBounds(now)
	var count int64
	err = db.Table("adty_translation_jobs AS j").
		Joins("INNER JOIN adty_translation_heads AS h ON h.object_key = j.object_key").
		Where("h.site_id = ?", siteID).
		Where("((j.finished_at >= ? AND j.finished_at < ?) OR (j.finished_at = 0 AND j.created_at >= ? AND j.created_at < ?))", dayStart, dayEnd, dayStart, dayEnd).
		Where("(j.status = ? OR j.model_name <> '')", model.AdtyTranslationReady).
		Count(&count).Error
	if err != nil {
		return 0, err
	}
	return int(count), nil
}

func adtyTranslationSiteUsageToday(siteID int, totalCallsToday int) (int, error) {
	if siteID <= 0 {
		return 0, nil
	}
	now := time.Now().UTC()
	day := now.Format("2006-01-02")
	dbCalls, err := adtyTranslationSiteCallsTodayWithDB(model.DB, siteID, now)
	if err != nil {
		return 0, err
	}
	adtyTranslationUsageMu.Lock()
	if adtyTranslationSiteUsageDay != day || adtyTranslationSiteUsageDB != model.DB || totalCallsToday == 0 {
		adtyTranslationSiteUsageDay = day
		adtyTranslationSiteUsageDB = model.DB
		adtyTranslationSiteCalls = make(map[int]int)
	}
	memCalls := adtyTranslationSiteCalls[siteID]
	adtyTranslationUsageMu.Unlock()
	return max(dbCalls, memCalls), nil
}

func translateAdtyDynamicInternal(objectKey, source string, siteId, notifPubID int, notifRevision int64) (*AdtyTranslationResult, error) {
	source = strings.TrimSpace(source)
	objectKey = strings.TrimSpace(objectKey)
	if source == "" || objectKey == "" {
		return &AdtyTranslationResult{ObjectKey: objectKey, Source: source, Status: model.AdtyTranslationFailed, Notice: AdtyTranslationNotReady}, nil
	}
	if utf8.RuneCountInString(objectKey) > 160 {
		return &AdtyTranslationResult{ObjectKey: objectKey, Source: source, Status: model.AdtyTranslationFailed, Notice: AdtyTranslationNotReady}, ErrAdtyTranslationInvalid
	}
	hash := adtyTranslationSourceHash(source)
	if adtyTextHasOutboundSecret(source) {
		if err := invalidateAdtyTranslationHeadOnSecret(objectKey, hash, siteId, notifPubID, notifRevision); err != nil {
			return nil, err
		}
		return &AdtyTranslationResult{ObjectKey: objectKey, Source: source, Status: model.AdtyTranslationFailed, Notice: AdtyTranslationNotReady}, nil
	}

	var version int
	var leaseUntil int64
	var reused *AdtyTranslationResult
	var staleNotification bool
	err := withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var head model.AdtyTranslationHead
		lookup := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).Limit(1).Find(&head)
		if lookup.Error != nil {
			return lookup.Error
		}
		if notifPubID > 0 {
			ok, checkErr := adtyNotificationRevisionMatchesTx(tx, notifPubID, notifRevision)
			if checkErr != nil {
				return checkErr
			}
			if !ok {
				staleNotification = true
				return nil
			}
		}
		if lookup.RowsAffected > 0 && head.SourceHash == hash && head.Status == model.AdtyTranslationReady && head.English != "" {
			reused = &AdtyTranslationResult{
				ObjectKey: objectKey,
				Source:    source,
				English:   head.English,
				Status:    head.Status,
				Version:   head.Version,
				Reused:    true,
			}
			return nil
		}
		if notifPubID == 0 && lookup.RowsAffected > 0 && head.SourceHash == hash && head.Status == model.AdtyTranslationPending && head.LeaseUntil > time.Now().Unix() {
			reused = &AdtyTranslationResult{
				ObjectKey: head.ObjectKey,
				Source:    head.Source,
				Version:   head.Version,
				Status:    head.Status,
				Notice:    head.Notice,
				Reused:    true,
			}
			return nil
		}
		version = 1
		var prevLease int64
		if lookup.RowsAffected > 0 {
			version = head.Version + 1
			prevLease = head.LeaseUntil
		}
		leaseUntil = nextAdtyTranslationLeaseUntil(prevLease)
		head.ObjectKey = objectKey
		head.SiteId = siteId
		head.Version = version
		head.SourceHash = hash
		head.Source = source
		head.English = ""
		head.Status = model.AdtyTranslationPending
		head.HumanEdited = false
		head.ModelName = ""
		head.Notice = AdtyTranslationNotReady
		head.LeaseUntil = leaseUntil
		if lookup.RowsAffected == 0 {
			if err := tx.Create(&head).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Model(&head).Updates(map[string]any{
				"site_id":      siteId,
				"version":      version,
				"source_hash":  hash,
				"source":       source,
				"english":      "",
				"status":       model.AdtyTranslationPending,
				"human_edited": false,
				"model_name":   "",
				"notice":       AdtyTranslationNotReady,
				"lease_until":  leaseUntil,
			}).Error; err != nil {
				return err
			}
		}
		return upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
			ObjectKey:  objectKey,
			Version:    version,
			SourceHash: hash,
			Status:     model.AdtyTranslationPending,
		})
	})
	if err != nil {
		return nil, err
	}
	if staleNotification {
		return nil, nil
	}
	if reused != nil {
		return reused, nil
	}

	return executeAdtyReservedTranslationWithGuard(objectKey, source, siteId, version, hash, notifPubID, notifRevision, leaseUntil)
}

// RetryAdtyTranslationJob retries an existing failed translation task for the same object_key and version.
func RetryAdtyTranslationJob(objectKey string, version int) (*AdtyTranslationResult, error) {
	objectKey = strings.TrimSpace(objectKey)
	if objectKey == "" {
		return nil, ErrAdtyTranslationInvalid
	}
	var head model.AdtyTranslationHead
	var leaseUntil int64
	var reused *AdtyTranslationResult
	var blocked *AdtyTranslationResult
	isTicketReply := strings.HasPrefix(objectKey, "ticket-reply:")
	err := withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		if err := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).First(&head).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyTranslationInvalid
			}
			return err
		}
		if version <= 0 {
			version = head.Version
		}
		if head.HumanEdited || head.Version != version {
			return ErrAdtyTranslationInvalid
		}
		now := time.Now().Unix()
		if isTicketReply && head.Status == model.AdtyTranslationPending {
			reused = &AdtyTranslationResult{ObjectKey: head.ObjectKey, Source: head.Source, Version: head.Version, Status: head.Status, Notice: head.Notice, Reused: true}
			return nil
		}
		if !isTicketReply && head.Status == model.AdtyTranslationPending && head.LeaseUntil > now {
			reused = &AdtyTranslationResult{ObjectKey: head.ObjectKey, Source: head.Source, Version: head.Version, Status: head.Status, Notice: head.Notice, Reused: true}
			return nil
		}
		if head.Status == model.AdtyTranslationReady && head.English != "" {
			reused = &AdtyTranslationResult{
				ObjectKey: objectKey,
				Source:    head.Source,
				English:   head.English,
				Status:    head.Status,
				Version:   head.Version,
				Reused:    true,
			}
			return nil
		}
		if head.SourceHash == "" {
			sum := sha256.Sum256([]byte(head.Source))
			head.SourceHash = hex.EncodeToString(sum[:])
		}
		if strings.TrimSpace(head.Source) == "" || adtyTextHasOutboundSecret(head.Source) {
			if err := tx.Model(&head).Updates(map[string]any{
				"source_hash": head.SourceHash,
				"english":     "",
				"status":      model.AdtyTranslationFailed,
				"notice":      AdtyTranslationNotReady,
				"lease_until": 0,
			}).Error; err != nil {
				return err
			}
			if err := upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
				ObjectKey:  objectKey,
				Version:    version,
				SourceHash: head.SourceHash,
				Status:     model.AdtyTranslationFailed,
				ModelName:  head.ModelName,
				FinishedAt: now,
			}); err != nil {
				return err
			}
			blocked = &AdtyTranslationResult{
				ObjectKey: objectKey,
				Source:    head.Source,
				Status:    model.AdtyTranslationFailed,
				Notice:    AdtyTranslationNotReady,
				Version:   version,
			}
			return nil
		}
		leaseUntil = 0
		if !isTicketReply {
			leaseUntil = nextAdtyTranslationLeaseUntil(head.LeaseUntil)
		}
		if err := tx.Model(&head).Updates(map[string]any{
			"source_hash": head.SourceHash,
			"status":      model.AdtyTranslationPending,
			"notice":      AdtyTranslationNotReady,
			"lease_until": leaseUntil,
		}).Error; err != nil {
			return err
		}
		return upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
			ObjectKey:  objectKey,
			Version:    version,
			SourceHash: head.SourceHash,
			Status:     model.AdtyTranslationPending,
			ModelName:  head.ModelName,
		})
	})
	if err != nil {
		return nil, err
	}
	if reused != nil {
		return reused, nil
	}
	if blocked != nil {
		return blocked, nil
	}

	if isTicketReply {
		return &AdtyTranslationResult{ObjectKey: objectKey, Source: head.Source, Version: version, Status: model.AdtyTranslationPending, Notice: AdtyTranslationNotReady}, nil
	}
	return executeAdtyReservedTranslation(objectKey, head.Source, head.SiteId, version, head.SourceHash, leaseUntil)
}

// ListAdtyTranslationTasks lists current translation heads with their job metadata.
func ListAdtyTranslationTasks(status string) ([]AdtyTranslationTaskView, error) {
	if model.DB == nil {
		return nil, ErrAdtyTranslationInvalid
	}
	query := model.DB.Model(&model.AdtyTranslationHead{})
	if st := strings.TrimSpace(status); st != "" {
		query = query.Where("status = ?", st)
	}
	var heads []model.AdtyTranslationHead
	if err := query.Order("updated_at DESC, id DESC").Limit(100).Find(&heads).Error; err != nil {
		return nil, err
	}
	out := make([]AdtyTranslationTaskView, 0, len(heads))
	if len(heads) == 0 {
		return out, nil
	}
	type jobLookupKey struct {
		objectKey string
		version   int
	}
	objectKeys := make([]string, 0, len(heads))
	seenKeys := make(map[string]struct{}, len(heads))
	for _, h := range heads {
		if _, ok := seenKeys[h.ObjectKey]; !ok {
			seenKeys[h.ObjectKey] = struct{}{}
			objectKeys = append(objectKeys, h.ObjectKey)
		}
	}
	jobsByKey := make(map[jobLookupKey]model.AdtyTranslationJob, len(heads))
	if len(objectKeys) > 0 {
		var jobs []model.AdtyTranslationJob
		if err := model.DB.Where("object_key IN ?", objectKeys).Order("id DESC").Find(&jobs).Error; err == nil {
			for _, job := range jobs {
				if job.Id <= 0 {
					continue
				}
				k := jobLookupKey{objectKey: job.ObjectKey, version: job.Version}
				if _, exists := jobsByKey[k]; !exists {
					jobsByKey[k] = job
				}
			}
		}
	}
	for _, h := range heads {
		view := AdtyTranslationTaskView{
			Id:          h.Id,
			ObjectKey:   h.ObjectKey,
			SiteId:      h.SiteId,
			Version:     h.Version,
			SourceHash:  h.SourceHash,
			Source:      h.Source,
			English:     h.English,
			Status:      h.Status,
			HumanEdited: h.HumanEdited,
			ModelName:   h.ModelName,
			Notice:      h.Notice,
			UpdatedAt:   h.UpdatedAt,
		}
		if job, ok := jobsByKey[jobLookupKey{objectKey: h.ObjectKey, version: h.Version}]; ok && job.Id > 0 {
			view.JobId = job.Id
			view.FinishedAt = job.FinishedAt
			if view.ModelName == "" {
				view.ModelName = job.ModelName
			}
		}
		out = append(out, view)
	}
	return out, nil
}

func lockAdtyNotificationPublicationForTranslationTx(tx *gorm.DB, objectKey string) (model.AdtyNotificationPublication, bool, error) {
	var pub model.AdtyNotificationPublication
	suffix, ok := strings.CutPrefix(strings.TrimSpace(objectKey), "notification:")
	if !ok || strings.Contains(suffix, ":") {
		return pub, false, nil
	}
	pubID, err := strconv.Atoi(suffix)
	if err != nil || pubID <= 0 || tx == nil {
		return pub, false, nil
	}
	hasPubTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
	if err != nil {
		return pub, false, err
	}
	if !hasPubTable {
		return pub, false, nil
	}
	lookup := model.AdtyLockForUpdate(tx).Where("id = ?", pubID).Limit(1).Find(&pub)
	if lookup.Error != nil {
		return pub, false, lookup.Error
	}
	return pub, lookup.RowsAffected > 0, nil
}

func syncAdtyNotificationBodyWithTranslationTx(tx *gorm.DB, pub *model.AdtyNotificationPublication, head model.AdtyTranslationHead, oldEnglish, english string) error {
	if tx == nil || pub == nil || pub.Status != "published" {
		return nil
	}
	liveSource := stripAdtyNotificationTranslationSuffix(pub.Content, oldEnglish)
	// R10-035: Only rewrite publication body when the translation head
	// still matches the live published source text.
	if liveSource == "" || !adtyTranslationHeadMatchesSource(head, liveSource) {
		return nil
	}
	nextEnglish := strings.TrimSpace(english)
	if strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html") {
		nextEnglish = SanitizeAdtyNotificationHTML(nextEnglish)
	}
	nextContent := liveSource
	if nextEnglish != "" && !strings.Contains(liveSource, nextEnglish) {
		nextContent = liveSource + "\n\n" + nextEnglish
	}
	if nextContent == pub.Content {
		return nil
	}
	return tx.Model(pub).Update("content", nextContent).Error
}

func CompleteAdtyTranslationJob(objectKey string, version int, english string) error {
	objectKey = strings.TrimSpace(objectKey)
	english = strings.TrimSpace(english)
	if objectKey == "" || english == "" {
		return ErrAdtyTranslationInvalid
	}
	return withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var head model.AdtyTranslationHead
		if err := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).First(&head).Error; err != nil {
			return err
		}
		if head.HumanEdited || head.Version != version || head.Status != model.AdtyTranslationPending {
			return ErrAdtyTranslationInvalid
		}
		var job model.AdtyTranslationJob
		if err := tx.Where("object_key = ? AND version = ?", objectKey, version).Limit(1).Find(&job).Error; err == nil && job.Id > 0 {
			if job.SourceHash != "" && head.SourceHash != "" && job.SourceHash != head.SourceHash {
				return ErrAdtyTranslationInvalid
			}
		}
		oldEnglish := strings.TrimSpace(head.English)
		pub, hasPub, err := lockAdtyNotificationPublicationForTranslationTx(tx, objectKey)
		if err != nil {
			return err
		}
		isHTML := (hasPub && strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html")) || adtyLooksLikeHTML(head.Source)
		if isHTML {
			english = SanitizeAdtyNotificationHTML(english)
			if strings.TrimSpace(english) == "" {
				return ErrAdtyTranslationInvalid
			}
		}
		if !adtyTranslationKeepsFactsWithDB(tx, head.Source, english) {
			return ErrAdtyTranslationInvalid
		}
		if err := tx.Model(&head).Updates(map[string]any{
			"english":     english,
			"status":      model.AdtyTranslationReady,
			"notice":      "",
			"lease_until": 0,
		}).Error; err != nil {
			return err
		}
		if err := upsertAdtyTranslationJobTx(tx, &model.AdtyTranslationJob{
			ObjectKey:  objectKey,
			Version:    version,
			SourceHash: head.SourceHash,
			Status:     model.AdtyTranslationReady,
			ModelName:  head.ModelName,
			FinishedAt: time.Now().Unix(),
		}); err != nil {
			return err
		}
		if hasPub && pub.Status == "published" {
			if err := syncAdtyNotificationBodyWithTranslationTx(tx, &pub, head, oldEnglish, english); err != nil {
				return err
			}
		}
		return nil
	})
}

func EditAdtyTranslation(objectKey, english string) error {
	objectKey = strings.TrimSpace(objectKey)
	english = strings.TrimSpace(english)
	if objectKey == "" || english == "" {
		return ErrAdtyTranslationInvalid
	}
	return withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var head model.AdtyTranslationHead
		if err := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).First(&head).Error; err != nil {
			return err
		}
		// R5-057: Capture prior English BEFORE updating head.english so double human edits
		// on secret-bearing ZH announcements strip the prior English cleanly instead of
		// appending duplicates and breaking adtyTranslationHeadMatchesSource.
		oldEnglish := strings.TrimSpace(head.English)
		pub, hasPub, err := lockAdtyNotificationPublicationForTranslationTx(tx, objectKey)
		if err != nil {
			return err
		}
		isHTML := (hasPub && strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html")) || adtyLooksLikeHTML(head.Source)
		if isHTML {
			english = SanitizeAdtyNotificationHTML(english)
			if strings.TrimSpace(english) == "" {
				return ErrAdtyTranslationInvalid
			}
		}
		if err := tx.Model(&head).Updates(map[string]any{
			"english":      english,
			"human_edited": true,
			"status":       model.AdtyTranslationReady,
			"notice":       "",
			"lease_until":  0,
		}).Error; err != nil {
			return err
		}
		if hasPub && pub.Status == "published" {
			if err := syncAdtyNotificationBodyWithTranslationTx(tx, &pub, head, oldEnglish, english); err != nil {
				return err
			}
		}
		return nil
	})
}
