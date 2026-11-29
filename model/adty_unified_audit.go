package model

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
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

	unifiedAuditDefaultPageSize = 50
	unifiedAuditMaxFetchWindow  = 10000
	unifiedAuditScanBatchSize   = 500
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

type unifiedAuditQuery struct {
	ObjectTypes    []string
	SiteID         *int
	UserID         int
	SinceUnix      int64
	ObjectID       string
	ObjectIDPrefix string
	ActionExact    string
	ActionPrefix   string
	Offset         int
	Limit          int
	// Match optionally filters decoded entries when predicates live inside JSON params.
	// BatchMatch optionally evaluates predicates over a decoded batch (e.g., to perform
	// batched SQL user lookups instead of preloading all users into memory).
	// When both are nil, total is computed directly via SQL COUNT(*) and each table pushes
	// down LIMIT (offset + limit) capped at unifiedAuditMaxFetchWindow.
	Match      func(AuditLog) bool
	BatchMatch func([]AuditLog) ([]bool, error)
}

func escapeUnifiedAuditLike(s string) string {
	return strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(s)
}

func applyUnifiedAuditLogFilters(q *gorm.DB, opts unifiedAuditQuery) *gorm.DB {
	if len(opts.ObjectTypes) > 0 {
		q = q.Where("object_type IN ?", opts.ObjectTypes)
	}
	if opts.SiteID != nil {
		q = q.Where("site_id = ?", *opts.SiteID)
	}
	if opts.UserID > 0 {
		q = q.Where("user_id = ?", opts.UserID)
	}
	if opts.SinceUnix > 0 {
		q = q.Where("created_at >= ?", opts.SinceUnix)
	}
	if opts.ObjectID != "" {
		q = q.Where("object_id = ?", opts.ObjectID)
	}
	if opts.ObjectIDPrefix != "" {
		q = q.Where("object_id LIKE ? ESCAPE '!'", escapeUnifiedAuditLike(opts.ObjectIDPrefix)+"%")
	}
	if opts.ActionExact != "" {
		q = q.Where("action IN ?", []string{opts.ActionExact, "adty." + opts.ActionExact, "adty.site." + opts.ActionExact})
	}
	if opts.ActionPrefix != "" {
		esc := escapeUnifiedAuditLike(opts.ActionPrefix)
		q = q.Where("(action LIKE ? ESCAPE '!' OR action LIKE ? ESCAPE '!' OR action LIKE ? ESCAPE '!')",
			esc+"%", "adty."+esc+"%", "adty.site."+esc+"%")
	}
	return q
}

func matchesUnifiedAuditQuery(entry AuditLog, objSet map[string]struct{}, opts unifiedAuditQuery) bool {
	if len(objSet) > 0 {
		if _, ok := objSet[entry.ObjectType]; !ok {
			return false
		}
	}
	if opts.SiteID != nil {
		if entry.SiteId == nil || *entry.SiteId != *opts.SiteID {
			return false
		}
	}
	if opts.UserID > 0 && entry.UserId != opts.UserID {
		return false
	}
	if opts.SinceUnix > 0 && entry.CreatedAt < opts.SinceUnix {
		return false
	}
	if opts.ObjectID != "" && entry.ObjectId != opts.ObjectID {
		return false
	}
	if opts.ObjectIDPrefix != "" && !strings.HasPrefix(entry.ObjectId, opts.ObjectIDPrefix) {
		return false
	}
	if opts.ActionExact != "" {
		if entry.Action != opts.ActionExact && entry.Action != "adty."+opts.ActionExact && entry.Action != "adty.site."+opts.ActionExact {
			return false
		}
	}
	if opts.ActionPrefix != "" {
		if !strings.HasPrefix(entry.Action, opts.ActionPrefix) &&
			!strings.HasPrefix(entry.Action, "adty."+opts.ActionPrefix) &&
			!strings.HasPrefix(entry.Action, "adty.site."+opts.ActionPrefix) {
			return false
		}
	}
	if opts.Match != nil && !opts.Match(entry) {
		return false
	}
	return true
}

func compareUnifiedAuditDesc(a, b AuditLog) int {
	if c := cmp.Compare(b.CreatedAt, a.CreatedAt); c != 0 {
		return c
	}
	if c := cmp.Compare(b.Id, a.Id); c != 0 {
		return c
	}
	return cmp.Compare(b.EventId, a.EventId)
}

