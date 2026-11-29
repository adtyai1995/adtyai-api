package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	DataRetentionCategoryUserAccountProfile  = "user_account_profile"
	DataRetentionCategoryLoginSecurity       = "login_security"
	DataRetentionCategoryAPIUsageLogs        = "api_usage_logs"
	DataRetentionCategoryOrdersPayments      = "orders_payments"
	DataRetentionCategoryFinancialLedgers    = "financial_ledgers"
	DataRetentionCategorySupportTickets      = "support_tickets"
	DataRetentionCategoryNotificationHistory = "notification_history"
	DataRetentionCategoryOperationAudit      = "operation_audit"
	DataRetentionCategoryTaskArtifacts       = "task_artifacts"

	DataRetentionActionDelete     = "delete"
	DataRetentionActionDeidentify = "deidentify"
	DataRetentionActionExclude    = "exclude"
	DataRetentionTriggerScheduled = "scheduled"
	DataRetentionTriggerManual    = "manual"
	DataRetentionScopePlatform    = "platform"
)

// AdtyDataRetentionPolicy is the Root-configured retention rule for one data category.
// A nil RetentionDays value means the category is unconfigured and must not auto-delete.
type AdtyDataRetentionPolicy struct {
	Category      string `json:"category" gorm:"primaryKey;type:varchar(64)"`
	RetentionDays *int   `json:"retention_days"`
	Action        string `json:"action" gorm:"type:varchar(32);not null;default:''"`
	UpdatedBy     int    `json:"updated_by"`
	UpdatedAt     int64  `json:"updated_at" gorm:"not null"`
}

func (AdtyDataRetentionPolicy) TableName() string { return "adty_data_retention_policies" }

// AdtyDataRetentionRun is one classified retention-task execution.
type AdtyDataRetentionRun struct {
	Id           int64  `json:"id" gorm:"primaryKey"`
	StartedAt    int64  `json:"started_at" gorm:"not null;index"`
	FinishedAt   int64  `json:"finished_at" gorm:"not null"`
	Trigger      string `json:"trigger" gorm:"type:varchar(32);not null"`
	Scope        string `json:"scope" gorm:"type:varchar(64);not null"`
	SystemTaskID string `json:"system_task_id" gorm:"type:varchar(64)"`
}

func (AdtyDataRetentionRun) TableName() string { return "adty_data_retention_runs" }

// AdtyDataRetentionRunItem records per-category outcomes for one run.
type AdtyDataRetentionRunItem struct {
	Id              int64  `json:"id" gorm:"primaryKey"`
	RunId           int64  `json:"run_id" gorm:"index;not null"`
	Category        string `json:"category" gorm:"type:varchar(64);not null;index"`
	Rule            string `json:"rule" gorm:"type:varchar(255);not null"`
	Scope           string `json:"scope" gorm:"type:varchar(64);not null"`
	DeleteCount     int64  `json:"delete_count" gorm:"not null;default:0"`
	DeidentifyCount int64  `json:"deidentify_count" gorm:"not null;default:0"`
	FailureCount    int64  `json:"failure_count" gorm:"not null;default:0"`
	SkipReason      string `json:"skip_reason" gorm:"type:text"`
	ExecutedAt      int64  `json:"executed_at" gorm:"not null"`
}

func (AdtyDataRetentionRunItem) TableName() string { return "adty_data_retention_run_items" }

func DataRetentionCategoryOrder() []string {
	return []string{
		DataRetentionCategoryUserAccountProfile,
		DataRetentionCategoryLoginSecurity,
		DataRetentionCategoryAPIUsageLogs,
		DataRetentionCategoryOrdersPayments,
		DataRetentionCategoryFinancialLedgers,
		DataRetentionCategorySupportTickets,
		DataRetentionCategoryNotificationHistory,
		DataRetentionCategoryOperationAudit,
		DataRetentionCategoryTaskArtifacts,
	}
}

func IsDataRetentionCategory(category string) bool {
	for _, item := range DataRetentionCategoryOrder() {
		if item == category {
			return true
		}
	}
	return false
}

