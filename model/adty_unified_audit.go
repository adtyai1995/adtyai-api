package model

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	AdtyAuditObjectSiteAudit     = "site_audit"
	AdtyAuditObjectSiteReferral  = "site_referral_audit"
	AdtyAuditObjectReferralAdmin = "referral_admin_audit"
	AdtyAuditObjectSiteLookup    = "site_lookup"

	adtySiteAuditActionParamKey = "site_audit_action"
)

// appendUnifiedDomainAuditTx writes an AuditLog into audit_intents inside tx
// (falling back to audit_logs on tx if an isolated unit test migrated only
// audit_logs). If neither table exists in an isolated minimal test DB, it is a no-op.
func appendUnifiedDomainAuditTx(tx *gorm.DB, entry AuditLog) (*AuditLog, error) {
	if tx == nil {
		return nil, nil
	}
	hasIntent, err := AdtyTableExists(tx, &AuditIntent{})
	if err != nil {
		return nil, err
	}
	if hasIntent {
		if err := AppendAuditIntentTx(tx, entry); err != nil {
			return nil, err
		}
		return &entry, nil
	}
	hasLog, err := AdtyTableExists(tx, &AuditLog{})
	if err != nil {
		return nil, err
	}
	if hasLog {
		entry.Id = 0
		redactAuditLog(&entry)
		if err := tx.Create(&entry).Error; err != nil {
			return nil, err
		}
		return &entry, nil
	}
	return nil, nil
}

// loadUnifiedAuditEntries collects matching AuditLog records from LOG_DB (or db)
// merged with any undelivered AuditIntent rows on db, deduplicated by event_id
// and sorted newest-first.
func loadUnifiedAuditEntries(db *gorm.DB, objectTypes []string, siteID *int) ([]AuditLog, error) {
	if db == nil {
		db = DB
	}
	byEventID := make(map[string]AuditLog)
	orderCounter := 0
	type indexedEntry struct {
		entry AuditLog
		seq   int
	}
	ordered := make([]indexedEntry, 0)
	addEntry := func(e AuditLog) {
		key := strings.TrimSpace(e.EventId)
		if key != "" {
			if _, exists := byEventID[key]; exists {
				return
			}
			byEventID[key] = e
		}
		orderCounter++
		ordered = append(ordered, indexedEntry{entry: e, seq: orderCounter})
	}

	logDB := LOG_DB
	if logDB == nil {
		logDB = db
	}
	if logDB != nil {
		hasLog, err := AdtyTableExists(logDB, &AuditLog{})
		if err != nil {
			return nil, err
		}
		if hasLog {
			q := logDB.Model(&AuditLog{})
			if len(objectTypes) > 0 {
				q = q.Where("object_type IN ?", objectTypes)
			}
			if siteID != nil {
				q = q.Where("site_id = ?", *siteID)
			}
			var logs []AuditLog
			if err := q.Order("created_at DESC, id DESC").Find(&logs).Error; err != nil {
				return nil, err
			}
			for _, l := range logs {
				addEntry(l)
			}
		}
	}

	if db != nil {
		hasIntent, err := AdtyTableExists(db, &AuditIntent{})
		if err != nil {
			return nil, err
		}
		if hasIntent {
			var intents []AuditIntent
			if err := db.Model(&AuditIntent{}).Order("created_at DESC, id DESC").Find(&intents).Error; err != nil {
				return nil, err
			}
			objSet := make(map[string]struct{}, len(objectTypes))
			for _, ot := range objectTypes {
				objSet[ot] = struct{}{}
			}
			for _, intent := range intents {
				if intent.EventID != "" {
					if _, exists := byEventID[intent.EventID]; exists {
						continue
					}
				}
				var entry AuditLog
				if err := common.UnmarshalJsonStr(intent.Payload, &entry); err != nil {
					continue
				}
				if len(objSet) > 0 {
					if _, ok := objSet[entry.ObjectType]; !ok {
						continue
					}
				}
				if siteID != nil {
					if entry.SiteId == nil || *entry.SiteId != *siteID {
						continue
					}
				}
				if entry.Id == 0 {
					entry.Id = int(intent.ID)
				}
				addEntry(entry)
			}
		}
	}

	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i].entry, ordered[j].entry
		if a.CreatedAt != b.CreatedAt {
			return a.CreatedAt > b.CreatedAt
		}
		if a.Id != b.Id {
			return a.Id > b.Id
		}
		return a.EventId > b.EventId
	})
	out := make([]AuditLog, len(ordered))
	for i, item := range ordered {
		out[i] = item.entry
	}
	return out, nil
}

