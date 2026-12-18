package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm/clause"
)

const (
	AuditCategoryLogin       = "login"
	AuditCategorySecurity    = "security"
	AuditCategoryOperation   = "operation"
	AuditCategoryAccessToken = "access_token"
)

// AuditLog is retained independently of usage logs and their cleanup/TTL policy.
// TokenRef identifies a PAT generation without storing its bearer credential.
type AuditLog struct {
	Id          int        `json:"id" gorm:"index:idx_audit_category_time_id,priority:3"`
	EventId     string     `json:"event_id" gorm:"type:varchar(64);uniqueIndex;index:idx_audit_time_event,priority:2"`
	UserId      int        `json:"user_id" gorm:"index:idx_audit_user_time,priority:1"`
	Username    string     `json:"username" gorm:"type:varchar(64);index"`
	ActorRole   int        `json:"actor_role"` // Immutable role of the actor when the event began, not the log owner.
	CreatedAt   int64      `json:"created_at" gorm:"type:bigint;index:idx_audit_user_time,priority:2;index:idx_audit_token_time,priority:2;index:idx_audit_time_event,priority:1;index:idx_audit_site_time,priority:2;index:idx_audit_category_time_id,priority:2"`
	Category    string     `json:"category" gorm:"type:varchar(24);index:idx_audit_category_time_id,priority:1"`
	Action      string     `json:"action" gorm:"type:varchar(128)"`
	TokenRef    string     `json:"token_ref" gorm:"type:varchar(64);index:idx_audit_token_time,priority:1"`
	AuthMethod  string     `json:"auth_method" gorm:"type:varchar(24)"`
	Ip          string     `json:"ip" gorm:"type:varchar(64)"`
	UserAgent   string     `json:"user_agent" gorm:"type:varchar(512)"`
	Method      string     `json:"method" gorm:"type:varchar(16)"`
	Route       string     `json:"route" gorm:"type:varchar(255)"`
	Status      int        `json:"status"`
	Success     bool       `json:"success"`
	RequestId   string     `json:"request_id" gorm:"type:varchar(64);index"`
	Content     string     `json:"content" gorm:"type:text"`
	Other       AuditOther `json:"other" gorm:"type:json"`
	SiteId      *int       `json:"site_id" gorm:"index:idx_audit_site_time,priority:1"`
	ObjectType  string     `json:"object_type" gorm:"type:varchar(64);index:idx_audit_object,priority:1"`
	ObjectId    string     `json:"object_id" gorm:"type:varchar(128);index:idx_audit_object,priority:2"`
	BeforeValue string     `json:"before_value" gorm:"type:text"`
	AfterValue  string     `json:"after_value" gorm:"type:text"`
	Reason      string     `json:"reason" gorm:"type:text"`
	ApprovalRef string     `json:"approval_ref" gorm:"type:varchar(128);index"`
	Result      string     `json:"result" gorm:"type:varchar(32)"`
}

type AuditLogFilter struct {
	SelfView        bool // Server-selected metadata projection, independent of the viewer's actual role.
	UserId          int
	Username        string
	Category        string
	TokenRef        string
	ExcludeTokenRef string
	RequestId       string
	StartTimestamp  int64
	EndTimestamp    int64
	Success         *bool
}

func AccessTokenFingerprint(token string) string {
	// PostgreSQL returns CHAR(32) tokens padded with spaces. Normalize that
	// storage padding so persisted tokens and incoming credentials share a ref.
	token = strings.TrimRight(token, " ")
	if token == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", digest)
}

// RecordAuditLog captures safe request metadata only; raw URLs, query strings,
// credentials and response/request bodies must never enter this table.
func RecordAuditLog(c *gin.Context, entry AuditLog) {
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	entry = PrepareAuditLog(c, entry)
	if entry.Username == "" {
		entry.Username, _ = GetUsernameById(entry.UserId, false)
	}
	if err := writeAuditLog(context.WithoutCancel(ctx), entry, false); err != nil {
		logger.LogError(ctx, common.LogText("audit log write failed (request_id=%s): %v", entry.RequestId, err))
	}
}