func adtyModelTableName(db *gorm.DB, modelOrTable any) string {
	if s, ok := modelOrTable.(string); ok {
		return strings.TrimSpace(s)
	}
	if tabler, ok := modelOrTable.(interface{ TableName() string }); ok {
		return strings.TrimSpace(tabler.TableName())
	}
	if db == nil {
		return ""
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(modelOrTable); err == nil && stmt.Schema != nil {
		return stmt.Schema.Table
	}
	return ""
}

type adtyTableExistsCacheKey struct {
	sqlDB any
	table string
}

type adtyColumnExistsCacheKey struct {
	sqlDB  any
	table  string
	column string
}

var (
	adtyTableExistsCache  sync.Map
	adtyColumnExistsCache sync.Map
)

// ResetAdtyTableExistsCache clears the positive table- and column-existence caches (intended for tests).
func ResetAdtyTableExistsCache() {
	adtyTableExistsCache.Clear()
	adtyColumnExistsCache.Clear()
}

// AdtyTableExists checks table existence across PostgreSQL and SQLite (tests)
// without aborting an active PostgreSQL transaction and without swallowing DB
// errors (unlike gorm.Migrator().HasTable).
// Confirmed existing tables are positively cached per (*sql.DB, tableName) pair.
func AdtyTableExists(db *gorm.DB, modelOrTable any) (bool, error) {
	if db == nil {
		return false, errors.New("database unavailable")
	}
	table := adtyModelTableName(db, modelOrTable)
	if table == "" {
		return false, nil
	}
	var cacheKey adtyTableExistsCacheKey
	hasCacheKey := false
	if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
		cacheKey = adtyTableExistsCacheKey{sqlDB: sqlDB, table: table}
		hasCacheKey = true
		if _, ok := adtyTableExistsCache.Load(cacheKey); ok {
			return true, nil
		}
	}
	var count int64
	var err error
	dialector := ""
	if db.Dialector != nil {
		dialector = db.Dialector.Name()
	}
	switch dialector {
	case "postgres":
		err = db.Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = CURRENT_SCHEMA() AND table_name = ?", table).Scan(&count).Error
	default:
		err = db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&count).Error
	}
	if err != nil {
		return false, err
	}
	if count > 0 {
		if hasCacheKey {
			adtyTableExistsCache.Store(cacheKey, struct{}{})
		}
		return true, nil
	}
	return false, nil
}

// AdtyColumnExists checks column existence across PostgreSQL and SQLite (tests)
// without aborting an active PostgreSQL transaction or swallowing DB errors.
// Confirmed existing columns are positively cached per (*sql.DB, table, column) (S03-P1-08).
func AdtyColumnExists(db *gorm.DB, modelOrTable any, column string) (bool, error) {
	if db == nil {
		return false, errors.New("database unavailable")
	}
	table := adtyModelTableName(db, modelOrTable)
	column = strings.TrimSpace(column)
	if table == "" || column == "" {
		return false, nil
	}
	var cacheKey adtyColumnExistsCacheKey
	hasCacheKey := false
	if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
		cacheKey = adtyColumnExistsCacheKey{sqlDB: sqlDB, table: table, column: column}
		hasCacheKey = true
		if _, ok := adtyColumnExistsCache.Load(cacheKey); ok {
			return true, nil
		}
	}
	var count int64
	var err error
	dialector := ""
	if db.Dialector != nil {
		dialector = db.Dialector.Name()
	}
	switch dialector {
	case "postgres":
		err = db.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = CURRENT_SCHEMA() AND table_name = ? AND column_name = ?", table, column).Scan(&count).Error
	default:
		err = db.Raw("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table, column).Scan(&count).Error
	}
	if err != nil {
		return false, err
	}
	if count > 0 {
		if hasCacheKey {
			adtyColumnExistsCache.Store(cacheKey, struct{}{})
		}
		return true, nil
	}
	return false, nil
}

func isAdtyUndefinedTableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "42p01") ||
		strings.Contains(msg, "error 1146") ||
		strings.Contains(msg, "42s02") ||
		(strings.Contains(msg, "relation") && strings.Contains(msg, "does not exist")) ||
		(strings.Contains(msg, "table") && strings.Contains(msg, "doesn't exist"))
}

