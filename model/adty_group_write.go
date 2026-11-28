package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"slices"
	"strings"
	"sync"
)

// CountAdtyGroupRefs 统计还在使用这个分组的用户、密钥、渠道和分站。
func CountAdtyGroupRefs(id string) (AdtyGroupRefs, error) {
	return countAdtyGroupRefs(DB, id)
}

// CountAdtyGroupRefsBatch 一次性统计多个分组的用户、密钥、渠道和分站引用数，消除列表 N+1 查询。
func CountAdtyGroupRefsBatch(ids []string) (map[string]AdtyGroupRefs, error) {
	return countAdtyGroupRefsBatch(DB, ids)
}

func countAdtyGroupRefsBatch(db *gorm.DB, ids []string) (map[string]AdtyGroupRefs, error) {
	out := make(map[string]AdtyGroupRefs, len(ids))
	if db == nil || len(ids) == 0 {
		return out, nil
	}
	wanted := make(map[string]struct{}, len(ids))
	uniqueIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, exists := wanted[id]; exists {
			continue
		}
		wanted[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
		out[id] = AdtyGroupRefs{}
	}

	// 1. Users grouped by group column.
	var userCounts []struct {
		Group string `gorm:"column:grp"`
		Total int64  `gorm:"column:total"`
	}
	if err := db.Model(&User{}).
		Select(commonGroupCol+" AS grp, COUNT(*) AS total").
		Where(commonGroupCol+" IN ?", uniqueIDs).
		Group(commonGroupCol).
		Scan(&userCounts).Error; err != nil {
		return nil, err
	}
	for _, row := range userCounts {
		if refs, ok := out[row.Group]; ok {
			refs.Users = row.Total
			out[row.Group] = refs
		}
	}

	// 2. Tokens: single-group tokens via GROUP BY, plus multi-group auto_groups tokens deduplicated once per row.
	var tokenSimpleCounts []struct {
		Group string `gorm:"column:grp"`
		Total int64  `gorm:"column:total"`
	}
	if err := db.Model(&Token{}).
		Select(commonGroupCol+" AS grp, COUNT(*) AS total").
		Where(commonGroupCol+" IN ? AND (auto_groups = '' OR auto_groups IS NULL)", uniqueIDs).
		Group(commonGroupCol).
		Scan(&tokenSimpleCounts).Error; err != nil {
		return nil, err
	}
	for _, row := range tokenSimpleCounts {
		if refs, ok := out[row.Group]; ok {
			refs.Tokens += row.Total
			out[row.Group] = refs
		}
	}
	var autoTokens []Token
	if err := db.Select("id", commonGroupCol, "auto_groups").
		Where("auto_groups <> ''").
		Find(&autoTokens).Error; err != nil {
		return nil, err
	}
	for _, token := range autoTokens {
		seen := make(map[string]struct{}, 4)
		if _, ok := wanted[token.Group]; ok {
			seen[token.Group] = struct{}{}
		}
		if groups, err := token.GetAutoGroups(); err == nil {
			for _, g := range groups {
				if _, ok := wanted[g]; ok {
					seen[g] = struct{}{}
				}
			}
		}
		for g := range seen {
			refs := out[g]
			refs.Tokens++
			out[g] = refs
		}
	}

	// 3. Channels: single scan of id and group column.
	var channels []Channel
	if err := db.Select("id", commonGroupCol).Find(&channels).Error; err != nil {
		return nil, err
	}
	for _, ch := range channels {
		seen := make(map[string]struct{}, 4)
		for _, g := range ch.GetGroups() {
			if _, ok := wanted[g]; ok {
				if _, dup := seen[g]; !dup {
					seen[g] = struct{}{}
					refs := out[g]
					refs.Channels++
					out[g] = refs
				}
			}
		}
	}

	// 4. Sites: single scan of active/non-closed sites with allowed_groups.
	hasSiteTable, err := AdtyTableExists(db, &AdtySite{})
	if err != nil {
		return nil, err
	}
	if hasSiteTable {
		var sites []AdtySite
		if err := db.Select("id", "allowed_groups").
			Where("allowed_groups <> '' AND status NOT IN (?, ?)", AdtySiteStatusClosed, AdtySiteStatusDeleting).
			Find(&sites).Error; err != nil {
			return nil, err
		}
		for _, site := range sites {
			groups, parseErr := parseAdtySiteAllowedGroups(site.AllowedGroups)
			if parseErr != nil {
				continue
			}
			seen := make(map[string]struct{}, len(groups))
			for _, g := range groups {
				if _, ok := wanted[g]; ok {
					if _, dup := seen[g]; !dup {
						seen[g] = struct{}{}
						refs := out[g]
						refs.Sites++
						out[g] = refs
					}
				}
			}
		}
	}
	return out, nil
}