// PrepareAuditLog freezes request metadata without querying a second database
// connection. Transactional producers supply the historical actor's username.
func PrepareAuditLog(c *gin.Context, entry AuditLog) AuditLog {
	if c != nil && c.Request != nil {
		entry.RequestId = c.GetString(common.RequestIdKey)
		entry.Ip = c.ClientIP()
		entry.UserAgent = c.Request.UserAgent()
		entry.Method = c.Request.Method
		entry.Route = c.FullPath()
		if entry.Status == 0 {
			entry.Status = c.Writer.Status()
		}
		if entry.AuthMethod == "" {
			entry.AuthMethod = "session"
			if c.GetBool("use_access_token") {
				entry.AuthMethod = "access_token"
			}
		}
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = common.GetTimestamp()
	}
	if entry.RequestId == "" {
		entry.RequestId = common.NewRequestId()
	}
	if entry.EventId == "" {
		entry.EventId = common.NewRequestId()
	}
	switch entry.ActorRole {
	case common.RoleCommonUser, common.RoleAdminUser, common.RoleRootUser:
	default:
		logger.LogError(context.Background(), common.LogText("audit actor role unavailable (request_id=%s, actor_role=%d)", entry.RequestId, entry.ActorRole))
		entry.ActorRole = 0 // Unknown actors remain visible to root only.
	}
	ua := []rune(entry.UserAgent)
	if len(ua) > 512 {
		entry.UserAgent = string(ua[:512])
	}
	return entry
}

func writeAuditLog(ctx context.Context, entry AuditLog, idempotent bool) error {
	if LOG_DB == nil {
		return errors.New("log database unavailable")
	}
	redactAuditLog(&entry)
	entry.Id = 0
	query := LOG_DB.WithContext(ctx).Table("audit_logs")
	if !idempotent {
		return query.Create(&entry).Error
	}
	if err := query.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).Create(&entry).Error; err != nil {
		return err
	}
	var stored AuditLog
	if err := LOG_DB.WithContext(ctx).Table("audit_logs").Where("event_id = ?", entry.EventId).Take(&stored).Error; err != nil {
		return err
	}
	entry.Id = 0 // GORM populates the sink's generated primary key on insertion.
	stored.Id = 0
	want, err := common.Marshal(entry)
	if err != nil {
		return err
	}
	got, err := common.Marshal(stored)
	if err != nil {
		return err
	}
	if !auditJSONEqual(want, got) {
		return errors.New("audit event identity conflict")
	}
	return nil
}

// SQL JSON columns may normalize nested key order, escaping and number syntax.
// Compare values without round-tripping audit integers through float64.
func auditJSONEqual(left, right []byte) bool {
	left, right = bytes.TrimSpace(left), bytes.TrimSpace(right)
	if bytes.Equal(left, right) {
		return true
	}
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	if (left[0] == '{' || left[0] == '[' || left[0] == '"') && left[0] != right[0] {
		return false
	}
	switch left[0] {
	case '{':
		var a, b map[string]common.RawMessage
		if common.Unmarshal(left, &a) != nil || common.Unmarshal(right, &b) != nil || len(a) != len(b) {
			return false
		}
		for key, value := range a {
			other, ok := b[key]
			if !ok || !auditJSONEqual(value, other) {
				return false
			}
		}
		return true
	case '[':
		var a, b []common.RawMessage
		if common.Unmarshal(left, &a) != nil || common.Unmarshal(right, &b) != nil || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !auditJSONEqual(a[i], b[i]) {
				return false
			}
		}
		return true
	case '"':
		var a, b string
		return common.Unmarshal(left, &a) == nil && common.Unmarshal(right, &b) == nil && a == b
	default:
		var a, b big.Rat
		_, aOK := a.SetString(string(left))
		_, bOK := b.SetString(string(right))
		return aOK && bOK && a.Cmp(&b) == 0
	}
}

