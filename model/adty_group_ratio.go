package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"slices"
	"strings"
)

// SyncActiveAdtyGroupsToOptions 幂等同步所有未删除的 adty_groups 到 options.GroupRatio 与
// options.UserUsableGroups（缺项补默认倍率 1 与分组名），同时清除已软删除的分组键，
// 持久化后刷新内存设置与定价缓存。
func SyncActiveAdtyGroupsToOptions() error {
	if DB == nil {
		return nil
	}
	hasGroupTable, err := AdtyTableExists(DB, &AdtyGroup{})
	if err != nil {
		return err
	}
	if !hasGroupTable {
		return nil
	}
	adtyGroupConfigMu.Lock()
	defer adtyGroupConfigMu.Unlock()
	var optionValues map[string]string
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := preLockAdtyGroupOptionsTx(tx, []string{"GroupRatio", "UserUsableGroups"}); err != nil {
			return err
		}
		var allGroups []AdtyGroup
		if err := tx.Unscoped().Order("id ASC").Find(&allGroups).Error; err != nil {
			return err
		}
		if len(allGroups) == 0 {
			return nil
		}
		activeGroups := make([]AdtyGroup, 0, len(allGroups))
		deletedSet := make(map[string]struct{})
		for _, g := range allGroups {
			id := strings.TrimSpace(g.ID)
			if id == "" || id == "auto" {
				continue
			}
			if g.Deleted() {
				deletedSet[id] = struct{}{}
				continue
			}
			activeGroups = append(activeGroups, g)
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
		ratioChanged := false
		for _, g := range activeGroups {
			id := strings.TrimSpace(g.ID)
			if _, exists := ratios[id]; !exists {
				ratios[id] = 1
				ratioChanged = true
			}
		}
		for id := range deletedSet {
			if _, exists := ratios[id]; exists {
				delete(ratios, id)
				ratioChanged = true
			}
		}

		usableRaw, err := adtyGroupOptionSource(load, "UserUsableGroups", setting.UserUsableGroups2JSONString())
		if err != nil {
			return err
		}
		usable := map[string]string{}
		if err := adtyUnmarshalObject(usableRaw, &usable); err != nil {
			return err
		}
		usableChanged := false
		for _, g := range activeGroups {
			id := strings.TrimSpace(g.ID)
			if existing, exists := usable[id]; !exists || strings.TrimSpace(existing) == "" {
				usable[id] = g.DisplayName()
				usableChanged = true
			}
		}
		for id := range deletedSet {
			if _, exists := usable[id]; exists {
				delete(usable, id)
				usableChanged = true
			}
		}

		if !ratioChanged && !usableChanged {
			return nil
		}
		optionValues = map[string]string{}
		if ratioChanged {
			ratioBytes, err := common.Marshal(ratios)
			if err != nil {
				return err
			}
			optionValues["GroupRatio"] = string(ratioBytes)
		}
		if usableChanged {
			usableBytes, err := common.Marshal(usable)
			if err != nil {
				return err
			}
			optionValues["UserUsableGroups"] = string(usableBytes)
		}
		if hasOptionTable && len(optionValues) > 0 {
			if err := SaveOptionsTx(tx, optionValues); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(optionValues) == 0 {
		return nil
	}
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMapRWMutex.Unlock()
	for _, key := range []string{"GroupRatio", "UserUsableGroups"} {
		if value, ok := optionValues[key]; ok {
			if updateErr := updateOptionMap(key, value); updateErr != nil {
				common.SysError(common.LogText("update option map after sync active adty groups (%s): %s", key, updateErr.Error()))
			}
		}
	}
	InvalidatePricingCache()
	return nil
}

// loadAdtyGroupOptionTx 锁住这一行配置再读。没有这一行时返回空串，调用方改用当前内存。
func loadAdtyGroupOptionTx(tx *gorm.DB, key string) (string, error) {
	var rows []Option
	if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", key).Limit(1).Find(&rows).Error; err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", nil
	}
	return rows[0].Value, nil
}

func adtyGroupOptionSource(load func(string) (string, error), key, memory string) (string, error) {
	if load == nil {
		return memory, nil
	}
	raw, err := load(key)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(raw) == "" {
		return memory, nil
	}
	return raw, nil
}

// adtyGroupOptionsWithout 返回去掉这个分组以后、内容有变化的分组配置（键 → 新的 JSON）。
// load 返回数据库里锁住的当前值。有行就以它为准，避免用删除开始前的内存快照盖掉后写入的倍率。
func adtyGroupOptionsWithout(id string, load func(string) (string, error)) (map[string]string, error) {
	values := map[string]string{}
	put := func(key string, changed bool, value any) error {
		if !changed {
			return nil
		}
		raw, err := common.Marshal(value)
		if err != nil {
			return err
		}
		values[key] = string(raw)
		return nil
	}

	ratioRaw, err := adtyGroupOptionSource(load, "GroupRatio", ratio_setting.GroupRatio2JSONString())
	if err != nil {
		return nil, err
	}
	ratios := map[string]float64{}
	if err := adtyUnmarshalObject(ratioRaw, &ratios); err != nil {
		return nil, err
	}
	_, had := ratios[id]
	delete(ratios, id)
	if err := put("GroupRatio", had, ratios); err != nil {
		return nil, err
	}

	usableRaw, err := adtyGroupOptionSource(load, "UserUsableGroups", setting.UserUsableGroups2JSONString())
	if err != nil {
		return nil, err
	}
	usable := map[string]string{}
	if err := adtyUnmarshalObject(usableRaw, &usable); err != nil {
		return nil, err
	}
	_, had = usable[id]
	delete(usable, id)
	if err := put("UserUsableGroups", had, usable); err != nil {
		return nil, err
	}

	topupRaw, err := adtyGroupOptionSource(load, "TopupGroupRatio", common.TopupGroupRatio2JSONString())
	if err != nil {
		return nil, err
	}
	topup := map[string]float64{}
	if err := adtyUnmarshalObject(topupRaw, &topup); err != nil {
		return nil, err
	}
	_, had = topup[id]
	delete(topup, id)
	if err := put("TopupGroupRatio", had, topup); err != nil {
		return nil, err
	}

	groupRaw, err := adtyGroupOptionSource(load, "GroupGroupRatio", ratio_setting.GroupGroupRatio2JSONString())
	if err != nil {
		return nil, err
	}
	nested := map[string]map[string]float64{}
	if err := adtyUnmarshalObject(groupRaw, &nested); err != nil {
		return nil, err
	}
	_, had = nested[id]
	delete(nested, id)
	for _, inner := range nested {
		if _, ok := inner[id]; ok {
			delete(inner, id)
			had = true
		}
	}
	if err := put("GroupGroupRatio", had, nested); err != nil {
		return nil, err
	}

	autoRaw, err := adtyGroupOptionSource(load, "AutoGroups", setting.AutoGroups2JsonString())
	if err != nil {
		return nil, err
	}
	auto := []string{}
	if err := adtyUnmarshalObject(autoRaw, &auto); err != nil {
		return nil, err
	}
	if err := put("AutoGroups", slices.Contains(auto, id), slices.DeleteFunc(slices.Clone(auto), func(group string) bool { return group == id })); err != nil {
		return nil, err
	}

	specialMemory := ""
	if spec := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup; spec != nil {
		specialMemory = spec.MarshalJSONString()
	}
	specialRaw, err := adtyGroupOptionSource(load, "group_ratio_setting.group_special_usable_group", specialMemory)
	if err != nil {
		return nil, err
	}
	special := map[string]map[string]string{}
	if err := adtyUnmarshalObject(specialRaw, &special); err != nil {
		return nil, err
	}
	_, had = special[id]
	delete(special, id)
	for owner, inner := range special {
		next := map[string]string{}
		for key, desc := range inner {
			if adtyStripGroupPrefix(key) == id {
				had = true
				continue
			}
			next[key] = desc
		}
		special[owner] = next
	}
	if err := put("group_ratio_setting.group_special_usable_group", had, special); err != nil {
		return nil, err
	}

	limitRaw, err := adtyGroupOptionSource(load, "ModelRequestRateLimitGroup", setting.ModelRequestRateLimitGroup2JSONString())
	if err != nil {
		return nil, err
	}
	limits := map[string][2]int{}
	if err := adtyUnmarshalObject(limitRaw, &limits); err != nil {
		return nil, err
	}
	_, had = limits[id]
	delete(limits, id)
	if err := put("ModelRequestRateLimitGroup", had, limits); err != nil {
		return nil, err
	}

	common.OptionMapRWMutex.RLock()
	gmaMemory := common.OptionMap[AdtyGroupModelAllowOption]
	common.OptionMapRWMutex.RUnlock()
	gmaRaw, err := adtyGroupOptionSource(load, AdtyGroupModelAllowOption, gmaMemory)
	if err != nil {
		return nil, err
	}
	gma := map[string][]string{}
	if err := adtyUnmarshalObject(gmaRaw, &gma); err != nil {
		return nil, err
	}
	_, had = gma[id]
	delete(gma, id)
	if err := put(AdtyGroupModelAllowOption, had, gma); err != nil {
		return nil, err
	}
	return values, nil
}

// adtyGroupOptionsMigrated 在分组迁移时把 GroupModelAllow 里的源分组模型白名单并入目标分组并删掉源分组。
func adtyGroupOptionsMigrated(fromID, toID string, load func(string) (string, error)) (map[string]string, error) {
	values := map[string]string{}
	common.OptionMapRWMutex.RLock()
	gmaMemory := common.OptionMap[AdtyGroupModelAllowOption]
	common.OptionMapRWMutex.RUnlock()
	gmaRaw, err := adtyGroupOptionSource(load, AdtyGroupModelAllowOption, gmaMemory)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(gmaRaw) == "" {
		return values, nil
	}
	gma := map[string][]string{}
	if err := adtyUnmarshalObject(gmaRaw, &gma); err != nil {
		return nil, err
	}
	fromModels, ok := gma[fromID]
	if !ok {
		return values, nil
	}
	// R9-033: Empty slice toID: [] means unrestricted; treat identically to !hasTo.
	if toModels, hasTo := gma[toID]; hasTo && len(toModels) > 0 {
		merged := make([]string, 0, len(toModels)+len(fromModels))
		for _, item := range toModels {
			item = strings.TrimSpace(item)
			if item != "" && !slices.Contains(merged, item) {
				merged = append(merged, item)
			}
		}
		for _, item := range fromModels {
			item = strings.TrimSpace(item)
			if item != "" && !slices.Contains(merged, item) {
				merged = append(merged, item)
			}
		}
		gma[toID] = merged
	}
	delete(gma, fromID)
	raw, err := common.Marshal(gma)
	if err != nil {
		return nil, err
	}
	values[AdtyGroupModelAllowOption] = string(raw)
	return values, nil
}

// ValidateAdtyGroupModelAllowSchema 校验 GroupModelAllow 的值结构：空串表示清空，
// 非空必须是「分组 ID → 非空模型名数组」的 JSON 对象，拒绝非对象、非数组、空数组元素或非字符串元素。
func ValidateAdtyGroupModelAllowSchema(raw string) (map[string][]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var generic any
	if err := common.UnmarshalJsonStr(raw, &generic); err != nil {
		return nil, common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": AdtyGroupModelAllowOption})
	}
	object, ok := generic.(map[string]any)
	if !ok || object == nil {
		return nil, common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": AdtyGroupModelAllowOption})
	}
	out := make(map[string][]string, len(object))
	for groupID, rawModels := range object {
		trimmedID := strings.TrimSpace(groupID)
		if trimmedID == "" || trimmedID != groupID {
			return nil, common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": AdtyGroupModelAllowOption})
		}
		items, ok := rawModels.([]any)
		if !ok || rawModels == nil {
			return nil, common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": AdtyGroupModelAllowOption})
		}
		models := make([]string, 0, len(items))
		for _, item := range items {
			name, ok := item.(string)
			if !ok || strings.TrimSpace(name) == "" {
				return nil, common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": AdtyGroupModelAllowOption})
			}
			models = append(models, strings.TrimSpace(name))
		}
		out[trimmedID] = models
	}
	return out, nil
}

// BeforeSave 在持久化 options 表前守住 GroupModelAllow 的结构与活动分组引用，防止非法值覆盖已有配置。
func (option *Option) BeforeSave(tx *gorm.DB) error {
	if option != nil && option.Key == "console_setting.uptime_kuma_groups" && option.Value != "" {
		return validateAdtyProbeModelAssignments(tx.Session(&gorm.Session{NewDB: true}), option.Value)
	}
	if option == nil || option.Key != AdtyGroupModelAllowOption {
		return nil
	}
	parsed, err := ValidateAdtyGroupModelAllowSchema(option.Value)
	if err != nil {
		return err
	}
	if len(parsed) == 0 {
		return nil
	}
	for id := range parsed {
		if id == "auto" {
			return common.NewMessage("Group auto cannot be used in {{key}}", map[string]any{"key": AdtyGroupModelAllowOption})
		}
	}
	if tx == nil {
		return nil
	}
	hasGroupTable, err := AdtyTableExists(tx, &AdtyGroup{})
	if err != nil {
		return err
	}
	if !hasGroupTable {
		return nil
	}
	var total int64
	if err := tx.Model(&AdtyGroup{}).Count(&total).Error; err != nil {
		return err
	}
	if total == 0 {
		return nil
	}
	var ids []string
	if err := tx.Model(&AdtyGroup{}).Pluck("id", &ids).Error; err != nil {
		return err
	}
	active := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		active[id] = struct{}{}
	}
	for id := range parsed {
		if _, ok := active[id]; !ok {
			return common.NewMessage("Unknown group ID {{id}} in {{key}}", map[string]any{"id": id, "key": AdtyGroupModelAllowOption})
		}
	}
	return nil
}
