package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

type Token struct {
	Id                 int            `json:"id"`
	UserId             int            `json:"user_id" gorm:"index"`
	Key                string         `json:"key" gorm:"type:varchar(128);uniqueIndex"`
	Status             int            `json:"status" gorm:"default:1"`
	Name               string         `json:"name" gorm:"index" `
	CreatedTime        int64          `json:"created_time" gorm:"bigint"`
	AccessedTime       int64          `json:"accessed_time" gorm:"bigint"`
	ExpiredTime        int64          `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	RemainQuota        int            `json:"remain_quota" gorm:"type:bigint;default:0"`
	QuotaPending       int            `json:"-" gorm:"type:bigint;not null;default:0;column:quota_pending"`
	UnlimitedQuota     bool           `json:"unlimited_quota"`
	ModelLimitsEnabled bool           `json:"model_limits_enabled"`
	ModelLimits        string         `json:"model_limits" gorm:"type:text"`
	AllowIps           *string        `json:"allow_ips" gorm:"default:''"`
	UsedQuota          int            `json:"used_quota" gorm:"type:bigint;default:0"` // used quota
	Group              string         `json:"group" gorm:"default:''"`
	DeletedAt          gorm.DeletedAt `gorm:"index"`
	// 允许用此令牌查询所属用户的额度；新建令牌默认开启，已有令牌升级后保持关闭
	AllowUserQuotaQuery bool   `json:"allow_user_quota_query"`
	TeamId              int64  `json:"team_id,omitempty" gorm:"index;not null;default:0"`
	TeamKeyStatus       string `json:"-" gorm:"type:varchar(16);not null;default:'';index"`
	TeamBoundAt         int64  `json:"-" gorm:"not null;default:0"`
	CacheExpiresAt      int64  `json:"-" gorm:"-"`
	CacheMAC            string `json:"-" gorm:"-"`
	CacheGeneration     string `json:"-" gorm:"-"`
}

var ErrTokenLimit = errors.New("maximum number of tokens reached")

func (token *Token) Clean() {
	token.Key = ""
}

func MaskTokenKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 4 {
		return strings.Repeat("*", len(key))
	}
	if len(key) <= 8 {
		return key[:2] + "****" + key[len(key)-2:]
	}
	return key[:4] + "**********" + key[len(key)-4:]
}

func (token *Token) GetFullKey() string {
	return token.Key
}

func (token *Token) GetMaskedKey() string {
	return MaskTokenKey(token.Key)
}

func (token *Token) GetIpLimits() []string {
	// delete empty spaces
	//split with \n
	ipLimits := make([]string, 0)
	if token.AllowIps == nil {
		return ipLimits
	}
	cleanIps := strings.ReplaceAll(*token.AllowIps, " ", "")
	if cleanIps == "" {
		return ipLimits
	}
	ips := strings.SplitSeq(cleanIps, "\n")
	for ip := range ips {
		ip = strings.TrimSpace(ip)
		ip = strings.ReplaceAll(ip, ",", "")
		if ip != "" {
			ipLimits = append(ipLimits, ip)
		}
	}
	return ipLimits
}

func GetAllUserTokens(userId int, startIdx int, num int) ([]*Token, error) {
	var tokens []*Token
	var err error
	err = DB.Where("user_id = ?", userId).Order("id desc").Limit(num).Offset(startIdx).Find(&tokens).Error
	if err == nil {
		for _, token := range tokens {
			if err = projectTokenQuota(token); err != nil {
				return nil, err
			}
		}
	}
	return tokens, err
}

// sanitizeLikePattern 校验并清洗用户输入的 LIKE 搜索模式。
// 规则：
//  1. 转义 ! 和 _（使用 ! 作为 ESCAPE 字符，兼容 MySQL/PostgreSQL/SQLite）
//  2. 连续的 % 合并为单个 %
//  3. 最多允许 2 个 %
//  4. 含 % 时（模糊搜索），去掉 % 后关键词长度必须 >= 2
//  5. 不含 % 时按精确匹配
func sanitizeLikePattern(input string) (string, error) {
	// 1. 先转义 ESCAPE 字符 ! 自身，再转义 _
	//    使用 ! 而非 \ 作为 ESCAPE 字符，避免 MySQL 中反斜杠的字符串转义问题
	input = strings.ReplaceAll(input, "!", "!!")
	input = strings.ReplaceAll(input, `_`, `!_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}

	// 5. 无 % 时，精确全匹配
	return input, nil
}