func countDeliveredIntentEventIDs(logDB *gorm.DB, eventIDs []string) (map[string]struct{}, error) {
	found := make(map[string]struct{})
	if logDB == nil || len(eventIDs) == 0 {
		return found, nil
	}
	for start := 0; start < len(eventIDs); start += unifiedAuditScanBatchSize {
		end := min(start+unifiedAuditScanBatchSize, len(eventIDs))
		var existing []string
		if err := logDB.Model(&AuditLog{}).Where("event_id IN ?", eventIDs[start:end]).Pluck("event_id", &existing).Error; err != nil {
			return nil, err
		}
		for _, eid := range existing {
			found[eid] = struct{}{}
		}
	}
	return found, nil
}

func applyUnifiedAuditIntentFilters(q *gorm.DB, opts unifiedAuditQuery) *gorm.DB {
	if q.Dialector != nil && q.Dialector.Name() == "postgres" {
		if len(opts.ObjectTypes) > 0 {
			q = q.Where("payload::jsonb->>'object_type' IN ?", opts.ObjectTypes)
		}
		if opts.SiteID != nil {
			q = q.Where("payload::jsonb->>'site_id' = ?", strconv.Itoa(*opts.SiteID))
		}
		if opts.UserID > 0 {
			q = q.Where("payload::jsonb->>'user_id' = ?", strconv.Itoa(opts.UserID))
		}
		if opts.ObjectID != "" {
			q = q.Where("payload::jsonb->>'object_id' = ?", opts.ObjectID)
		}
		if opts.ObjectIDPrefix != "" {
			q = q.Where("payload::jsonb->>'object_id' LIKE ? ESCAPE '!'", escapeUnifiedAuditLike(opts.ObjectIDPrefix)+"%")
		}
		if opts.ActionExact != "" {
			q = q.Where("payload::jsonb->>'action' IN ?", []string{opts.ActionExact, "adty." + opts.ActionExact, "adty.site." + opts.ActionExact})
		}
		if opts.ActionPrefix != "" {
			esc := escapeUnifiedAuditLike(opts.ActionPrefix)
			q = q.Where("(payload::jsonb->>'action' LIKE ? ESCAPE '!' OR payload::jsonb->>'action' LIKE ? ESCAPE '!' OR payload::jsonb->>'action' LIKE ? ESCAPE '!')",
				esc+"%", "adty."+esc+"%", "adty.site."+esc+"%")
		}
	}
	return q
}

// loadUnifiedAuditIntents scans matching AuditIntent rows with a bounded SQL LIMIT
// (only undelivered rows when audit_logs exists so delivered history is never rescanned).
func loadUnifiedAuditIntents(db *gorm.DB, hasLog bool, opts unifiedAuditQuery, intentLimit int) ([]AuditLog, error) {
	if db == nil {
		return nil, nil
	}
	hasIntent, err := AdtyTableExists(db, &AuditIntent{})
	if err != nil || !hasIntent {
		return nil, err
	}
	baseQ := db.Model(&AuditIntent{})
	if hasLog {
		baseQ = baseQ.Where("delivered_at = ?", 0)
	}
	if opts.SinceUnix > 0 {
		baseQ = baseQ.Where("created_at >= ?", opts.SinceUnix)
	}
	baseQ = applyUnifiedAuditIntentFilters(baseQ, opts)

	objSet := make(map[string]struct{}, len(opts.ObjectTypes))
	for _, ot := range opts.ObjectTypes {
		objSet[ot] = struct{}{}
	}
	matched := make([]AuditLog, 0, min(intentLimit, unifiedAuditScanBatchSize))
	scanned := 0
	hasCursor := false
	var lastCreatedAt int64
	var lastID int64
	for scanned < unifiedAuditMaxFetchWindow && len(matched) < intentLimit {
		batchCap := min(unifiedAuditScanBatchSize, unifiedAuditMaxFetchWindow-scanned)
		q := baseQ.Session(&gorm.Session{})
		if hasCursor {
			q = q.Where("(created_at < ? OR (created_at = ? AND id < ?))", lastCreatedAt, lastCreatedAt, lastID)
		}
		var intents []AuditIntent
		if err := q.Order("created_at DESC, id DESC").Limit(batchCap).Find(&intents).Error; err != nil {
			return nil, err
		}
		if len(intents) == 0 {
			break
		}
		scanned += len(intents)
		candidates := make([]AuditLog, 0, len(intents))
		for _, intent := range intents {
			var entry AuditLog
			if err := common.UnmarshalJsonStr(intent.Payload, &entry); err != nil {
				continue
			}
			if entry.Id == 0 {
				entry.Id = int(intent.ID)
			}
			if !matchesUnifiedAuditQuery(entry, objSet, opts) {
				continue
			}
			candidates = append(candidates, entry)
		}
		if len(candidates) > 0 && opts.BatchMatch != nil {
			flags, batchErr := opts.BatchMatch(candidates)
			if batchErr != nil {
				return nil, batchErr
			}
			for i, entry := range candidates {
				if i < len(flags) && flags[i] {
					matched = append(matched, entry)
					if len(matched) >= intentLimit {
						break
					}
				}
			}
		} else {
			for _, entry := range candidates {
				matched = append(matched, entry)
				if len(matched) >= intentLimit {
					break
				}
			}
		}
		last := intents[len(intents)-1]
		lastCreatedAt, lastID, hasCursor = last.CreatedAt, last.ID, true
		if len(intents) < batchCap {
			break
		}
	}
	return matched, nil
}