func countAdtyGroupRefs(db *gorm.DB, id string) (AdtyGroupRefs, error) {
	var refs AdtyGroupRefs
	var err error
	refs.Users, err = countAdtyUserRefs(db, id)
	if err != nil {
		return refs, err
	}
	refs.Tokens, err = countAdtyTokenRefs(db, id)
	if err != nil {
		return refs, err
	}
	refs.Channels, err = countAdtyChannelRefs(db, id)
	if err != nil {
		return refs, err
	}
	refs.Sites, err = countAdtySiteRefs(db, id)
	return refs, err
}

func countAdtySiteRefs(db *gorm.DB, id string) (int64, error) {
	if db == nil {
		return 0, nil
	}
	hasSiteTable, err := AdtyTableExists(db, &AdtySite{})
	if err != nil {
		return 0, err
	}
	if !hasSiteTable {
		return 0, nil
	}
	var sites []AdtySite
	if err := db.Select("id", "allowed_groups").
		Where("allowed_groups <> '' AND status NOT IN (?, ?)", AdtySiteStatusClosed, AdtySiteStatusDeleting).
		Find(&sites).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, site := range sites {
		groups, err := parseAdtySiteAllowedGroups(site.AllowedGroups)
		if err != nil {
			continue
		}
		if slices.Contains(groups, id) {
			count++
		}
	}
	return count, nil
}

func parseAdtySiteAllowedGroups(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var groups []string
	if strings.HasPrefix(raw, "[") {
		if err := common.UnmarshalJsonStr(raw, &groups); err != nil {
			return nil, err
		}
	} else if err := common.UnmarshalJsonStr(raw, &groups); err != nil {
		// Fallback for legacy comma-separated allowed_groups values.
		groups = strings.Split(raw, ",")
	}
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		group = strings.TrimSpace(group)
		if group == "" || slices.Contains(out, group) {
			continue
		}
		out = append(out, group)
	}
	return out, nil
}

func replaceAdtyGroupInSlice(groups []string, fromID, toID string) []string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		if group == fromID {
			group = toID
		}
		if group == "" || slices.Contains(out, group) {
			continue
		}
		out = append(out, group)
	}
	return out
}

func countAdtyUserRefs(db *gorm.DB, id string) (int64, error) {
	var count int64
	err := db.Model(&User{}).Where(commonGroupCol+" = ?", id).Count(&count).Error
	return count, err
}

func adtyIsPostgresDB(db *gorm.DB) bool {
	return db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres"
}

func countAdtyTokenRefs(db *gorm.DB, id string) (int64, error) {
	if adtyIsPostgresDB(db) {
		var count int64
		// 空字符串不能转 jsonb。分组列和自动分组同时命中时，这一行只计一次。
		err := db.Model(&Token{}).Where(
			`(`+commonGroupCol+` = ? OR (auto_groups <> '' AND jsonb_exists(auto_groups::jsonb, ?)))`,
			id, id,
		).Count(&count).Error
		return count, err
	}
	var tokens []Token
	if err := db.Select("id", commonGroupCol, "auto_groups").
		Where(commonGroupCol+" = ? OR auto_groups <> ''", id).Find(&tokens).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, token := range tokens {
		if token.Group == id {
			count++
			continue
		}
		groups, err := token.GetAutoGroups()
		if err == nil && slices.Contains(groups, id) {
			count++
		}
	}
	return count, nil
}