func validateLikePattern(input string) error {
	// 1. 连续的 % 直接拒绝
	if strings.Contains(input, "%%") {
		return common.NewMessage("The search pattern cannot contain consecutive % wildcards")
	}

	// 2. 统计 % 数量，不得超过 2
	count := strings.Count(input, "%")
	if count > 2 {
		return common.NewMessage("The search pattern can contain at most 2 % wildcards")
	}

	// 3. 含 % 时，去掉 % 后关键词长度必须 >= 2
	if count > 0 {
		stripped := strings.ReplaceAll(input, "%", "")
		if len(stripped) < 2 {
			return common.NewMessage("Fuzzy search keywords must be at least 2 characters long")
		}
	}

	return nil
}

const searchHardLimit = 100

func SearchUserTokens(userId int, keyword string, token string, offset int, limit int) (tokens []*Token, total int64, err error) {
	// model 层强制截断
	if limit <= 0 || limit > searchHardLimit {
		limit = searchHardLimit
	}
	if offset < 0 {
		offset = 0
	}

	if token != "" {
		token = strings.TrimPrefix(token, "sk-")
	}

	// 超量用户（令牌数超过上限）只允许精确搜索，禁止模糊搜索
	maxTokens := operation_setting.GetMaxUserTokens()
	hasFuzzy := strings.Contains(keyword, "%") || strings.Contains(token, "%")
	if hasFuzzy {
		count, err := CountUserTokens(userId)
		if err != nil {
			common.SysLog(common.LogText("failed to count user tokens: %s", err.Error()))
			return nil, 0, common.NewMessage("Failed to get the token count")
		}
		if int(count) > maxTokens {
			return nil, 0, common.NewMessage("Token count exceeds the limit. Only exact search is allowed, do not use the % wildcard")
		}
	}

	baseQuery := DB.Model(&Token{}).Where("user_id = ?", userId)

	// 非空才加 LIKE 条件，空则跳过（不过滤该字段）
	if keyword != "" {
		keywordPattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where("name LIKE ? ESCAPE '!'", keywordPattern)
	}
	if token != "" {
		tokenPattern, err := sanitizeLikePattern(token)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where(commonKeyCol+" LIKE ? ESCAPE '!'", tokenPattern)
	}

	// 分页查数据，尾页免 COUNT；满页时用受限子查询封顶计数避免全表 COUNT (S03-P2-03)。
	err = baseQuery.Session(&gorm.Session{}).Order("id desc").Offset(offset).Limit(limit).Find(&tokens).Error
	if err != nil {
		common.SysError(common.LogText("failed to search tokens: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search tokens")
	}
	if limit > 0 && len(tokens) < limit && (offset == 0 || len(tokens) > 0) {
		total = int64(offset) + int64(len(tokens))
	} else {
		capped := baseQuery.Session(&gorm.Session{}).Select("1").Limit(maxTokens)
		if err = DB.Table("(?) AS capped_tokens", capped).Count(&total).Error; err != nil {
			common.SysError(common.LogText("failed to count search tokens: %s", err.Error()))
			return nil, 0, common.NewMessage("Failed to search tokens")
		}
	}
	for _, token := range tokens {
		if err := projectTokenQuota(token); err != nil {
			return nil, 0, err
		}
	}
	return tokens, total, nil
}

func (token *Token) EffectiveStatus(now int64) int {
	if token.Status != common.TokenStatusEnabled {
		return token.Status
	}
	if token.ExpiredTime != -1 && token.ExpiredTime < now {
		return common.TokenStatusExpired
	}
	if !token.UnlimitedQuota {
		remain, _ := TokenQuotaForBilling(token)
		if remain <= 0 {
			return common.TokenStatusExhausted
		}
	}
	return token.Status
}

func ValidateUserToken(key string) (token *Token, err error) {
	if key == "" {
		return nil, ErrTokenNotProvided
	}
	token, err = GetTokenByKey(key, false)
	if err == nil {
		if effective := token.EffectiveStatus(common.GetTimestamp()); effective != common.TokenStatusEnabled {
			if !common.RedisEnabled && effective == common.TokenStatusExpired && token.Status != effective {
				token.Status = effective
				if err := token.SelectUpdate(); err != nil {
					common.SysLog(common.LogText("failed to update token status%s", err.Error()))
				}
			}
			return token, ErrTokenInvalid
		}
		if err := ValidateAdtyTeamTokenTx(DB, token); err != nil {
			if errors.Is(err, ErrTokenInvalid) {
				return token, ErrTokenInvalid
			}
			return token, fmt.Errorf("%w: %v", ErrDatabase, err)
		}
		return token, nil
	}
	common.SysLog(common.LogText("ValidateUserToken: failed to get token: %s", err.Error()))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
}

func GetTokenByIds(id int, userId int) (*Token, error) {
	if id == 0 || userId == 0 {
		return nil, common.NewMessage("Token ID or user ID is empty")
	}
	token := Token{Id: id, UserId: userId}
	var err error = nil
	err = DB.First(&token, "id = ? and user_id = ?", id, userId).Error
	if err == nil {
		err = projectTokenQuota(&token)
	}
	return &token, err
}

func GetTokenById(id int) (*Token, error) {
	if id == 0 {
		return nil, errors.New("token id is empty")
	}
	token := Token{Id: id}
	var err error = nil
	err = DB.First(&token, "id = ?", id).Error
	if err == nil {
		err = projectTokenQuota(&token)
	}
	return &token, err
}

func GetTokenByKey(key string, fromDB bool) (token *Token, err error) {
	if !fromDB && common.RedisEnabled {
		cached, cacheErr := cacheGetTokenByKey(key)
		if cacheErr == nil && cached != nil {
			if err := projectTokenQuota(cached); err != nil {
				return nil, err
			}
			return cached, nil
		}
		// Cache miss or integrity mismatch: fall through to lock-free DB read.
	}
	var generation string
	var generationErr error
	if !fromDB && common.RedisEnabled {
		generation, generationErr = tokenCacheGeneration(key)
	}
	token = &Token{}
	if err = DB.Where(commonKeyCol+" = ?", key).First(token).Error; err != nil {
		return nil, err
	}
	// S03-P1-05: Never acquire SELECT ... FOR UPDATE on the hot read path;
	// backfill Redis on a best-effort basis after a lock-free committed read.
	if !fromDB && common.RedisEnabled && generationErr == nil {
		token.CacheGeneration = generation
		if _, cacheErr := cacheInitToken(*token); cacheErr != nil {
			common.SysLog(common.LogText("failed to init token cache: %s", cacheErr.Error()))
		}
	}
	if err := projectTokenQuota(token); err != nil {
		return nil, err
	}
	return token, nil
}

func (token *Token) Insert() error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockAssignableAdtyGroupsTx(tx, []string{token.Group}); err != nil {
			return err
		}
		member, err := lockAdtyTokenMembershipTx(tx, token)
		if err != nil {
			return err
		}
		return insertAdtyEmployeeTokenTx(tx, token, member)
	})
}