func auditParamString(entry AuditLog, key string) string {
	if entry.Other.Op == nil || entry.Other.Op.Params == nil {
		return ""
	}
	raw, ok := entry.Other.Op.Params[key]
	if !ok || raw == nil {
		return ""
	}
	switch v := raw.(type) {
	case string:
		return v
	case json.RawMessage:
		var s string
		if err := common.Unmarshal(v, &s); err == nil {
			return s
		}
		return strings.Trim(string(v), "\"")
	case []byte:
		var s string
		if err := common.Unmarshal(v, &s); err == nil {
			return s
		}
		return string(v)
	default:
		return fmt.Sprint(raw)
	}
}

func auditParamInt(entry AuditLog, key string) int {
	if entry.Other.Op == nil || entry.Other.Op.Params == nil {
		return 0
	}
	raw, ok := entry.Other.Op.Params[key]
	if !ok || raw == nil {
		return 0
	}
	switch v := raw.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.RawMessage:
		var n int
		if err := common.Unmarshal(v, &n); err == nil {
			return n
		}
		var s string
		if err := common.Unmarshal(v, &s); err == nil {
			n, _ = strconv.Atoi(strings.TrimSpace(s))
			return n
		}
		return 0
	case []byte:
		n, _ := strconv.Atoi(strings.TrimSpace(string(v)))
		return n
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	default:
		n, _ := strconv.Atoi(strings.TrimSpace(fmt.Sprint(v)))
		return n
	}
}

func siteAuditActionFromLog(entry AuditLog) (string, bool) {
	if action := strings.TrimSpace(auditParamString(entry, adtySiteAuditActionParamKey)); action != "" {
		return action, true
	}
	if entry.ObjectType == AdtyAuditObjectSiteAudit {
		return strings.TrimPrefix(entry.Action, "adty.site."), true
	}
	return "", false
}

// RecordAdtySiteAuditTx writes a standalone site audit entry into audit_intents/audit_logs.
func RecordAdtySiteAuditTx(tx *gorm.DB, row AdtySiteAudit) (*AuditLog, error) {
	if tx == nil {
		return nil, nil
	}
	action := strings.TrimSpace(row.Action)
	officialAction := action
	if !strings.Contains(officialAction, ".") {
		officialAction = "adty.site." + officialAction
	}
	rec := OfficialAuditWrite{
		UserId:     row.OperatorId,
		SiteID:     OfficialAuditSiteIDPointer(row.SiteId),
		ObjectType: AdtyAuditObjectSiteAudit,
		ObjectID:   strconv.Itoa(row.SiteId),
		Action:     officialAction,
		Category:   AuditCategoryOperation,
		Content:    officialAction,
		Before:     row.OldValue,
		After:      row.NewValue,
		Reason:     row.Reason,
		Result:     AuditResultSuccess,
		Success:    true,
		CreatedAt:  row.CreatedAt,
		Other: AuditOther{
			Op: &AuditOperation{
				Action: officialAction,
				Params: AuditFields{adtySiteAuditActionParamKey: action},
			},
		},
	}
	entry, err := PrepareOfficialAuditLog(nil, rec)
	if err != nil {
		return nil, err
	}
	return appendUnifiedDomainAuditTx(tx, entry)
}

var siteAuditObjectTypes = []string{
	AdtyAuditObjectSiteAudit,
	"site",
	"site.staff",
	"site_auth_config",
	"site_mail_config",
}

