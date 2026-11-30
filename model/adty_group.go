package model

import (
	"crypto/rand"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"math/big"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	adtyGroupIDMaxLen      = 32
	adtyGroupIDAlphabet    = "abcdefghijklmnopqrstuvwxyz0123456789"
	adtyGroupIDSuffixLen   = 4
	adtyGroupUserBatchSize = 1000
	adtyGroupCacheWorkers  = 8
	// AdtyDefaultGroupID 是 users、channels 的默认分组 ID；当系统仍有其他活跃分组时允许删除。
	AdtyDefaultGroupID = "default"
	// AdtyGroupModelAllowOption 是分组可用模型白名单在 options 表里的键。
	AdtyGroupModelAllowOption = "GroupModelAllow"
)

// AdtyOnSiteGroupConfigChanged 在分组迁移或删除改到分站 allowed_groups 后调用，由 service 挂上清站点缓存。
var AdtyOnSiteGroupConfigChanged func()

// ValidateAdtyGroupOptionTx 由 service/adty_group_guard.go 注册，用于在事务内持锁复验全部 8 个分组配置。
var ValidateAdtyGroupOptionTx func(tx *gorm.DB, key, value string) error

var adtyGroupOptionKeysSorted = []string{
	"AutoGroups",
	"GroupGroupRatio",
	AdtyGroupModelAllowOption,
	"GroupRatio",
	"ModelRequestRateLimitGroup",
	"TopupGroupRatio",
	"UserUsableGroups",
	"group_ratio_setting.group_special_usable_group",
}

func adtyGroupOptionDefaultValue(key string) string {
	switch key {
	case "AutoGroups":
		return setting.AutoGroups2JsonString()
	case "GroupRatio":
		return ratio_setting.GroupRatio2JSONString()
	case "UserUsableGroups":
		return setting.UserUsableGroups2JSONString()
	case "TopupGroupRatio":
		return common.TopupGroupRatio2JSONString()
	case "GroupGroupRatio":
		return ratio_setting.GroupGroupRatio2JSONString()
	case "group_ratio_setting.group_special_usable_group":
		if spec := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup; spec != nil {
			return spec.MarshalJSONString()
		}
		return "{}"
	case "ModelRequestRateLimitGroup":
		if raw := setting.ModelRequestRateLimitGroup2JSONString(); raw != "" {
			return raw
		}
		return "{}"
	default:
		return "{}"
	}
}

func preLockAdtyGroupOptionsTx(tx *gorm.DB, keys []string) error {
	if tx == nil || len(keys) == 0 {
		return nil
	}
	hasOptionTable, err := AdtyTableExists(tx, &Option{})
	if err != nil {
		return err
	}
	if !hasOptionTable {
		return nil
	}
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	// Seed any missing option rows with valid default JSON BEFORE FOR UPDATE so
	// concurrent UpdateOptionWithAudit cannot form an AB-BA 40P01 deadlock (R10-025).
	for _, key := range sorted {
		seed := Option{Key: key, Value: adtyGroupOptionDefaultValue(key)}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
	}
	var rows []Option
	return lockForUpdate(tx).Where(commonKeyCol+" IN ?", sorted).Order(commonKeyCol + " ASC").Find(&rows).Error
}

// adtyGroupConfigMu 让删除分组时的整份回写和单键保存排队。
// 只在内存快照上改完再写回，会盖掉这中间已经保存的倍率。
var adtyGroupConfigMu sync.Mutex

func adtyGroupConfigOption(key string) bool {
	switch key {
	case "GroupRatio", "UserUsableGroups", "TopupGroupRatio", "GroupGroupRatio", "AutoGroups",
		"group_ratio_setting.group_special_usable_group", "ModelRequestRateLimitGroup", AdtyGroupModelAllowOption:
		return true
	default:
		return false
	}
}

func lockAdtyGroupConfig(keys ...string) func() {
	for _, key := range keys {
		if adtyGroupConfigOption(key) {
			adtyGroupConfigMu.Lock()
			return adtyGroupConfigMu.Unlock
		}
	}
	return func() {}
}

// AdtyContentLangs 保留历史内容语言列表供旧数据读取回退；写入链路仅使用正式语言 adtyOfficialContentLangs。
var AdtyContentLangs = []string{"zh-CN", "zh-TW", "en", "fr", "ja", "ko", "ru", "vi"}

// adtyOfficialContentLangs 是正式产品语言（简体中文与英文），创建和重命名分组时仅保留并写入这两项。
var adtyOfficialContentLangs = []string{"zh-CN", "en"}