// InsertWithLimit serializes owner-scoped creation across processes. The count
// includes disabled and expired tokens until they are actually deleted.
func (token *Token) InsertWithLimit(limit int, audits ...AuditLog) error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockAssignableAdtyGroupsTx(tx, []string{token.Group}); err != nil {
			return err
		}
		member, err := lockAdtyTokenMembershipTx(tx, token)
		if err != nil {
			return err
		}
		var owner User
		if err := lockForUpdate(tx).Select("id").First(&owner, token.UserId).Error; err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&Token{}).Where("user_id = ?", token.UserId).Count(&count).Error; err != nil {
			return err
		}
		if count >= int64(limit) {
			return ErrTokenLimit
		}
		if err := insertAdtyEmployeeTokenTx(tx, token, member); err != nil {
			return err
		}
		for _, event := range audits {
			if err := appendTokenMutationAuditTx(tx, event, nil, token); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		token.Id = 0
		return err
	}
	return nil
}

// mutateMetadata locks the same row used by cold-cache readers. Invalidation
// before the write prevents old cache hits; the second generation advance after
// commit also rejects snapshots retained by callers. Rollback or interruption
// leaves no pending fence to strand future readers.
func (token *Token) mutateMetadata(mutate func(*gorm.DB) error, groups ...string) error {
	key := token.Key
	err := DB.Transaction(func(tx *gorm.DB) error {
		if len(groups) > 0 {
			if err := lockAssignableAdtyGroupsTx(tx, groups); err != nil {
				return err
			}
		}
		var current Token
		if err := lockForUpdate(tx).Select("id", commonKeyCol).First(&current, token.Id).Error; err != nil {
			return err
		}
		key = current.Key
		if err := invalidateTokenCacheForMutation(key); err != nil {
			return err
		}
		return mutate(tx)
	})
	if err != nil {
		return err
	}
	// SQL has committed, and authorization checks its metadata even on cache
	// hits. Do not misreport a committed mutation as rolled back when this extra
	// invalidation cannot reach Redis.
	if err := invalidateTokenCacheForMutation(key); err != nil {
		common.SysLog(common.LogText("failed to invalidate token cache after commit: %s", err.Error()))
	}
	return nil
}