// ListAdtySiteAudits returns site audit entries newest-first from unified audit_logs/audit_intents.
func ListAdtySiteAudits(db *gorm.DB, siteID int, actionPrefix string, offset, limit int) ([]AdtySiteAudit, int64, error) {
	entries, err := loadUnifiedAuditEntries(db, siteAuditObjectTypes, &siteID)
	if err != nil {
		return nil, 0, err
	}
	filtered := make([]AdtySiteAudit, 0, len(entries))
	for _, entry := range entries {
		action, ok := siteAuditActionFromLog(entry)
		if !ok {
			continue
		}
		if actionPrefix != "" && !strings.HasPrefix(action, actionPrefix) {
			continue
		}
		filtered = append(filtered, AdtySiteAudit{
			Id:         int64(entry.Id),
			SiteId:     siteID,
			Action:     action,
			OperatorId: entry.UserId,
			OldValue:   entry.BeforeValue,
			NewValue:   entry.AfterValue,
			Reason:     entry.Reason,
			CreatedAt:  entry.CreatedAt,
		})
	}
	total := int64(len(filtered))
	if offset < 0 {
		offset = 0
	}
	if offset >= len(filtered) {
		return []AdtySiteAudit{}, total, nil
	}
	end := len(filtered)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return filtered[offset:end], total, nil
}

// CountAdtySiteAuditActions counts matching site audit entries (used by rate-limit & tests).
func CountAdtySiteAuditActions(db *gorm.DB, siteID int, action string, operatorID int, sinceUnix int64) (int64, error) {
	entries, err := loadUnifiedAuditEntries(db, siteAuditObjectTypes, &siteID)
	if err != nil {
		return 0, err
	}
	var count int64
	for _, entry := range entries {
		act, ok := siteAuditActionFromLog(entry)
		if !ok {
			continue
		}
		if action != "" && act != action {
			continue
		}
		if operatorID > 0 && entry.UserId != operatorID {
			continue
		}
		if sinceUnix > 0 && entry.CreatedAt < sinceUnix {
			continue
		}
		count++
	}
	return count, nil
}

// RecordAdtySiteReferralAuditTx writes a subsite referral audit entry into audit_intents/audit_logs.
func RecordAdtySiteReferralAuditTx(tx *gorm.DB, row AdtySiteReferralAuditLog) (*AuditLog, error) {
	if tx == nil || row.SiteId <= 0 {
		return nil, nil
	}
	action := strings.TrimSpace(row.Action)
	if action == "" {
		action = "site_referral"
	}
	rec := OfficialAuditWrite{
		UserId:     row.OperatorId,
		SiteID:     OfficialAuditSiteIDPointer(row.SiteId),
		ObjectType: AdtyAuditObjectSiteReferral,
		ObjectID:   strconv.Itoa(row.TargetUserId),
		Action:     action,
		Category:   AuditCategoryOperation,
		Content:    action,
		Before:     row.OldValue,
		After:      row.NewValue,
		Reason:     row.Reason,
		Ip:         row.Ip,
		Result:     AuditResultSuccess,
		Success:    true,
		CreatedAt:  row.CreatedAt,
		Other: AuditOther{
			Op: &AuditOperation{
				Action: action,
				Params: AuditFields{
					"target_user_id": row.TargetUserId,
				},
			},
		},
	}
	entry, err := PrepareOfficialAuditLog(nil, rec)
	if err != nil {
		return nil, err
	}
	entry.UserAgent = RedactAuditText(row.UserAgent)
	return appendUnifiedDomainAuditTx(tx, entry)
}

// ListAdtySiteReferralAudits returns subsite referral audit entries newest-first.
func ListAdtySiteReferralAudits(db *gorm.DB, siteID int, offset, limit int) ([]AdtySiteReferralAuditLog, int64, error) {
	entries, err := loadUnifiedAuditEntries(db, []string{AdtyAuditObjectSiteReferral}, &siteID)
	if err != nil {
		return nil, 0, err
	}
	all := make([]AdtySiteReferralAuditLog, 0, len(entries))
	for _, entry := range entries {
		targetUID := auditParamInt(entry, "target_user_id")
		if targetUID == 0 && entry.ObjectId != "" {
			targetUID, _ = strconv.Atoi(entry.ObjectId)
		}
		all = append(all, AdtySiteReferralAuditLog{
			Id:           int64(entry.Id),
			SiteId:       siteID,
			Action:       entry.Action,
			TargetUserId: targetUID,
			OperatorId:   entry.UserId,
			Reason:       entry.Reason,
			Ip:           entry.Ip,
			UserAgent:    entry.UserAgent,
			OldValue:     entry.BeforeValue,
			NewValue:     entry.AfterValue,
			CreatedAt:    entry.CreatedAt,
		})
	}
	total := int64(len(all))
	if offset < 0 {
		offset = 0
	}
	if offset >= len(all) {
		return []AdtySiteReferralAuditLog{}, total, nil
	}
	end := len(all)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return all[offset:end], total, nil
}

