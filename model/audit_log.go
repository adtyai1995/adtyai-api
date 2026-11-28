package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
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
	Id          int        `json:"id"`
	EventId     string     `json:"event_id" gorm:"type:varchar(64);uniqueIndex;index:idx_audit_time_event,priority:2"`
	UserId      int        `json:"user_id" gorm:"index:idx_audit_user_time,priority:1"`
	Username    string     `json:"username" gorm:"type:varchar(64);index"`
	ActorRole   int        `json:"actor_role"` // Immutable role of the actor when the event began, not the log owner.
	CreatedAt   int64      `json:"created_at" gorm:"type:bigint;index:idx_audit_user_time,priority:2;index:idx_audit_token_time,priority:2;index;index:idx_audit_time_event,priority:1;index:idx_audit_site_time,priority:2"`
	Category    string     `json:"category" gorm:"type:varchar(24);index"`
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
	var row any = &entry
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		encoded, err := common.Marshal(entry.Other)
		if err != nil {
			return err
		}
		// The ClickHouse GORM insert callback passes structs to the native
		// driver without resolving their Valuer. Bind this column's JSON
		// encoding while retaining AuditOther in the domain and API models.
		row = &struct {
			AuditLog     `gorm:"embedded"`
			EncodedOther string `gorm:"column:other;type:json"`
		}{AuditLog: entry, EncodedOther: string(encoded)}
	}
	query := LOG_DB.WithContext(ctx).Table("audit_logs")
	if !idempotent || common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// ClickHouse MergeTree has no event_id uniqueness constraint. Replays
		// keep the identity, but physical deduplication is not guaranteed here.
		return query.Create(row).Error
	}
	if err := query.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).Create(row).Error; err != nil {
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
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// Decode native JSON through database/sql as text for AuditOther.Scan.
		// Preserve numeric metadata instead of returning quoted Int64 values.
		query = query.WithContext(clickhouse.Context(query.Statement.Context, clickhouse.WithSettings(clickhouse.Settings{
			"output_format_native_write_json_as_string": 1,
			"output_format_json_quote_64bit_integers":   0,
		})))
	}
	if viewerRole < common.RoleAdminUser {
		query = query.Where("actor_role = ?", common.RoleCommonUser)
	} else if viewerRole < common.RoleRootUser {
		query = query.Where("actor_role IN ?", []int{common.RoleCommonUser, common.RoleAdminUser})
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
		}
	}
	return logs, total, nil
}

// UserAccessTokenStatus describes the legacy users.access_token credential.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
type UserAccessTokenStatus struct {
	Exists     bool   `json:"exists"`
	TokenHint  string `json:"token_hint"`
	TokenRef   string `json:"token_ref"`
	CreatedAt  *int64 `json:"created_at"`
	LastUsedAt *int64 `json:"last_used_at"`
	LastUsedIp string `json:"last_used_ip"`
}

// GetUserAccessTokenStatus reads last use of the legacy token from the access audit.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func GetUserAccessTokenStatus(userId int) (*UserAccessTokenStatus, error) {
	var user User
	if err := DB.Select("id", "role", "access_token", "access_token_created_at").First(&user, userId).Error; err != nil {
		return nil, err
	}
	status := &UserAccessTokenStatus{Exists: user.GetAccessToken() != ""}
	if !status.Exists {
		return status, nil
	}
	fullRef := AccessTokenFingerprint(user.GetAccessToken())
	status.TokenRef = AccessTokenRefPrefix(fullRef)
	status.TokenHint = AccessTokenHint(user.GetAccessToken())
	status.CreatedAt = user.AccessTokenCreatedAt
	var latest AuditLog
	query := LOG_DB.Select("created_at", "ip").Where("user_id = ? AND token_ref = ? AND category = ?", userId, fullRef, AuditCategoryAccessToken)
	if user.Role < common.RoleRootUser {
		query = query.Where("actor_role IN ?", []int{common.RoleCommonUser, common.RoleAdminUser})
	}
	err := query.Order("created_at DESC").Order("event_id DESC").Take(&latest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return status, nil
	}
	if err != nil {
		return nil, err
	}
	status.LastUsedAt = &latest.CreatedAt
	status.LastUsedIp = latest.Ip
	return status, nil
}

// MigrateAuditLogs also supports independently configured ClickHouse log stores.
// No TTL clause or usage-log cleanup integration is intentional.
func MigrateAuditLogs() error {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return LOG_DB.AutoMigrate(&AuditLog{})
	}
	if err := LOG_DB.Exec(`CREATE TABLE IF NOT EXISTS audit_logs (
		id Int64 DEFAULT 0, event_id String, user_id Int64, username String, actor_role Int32,
		created_at Int64, category String, action String, token_ref String,
		auth_method String, ip String, user_agent String, method String, route String,
		status Int32, success UInt8, request_id String, content String, other JSON,
		site_id Nullable(Int64), object_type String, object_id String, before_value String,
		after_value String, reason String, approval_ref String, result String
	) ENGINE = MergeTree()
	PARTITION BY toYYYYMM(toDateTime(created_at))
	ORDER BY (created_at, event_id)`).Error; err != nil {
		return err
	}
	// Existing ClickHouse stores created before G.13.2 keep historical rows
	// unchanged; new columns are added empty when the table already exists.
	for _, stmt := range []string{
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS site_id Nullable(Int64)`,
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS object_type String`,
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS object_id String`,
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS before_value String`,
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS after_value String`,
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS reason String`,
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS approval_ref String`,
		`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS result String`,
	} {
		if err := LOG_DB.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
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