func countAdtyChannelRefs(db *gorm.DB, id string) (int64, error) {
	if adtyIsPostgresDB(db) {
		var count int64
		// 和 Channel.GetGroups 一样：先去掉首尾逗号，再按逗号拆开后精确匹配。group_2 不能命中 group_20。
		query := `EXISTS (
		SELECT 1
		FROM unnest(string_to_array(trim(both ',' from channels.` + commonGroupCol + `), ',')) AS part
		WHERE btrim(part) = ?
	)`
		err := db.Model(&Channel{}).Where(query, id).Count(&count).Error
		return count, err
	}
	var channels []Channel
	if err := db.Select("id", commonGroupCol).Find(&channels).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, ch := range channels {
		if slices.Contains(ch.GetGroups(), id) {
			count++
		}
	}
	return count, nil
}

var ErrAdtyGroupSameTarget = errors.New("adty group migrate target equals source")

// MigrateAdtyGroup 在一个事务里把用户、密钥（分组和自动分组）、渠道、分站 allowed_groups 和 GroupModelAllow 从 fromID 改到 toID，
// 渠道的 abilities 跟着重建。软删除的用户和密钥也一起改，免得恢复后指向不存在的分组。
// 历史计费快照（RequestPriceSnapshot 等）保持原样不改。
// 提交后刷新受影响用户的分组缓存、密钥缓存、渠道缓存、分站缓存与内存配置。
func MigrateAdtyGroup(fromID, toID string) (AdtyGroupRefs, error) {
	var moved AdtyGroupRefs
	if fromID == toID {
		return moved, ErrAdtyGroupSameTarget
	}
	if _, err := GetAdtyGroup(fromID); err != nil {
		return moved, err
	}
	if _, err := GetAdtyGroup(toID); err != nil {
		return moved, err
	}
	adtyGroupConfigMu.Lock()
	defer adtyGroupConfigMu.Unlock()
	affectedUsers := map[int]struct{}{}
	var optionValues map[string]string
	var siteChanged bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		// R9-008: Pre-lock options (sorted) BEFORE adty_groups -> adty_sites to match
		// UpdateOptionWithAudit canonical lock order and prevent 40P01 deadlocks.
		if err := preLockAdtyGroupOptionsTx(tx, []string{AdtyGroupModelAllowOption}); err != nil {
			return err
		}
		if err := lockLiveAdtyGroupsTx(tx, fromID, toID); err != nil {
			return err
		}
		hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
		if err != nil {
			return err
		}
		if hasSiteTable {
			var sites []AdtySite
			if err := lockForUpdate(tx).Select("id", "status", "allowed_groups").
				Where("allowed_groups <> '' AND status <> ?", AdtySiteStatusDeleting).
				Order("id").Find(&sites).Error; err != nil {
				return err
			}
			for _, site := range sites {
				groups, err := parseAdtySiteAllowedGroups(site.AllowedGroups)
				if err != nil || !slices.Contains(groups, fromID) {
					continue
				}
				next := replaceAdtyGroupInSlice(groups, fromID, toID)
				raw, err := common.Marshal(next)
				if err != nil {
					return err
				}
				if err := tx.Model(&AdtySite{}).Where("id = ?", site.Id).Update("allowed_groups", string(raw)).Error; err != nil {
					return err
				}
				siteChanged = true
				if site.Status != AdtySiteStatusClosed && site.Status != AdtySiteStatusDeleting {
					moved.Sites++
				}
			}
		}
		lastUserID := 0
		for {
			var users []User
			if err := lockForUpdate(tx.Unscoped()).Select("id").
				Where(commonGroupCol+" = ? AND id > ?", fromID, lastUserID).
				Order("id ASC").Limit(adtyGroupUserBatchSize).Find(&users).Error; err != nil {
				return err
			}
			if len(users) == 0 {
				break
			}
			ids := make([]int, 0, len(users))
			for _, user := range users {
				ids = append(ids, user.Id)
				affectedUsers[user.Id] = struct{}{}
			}
			lastUserID = users[len(users)-1].Id
			if err := tx.Unscoped().Model(&User{}).Where("id IN ?", ids).Update(commonGroupCol, toID).Error; err != nil {
				return err
			}
			moved.Users += int64(len(ids))
			if len(users) < adtyGroupUserBatchSize {
				break
			}
		}

		var tokens []Token
		tokenQuery := lockForUpdate(tx.Unscoped()).Select("id", "user_id", commonKeyCol, commonGroupCol, "auto_groups")
		if adtyIsPostgresDB(tx) {
			tokenQuery = tokenQuery.Where(`(`+commonGroupCol+` = ? OR (auto_groups <> '' AND jsonb_exists(auto_groups::jsonb, ?)))`, fromID, fromID)
		} else {
			tokenQuery = tokenQuery.Where(commonGroupCol+` = ? OR auto_groups <> ''`, fromID)
		}
		if err := tokenQuery.Order("id").Find(&tokens).Error; err != nil {
			return err
		}
		if err := invalidateTokensCache(tokens); err != nil {
			return err
		}
		for _, token := range tokens {
			updates := map[string]any{}
			if token.Group == fromID {
				updates[commonGroupCol] = toID
			}
			groups, err := token.GetAutoGroups()
			if err != nil {
				return err
			}
			if slices.Contains(groups, fromID) {
				next := replaceAdtyGroupInSlice(groups, fromID, toID)
				if err := token.SetAutoGroups(next); err != nil {
					return err
				}
				updates["auto_groups"] = token.AutoGroups
			}
			if len(updates) == 0 {
				continue
			}
			if err := tx.Unscoped().Model(&Token{}).Where("id = ?", token.Id).Updates(updates).Error; err != nil {
				return err
			}
			affectedUsers[token.UserId] = struct{}{}
			moved.Tokens++
		}

		var channels []Channel
		channelLike := "%" + escapeAdtySQLLikeRaw(fromID) + "%"
		if err := lockForUpdate(tx).Select("id", "models", "status", commonGroupCol, "priority", "weight", "tag").
			Where(commonGroupCol+" = ? OR "+commonGroupCol+" LIKE ? ESCAPE '!'", fromID, channelLike).
			Order("id").Find(&channels).Error; err != nil {
			return err
		}
		for _, channel := range channels {
			groups := channel.GetGroups()
			if !slices.Contains(groups, fromID) {
				continue
			}
			next := replaceAdtyGroupInSlice(groups, fromID, toID)
			channel.Group = strings.Join(next, ",")
			if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Update(commonGroupCol, channel.Group).Error; err != nil {
				return err
			}
			if err := channel.UpdateAbilities(tx); err != nil {
				return err
			}
			moved.Channels++
		}

		hasOptionTable, err := AdtyTableExists(tx, &Option{})
		if err != nil {
			return err
		}
		if hasOptionTable {
			var err error
			optionValues, err = adtyGroupOptionsMigrated(fromID, toID, func(key string) (string, error) {
				return loadAdtyGroupOptionTx(tx, key)
			})
			if err != nil {
				return err
			}
			if err := SaveOptionsTx(tx, optionValues); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return AdtyGroupRefs{}, err
	}
	for key, value := range optionValues {
		if err := updateOptionMap(key, value); err != nil {
			common.SysError(common.LogText("update option map after group migrate (%s): %s", key, err.Error()))
		}
	}
	if siteChanged && AdtyOnSiteGroupConfigChanged != nil {
		AdtyOnSiteGroupConfigChanged()
	}
	invalidateAdtyGroupAffectedUsers(affectedUsers, true, "group migrate")
	if moved.Channels > 0 {
		_ = RefreshChannelCache()
	}
	InvalidatePricingCache()
	return moved, nil
}