var (
	ErrAdtyGroupNotFound     = common.NewMessage("Group not found")
	ErrAdtyGroupTextRequired = errors.New("adty group text required")
	errAdtyGroupIDExhausted  = errors.New("adty group id exhausted")
	adtyGroupCreateAttempts  = 5
	adtySkippedSeedGroupIDs  = map[string]struct{}{"auto": {}, "all": {}, "edit_this": {}}
	// adtyReservedGroupIDs 永远不会被生成：auto/all 是保留关键字，default 是列默认值。
	adtyReservedGroupIDs = map[string]struct{}{"auto": {}, "all": {}, AdtyDefaultGroupID: {}}
)

// IsReservedAdtyGroupID reports whether id is a reserved pseudo-group ("auto" or "all")
// that must never be assigned to channels, users, or tokens.
func IsReservedAdtyGroupID(id string) bool {
	trimmed := strings.TrimSpace(id)
	return strings.EqualFold(trimmed, "auto") || strings.EqualFold(trimmed, "all")
}

// AdtyLangText 按语言存文本。Value 返回字符串，PostgreSQL 简单协议才能写入 json 列。
type AdtyLangText map[string]string

func (text AdtyLangText) Value() (driverValue, error) {
	return adtyLangTextValue(text)
}

func (text *AdtyLangText) Scan(value any) error {
	return adtyLangTextScan(text, value)
}

// AdtyGroup 是分组表。ID 创建后不改；软删除的行仍占用 ID，历史日志靠它显示名字。
type AdtyGroup struct {
	ID             string         `json:"id" gorm:"column:id;type:varchar(32);primaryKey"`
	Names          AdtyLangText   `json:"names" gorm:"column:names;type:json;not null"`
	Descs          AdtyLangText   `json:"descs" gorm:"column:descs;type:json;not null"`
	CreatedAt      int64          `json:"created_at" gorm:"autoCreateTime"`
	CreatedAtNanos int32          `json:"-" gorm:"not null;default:0"`
	UpdatedAt      int64          `json:"updated_at" gorm:"autoUpdateTime"`
	DeletedAt      gorm.DeletedAt `json:"-" gorm:"index"`
}

// BeforeCreate records the subsecond portion alongside the existing Unix seconds.
func (group *AdtyGroup) BeforeCreate(tx *gorm.DB) error {
	if group.CreatedAt == 0 {
		now := tx.NowFunc()
		group.CreatedAt = now.Unix()
		group.CreatedAtNanos = int32(now.Nanosecond())
	}
	return nil
}

func (AdtyGroup) TableName() string {
	return "adty_groups"
}

// Deleted 表示这一行已软删除。
func (group AdtyGroup) Deleted() bool {
	return group.DeletedAt.Valid
}

// DisplayName 按优先语言 → zh-CN → en → 其余内容语言 → ID 取分组显示名。
func (group AdtyGroup) DisplayName(preferredLangs ...string) string {
	for _, lang := range preferredLangs {
		if v := strings.TrimSpace(group.Names[lang]); v != "" {
			return v
		}
	}
	for _, lang := range []string{"zh-CN", "en"} {
		if v := strings.TrimSpace(group.Names[lang]); v != "" {
			return v
		}
	}
	for _, lang := range AdtyContentLangs {
		if v := strings.TrimSpace(group.Names[lang]); v != "" {
			return v
		}
	}
	return group.ID
}

// DisplayDesc 按优先语言取分组说明，全部为空时回退到 DisplayName。
func (group AdtyGroup) DisplayDesc(preferredLangs ...string) string {
	for _, lang := range preferredLangs {
		if v := strings.TrimSpace(group.Descs[lang]); v != "" {
			return v
		}
	}
	for _, lang := range []string{"zh-CN", "en"} {
		if v := strings.TrimSpace(group.Descs[lang]); v != "" {
			return v
		}
	}
	for _, lang := range AdtyContentLangs {
		if v := strings.TrimSpace(group.Descs[lang]); v != "" {
			return v
		}
	}
	return group.DisplayName(preferredLangs...)
}

// AdtyGroupRefs 是分组被引用的数量。一个密钥即使分组和自动分组都命中，也只算一次。
type AdtyGroupRefs struct {
	Users    int64 `json:"users"`
	Tokens   int64 `json:"tokens"`
	Channels int64 `json:"channels"`
	Sites    int64 `json:"sites"`
}

// Total 是四类引用之和。
func (refs AdtyGroupRefs) Total() int64 {
	return refs.Users + refs.Tokens + refs.Channels + refs.Sites
}