// ReferralAdminAuditFilter scopes referral admin audit queries.
type ReferralAdminAuditFilter struct {
	SiteID      *int
	AffiliateID int
}

// RecordReferralAdminAuditTx writes a main-site referral admin audit entry into audit_intents/audit_logs.
func RecordReferralAdminAuditTx(tx *gorm.DB, row ReferralAdminAuditLog) (*AuditLog, error) {
	if tx == nil {
		return nil, nil
	}
	action := strings.TrimSpace(row.Action)
	if action == "" {
		action = "referral_admin"
	}
	objID := strconv.Itoa(row.AffiliateId)
	if row.AffiliateId <= 0 && row.TargetUserId > 0 {
		objID = "user:" + strconv.Itoa(row.TargetUserId)
	}
	rec := OfficialAuditWrite{
		UserId:     row.AdminUserId,
		SiteID:     OfficialAuditSiteIDPointer(0),
		ObjectType: AdtyAuditObjectReferralAdmin,
		ObjectID:   objID,
		Action:     action,
		Category:   AuditCategoryOperation,
		Content:    action,
		Before:     row.OldValue,
		After:      row.NewValue,
		Reason:     row.Reason,
		Ip:         row.Ip,
		Result:     AuditResultSuccess,
		Success:    true,
		CreatedAt:  row.CreatedAt,
		Other: AuditOther{
			Op: &AuditOperation{
				Action: action,
				Params: AuditFields{
					"target_user_id": row.TargetUserId,
					"affiliate_id":   row.AffiliateId,
				},
			},
		},
	}
	entry, err := PrepareOfficialAuditLog(nil, rec)
	if err != nil {
		return nil, err
	}
	entry.UserAgent = RedactAuditText(row.UserAgent)
	return appendUnifiedDomainAuditTx(tx, entry)
}

// ListReferralAdminAudits returns referral admin audit entries newest-first.
func ListReferralAdminAudits(db *gorm.DB, filter ReferralAdminAuditFilter, offset, limit int) ([]ReferralAdminAuditLog, int64, error) {
	if db == nil {
		db = DB
	}
	entries, err := loadUnifiedAuditEntries(db, []string{AdtyAuditObjectReferralAdmin}, nil)
	if err != nil {
		return nil, 0, err
	}
	var allowedUsers map[int]struct{}
	if filter.SiteID != nil && db != nil {
		var uids []int
		if err := db.Model(&User{}).Where("site_id = ?", *filter.SiteID).Pluck("id", &uids).Error; err != nil {
			return nil, 0, err
		}
		allowedUsers = make(map[int]struct{}, len(uids))
		for _, id := range uids {
			allowedUsers[id] = struct{}{}
		}
	}
	all := make([]ReferralAdminAuditLog, 0, len(entries))
	for _, entry := range entries {
		targetUID := auditParamInt(entry, "target_user_id")
		affID := auditParamInt(entry, "affiliate_id")
		if filter.AffiliateID > 0 && affID != filter.AffiliateID {
			continue
		}
		if filter.SiteID != nil {
			if *filter.SiteID == 0 {
				if targetUID > 0 {
					if _, ok := allowedUsers[targetUID]; !ok {
						continue
					}
				}
			} else {
				if targetUID <= 0 {
					continue
				}
				if _, ok := allowedUsers[targetUID]; !ok {
					continue
				}
			}
		}
		all = append(all, ReferralAdminAuditLog{
			Id:           entry.Id,
			Action:       entry.Action,
			TargetUserId: targetUID,
			AffiliateId:  affID,
			AdminUserId:  entry.UserId,
			Reason:       entry.Reason,
			Ip:           entry.Ip,
			UserAgent:    entry.UserAgent,
			OldValue:     entry.BeforeValue,
			NewValue:     entry.AfterValue,
			CreatedAt:    entry.CreatedAt,
		})
	}
	total := int64(len(all))
	if offset < 0 {
		offset = 0
	}
	if offset >= len(all) {
		return []ReferralAdminAuditLog{}, total, nil
	}
	end := len(all)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return all[offset:end], total, nil
}