// DeleteAdtyGroup 软删除任意未删除分组（含 default），只要系统里还剩下至少 1 个其他未删除分组。
// 同一个事务里清理渠道（若分组清空则手动禁用并删空 abilities）、分站 allowed_groups、用户默认分组、
// 全部 8 个分组配置项并软删除分组行；不改 tokens（避免静默重绑到不同倍率分组）。
// 提交后同步内存配置并刷新用户、渠道、定价与分站缓存。
func DeleteAdtyGroup(id string) error {
	if _, err := GetAdtyGroup(id); err != nil {
		return err
	}
	adtyGroupConfigMu.Lock()
	defer adtyGroupConfigMu.Unlock()
	var values map[string]string
	var channelsChanged bool
	affectedUsers := map[int]struct{}{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		// R9-008: Pre-lock all active group option keys in sorted order BEFORE
		// adty_groups -> adty_sites -> users -> channels.
		if err := preLockAdtyGroupOptionsTx(tx, adtyGroupOptionKeysSorted); err != nil {
			return err
		}
		activeIDs, err := ActiveAdtyGroupIDsTx(tx, true)
		if err != nil {
			return err
		}
		if _, exists := activeIDs[id]; !exists {
			return ErrAdtyGroupNotFound
		}
		if len(activeIDs) <= 1 {
			return common.NewMessage("At least one active group must remain")
		}
		hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
		if err != nil {
			return err
		}
		if hasSiteTable {
			var sites []AdtySite
			if err := lockForUpdate(tx).Select("id", "status", "allowed_groups").
				Where("allowed_groups <> ''").
				Order("id").Find(&sites).Error; err != nil {
				return err
			}
			type siteAllowUpdate struct {
				id      int
				encoded string
			}
			pendingUpdates := make([]siteAllowUpdate, 0)
			for _, site := range sites {
				groups, err := parseAdtySiteAllowedGroups(site.AllowedGroups)
				if err != nil || !slices.Contains(groups, id) {
					continue
				}
				next := slices.DeleteFunc(slices.Clone(groups), func(group string) bool { return group == id })
				if len(next) == 0 {
					if site.Status != AdtySiteStatusClosed && site.Status != AdtySiteStatusDeleting {
						return common.NewMessage("This group is the only allowed group for an active reseller site. Update the site's allowed groups first")
					}
					pendingUpdates = append(pendingUpdates, siteAllowUpdate{id: site.Id, encoded: "[]"})
					continue
				}
				raw, err := common.Marshal(next)
				if err != nil {
					return err
				}
				pendingUpdates = append(pendingUpdates, siteAllowUpdate{id: site.Id, encoded: string(raw)})
			}
			for _, upd := range pendingUpdates {
				if err := tx.Model(&AdtySite{}).Where("id = ?", upd.id).Update("allowed_groups", upd.encoded).Error; err != nil {
					return err
				}
			}
		}
		hasUserTable, err := AdtyTableExists(tx, &User{})
		if err != nil {
			return err
		}
		if hasUserTable {
			lastUserID := 0
			for {
				var users []User
				if err := lockForUpdate(tx.Unscoped()).Select("id").
					Where(AdtyGroupColumn()+" = ? AND id > ?", id, lastUserID).
					Order("id ASC").Limit(adtyGroupUserBatchSize).Find(&users).Error; err != nil {
					return err
				}
				if len(users) == 0 {
					break
				}
				ids := make([]int, 0, len(users))
				for _, user := range users {
					ids = append(ids, user.Id)
					affectedUsers[user.Id] = struct{}{}
				}
				lastUserID = users[len(users)-1].Id
				if err := tx.Unscoped().Model(&User{}).Where("id IN ?", ids).Update(AdtyGroupColumn(), "").Error; err != nil {
					return err
				}
				if len(users) < adtyGroupUserBatchSize {
					break
				}
			}
		}
		// Keep tokens untouched so existing API keys are never silently rebound to another group.
		hasChannelTable, err := AdtyTableExists(tx, &Channel{})
		if err != nil {
			return err
		}
		if hasChannelTable {
			hasAbilityTable, err := AdtyTableExists(tx, &Ability{})
			if err != nil {
				return err
			}
			var channels []Channel
			channelLike := "%" + escapeAdtySQLLikeRaw(id) + "%"
			if err := lockForUpdate(tx).Select("id", "models", "status", commonGroupCol, "priority", "weight", "tag").
				Where(commonGroupCol+" = ? OR "+commonGroupCol+" LIKE ? ESCAPE '!'", id, channelLike).
				Order("id").Find(&channels).Error; err != nil {
				return err
			}
			for _, channel := range channels {
				groups := channel.GetGroups()
				if !slices.Contains(groups, id) {
					continue
				}
				next := make([]string, 0, len(groups))
				for _, g := range groups {
					g = strings.TrimSpace(g)
					if g == "" || g == id || slices.Contains(next, g) {
						continue
					}
					next = append(next, g)
				}
				if len(next) == 0 {
					if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
						commonGroupCol: "",
						"status":       common.ChannelStatusManuallyDisabled,
					}).Error; err != nil {
						return err
					}
					if hasAbilityTable {
						if err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error; err != nil {
							return err
						}
					}
				} else {
					channel.Group = strings.Join(next, ",")
					if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Update(commonGroupCol, channel.Group).Error; err != nil {
						return err
					}
					if hasAbilityTable {
						if err := channel.UpdateAbilities(tx); err != nil {
							return err
						}
					}
				}
				channelsChanged = true
			}
		}
		values, err = adtyGroupOptionsWithout(id, func(key string) (string, error) {
			return loadAdtyGroupOptionTx(tx, key)
		})
		if err != nil {
			return err
		}
		hasOptionTable, err := AdtyTableExists(tx, &Option{})
		if err != nil {
			return err
		}
		hasModelProbeTable, err := AdtyTableExists(tx, &AdtyModelProbe{})
		if err != nil {
			return err
		}
		if hasModelProbeTable {
			if err := tx.Where("group_id = ?", id).Delete(&AdtyModelProbe{}).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("id = ?", id).Delete(&AdtyGroup{}).Error; err != nil {
			return err
		}
		if hasOptionTable {
			if err := SaveOptionsTx(tx, values); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMapRWMutex.Unlock()
	for key, value := range values {
		if err := updateOptionMap(key, value); err != nil {
			common.SysError(common.LogText("update option map after group delete (%s): %s", key, err.Error()))
		}
	}
	ratio_setting.InvalidateExposedDataCache()
	invalidateAdtyGroupAffectedUsers(affectedUsers, false, "group delete")
	if channelsChanged {
		_ = RefreshChannelCache()
	}
	InvalidatePricingCache()
	if AdtyOnSiteGroupConfigChanged != nil {
		AdtyOnSiteGroupConfigChanged()
	}
	return nil
}

func invalidateAdtyGroupAffectedUsers(affectedUsers map[int]struct{}, includeTokens bool, contextLabel string) {
	if len(affectedUsers) == 0 {
		return
	}
	sem := make(chan struct{}, adtyGroupCacheWorkers)
	var wg sync.WaitGroup
	for userID := range affectedUsers {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if err := RefreshUserGroupCache(userID); err != nil {
				common.SysError(common.LogText("refresh user group cache after %s: %s", contextLabel, err.Error()))
			}
			if includeTokens {
				if err := InvalidateUserTokensCache(userID); err != nil {
					common.SysError(common.LogText("invalidate token cache after %s: %s", contextLabel, err.Error()))
				}
			}
		})
	}
	wg.Wait()
}