const adtyStoreDataRetentionPoliciesKey = AdtyStoreOptionPrefix + "data_retention_policies"

func GetAdtyDataRetentionPolicies() (map[string]AdtyDataRetentionPolicy, error) {
	if DB == nil {
		return nil, errors.New("database unavailable")
	}
	out := map[string]AdtyDataRetentionPolicy{}
	_, err := ReadOptionStoreJSON(DB, adtyStoreDataRetentionPoliciesKey, &out)
	if err != nil {
		if isAdtyUndefinedTableError(err) {
			return map[string]AdtyDataRetentionPolicy{}, nil
		}
		return nil, err
	}
	return out, nil
}

func GetAdtyDataRetentionPolicy(category string) (AdtyDataRetentionPolicy, bool, error) {
	policies, err := GetAdtyDataRetentionPolicies()
	if err != nil {
		return AdtyDataRetentionPolicy{}, false, err
	}
	row, ok := policies[category]
	return row, ok, nil
}

func LockAdtyDataRetentionPoliciesTx(tx *gorm.DB) (map[string]AdtyDataRetentionPolicy, error) {
	out := map[string]AdtyDataRetentionPolicy{}
	_, err := ReadOptionStoreJSONForUpdate(tx, adtyStoreDataRetentionPoliciesKey, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func SaveAdtyDataRetentionPoliciesTx(tx *gorm.DB, policies map[string]AdtyDataRetentionPolicy) error {
	if policies == nil {
		policies = map[string]AdtyDataRetentionPolicy{}
	}
	return WriteOptionStoreJSON(tx, adtyStoreDataRetentionPoliciesKey, policies)
}

type adtyDataRetentionRunEnvelope struct {
	Run   AdtyDataRetentionRun       `json:"run"`
	Items []AdtyDataRetentionRunItem `json:"items"`
}

func CreateAdtyDataRetentionRun(run *AdtyDataRetentionRun) error {
	if DB == nil || run == nil {
		return nil
	}
	taskID := "retention_run:" + common.GetUUID()
	if len(taskID) > 64 {
		taskID = taskID[:64]
	}
	raw, err := common.Marshal(adtyDataRetentionRunEnvelope{Run: *run, Items: []AdtyDataRetentionRunItem{}})
	if err != nil {
		return err
	}
	row := SystemTask{
		TaskID:    taskID,
		Type:      SystemTaskTypeDataRetentionRun,
		Status:    SystemTaskStatusRunning,
		Result:    string(raw),
		CreatedAt: run.StartedAt,
		UpdatedAt: run.FinishedAt,
	}
	if err := DB.Create(&row).Error; err != nil {
		return err
	}
	run.Id = row.ID
	return nil
}

func SaveAdtyDataRetentionRunState(run *AdtyDataRetentionRun, items []AdtyDataRetentionRunItem, status SystemTaskStatus) error {
	if DB == nil || run == nil || run.Id <= 0 {
		return nil
	}
	for i := range items {
		items[i].RunId = run.Id
		if items[i].Id == 0 {
			items[i].Id = int64(i + 1)
		}
	}
	raw, err := common.Marshal(adtyDataRetentionRunEnvelope{Run: *run, Items: items})
	if err != nil {
		return err
	}
	return DB.Model(&SystemTask{}).Where("id = ? AND type = ?", run.Id, SystemTaskTypeDataRetentionRun).Updates(map[string]any{
		"status":     status,
		"result":     string(raw),
		"updated_at": run.FinishedAt,
	}).Error
}

func ListAdtyDataRetentionRuns(limit int) ([]AdtyDataRetentionRun, map[int64][]AdtyDataRetentionRunItem, error) {
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	var tasks []SystemTask
	if err := DB.Where("type = ?", SystemTaskTypeDataRetentionRun).Order("created_at DESC, id DESC").Limit(limit).Find(&tasks).Error; err != nil {
		return nil, nil, err
	}
	runs := make([]AdtyDataRetentionRun, 0, len(tasks))
	itemsByRun := make(map[int64][]AdtyDataRetentionRunItem, len(tasks))
	for _, task := range tasks {
		var env adtyDataRetentionRunEnvelope
		if task.Result == "" || common.UnmarshalJsonStr(task.Result, &env) != nil {
			continue
		}
		env.Run.Id = task.ID
		runs = append(runs, env.Run)
		items := env.Items
		if items == nil {
			items = []AdtyDataRetentionRunItem{}
		}
		for i := range items {
			items[i].RunId = task.ID
		}
		itemsByRun[task.ID] = items
	}
	return runs, itemsByRun, nil
}

// DeleteOldQuotaDataBatch removes usage-statistic rows older than targetTimestamp.
func DeleteOldQuotaDataBatch(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	return batchDeleteByPK(ctx, DB, &QuotaData{}, "", "id", "created_at < ?", []any{targetTimestamp}, limit)
}

// DeleteOldQuotaDataBatchAfter removes usage-statistic rows with id > lastID older than targetTimestamp.
func DeleteOldQuotaDataBatchAfter(ctx context.Context, targetTimestamp int64, lastID int64, limit int) (int64, int64, error) {
	return batchDeleteByPKAfter(ctx, DB, &QuotaData{}, "", "id", "created_at < ?", []any{targetTimestamp}, lastID, limit)
}

// DeleteOldLogsOfTypesBatch deletes log rows of the given types older than targetTimestamp.
func DeleteOldLogsOfTypesBatch(ctx context.Context, types []int, targetTimestamp int64, limit int) (int64, error) {
	if len(types) == 0 {
		return 0, nil
	}
	return batchDeleteByPK(ctx, LOG_DB, &Log{}, "", "id", "created_at < ? AND type IN ?", []any{targetTimestamp, types}, limit)
}

// DeleteOldLogsOfTypesBatchAfter deletes log rows of the given types with id > lastID older than targetTimestamp.
func DeleteOldLogsOfTypesBatchAfter(ctx context.Context, types []int, targetTimestamp int64, lastID int64, limit int) (int64, int64, error) {
	if len(types) == 0 {
		return 0, lastID, nil
	}
	return batchDeleteByPKAfter(ctx, LOG_DB, &Log{}, "", "id", "created_at < ? AND type IN ?", []any{targetTimestamp, types}, lastID, limit)
}

// DeleteOldAuditLogsByCategoriesBatch deletes audit rows in the given categories older than targetTimestamp.
func DeleteOldAuditLogsByCategoriesBatch(ctx context.Context, categories []string, targetTimestamp int64, limit int) (int64, error) {
	if len(categories) == 0 {
		return 0, nil
	}
	return batchDeleteByPK(ctx, LOG_DB, &AuditLog{}, "audit_logs", "id", "created_at < ? AND category IN ?", []any{targetTimestamp, categories}, limit)
}

// DeleteOldAuditLogsByCategoriesBatchAfter deletes audit rows with id > lastID in the given categories older than targetTimestamp.
func DeleteOldAuditLogsByCategoriesBatchAfter(ctx context.Context, categories []string, targetTimestamp int64, lastID int64, limit int) (int64, int64, error) {
	if len(categories) == 0 {
		return 0, lastID, nil
	}
	return batchDeleteByPKAfter(ctx, LOG_DB, &AuditLog{}, "audit_logs", "id", "created_at < ? AND category IN ?", []any{targetTimestamp, categories}, lastID, limit)
}

// DeleteDeliveredAuditIntentsByCategoriesBatch prunes already-delivered
// audit_intents rows matching categories older than targetTimestamp, preserving
// pending (delivered_at = 0) intents and unrelated categories. Legacy rows
// persisted before AuditIntent.Category existed have their category backfilled
// from Payload once so each row is classified deterministically.
func DeleteDeliveredAuditIntentsByCategoriesBatch(ctx context.Context, categories []string, targetTimestamp int64, limit int) (int64, error) {
	if len(categories) == 0 || DB == nil {
		return 0, nil
	}
	if limit <= 0 {
		limit = 100
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	hasTable, err := AdtyTableExists(DB, &AuditIntent{})
	if err != nil {
		return 0, err
	}
	if !hasTable {
		return 0, nil
	}
	catSet := make(map[string]struct{}, len(categories))
	for _, cat := range categories {
		if trimmed := strings.TrimSpace(cat); trimmed != "" {
			catSet[trimmed] = struct{}{}
		}
	}
	if len(catSet) == 0 {
		return 0, nil
	}
	var deleted int64
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		var legacy []struct {
			ID      int64
			Payload string
		}
		if err := DB.WithContext(ctx).Table("audit_intents").
			Select("id, payload").
			Where("delivered_at > 0 AND created_at < ? AND (category = '' OR category IS NULL)", targetTimestamp).
			Order("id ASC").Limit(limit).Scan(&legacy).Error; err != nil {
			return deleted, err
		}
		if len(legacy) == 0 {
			break
		}
		var deleteIDs []int64
		backfillByCategory := map[string][]int64{}
		for _, row := range legacy {
			var meta struct {
				Category string `json:"category"`
			}
			_ = common.UnmarshalJsonStr(row.Payload, &meta)
			cat := strings.TrimSpace(meta.Category)
			if cat == "" {
				cat = "_unknown"
			}
			if _, match := catSet[cat]; match {
				deleteIDs = append(deleteIDs, row.ID)
			} else {
				backfillByCategory[cat] = append(backfillByCategory[cat], row.ID)
			}
		}
		for cat, ids := range backfillByCategory {
			if err := DB.WithContext(ctx).Table("audit_intents").
				Where("id IN ? AND (category = '' OR category IS NULL)", ids).
				Update("category", cat).Error; err != nil {
				return deleted, err
			}
		}
		if len(deleteIDs) > 0 {
			res := DB.WithContext(ctx).Table("audit_intents").
				Where("id IN ? AND delivered_at > 0", deleteIDs).
				Delete(&AuditIntent{})
			if res.Error != nil {
				return deleted, res.Error
			}
			deleted += res.RowsAffected
			return deleted, nil
		}
	}
	var ids []int64
	if err := DB.WithContext(ctx).Table("audit_intents").
		Where("delivered_at > 0 AND created_at < ? AND category IN ?", targetTimestamp, categories).
		Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return deleted, err
	}
	if len(ids) == 0 {
		return deleted, nil
	}
	res := DB.WithContext(ctx).Table("audit_intents").
		Where("id IN ? AND delivered_at > 0", ids).
		Delete(&AuditIntent{})
	if res.Error != nil {
		return deleted, res.Error
	}
	return deleted + res.RowsAffected, nil
}

// DeleteInactiveUserSessionsForRetention removes expired or revoked sessions older than retentionDays.
// Active, unexpired sessions are left in place. The issuance window still applies as an operational safety bound.
func DeleteInactiveUserSessionsForRetention(ctx context.Context, now int64, retentionDays int) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if retentionDays <= 0 {
		return 0, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	if common.UserSessionIssuanceWindowSeconds <= 0 {
		return 0, ErrUserSessionInvalid
	}
	issuanceCutoff := now - common.UserSessionIssuanceWindowSeconds
	cutoff := now - int64(retentionDays)*24*60*60
	deleted := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		var sids []string
		if err := DB.WithContext(ctx).Model(&UserSession{}).
			Where(
				"created_at <= ? AND ((status = ? AND revoked_at > 0 AND revoked_at < ?) OR (expires_at < ? AND (status <> ? OR revoked_at <= 0 OR revoked_at < ?)))",
				issuanceCutoff,
				UserSessionStatusRevoked,
				cutoff,
				cutoff,
				UserSessionStatusRevoked,
				cutoff,
			).
			Order("created_at, sid").Limit(userSessionCleanupScanLimit).Pluck("sid", &sids).Error; err != nil {
			return deleted, err
		}
		if len(sids) == 0 {
			return deleted, nil
		}
		for start := 0; start < len(sids); start += userSessionCleanupBatchSize {
			if err := ctx.Err(); err != nil {
				return deleted, err
			}
			end := min(start+userSessionCleanupBatchSize, len(sids))
			result := DB.WithContext(ctx).Where("sid IN ?", sids[start:end]).
				Where(
					"created_at <= ? AND ((status = ? AND revoked_at > 0 AND revoked_at < ?) OR (expires_at < ? AND (status <> ? OR revoked_at <= 0 OR revoked_at < ?)))",
					issuanceCutoff,
					UserSessionStatusRevoked,
					cutoff,
					cutoff,
					UserSessionStatusRevoked,
					cutoff,
				).
				Delete(&UserSession{})
			if result.Error != nil {
				return deleted, result.Error
			}
			deleted += result.RowsAffected
		}
	}
}