// --- Site lookup rate limiter (replaces adty_site_lookups table) ---

var (
	adtySiteLookupMu     sync.Mutex
	adtySiteLookupWindow = map[int][]int64{}
)

// CheckAndRecordAdtySiteLookupRate enforces the per-site hourly lookup cap via
// Redis (when enabled) with an in-process sliding-window fallback.
func CheckAndRecordAdtySiteLookupRate(siteID, limit int, now int64) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		key := fmt.Sprintf("adty:site_lookup:%d", siteID)
		cutoff := strconv.FormatInt(now-3600, 10)
		// Prune entries older than 1 hour, check cardinality, and record member.
		pipe := common.RDB.TxPipeline()
		pipe.ZRemRangeByScore(ctx, key, "-inf", cutoff)
		cardCmd := pipe.ZCard(ctx, key)
		if _, err := pipe.Exec(ctx); err == nil {
			if cardCmd.Val() >= int64(limit) {
				return false, nil
			}
			member := fmt.Sprintf("%d:%s", now, common.GetUUID())
			addPipe := common.RDB.TxPipeline()
			addPipe.ZAdd(ctx, key, redis.Z{Score: float64(now), Member: member})
			addPipe.Expire(ctx, key, time.Hour)
			if _, err := addPipe.Exec(ctx); err == nil {
				return true, nil
			}
		}
	}
	adtySiteLookupMu.Lock()
	defer adtySiteLookupMu.Unlock()
	cutoff := now - 3600
	times := adtySiteLookupWindow[siteID]
	kept := times[:0]
	for _, ts := range times {
		if ts > cutoff {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= limit {
		adtySiteLookupWindow[siteID] = kept
		return false, nil
	}
	kept = append(kept, now)
	adtySiteLookupWindow[siteID] = kept
	return true, nil
}

// ResetAdtySiteLookupRate clears in-memory (and best-effort Redis) lookup counters for a site.
func ResetAdtySiteLookupRate(siteID int) {
	adtySiteLookupMu.Lock()
	if siteID <= 0 {
		adtySiteLookupWindow = map[int][]int64{}
	} else {
		delete(adtySiteLookupWindow, siteID)
	}
	adtySiteLookupMu.Unlock()
	if common.RedisEnabled && common.RDB != nil && siteID > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = common.RDB.Del(ctx, fmt.Sprintf("adty:site_lookup:%d", siteID)).Err()
	}
}

// RecordAdtySiteLookupAudit persists an owner customer lookup to official audit_logs.
func RecordAdtySiteLookupAudit(siteID, ownerID int, query string, found bool) {
	_ = WriteDurableOfficialAuditLog(nil, OfficialAuditWrite{
		UserId:     ownerID,
		SiteID:     OfficialAuditSiteIDPointer(siteID),
		ObjectType: AdtyAuditObjectSiteLookup,
		ObjectID:   strconv.Itoa(siteID),
		Action:     "adty.site.lookup",
		Category:   AuditCategoryOperation,
		Content:    "adty.site.lookup",
		After:      map[string]any{"query": query, "found": found},
		Result:     AuditResultSuccess,
		Success:    true,
	})
}

const (
	AdtyAuditObjectPriceRevision = "price_revision"
	AdtyAuditObjectSiteTierEval  = "site_tier_evaluation"
)

// RecordAdtyPriceRevisionAuditTx appends a price revision record to audit_intents
// inside the caller's transaction so pricing history lives in official audit_logs.
func RecordAdtyPriceRevisionAuditTx(tx *gorm.DB, rev AdtyPriceRevision) (*AuditLog, error) {
	if tx == nil {
		return nil, nil
	}
	event, err := PrepareOfficialAuditLog(nil, OfficialAuditWrite{
		UserId:     rev.ActorId,
		SiteID:     OfficialAuditSiteIDPointer(rev.SiteId),
		ObjectType: AdtyAuditObjectPriceRevision,
		ObjectID:   fmt.Sprintf("%d:%d:%d", rev.SiteId, rev.UserId, rev.Version),
		Action:     "adty.price.revision",
		Category:   AuditCategoryOperation,
		Content:    "adty.price.revision",
		Result:     AuditResultSuccess,
		Success:    true,
	})
	if err != nil {
		return nil, err
	}
	event.Other.Op = &AuditOperation{
		Action: "adty.price.revision",
		Params: AuditFields{
			"site_id":      rev.SiteId,
			"user_id":      rev.UserId,
			"actor_id":     rev.ActorId,
			"group":        rev.Group,
			"model":        rev.Model,
			"kind":         rev.Kind,
			"action":       rev.Action,
			"version":      rev.Version,
			"effective_at": rev.EffectiveAt,
			"before":       rev.Before,
			"after":        rev.After,
		},
	}
	event.BeforeValue = rev.BeforeState
	event.AfterValue = rev.AfterState
	if rev.CreatedAt > 0 {
		event.CreatedAt = rev.CreatedAt
	}
	return appendUnifiedDomainAuditTx(tx, event)
}