func GetAuditLogs(filter AuditLogFilter, start, limit, viewerRole int) ([]*AuditLog, int64, error) {
	query := LOG_DB.Model(&AuditLog{})
	if viewerRole < common.RoleAdminUser {
		query = query.Where("actor_role = ?", common.RoleCommonUser)
		// Never expose historical or current site-owner gift guarantee split records
		// to non-admin users on /api/audit/self.
		if filter.SelfView {
			query = query.Where("object_type <> ?", "gift")
		}
	} else if viewerRole < common.RoleRootUser {
		query = query.Where("actor_role IN ?", []int{common.RoleCommonUser, common.RoleAdminUser})
		// Non-Root Admins are hard-isolated from subsite (site_id > 0) records.
		if !filter.SelfView {
			query = query.Where("(site_id IS NULL OR site_id = 0)")
		}
	}
	if filter.UserId > 0 {
		query = query.Where("user_id = ?", filter.UserId)
	}
	if filter.Username != "" {
		query = query.Where("username = ?", filter.Username)
	}
	if filter.Category != "" {
		query = query.Where("category = ?", filter.Category)
	}
	if filter.TokenRef != "" {
		if len(filter.TokenRef) == AccessTokenRefDisplayLen && strings.Trim(filter.TokenRef, "0123456789abcdef") == "" {
			query = query.Where("token_ref LIKE ?", filter.TokenRef+"%")
		} else {
			query = query.Where("token_ref = ?", filter.TokenRef)
		}
	}
	if filter.ExcludeTokenRef != "" {
		if len(filter.ExcludeTokenRef) == AccessTokenRefDisplayLen && strings.Trim(filter.ExcludeTokenRef, "0123456789abcdef") == "" {
			query = query.Where("token_ref NOT LIKE ?", filter.ExcludeTokenRef+"%")
		} else {
			query = query.Where("token_ref <> ?", filter.ExcludeTokenRef)
		}
	}
	if filter.RequestId != "" {
		query = query.Where("request_id = ?", filter.RequestId)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", filter.EndTimestamp)
	}
	if filter.Success != nil {
		query = query.Where("success = ?", *filter.Success)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	logs := make([]*AuditLog, 0)
	if err := query.Order("created_at DESC").Order("event_id DESC").Offset(start).Limit(limit).Find(&logs).Error; err != nil {
		return nil, 0, err
	}
	visibility := logOtherVisibilityUser
	if !filter.SelfView && viewerRole >= common.RoleRootUser {
		visibility = logOtherVisibilityRoot
	} else if !filter.SelfView && viewerRole >= common.RoleAdminUser {
		visibility = logOtherVisibilityAdmin
	}
	for _, entry := range logs {
		if entry.TokenRef != "" {
			entry.TokenRef = AccessTokenRefPrefix(entry.TokenRef)
		}
		if visibility != logOtherVisibilityRoot {
			entry.Other.RootInfo = nil
		}
		if visibility == logOtherVisibilityUser {
			entry.Other.AdminInfo = nil
			entry.Other.AuditInfo = nil
			// Strip internal site-owner funding wallet kind ("earning"/"margin") from
			// customer-visible voucher redemption audit payloads.
			if filter.SelfView && entry.Action == "adty.voucher.redeem" && strings.TrimSpace(entry.AfterValue) != "" {
				var payload map[string]any
				if err := common.UnmarshalJsonStr(entry.AfterValue, &payload); err == nil && payload != nil {
					if _, hasSourceKind := payload["source_kind"]; hasSourceKind {
						delete(payload, "source_kind")
						if sanitized, mErr := common.Marshal(payload); mErr == nil {
							entry.AfterValue = string(sanitized)
						}
					}
				}
			}
		}
	}
	return logs, total, nil
}

// MigrateAuditLogs reconciles the audit_logs table schema and ensures composite
// indexes on LOG_DB (including when LOG_SQL_DSN points to a separate database).
// No TTL clause or usage-log cleanup integration is intentional.
func MigrateAuditLogs() error {
	if err := migrateManagedModels(LOG_DB, &AuditLog{}); err != nil {
		return err
	}
	if LOG_DB.Dialector.Name() == "postgres" {
		return nil
	}
	return ensureAdtyHotPathIndexSpecs(LOG_DB, []adtyHotPathIndexSpec{
		{table: "audit_logs", indexName: "idx_audit_category_time_id", columns: []string{"category", "created_at", "id"}},
	})
}

func ValidAuditCategory(category string) bool {
	return category == "" || category == AuditCategoryLogin || category == AuditCategorySecurity || category == AuditCategoryOperation || category == AuditCategoryAccessToken
}

func ValidTokenFingerprint(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != 64 && len(value) != AccessTokenRefDisplayLen {
		return false
	}
	return strings.Trim(value, "0123456789abcdef") == ""
}