// DeleteExpiredUserAccessTokensForRetention deletes access tokens that expired before the retention cutoff.
func DeleteExpiredUserAccessTokensForRetention(ctx context.Context, now int64, retentionDays int) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if retentionDays <= 0 {
		return 0, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	before := now - int64(retentionDays)*24*60*60
	deleted := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		var ids []int
		if err := DB.WithContext(ctx).Model(&UserAccessToken{}).
			Where("expires_at > 0 AND expires_at < ?", before).
			Order("id").Limit(userAccessTokenCleanupBatchSize).Pluck("id", &ids).Error; err != nil {
			return deleted, err
		}
		if len(ids) == 0 {
			return deleted, nil
		}
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		result := DB.WithContext(ctx).Where("id IN ?", ids).Delete(&UserAccessToken{})
		if result.Error != nil {
			return deleted, result.Error
		}
		deleted += result.RowsAffected
		if len(ids) < userAccessTokenCleanupBatchSize {
			return deleted, nil
		}
	}
}

// DeleteOldAdtyOutboxDeliveriesBatchAfter removes terminal unified outbox rows
// (email / telegram / channel watcher / site-close batches) older than cutoff.
func DeleteOldAdtyOutboxDeliveriesBatchAfter(ctx context.Context, cutoff, lastID int64, limit int) (int64, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, lastID, err
	}
	if DB == nil || cutoff <= 0 || limit <= 0 {
		return 0, lastID, nil
	}
	hasTable, err := AdtyTableExists(DB, &AdtyOutboxDelivery{})
	if err != nil || !hasTable {
		return 0, lastID, err
	}
	terminalStatuses := []string{
		"sent",
		"expired",
		"dead",
		"canceled",
		"cancelled",
		"completed",
		"skipped",
	}
	var ids []int64
	if err := DB.WithContext(ctx).Model(&AdtyOutboxDelivery{}).
		Where("id > ? AND created_at < ? AND status IN ?", lastID, cutoff, terminalStatuses).
		Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, lastID, err
	}
	if len(ids) == 0 {
		return 0, lastID, nil
	}
	res := DB.WithContext(ctx).Where("id IN ? AND status IN ?", ids, terminalStatuses).Delete(&AdtyOutboxDelivery{})
	if res.Error != nil {
		return 0, lastID, res.Error
	}
	return res.RowsAffected, ids[len(ids)-1], nil
}

// DeleteOldAdtyUserFingerprintsBatchAfter removes login/register fingerprint rows
// older than cutoff in bounded PK-cursor batches.
func DeleteOldAdtyUserFingerprintsBatchAfter(ctx context.Context, cutoff, lastID int64, limit int) (int64, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, lastID, err
	}
	if DB == nil || cutoff <= 0 || limit <= 0 {
		return 0, lastID, nil
	}
	hasTable, err := AdtyTableExists(DB, &AdtyUserFingerprint{})
	if err != nil || !hasTable {
		return 0, lastID, err
	}
	var ids []int64
	if err := DB.WithContext(ctx).Model(&AdtyUserFingerprint{}).
		Where("id > ? AND created_at < ?", lastID, cutoff).
		Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, lastID, err
	}
	if len(ids) == 0 {
		return 0, lastID, nil
	}
	res := DB.WithContext(ctx).Where("id IN ?", ids).Delete(&AdtyUserFingerprint{})
	if res.Error != nil {
		return 0, lastID, res.Error
	}
	return res.RowsAffected, ids[len(ids)-1], nil
}