func auditLogToAdtyPriceRevision(row AuditLog) (AdtyPriceRevision, bool) {
	if row.ObjectType != AdtyAuditObjectPriceRevision {
		return AdtyPriceRevision{}, false
	}
	siteID := 0
	if row.SiteId != nil {
		siteID = *row.SiteId
	}
	if v := auditParamInt(row, "site_id"); v > 0 {
		siteID = v
	}
	return AdtyPriceRevision{
		Id:          int64(row.Id),
		SiteId:      siteID,
		ActorId:     row.UserId,
		UserId:      auditParamInt(row, "user_id"),
		Group:       auditParamString(row, "group"),
		Model:       auditParamString(row, "model"),
		Kind:        auditParamString(row, "kind"),
		Action:      auditParamString(row, "action"),
		Version:     int64(auditParamInt(row, "version")),
		EffectiveAt: int64(auditParamInt(row, "effective_at")),
		BeforeState: row.BeforeValue,
		AfterState:  row.AfterValue,
		Before:      auditParamString(row, "before"),
		After:       auditParamString(row, "after"),
		CreatedAt:   row.CreatedAt,
	}, true
}

// ListAdtyPriceRevisions lists pricing history for (siteID, userID) from unified audit_logs + audit_intents.
func ListAdtyPriceRevisions(siteID, userID, offset, limit int) ([]AdtyPriceRevision, int64, error) {
	sid := siteID
	rows, err := loadUnifiedAuditEntries(DB, []string{AdtyAuditObjectPriceRevision}, &sid)
	if err != nil {
		return nil, 0, err
	}
	filtered := make([]AdtyPriceRevision, 0, len(rows))
	for _, row := range rows {
		rev, ok := auditLogToAdtyPriceRevision(row)
		if !ok || rev.UserId != userID {
			continue
		}
		filtered = append(filtered, rev)
	}
	total := int64(len(filtered))
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset >= len(filtered) {
		return []AdtyPriceRevision{}, total, nil
	}
	end := min(offset+limit, len(filtered))
	return filtered[offset:end], total, nil
}

// RecordAdtySiteTierEvaluationAuditTx appends an auto-tier evaluation audit entry to audit_intents.
func RecordAdtySiteTierEvaluationAuditTx(tx *gorm.DB, eval AdtySiteTierEvaluation) error {
	if tx == nil {
		return nil
	}
	event, err := PrepareOfficialAuditLog(nil, OfficialAuditWrite{
		SiteID:     OfficialAuditSiteIDPointer(eval.SiteId),
		ObjectType: AdtyAuditObjectSiteTierEval,
		ObjectID:   fmt.Sprintf("%d:%s", eval.SiteId, eval.PeriodId),
		Action:     "adty.site.tier.evaluate",
		Category:   AuditCategoryOperation,
		Content:    "adty.site.tier.evaluate",
		After: map[string]any{
			"site_id":            eval.SiteId,
			"period_id":          eval.PeriodId,
			"stat_at":            eval.StatAt,
			"effective_users":    eval.EffectiveUsers,
			"principal_usd":      eval.PrincipalUSD.String(),
			"consumption_usd":    eval.ConsumptionUSD.String(),
			"tier_code":          eval.TierCode,
			"previous_tier_code": eval.PreviousTierCode,
			"warned":             eval.Warned,
		},
		Result:  AuditResultSuccess,
		Success: true,
	})
	if err != nil {
		return err
	}
	_, err = appendUnifiedDomainAuditTx(tx, event)
	return err
}