// NewAdtyGroupID 生成 "g" + 4 位 [a-z0-9]，避开保留字、表里已有的 ID（含软删除）和设置里出现过的分组键。
func NewAdtyGroupID(tx *gorm.DB) (string, error) {
	var ids []string
	if err := tx.Unscoped().Model(&AdtyGroup{}).Pluck("id", &ids).Error; err != nil {
		return "", err
	}
	used := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		used[id] = struct{}{}
	}
	taken, err := adtyGroupSeedSources()
	if err != nil {
		return "", err
	}
	for id := range taken {
		used[id] = struct{}{}
	}
	for range 100 {
		id, err := randomAdtyGroupID()
		if err != nil {
			return "", err
		}
		if _, reserved := adtyReservedGroupIDs[id]; reserved {
			continue
		}
		if _, exists := used[id]; exists {
			continue
		}
		return id, nil
	}
	return "", errAdtyGroupIDExhausted
}

func randomAdtyGroupID() (string, error) {
	var b strings.Builder
	b.WriteByte('g')
	limit := big.NewInt(int64(len(adtyGroupIDAlphabet)))
	for range adtyGroupIDSuffixLen {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		b.WriteByte(adtyGroupIDAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// CreateAdtyGroup 新建分组。名字必填，说明可空；两者都写进全部语言，之后可按语言改。
// 同一个事务里把新分组写入 options 的 GroupRatio（默认倍率 1）与 UserUsableGroups（描述/名字），
// 提交后立即刷新内存缓存，使新分组无需二次保存即可在渠道、定价和 API Key 中立即可见可用。
func CreateAdtyGroup(name, desc string) (*AdtyGroup, error) {
	name = strings.TrimSpace(name)
	desc = strings.TrimSpace(desc)
	if name == "" {
		return nil, ErrAdtyGroupTextRequired
	}
	adtyGroupConfigMu.Lock()
	defer adtyGroupConfigMu.Unlock()
	var created *AdtyGroup
	var lastErr error
	for range adtyGroupCreateAttempts {
		var optionValues map[string]string
		err := DB.Transaction(func(tx *gorm.DB) error {
			// Preserve canonical options -> adty_groups lock order (R9-008).
			if err := preLockAdtyGroupOptionsTx(tx, []string{"GroupRatio", "UserUsableGroups"}); err != nil {
				return err
			}
			id, err := NewAdtyGroupID(tx)
			if err != nil {
				return err
			}
			row := &AdtyGroup{
				ID:    id,
				Names: adtyFillLangs(name),
				Descs: adtyFillLangs(desc),
			}
			if err := tx.Create(row).Error; err != nil {
				return err
			}
			var load func(string) (string, error)
			hasOptionTable, err := AdtyTableExists(tx, &Option{})
			if err != nil {
				return err
			}
			if hasOptionTable {
				load = func(key string) (string, error) {
					return loadAdtyGroupOptionTx(tx, key)
				}
			}
			ratioRaw, err := adtyGroupOptionSource(load, "GroupRatio", ratio_setting.GroupRatio2JSONString())
			if err != nil {
				return err
			}
			ratios := map[string]float64{}
			if err := adtyUnmarshalObject(ratioRaw, &ratios); err != nil {
				return err
			}
			if _, exists := ratios[id]; !exists {
				ratios[id] = 1
			}
			ratioBytes, err := common.Marshal(ratios)
			if err != nil {
				return err
			}
			usableRaw, err := adtyGroupOptionSource(load, "UserUsableGroups", setting.UserUsableGroups2JSONString())
			if err != nil {
				return err
			}
			usable := map[string]string{}
			if err := adtyUnmarshalObject(usableRaw, &usable); err != nil {
				return err
			}
			usableDesc := desc
			if usableDesc == "" {
				usableDesc = name
			}
			usable[id] = usableDesc
			usableBytes, err := common.Marshal(usable)
			if err != nil {
				return err
			}
			optionValues = map[string]string{
				"GroupRatio":       string(ratioBytes),
				"UserUsableGroups": string(usableBytes),
			}
			if hasOptionTable {
				if err := SaveOptionsTx(tx, optionValues); err != nil {
					return err
				}
			}
			created = row
			return nil
		})
		if err == nil {
			common.OptionMapRWMutex.Lock()
			if common.OptionMap == nil {
				common.OptionMap = make(map[string]string)
			}
			common.OptionMapRWMutex.Unlock()
			for _, key := range []string{"GroupRatio", "UserUsableGroups"} {
				if value, ok := optionValues[key]; ok {
					if updateErr := updateOptionMap(key, value); updateErr != nil {
						common.SysError(common.LogText("update option map after group create (%s): %s", key, updateErr.Error()))
					}
				}
			}
			InvalidatePricingCache()
			return created, nil
		}
		if !isAdtyUniqueViolation(err) {
			return nil, err
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errAdtyGroupIDExhausted
	}
	return nil, lastErr
}

// UpdateAdtyGroupTexts 只改显示名和说明，ID 不变。英文名必填，其余语言可空（显示时回退英文）。
func UpdateAdtyGroupTexts(id string, names, descs AdtyLangText) (*AdtyGroup, error) {
	names, descs, err := normalizeAdtyGroupTexts(names, descs)
	if err != nil {
		return nil, err
	}
	group, err := GetAdtyGroup(id)
	if err != nil {
		return nil, err
	}
	group.Names = names
	group.Descs = descs
	if err := DB.Save(group).Error; err != nil {
		return nil, err
	}
	InvalidatePricingCache()
	return group, nil
}

// ListAdtyGroups 按创建时间倒序返回分组；includeDeleted 为真时带上软删除的行。
func ListAdtyGroups(includeDeleted bool) ([]AdtyGroup, error) {
	var groups []AdtyGroup
	query := DB
	if includeDeleted {
		query = query.Unscoped()
	}
	err := query.Order("created_at DESC, created_at_nanos DESC, id ASC").Find(&groups).Error
	return groups, err
}

// GetAdtyGroup 取一个未删除的分组。
func GetAdtyGroup(id string) (*AdtyGroup, error) {
	var groups []AdtyGroup
	if err := DB.Where("id = ?", id).Limit(1).Find(&groups).Error; err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return nil, ErrAdtyGroupNotFound
	}
	return &groups[0], nil
}

// ActiveAdtyGroupIDs 返回未删除分组的 ID 集合，保存设置时按它校验。
func ActiveAdtyGroupIDs() (map[string]struct{}, error) {
	return ActiveAdtyGroupIDsTx(DB, false)
}

// ActiveAdtyGroupIDsTx returns active (non-deleted) group IDs inside tx,
// optionally locking live rows in ascending ID order.
func ActiveAdtyGroupIDsTx(tx *gorm.DB, lock bool) (map[string]struct{}, error) {
	if tx == nil {
		tx = DB
	}
	hasGroupTable, err := AdtyTableExists(tx, &AdtyGroup{})
	if err != nil {
		return nil, err
	}
	if !hasGroupTable {
		return map[string]struct{}{}, nil
	}
	q := tx
	if lock {
		q = lockForUpdate(q)
	}
	var groups []AdtyGroup
	if err := q.Select("id").Order("id ASC").Find(&groups).Error; err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		out[g.ID] = struct{}{}
	}
	return out, nil
}

// lockLiveAdtyGroupsTx 按 ID 顺序锁住还在的分组行，避免删除和迁移互相死锁。
func lockLiveAdtyGroupsTx(tx *gorm.DB, ids ...string) error {
	sorted := append([]string(nil), ids...)
	slices.Sort(sorted)
	seen := map[string]struct{}{}
	for _, id := range sorted {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		var rows []AdtyGroup
		if err := lockForUpdate(tx).Where("id = ?", id).Limit(1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrAdtyGroupNotFound
		}
	}
	return nil
}

// lockAssignableAdtyGroupsTx 在把分组写到用户、密钥或渠道上时调用。
// 显式拒绝保留分组 "auto" 与 "all"；当 adty_groups 表存在且已有活跃分组时，
// 查不到活跃记录的分组 ID 返回 ErrAdtyGroupNotFound。已经软删除的分组同样拒绝。
func lockAssignableAdtyGroupsTx(tx *gorm.DB, ids []string) error {
	sorted := append([]string(nil), ids...)
	slices.Sort(sorted)
	seen := map[string]struct{}{}
	unique := make([]string, 0, len(sorted))
	for _, id := range sorted {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if IsReservedAdtyGroupID(id) {
			return common.NewMessage("Group {{group}} is reserved and cannot be used", map[string]any{"group": strings.ToLower(id)})
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	// 还没建分组表的库没有可锁定的行，旧名字照旧放行。
	if len(unique) == 0 || tx == nil {
		return nil
	}
	hasGroupTable, err := AdtyTableExists(tx, &AdtyGroup{})
	if err != nil {
		return err
	}
	if !hasGroupTable {
		return nil
	}
	var activeCount int64
	if err := tx.Model(&AdtyGroup{}).Count(&activeCount).Error; err != nil {
		return err
	}
	hasActiveGroups := activeCount > 0
	for _, id := range unique {
		var rows []AdtyGroup
		if err := lockForUpdate(tx.Unscoped()).Where("id = ?", id).Limit(1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			if hasActiveGroups {
				return ErrAdtyGroupNotFound
			}
			continue
		}
		if rows[0].DeletedAt.Valid {
			return ErrAdtyGroupNotFound
		}
	}
	return nil
}

// PreLockAdtyGroupRowAllowDeletedTx acquires the FOR UPDATE lock on one
// adty_groups row before locking users, reporting whether the row exists and
// is soft-deleted so callers can allow keeping an unchanged legacy group while
// rejecting transitions onto a soft-deleted group without reversing lock order.
func PreLockAdtyGroupRowAllowDeletedTx(tx *gorm.DB, id string) (bool, error) {
	return preLockAdtyGroupRowAllowDeletedTx(tx, id)
}

func preLockAdtyGroupRowAllowDeletedTx(tx *gorm.DB, id string) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" || tx == nil {
		return false, nil
	}
	hasGroupTable, err := AdtyTableExists(tx, &AdtyGroup{})
	if err != nil {
		return false, err
	}
	if !hasGroupTable {
		return false, nil
	}
	var rows []AdtyGroup
	if err := lockForUpdate(tx.Unscoped()).Where("id = ?", id).Limit(1).Find(&rows).Error; err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, nil
	}
	return rows[0].DeletedAt.Valid, nil
}

// PreLockAdtyGroupsTx locks assignable adty_groups rows in sorted order so callers
// that subsequently lock users/channels preserve the canonical adty_groups -> users lock order.
func PreLockAdtyGroupsTx(tx *gorm.DB, ids ...string) error {
	return lockAssignableAdtyGroupsTx(tx, ids)
}

// LockActiveAdtyGroupsTx locks every requested adty_groups row in sorted order and
// requires each group ID to exist and remain active (not soft-deleted).
func LockActiveAdtyGroupsTx(tx *gorm.DB, ids []string) (string, error) {
	if tx == nil || len(ids) == 0 {
		return "", nil
	}
	sorted := append([]string(nil), ids...)
	slices.Sort(sorted)
	seen := map[string]struct{}{}
	for _, id := range sorted {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		var rows []AdtyGroup
		if err := lockForUpdate(tx.Unscoped()).Where("id = ?", id).Limit(1).Find(&rows).Error; err != nil {
			return "", err
		}
		if len(rows) == 0 || rows[0].DeletedAt.Valid {
			return id, ErrAdtyGroupNotFound
		}
	}
	return "", nil
}

func adtyFillLangs(text string) AdtyLangText {
	out := make(AdtyLangText, len(adtyOfficialContentLangs))
	for _, lang := range adtyOfficialContentLangs {
		out[lang] = text
	}
	return out
}

// ValidateAdtyGroupTexts 在读库前检查英文名不为空。
func ValidateAdtyGroupTexts(names, descs AdtyLangText) error {
	_, _, err := normalizeAdtyGroupTexts(names, descs)
	return err
}

// normalizeAdtyGroupTexts 去掉首尾空白，仅保留正式语言（zh-CN 与 en）；英文名必须有。
func normalizeAdtyGroupTexts(names, descs AdtyLangText) (AdtyLangText, AdtyLangText, error) {
	outNames := make(AdtyLangText, len(adtyOfficialContentLangs))
	outDescs := make(AdtyLangText, len(adtyOfficialContentLangs))
	for _, lang := range adtyOfficialContentLangs {
		outNames[lang] = strings.TrimSpace(names[lang])
		outDescs[lang] = strings.TrimSpace(descs[lang])
	}
	if outNames["en"] == "" {
		return nil, nil, ErrAdtyGroupTextRequired
	}
	return outNames, outDescs, nil
}

func adtySeedableGroupID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || utf8.RuneCountInString(id) > adtyGroupIDMaxLen {
		return false
	}
	_, skip := adtySkippedSeedGroupIDs[id]
	return !skip
}

func adtyStripGroupPrefix(key string) string {
	key = strings.TrimSpace(key)
	if after, ok := strings.CutPrefix(key, "+:"); ok {
		return strings.TrimSpace(after)
	}
	if after, ok := strings.CutPrefix(key, "-:"); ok {
		return strings.TrimSpace(after)
	}
	return key
}

// IsAdtyUniqueViolation reports a unique-index conflict from a supported database.
func IsAdtyUniqueViolation(err error) bool {
	return isAdtyUniqueViolation(err)
}

func isAdtyUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return true
	}
	text := err.Error()
	return strings.Contains(text, "UNIQUE constraint failed") || strings.Contains(text, "duplicate key")
}