// TokenMetadataUpdate describes an explicit metadata edit executed under the
// token row lock so concurrent status disables or quota consumption are never
// overwritten by a stale pre-read snapshot.
type TokenMetadataUpdate struct {
	Name                  string
	ExpiredTime           int64
	RemainQuota           int
	RemainQuotaSet        bool
	RemainQuotaFromClient int
	PreviousRemainQuota   int
	UnlimitedQuota        bool
	ModelLimitsEnabled    bool
	ModelLimits           string
	AllowIps              *string
	AllowUserQuotaQuery   *bool
	Group                 string
	GroupSet              bool
	RequestedStatus       int
	ValidateEnabledGroup  func(siteID int, group string) error
	ResolveSiteID         func(current *Token) int
}

// UpdateTokenStatus atomically updates ONLY the status column under row lock.
// A concurrent metadata edit cannot revert a disable and this call never writes
// unrelated columns.
var errRetryTokenStatusGroupLock = errors.New("retry token status group pre-lock")

func UpdateTokenStatus(userID, tokenID, newStatus int, validate func(current *Token) error, audits ...AuditLog) (*Token, error) {
	if userID <= 0 || tokenID <= 0 {
		return nil, common.NewMessage("Token ID or user ID is empty")
	}
	if newStatus != common.TokenStatusEnabled && newStatus != common.TokenStatusDisabled {
		return nil, common.NewMessage("Invalid parameters")
	}
	// Pre-lock adty_groups BEFORE locking tokens when enabling a token so canonical
	// lock order (adty_groups -> users -> tokens) holds against MigrateAdtyGroup and
	// ApplyTokenMetadataUpdate without PG18 AB-BA deadlocks (R5-P1-04).
	hintedGroup := ""
	hasHint := false
	if newStatus == common.TokenStatusEnabled {
		var peek struct {
			Group string
		}
		res := DB.Model(&Token{}).Select(commonGroupCol).Where("id = ? AND user_id = ?", tokenID, userID).Limit(1).Scan(&peek)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected > 0 {
			hintedGroup = peek.Group
			hasHint = true
		}
	}
	var updated Token
	key := ""
	var err error
	maxAttempts := 1
	if newStatus == common.TokenStatusEnabled {
		maxAttempts = 2
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		updated = Token{}
		key = ""
		err = DB.Transaction(func(tx *gorm.DB) error {
			if newStatus == common.TokenStatusEnabled && hasHint {
				if err := lockAssignableAdtyGroupsTx(tx, []string{hintedGroup}); err != nil {
					return err
				}
			}
			var current Token
			if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", tokenID, userID).First(&current).Error; err != nil {
				return err
			}
			if newStatus == common.TokenStatusEnabled && (!hasHint || strings.TrimSpace(current.Group) != strings.TrimSpace(hintedGroup)) {
				hintedGroup = current.Group
				hasHint = true
				return errRetryTokenStatusGroupLock
			}
			if err := projectTokenQuota(&current); err != nil {
				return err
			}
			if newStatus == common.TokenStatusEnabled {
				if validate != nil {
					if err := validate(&current); err != nil {
						return err
					}
				}
				if err := ValidateAdtyTeamTokenTx(tx, &current); err != nil {
					return err
				}
			}
			key = current.Key
			if err := invalidateTokenCacheForMutation(key); err != nil {
				return err
			}
			before := current
			if err := tx.Model(&Token{}).Where("id = ? AND user_id = ?", tokenID, userID).Update("status", newStatus).Error; err != nil {
				return err
			}
			current.Status = newStatus
			updated = current
			for _, event := range audits {
				if event.Other.Op != nil {
					event.Other.Op.Params["name"] = current.Name
					event.Other.Op.Params["from"] = before.Status
					event.Other.Op.Params["to"] = current.Status
				}
				if err := appendTokenMutationAuditTx(tx, event, &before, &current); err != nil {
					return err
				}
			}
			return nil
		})
		if errors.Is(err, errRetryTokenStatusGroupLock) {
			continue
		}
		break
	}
	if err != nil {
		return nil, err
	}
	if key != "" {
		if err := invalidateTokenCacheForMutation(key); err != nil {
			common.SysLog(common.LogText("failed to invalidate token cache after commit: %s", err.Error()))
		}
	}
	return &updated, nil
}