// loadUnifiedAuditEntries collects a bounded page of matching AuditLog records
// from LOG_DB (or db) merged with any undelivered AuditIntent rows on db,
// pushing down SQL LIMIT (offset + limit) per table and computing total via COUNT.
func loadUnifiedAuditEntries(db *gorm.DB, opts unifiedAuditQuery) ([]AuditLog, int64, error) {
	if db == nil {
		db = DB
	}
	offset := max(opts.Offset, 0)
	limit := opts.Limit
	if limit <= 0 {
		limit = unifiedAuditDefaultPageSize
	}
	if limit > unifiedAuditMaxFetchWindow {
		limit = unifiedAuditMaxFetchWindow
	}
	overDepth := offset >= unifiedAuditMaxFetchWindow
	fetchLimit := min(offset+limit, unifiedAuditMaxFetchWindow)
	if fetchLimit <= 0 {
		fetchLimit = unifiedAuditDefaultPageSize
	}

	logDB := LOG_DB
	if logDB == nil {
		logDB = db
	}
	hasLog := false
	var logTotal int64
	var logs []AuditLog
	if logDB != nil {
		var err error
		hasLog, err = AdtyTableExists(logDB, &AuditLog{})
		if err != nil {
			return nil, 0, err
		}
		if hasLog {
			baseQ := applyUnifiedAuditLogFilters(logDB.Model(&AuditLog{}), opts)
			if opts.Match == nil && opts.BatchMatch == nil {
				if err := baseQ.Session(&gorm.Session{}).Count(&logTotal).Error; err != nil {
					return nil, 0, err
				}
				if !overDepth && logTotal > 0 {
					if err := baseQ.Session(&gorm.Session{}).Order("created_at DESC, id DESC").Limit(fetchLimit).Find(&logs).Error; err != nil {
						return nil, 0, err
					}
				}
			} else {
				// Bounded keyset scan when JSON-level or cross-DB filtering is required: keeps
				// memory capped at fetchLimit + batchSize instead of loading the table.
				scanned := 0
				hasCursor := false
				var lastCreatedAt int64
				var lastID int
				for scanned < unifiedAuditMaxFetchWindow {
					batchCap := min(unifiedAuditScanBatchSize, unifiedAuditMaxFetchWindow-scanned)
					batchQ := baseQ.Session(&gorm.Session{})
					if hasCursor {
						batchQ = batchQ.Where("(created_at < ? OR (created_at = ? AND id < ?))", lastCreatedAt, lastCreatedAt, lastID)
					}
					var batch []AuditLog
					if err := batchQ.Order("created_at DESC, id DESC").Limit(batchCap).Find(&batch).Error; err != nil {
						return nil, 0, err
					}
					if len(batch) == 0 {
						break
					}
					scanned += len(batch)
					var batchFlags []bool
					if opts.BatchMatch != nil {
						var bErr error
						batchFlags, bErr = opts.BatchMatch(batch)
						if bErr != nil {
							return nil, 0, bErr
						}
					}
					for i, row := range batch {
						if opts.Match != nil && !opts.Match(row) {
							continue
						}
						if opts.BatchMatch != nil && (i >= len(batchFlags) || !batchFlags[i]) {
							continue
						}
						logTotal++
						if !overDepth && len(logs) < fetchLimit {
							logs = append(logs, row)
						}
					}
					last := batch[len(batch)-1]
					lastCreatedAt, lastID, hasCursor = last.CreatedAt, last.Id, true
					if len(batch) < batchCap {
						break
					}
				}
			}
		}
	}

	intentLimit := min(max(fetchLimit, unifiedAuditScanBatchSize), unifiedAuditMaxFetchWindow)
	matchedIntents, err := loadUnifiedAuditIntents(db, hasLog, opts, intentLimit)
	if err != nil {
		return nil, 0, err
	}

	var undeliveredOnly int64
	if len(matchedIntents) > 0 {
		if hasLog {
			eventIDs := make([]string, 0, len(matchedIntents))
			for _, item := range matchedIntents {
				if eid := strings.TrimSpace(item.EventId); eid != "" {
					eventIDs = append(eventIDs, eid)
				}
			}
			deliveredSet, err := countDeliveredIntentEventIDs(logDB, eventIDs)
			if err != nil {
				return nil, 0, err
			}
			for _, item := range matchedIntents {
				eid := strings.TrimSpace(item.EventId)
				if eid != "" {
					if _, exists := deliveredSet[eid]; exists {
						continue
					}
				}
				undeliveredOnly++
			}
		} else {
			undeliveredOnly = int64(len(matchedIntents))
		}
	}

	total := logTotal + undeliveredOnly
	if overDepth {
		return []AuditLog{}, total, nil
	}

	byEventID := make(map[string]struct{}, len(logs)+len(matchedIntents))
	merged := make([]AuditLog, 0, len(logs)+len(matchedIntents))
	appendUnique := func(e AuditLog) {
		if key := strings.TrimSpace(e.EventId); key != "" {
			if _, exists := byEventID[key]; exists {
				return
			}
			byEventID[key] = struct{}{}
		}
		merged = append(merged, e)
	}
	for _, l := range logs {
		appendUnique(l)
	}
	for _, it := range matchedIntents {
		appendUnique(it)
	}
	slices.SortFunc(merged, compareUnifiedAuditDesc)
	if offset >= len(merged) {
		return []AuditLog{}, total, nil
	}
	end := min(offset+limit, len(merged))
	return merged[offset:end], total, nil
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
	if limit <= 0 {
		limit = unifiedAuditMaxFetchWindow
	}
	entries, total, err := loadUnifiedAuditEntries(db, unifiedAuditQuery{
		ObjectTypes:  siteAuditObjectTypes,
		SiteID:       &siteID,
		ActionPrefix: actionPrefix,
		Offset:       offset,
		Limit:        limit,
		Match: func(entry AuditLog) bool {
			action, ok := siteAuditActionFromLog(entry)
			if !ok {
				return false
			}
			return actionPrefix == "" || strings.HasPrefix(action, actionPrefix)
		},
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]AdtySiteAudit, 0, len(entries))
	for _, entry := range entries {
		action, ok := siteAuditActionFromLog(entry)
		if !ok {
			continue
		}
		out = append(out, AdtySiteAudit{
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
	return out, total, nil
}

// CountAdtySiteAuditActions counts matching site audit entries (used by rate-limit & tests).
func CountAdtySiteAuditActions(db *gorm.DB, siteID int, action string, operatorID int, sinceUnix int64) (int64, error) {
	if db == nil {
		db = DB
	}
	opts := unifiedAuditQuery{
		ObjectTypes: siteAuditObjectTypes,
		SiteID:      &siteID,
		UserID:      operatorID,
		SinceUnix:   sinceUnix,
		ActionExact: action,
		Match: func(entry AuditLog) bool {
			act, ok := siteAuditActionFromLog(entry)
			if !ok {
				return false
			}
			return action == "" || act == action
		},
	}
	logDB := LOG_DB
	if logDB == nil {
		logDB = db
	}
	hasLog := false
	var logCount int64
	if logDB != nil {
		var err error
		hasLog, err = AdtyTableExists(logDB, &AuditLog{})
		if err != nil {
			return 0, err
		}
		if hasLog {
			if err := applyUnifiedAuditLogFilters(logDB.Model(&AuditLog{}), opts).Count(&logCount).Error; err != nil {
				return 0, err
			}
		}
	}
	matchedIntents, err := loadUnifiedAuditIntents(db, hasLog, opts, unifiedAuditMaxFetchWindow)
	if err != nil {
		return 0, err
	}
	if len(matchedIntents) == 0 {
		return logCount, nil
	}
	if !hasLog {
		return int64(len(matchedIntents)), nil
	}
	eventIDs := make([]string, 0, len(matchedIntents))
	for _, item := range matchedIntents {
		if eid := strings.TrimSpace(item.EventId); eid != "" {
			eventIDs = append(eventIDs, eid)
		}
	}
	deliveredSet, err := countDeliveredIntentEventIDs(logDB, eventIDs)
	if err != nil {
		return 0, err
	}
	var undeliveredOnly int64
	for _, item := range matchedIntents {
		eid := strings.TrimSpace(item.EventId)
		if eid != "" {
			if _, exists := deliveredSet[eid]; exists {
				continue
			}
		}
		undeliveredOnly++
	}
	return logCount + undeliveredOnly, nil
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
	if limit <= 0 {
		limit = unifiedAuditMaxFetchWindow
	}
	entries, total, err := loadUnifiedAuditEntries(db, unifiedAuditQuery{
		ObjectTypes: []string{AdtyAuditObjectSiteReferral},
		SiteID:      &siteID,
		Offset:      offset,
		Limit:       limit,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]AdtySiteReferralAuditLog, 0, len(entries))
	for _, entry := range entries {
		targetUID := auditParamInt(entry, "target_user_id")
		if targetUID == 0 && entry.ObjectId != "" {
			targetUID, _ = strconv.Atoi(entry.ObjectId)
		}
		out = append(out, AdtySiteReferralAuditLog{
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
	return out, total, nil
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
	if limit <= 0 {
		limit = unifiedAuditMaxFetchWindow
	}
	opts := unifiedAuditQuery{
		ObjectTypes: []string{AdtyAuditObjectReferralAdmin},
		Offset:      offset,
		Limit:       limit,
	}
	if filter.AffiliateID > 0 {
		opts.ObjectID = strconv.Itoa(filter.AffiliateID)
	}
	if filter.SiteID != nil {
		targetSiteID := *filter.SiteID
		// Lazily resolve only target_user_ids present in each scanned batch using
		// Unscoped() so soft-deleted users retain their historical site scope and
		// memory stays O(batch) instead of O(all users) (R1-P2-15).
		userSiteCache := make(map[int]int)
		userFoundCache := make(map[int]bool)
		opts.BatchMatch = func(batch []AuditLog) ([]bool, error) {
			missing := make([]int, 0)
			missingSet := make(map[int]struct{})
			for _, entry := range batch {
				if filter.AffiliateID > 0 && auditParamInt(entry, "affiliate_id") != filter.AffiliateID {
					continue
				}
				uid := auditParamInt(entry, "target_user_id")
				if uid > 0 {
					if _, cached := userFoundCache[uid]; !cached {
						if _, dup := missingSet[uid]; !dup {
							missingSet[uid] = struct{}{}
							missing = append(missing, uid)
						}
					}
				}
			}
			if len(missing) > 0 && db != nil {
				var rows []struct {
					Id     int `gorm:"column:id"`
					SiteId int `gorm:"column:site_id"`
				}
				if err := db.Unscoped().Model(&User{}).Select("id, site_id").Where("id IN ?", missing).Scan(&rows).Error; err != nil {
					return nil, err
				}
				for _, uid := range missing {
					userFoundCache[uid] = false
				}
				for _, row := range rows {
					userFoundCache[row.Id] = true
					userSiteCache[row.Id] = row.SiteId
				}
			}
			flags := make([]bool, len(batch))
			for i, entry := range batch {
				if filter.AffiliateID > 0 && auditParamInt(entry, "affiliate_id") != filter.AffiliateID {
					continue
				}
				uid := auditParamInt(entry, "target_user_id")
				if targetSiteID == 0 {
					if uid > 0 {
						flags[i] = userFoundCache[uid] && userSiteCache[uid] == 0
					} else {
						flags[i] = true
					}
					continue
				}
				if uid <= 0 {
					continue
				}
				flags[i] = userFoundCache[uid] && userSiteCache[uid] == targetSiteID
			}
			return flags, nil
		}
	}
	entries, total, err := loadUnifiedAuditEntries(db, opts)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ReferralAdminAuditLog, 0, len(entries))
	for _, entry := range entries {
		targetUID := auditParamInt(entry, "target_user_id")
		affID := auditParamInt(entry, "affiliate_id")
		out = append(out, ReferralAdminAuditLog{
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
	return out, total, nil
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
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	sid := siteID
	rows, total, err := loadUnifiedAuditEntries(DB, unifiedAuditQuery{
		ObjectTypes:    []string{AdtyAuditObjectPriceRevision},
		SiteID:         &sid,
		ObjectIDPrefix: fmt.Sprintf("%d:%d:", siteID, userID),
		Offset:         offset,
		Limit:          limit,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]AdtyPriceRevision, 0, len(rows))
	for _, row := range rows {
		rev, ok := auditLogToAdtyPriceRevision(row)
		if !ok || rev.UserId != userID {
			continue
		}
		out = append(out, rev)
	}
	return out, total, nil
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