// ApplyTokenMetadataUpdate reads and locks the authoritative token row inside
// a transaction, merges only the requested editable columns, and never
// resurrects a token that was concurrently disabled.
func ApplyTokenMetadataUpdate(userID, tokenID int, spec TokenMetadataUpdate, audits ...AuditLog) (updated *Token, err error) {
	if userID <= 0 || tokenID <= 0 {
		return nil, common.NewMessage("Token ID or user ID is empty")
	}
	// R6-P1-06: When spec does not explicitly pass group, an expired/exhausted or
	// enabled token may auto-re-enable or stay enabled on its existing group.
	// Pre-lock adty_groups BEFORE locking tokens (with 1 retry if group changed
	// concurrently) so soft-deleting a group cannot race with token re-activation.
	hintedGroup := ""
	preLockExistingGroup := false
	if !spec.GroupSet {
		var peek struct {
			Group  string
			Status int
		}
		res := DB.Model(&Token{}).Select(commonGroupCol, "status").Where("id = ? AND user_id = ?", tokenID, userID).Limit(1).Scan(&peek)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected > 0 && peek.Status != common.TokenStatusDisabled {
			hintedGroup = strings.TrimSpace(peek.Group)
			preLockExistingGroup = hintedGroup != ""
		}
	}
	var key string
	var result Token
	maxAttempts := 1
	if !spec.GroupSet {
		maxAttempts = 2
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		key = ""
		result = Token{}
		lockedExistingGroup := ""
		err = DB.Transaction(func(tx *gorm.DB) error {
			if spec.GroupSet && strings.TrimSpace(spec.Group) != "" {
				if err := lockAssignableAdtyGroupsTx(tx, []string{strings.TrimSpace(spec.Group)}); err != nil {
					return err
				}
			} else if !spec.GroupSet && preLockExistingGroup && hintedGroup != "" {
				if err := lockAssignableAdtyGroupsTx(tx, []string{hintedGroup}); err != nil {
					return err
				}
				lockedExistingGroup = hintedGroup
			}
			var current Token
			if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", tokenID, userID).First(&current).Error; err != nil {
				return err
			}
			if err := projectTokenQuota(&current); err != nil {
				return err
			}
			before := current
			key = current.Key

			nextName := spec.Name
			nextExpired := spec.ExpiredTime
			nextUnlimited := spec.UnlimitedQuota
			nextModelLimitsEnabled := spec.ModelLimitsEnabled
			nextModelLimits := spec.ModelLimits
			nextAllowIps := spec.AllowIps
			nextAllowUserQuotaQuery := current.AllowUserQuotaQuery
			if spec.AllowUserQuotaQuery != nil {
				nextAllowUserQuotaQuery = *spec.AllowUserQuotaQuery
			}

			writeRemainQuota := spec.RemainQuotaSet && spec.RemainQuota != spec.PreviousRemainQuota
			nextRemainQuota := current.RemainQuota
			if writeRemainQuota {
				nextRemainQuota = spec.RemainQuota
			}

			isExpired := nextExpired != -1 && nextExpired <= common.GetTimestamp()
			isExhausted := !nextUnlimited && nextRemainQuota <= 0
			if spec.RequestedStatus == common.TokenStatusEnabled && current.Status != common.TokenStatusDisabled {
				if isExpired {
					return common.NewMessage("Token has expired and cannot be enabled. Please modify the expiration time or set it to never expire")
				}
				if isExhausted {
					return common.NewMessage("Token quota is exhausted and cannot be enabled. Please modify the remaining quota or set it to unlimited")
				}
			}

			// Never resurrect a concurrently disabled key during a metadata edit;
			// only auto-re-enable keys whose previous status was expired or exhausted.
			nextStatus := current.Status
			statusChanged := false
			if (current.Status == common.TokenStatusExpired || current.Status == common.TokenStatusExhausted) && !isExpired && !isExhausted {
				nextStatus = common.TokenStatusEnabled
				statusChanged = true
			}

			targetGroup := strings.TrimSpace(spec.Group)
			if !spec.GroupSet {
				targetGroup = strings.TrimSpace(current.Group)
				if nextStatus != common.TokenStatusDisabled && targetGroup != "" && lockedExistingGroup != targetGroup {
					hintedGroup = targetGroup
					preLockExistingGroup = true
					return errRetryTokenStatusGroupLock
				}
			}
			if nextStatus != common.TokenStatusDisabled || targetGroup != current.Group {
				siteID := 0
				if spec.ResolveSiteID != nil {
					siteID = spec.ResolveSiteID(&current)
				}
				if spec.ValidateEnabledGroup != nil {
					if err := spec.ValidateEnabledGroup(siteID, targetGroup); err != nil {
						return err
					}
				}
			}
			if nextStatus == common.TokenStatusEnabled {
				candidate := current
				candidate.Status = nextStatus
				candidate.Group = targetGroup
				if err := ValidateAdtyTeamTokenTx(tx, &candidate); err != nil {
					return err
				}
			}
			if err := invalidateTokenCacheForMutation(key); err != nil {
				return err
			}

			updates := map[string]any{
				"name":                   nextName,
				"expired_time":           nextExpired,
				"unlimited_quota":        nextUnlimited,
				"model_limits_enabled":   nextModelLimitsEnabled,
				"model_limits":           nextModelLimits,
				"allow_ips":              nextAllowIps,
				"group":                  targetGroup,
				"allow_user_quota_query": nextAllowUserQuotaQuery,
			}
			if statusChanged {
				updates["status"] = nextStatus
			}
			if writeRemainQuota {
				_, used, err := tokenQuotaBalance(&current)
				if err != nil {
					return err
				}
				updates["remain_quota"] = nextRemainQuota
				updates["used_quota"] = used
				updates["quota_pending"] = 0
			}
			if err := tx.Model(&Token{}).Where("id = ? AND user_id = ?", tokenID, userID).Updates(updates).Error; err != nil {
				return err
			}
			current.Name = nextName
			current.ExpiredTime = nextExpired
			current.RemainQuota = nextRemainQuota
			current.UnlimitedQuota = nextUnlimited
			current.ModelLimitsEnabled = nextModelLimitsEnabled
			current.ModelLimits = nextModelLimits
			current.AllowIps = nextAllowIps
			current.AllowUserQuotaQuery = nextAllowUserQuotaQuery
			current.Group = targetGroup
			current.Status = nextStatus
			result = current

			for _, event := range audits {
				if event.Other.Op != nil {
					params := event.Other.Op.Params
					params["name"] = current.Name
					fields := []string{}
					for _, field := range []struct {
						name    string
						changed bool
					}{
						{"name", before.Name != current.Name},
						{"expired_time", before.ExpiredTime != current.ExpiredTime},
						{"remain_quota", writeRemainQuota},
						{"unlimited_quota", before.UnlimitedQuota != current.UnlimitedQuota},
						{"model_limits_enabled", before.ModelLimitsEnabled != current.ModelLimitsEnabled},
						{"model_limits", before.ModelLimits != current.ModelLimits},
						{"allow_ips", (before.AllowIps == nil) != (current.AllowIps == nil) || (before.AllowIps != nil && current.AllowIps != nil && *before.AllowIps != *current.AllowIps)},
						{"allow_user_quota_query", before.AllowUserQuotaQuery != current.AllowUserQuotaQuery},
						{"group", before.Group != current.Group},
					} {
						if field.changed {
							fields = append(fields, field.name)
						}
					}
					params["changed_fields"] = fields
				}
				if err := appendTokenMutationAuditTx(tx, event, &before, &current); err != nil {
					return err
				}
			}
			return nil
		})
		if errors.Is(err, errRetryTokenStatusGroupLock) {
			continue
		}
		break
	}
	if err != nil {
		return nil, err
	}
	if key != "" {
		if err := invalidateTokenCacheForMutation(key); err != nil {
			common.SysLog(common.LogText("failed to invalidate token cache after commit: %s", err.Error()))
		}
	}
	return &result, nil
}

// Update writes the editable token fields except remain_quota. A loaded snapshot
// must not put an already-spent balance back.
func (token *Token) Update() error {
	return token.updateMetadataWithAudit(false)
}

// UpdateReplacingRemainQuota writes remain_quota as well. Call it only when the
// request asks for a different remaining quota than the one just read.
func (token *Token) UpdateReplacingRemainQuota() error {
	return token.updateMetadataWithAudit(true)
}

func (token *Token) updateMetadataWithAudit(writeRemainQuota bool, audits ...AuditLog) error {
	columns := []string{"name", "status", "expired_time", "unlimited_quota",
		"model_limits_enabled", "model_limits", "allow_ips", "group",
		"allow_user_quota_query"}
	return token.mutateMetadata(func(tx *gorm.DB) error {
		if token.Status == common.TokenStatusEnabled {
			if err := ValidateAdtyTeamTokenTx(tx, token); err != nil {
				return err
			}
		}
		var before Token
		if len(audits) > 0 {
			if err := tx.First(&before, token.Id).Error; err != nil {
				return err
			}
		}
		if writeRemainQuota {
			var current Token
			if err := tx.First(&current, token.Id).Error; err != nil {
				return err
			}
			_, used, err := tokenQuotaBalance(&current)
			if err != nil {
				return err
			}
			if err := tx.Model(&Token{}).Where("id = ?", token.Id).Updates(map[string]any{
				"remain_quota": token.RemainQuota, "used_quota": used, "quota_pending": 0,
			}).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(token).Select(columns).Updates(token).Error; err != nil {
			return err
		}
		for _, event := range audits {
			if event.Other.Op != nil {
				params := event.Other.Op.Params
				params["name"] = token.Name
				if event.Action == "token.status_update" {
					params["from"], params["to"] = before.Status, token.Status
				} else {
					fields := []string{}
					for _, field := range []struct {
						name    string
						changed bool
					}{
						{"name", before.Name != token.Name}, {"expired_time", before.ExpiredTime != token.ExpiredTime}, {"remain_quota", writeRemainQuota},
						{"unlimited_quota", before.UnlimitedQuota != token.UnlimitedQuota}, {"model_limits_enabled", before.ModelLimitsEnabled != token.ModelLimitsEnabled},
						{"model_limits", before.ModelLimits != token.ModelLimits}, {"allow_ips", (before.AllowIps == nil) != (token.AllowIps == nil) || (before.AllowIps != nil && token.AllowIps != nil && *before.AllowIps != *token.AllowIps)},
						{"allow_user_quota_query", before.AllowUserQuotaQuery != token.AllowUserQuotaQuery}, {"group", before.Group != token.Group},
					} {
						if field.changed {
							fields = append(fields, field.name)
						}
					}
					params["changed_fields"] = fields
				}
			}
			if err := appendTokenMutationAuditTx(tx, event, &before, token); err != nil {
				return err
			}
		}
		return nil
	}, func() []string {
		if token.Status == common.TokenStatusDisabled {
			return nil
		}
		return []string{token.Group}
	}()...)
}

func (token *Token) SelectUpdate() (err error) {
	// This can update zero values
	return token.mutateMetadata(func(tx *gorm.DB) error {
		return tx.Model(token).Select("accessed_time", "status").Updates(token).Error
	})
}

func (token *Token) Delete(audits ...AuditLog) (err error) {
	return token.mutateMetadata(func(tx *gorm.DB) error {
		var before Token
		if err := tx.First(&before, token.Id).Error; err != nil {
			return err
		}
		if err := tx.Delete(token).Error; err != nil {
			return err
		}
		for _, event := range audits {
			if err := appendTokenMutationAuditTx(tx, event, &before, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

func (token *Token) GetModelLimits() []string {
	if token.ModelLimits == "" {
		return []string{}
	}
	return strings.Split(token.ModelLimits, ",")
}

func (token *Token) GetModelLimitsMap() map[string]bool {
	limits := token.GetModelLimits()
	limitsMap := make(map[string]bool)
	for _, limit := range limits {
		limitsMap[limit] = true
	}
	return limitsMap
}

func IncreaseTokenQuota(tokenId int, key string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	return persistTokenQuotaDelta(tokenId, quota)
}

func DecreaseTokenQuota(id int, key string, quota int) error {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	return persistTokenQuotaDelta(id, -quota)
}

// CountUserTokens returns total number of tokens for the given user, used for pagination
func CountUserTokens(userId int) (int64, error) {
	var total int64
	err := DB.Model(&Token{}).Where("user_id = ?", userId).Count(&total).Error
	return total, err
}

// BatchDeleteTokens 删除指定用户的一组令牌，返回成功删除数量
func BatchDeleteTokens(ids []int, userId int, audits ...AuditLog) (int, error) {
	if len(ids) == 0 {
		return 0, common.NewMessage("Token IDs cannot be empty")
	}
	var tokens []Token
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("user_id = ? AND id IN (?)", userId, ids).Order("id").Find(&tokens).Error; err != nil {
			return err
		}
		if err := invalidateTokensCache(tokens); err != nil {
			return err
		}
		if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Delete(&Token{}).Error; err != nil {
			return err
		}
		for _, event := range audits {
			if event.Other.Op != nil {
				event.Other.Op.Params["count"] = len(tokens)
			}
			event.BeforeValue = common.GetJsonString(map[string]any{"count": len(tokens)})
			event.AfterValue = common.GetJsonString(map[string]any{"count": 0})
			if err := AppendAuditIntentTx(tx, event); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if err := invalidateTokensCache(tokens); err != nil {
		common.SysLog(common.LogText("failed to invalidate token cache after commit: %s", err.Error()))
	}
	return len(tokens), nil
}

// Freeze only safe token metadata from the row protected by the mutation lock.
func appendTokenMutationAuditTx(tx *gorm.DB, event AuditLog, before, after *Token) error {
	snapshot := func(token *Token) any {
		if token == nil {
			return nil
		}
		return map[string]any{"id": token.Id, "user_id": token.UserId, "name": token.Name, "status": token.Status, "group": token.Group, "expired_time": token.ExpiredTime, "unlimited_quota": token.UnlimitedQuota, "model_limits_enabled": token.ModelLimitsEnabled, "allow_user_quota_query": token.AllowUserQuotaQuery}
	}
	if after != nil && event.Other.Op != nil {
		event.Other.Op.Params["id"] = after.Id
	}
	if before != nil {
		event.ObjectId = fmt.Sprint(before.Id)
		event.BeforeValue = common.GetJsonString(snapshot(before))
	}
	if after != nil {
		event.ObjectId = fmt.Sprint(after.Id)
		event.AfterValue = common.GetJsonString(snapshot(after))
	}
	return AppendAuditIntentTx(tx, event)
}

func GetTokenKeysByIds(ids []int, userId int) ([]Token, error) {
	var tokens []Token
	err := DB.Select("id", commonKeyCol).
		Where("user_id = ? AND id IN (?)", userId, ids).
		Find(&tokens).Error
	return tokens, err
}

// InvalidateUserTokensCache 清理指定用户所有令牌在 Redis 中的缓存，
// 配合 InvalidateUserCache 使用，可在用户被禁用/删除时立即阻断其令牌的请求。
// 下一次请求将从数据库重新加载令牌及用户状态，从而立即识别出被禁用的用户。
func InvalidateUserTokensCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 {
		return errors.New("invalid user id")
	}
	var tokens []Token
	if err := DB.Unscoped().
		Select("id", commonKeyCol).
		Where("user_id = ?", userId).
		Find(&tokens).Error; err != nil {
		return err
	}
	return invalidateTokensCache(tokens)
}

func invalidateTokensCache(tokens []Token) error {
	if !common.RedisEnabled {
		return nil
	}
	var firstErr error
	for _, t := range tokens {
		if t.Key == "" {
			continue
		}
		if err := invalidateTokenCacheForMutation(t.Key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
