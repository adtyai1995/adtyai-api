package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/samber/lo"
	"gorm.io/gorm"
	"maps"
	"slices"
	"strings"
	"sync"
)

func (channel *Channel) Save() error {
	if err := channel.ValidateParamOverride(); err != nil {
		return err
	}
	return DB.Save(channel).Error
}

// multiKeyManagementBase is the key list and key states an administrator action was prepared from.
type multiKeyManagementBase struct {
	key  string
	info ChannelInfo
}

func newMultiKeyManagementBase(key string, info ChannelInfo) *multiKeyManagementBase {
	info.MultiKeyStatusList = maps.Clone(info.MultiKeyStatusList)
	info.MultiKeyDisabledReason = maps.Clone(info.MultiKeyDisabledReason)
	info.MultiKeyDisabledTime = maps.Clone(info.MultiKeyDisabledTime)
	return &multiKeyManagementBase{key: key, info: info}
}

// matches reports whether the stored key list and key states are still the ones the action started
// from. The rotation cursor is deliberately left out: it moves with traffic and decides nothing here.
func (b *multiKeyManagementBase) matches(key string, info ChannelInfo) bool {
	return b.key == key &&
		b.info.IsMultiKey == info.IsMultiKey &&
		b.info.MultiKeySize == info.MultiKeySize &&
		b.info.MultiKeyMode == info.MultiKeyMode &&
		maps.Equal(b.info.MultiKeyStatusList, info.MultiKeyStatusList) &&
		maps.Equal(b.info.MultiKeyDisabledReason, info.MultiKeyDisabledReason) &&
		maps.Equal(b.info.MultiKeyDisabledTime, info.MultiKeyDisabledTime)
}

// SaveMultiKeyManagement persists a multi-key administrator action. It writes
// the key list, key-status JSON, and channel status only. used_quota and
// balance are left alone so a settlement that committed after this request
// read the row is not replaced by that old snapshot.
//
// The action was prepared from the channel as it was loaded by GetChannelById. Under the row lock the
// stored key list and key states are compared with that snapshot, and the save is refused with
// ErrChannelChangedConcurrently when another request (possibly on another replica, which the
// in-process polling lock does not order) changed them in between. Writing the old snapshot back
// would restore a deleted key or re-enable a disabled one.
func (channel *Channel) SaveMultiKeyManagement() error {
	if channel.Id == 0 {
		return errors.New("channel ID is 0")
	}
	if channel.multiKeyBase == nil {
		return errors.New("multi-key management needs a channel loaded with its keys")
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked Channel
		if err := lockForUpdate(tx).First(&locked, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		// The controller authorized the loaded channel. Recheck the permission
		// boundary in case a plugin was attached on a different replica.
		if channel.RequiresTaskPluginBind() != locked.RequiresTaskPluginBind() || !channel.multiKeyBase.matches(locked.Key, locked.ChannelInfo) {
			return ErrChannelChangedConcurrently
		}
		// R7-20: Derive effective status from the locked authoritative row so a
		// stale pre-transaction snapshot can never revive a manually disabled channel.
		keys := locked.GetKeys()
		if channel.Key != "" {
			keys = channel.GetKeys()
		}
		hasAvailable := hasEnabledMultiKey(keys, channel.ChannelInfo.MultiKeyStatusList)
		effectiveStatus := locked.Status
		otherInfo := locked.GetOtherInfo()
		if !hasAvailable {
			if locked.Status == common.ChannelStatusEnabled {
				effectiveStatus = common.ChannelStatusManuallyDisabled
				otherInfo["status_reason"] = ChannelStatusReasonAllKeysDisabled
				otherInfo["status_time"] = common.GetTimestamp()
			}
		} else if (locked.Status == common.ChannelStatusAutoDisabled || locked.Status == common.ChannelStatusManuallyDisabled) &&
			otherInfo["status_reason"] == ChannelStatusReasonAllKeysDisabled {
			if len(locked.GetGroups()) == 0 {
				return ErrChannelNoGroup
			}
			effectiveStatus = common.ChannelStatusEnabled
			delete(otherInfo, "status_reason")
			otherInfo["status_time"] = common.GetTimestamp()
		}
		if effectiveStatus == common.ChannelStatusEnabled && len(locked.GetGroups()) == 0 {
			return ErrChannelNoGroup
		}
		locked.SetOtherInfo(otherInfo)
		updates := map[string]any{
			"status":       effectiveStatus,
			"other_info":   locked.OtherInfo,
			"channel_info": channel.ChannelInfo,
		}
		if channel.Key != "" {
			updates["key"] = channel.Key
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Updates(updates).Error; err != nil {
			return err
		}
		channel.Status = effectiveStatus
		channel.OtherInfo = locked.OtherInfo
		if err := tx.First(&locked, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		return locked.UpdateAbilities(tx)
	})
	if err != nil {
		return err
	}
	// What was just written is the new starting point if this object is saved again.
	savedKey := channel.multiKeyBase.key
	if channel.Key != "" {
		savedKey = channel.Key
	}
	channel.multiKeyBase = newMultiKeyManagementBase(savedKey, channel.ChannelInfo)
	return nil
}

func BatchInsertChannels(channels []Channel) error {
	if len(channels) == 0 {
		return nil
	}
	for i := range channels {
		if err := channels[i].ValidateParamOverride(); err != nil {
			return err
		}
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var allGroups []string
		for i := range channels {
			channels[i].NormalizeGroup()
			groups := channels[i].GetGroups()
			if len(groups) == 0 && (channels[i].Status == 0 || channels[i].Status == common.ChannelStatusEnabled) {
				return ErrChannelNoGroup
			}
			allGroups = append(allGroups, groups...)
		}
		if len(allGroups) > 0 {
			if err := lockAssignableAdtyGroupsTx(tx, allGroups); err != nil {
				return err
			}
		}

		for _, chunk := range lo.Chunk(channels, 50) {
			if err := tx.Create(&chunk).Error; err != nil {
				return err
			}
			for _, channel_ := range chunk {
				if err := channel_.AddAbilities(tx); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func BatchDeleteChannels(ids []int) (int64, error) {
	uniqueIDs := make([]int, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	if len(uniqueIDs) == 0 {
		return 0, nil
	}
	slices.Sort(uniqueIDs)
	uniqueIDs = slices.Compact(uniqueIDs)
	var deletedCount int64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		// R7-P1-04: Pre-lock existing channels strictly in id ASC order before deleting
		// channels and abilities to eliminate AB-BA deadlocks with status/tag/group writes.
		lockedIDs := make([]int, 0, len(uniqueIDs))
		for _, chunk := range lo.Chunk(uniqueIDs, 200) {
			var locked []Channel
			if err := lockForUpdate(tx).Select("id").Where("id IN ?", chunk).Order("id ASC").Find(&locked).Error; err != nil {
				return err
			}
			for _, ch := range locked {
				lockedIDs = append(lockedIDs, ch.Id)
			}
		}
		for _, chunk := range lo.Chunk(lockedIDs, 200) {
			if err := tx.Where("channel_id in (?)", chunk).Delete(&Ability{}).Error; err != nil {
				return err
			}
			result := tx.Where("id in (?)", chunk).Delete(&Channel{})
			if result.Error != nil {
				return result.Error
			}
			deletedCount += result.RowsAffected
		}
		return nil
	}); err != nil {
		return 0, err
	}
	for _, id := range uniqueIDs {
		channelPollingCursors.Delete(id)
	}
	return deletedCount, nil
}

func (channel *Channel) Insert() error {
	if err := channel.ValidateParamOverride(); err != nil {
		return err
	}
	channel.NormalizeGroup()
	groups := channel.GetGroups()
	if len(groups) == 0 && (channel.Status == 0 || channel.Status == common.ChannelStatusEnabled) {
		return ErrChannelNoGroup
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockAssignableAdtyGroupsTx(tx, groups); err != nil {
			return err
		}
		if err := tx.Create(channel).Error; err != nil {
			return err
		}
		return channel.AddAbilities(tx)
	})
}

func (channel *Channel) Update() error {
	return channel.UpdateWithClearFlags(false, false, false)
}

func (channel *Channel) UpdateWithClearFlags(clearModels, clearOther, clearSupplyCost bool) error {
	if err := channel.ValidateParamOverride(); err != nil {
		return err
	}
	// If this is a multi-key channel, recalculate MultiKeySize based on the current key list to avoid inconsistency after editing keys
	if channel.ChannelInfo.IsMultiKey {
		var keyStr string
		if channel.Key != "" {
			keyStr = channel.Key
		} else {
			// If key is not provided, read the existing key from the database
			if existing, err := GetChannelById(channel.Id, true); err == nil {
				keyStr = existing.Key
			}
		}
		// Parse the key list (supports newline separation or JSON array)
		keys := []string{}
		if keyStr != "" {
			trimmed := strings.TrimSpace(keyStr)
			if strings.HasPrefix(trimmed, "[") {
				var arr []json.RawMessage
				if err := common.Unmarshal([]byte(trimmed), &arr); err == nil {
					keys = make([]string, len(arr))
					for i, v := range arr {
						keys[i] = string(v)
					}
				}
			}
			if len(keys) == 0 { // fallback to newline split
				keys = strings.Split(strings.Trim(keyStr, "\n"), "\n")
			}
		}
		channel.ChannelInfo.MultiKeySize = len(keys)
		// Clean up status data that exceeds the new key count to prevent index out of range
		if channel.ChannelInfo.MultiKeyStatusList != nil {
			for idx := range channel.ChannelInfo.MultiKeyStatusList {
				if idx >= channel.ChannelInfo.MultiKeySize {
					delete(channel.ChannelInfo.MultiKeyStatusList, idx)
				}
			}
		}
	}
	rawGroupProvided := channel.Group != ""
	channel.NormalizeGroup()
	if rawGroupProvided && len(channel.GetGroups()) == 0 {
		return ErrChannelNoGroup
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockAssignableAdtyGroupsTx(tx, channel.GetGroups()); err != nil {
			return err
		}
		var existing Channel
		if err := lockForUpdate(tx).First(&existing, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		effectiveGroups := channel.GetGroups()
		if len(effectiveGroups) == 0 && !rawGroupProvided {
			effectiveGroups = existing.GetGroups()
		}
		effectiveStatus := existing.Status
		if channel.Status != 0 {
			if channel.Status != common.ChannelStatusEnabled &&
				channel.Status != common.ChannelStatusManuallyDisabled &&
				channel.Status != common.ChannelStatusAutoDisabled {
				return common.NewMessage("Invalid parameters")
			}
			effectiveStatus = channel.Status
		}
		if effectiveStatus == common.ChannelStatusEnabled && len(effectiveGroups) == 0 {
			return ErrChannelNoGroup
		}
		if err := tx.Model(channel).Omit(
			"used_quota",
			"balance",
			"balance_updated_time",
			"created_time",
			"test_time",
			"response_time",
		).Updates(channel).Error; err != nil {
			return err
		}
		clearUpdates := make(map[string]any, 3)
		if clearSupplyCost && channel.SupplyCostMultiplier == nil {
			clearUpdates["supply_cost_multiplier"] = nil
		}
		if clearModels && channel.Models == "" {
			clearUpdates["models"] = ""
		}
		if clearOther && channel.Other == "" {
			clearUpdates["other"] = ""
		}
		if len(clearUpdates) > 0 {
			if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Updates(clearUpdates).Error; err != nil {
				return err
			}
		}
		if err := tx.First(channel, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		return channel.UpdateAbilities(tx)
	})
}

func (channel *Channel) UpdateResponseTime(responseTime int64) {
	err := DB.Model(&Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
		"test_time":     common.GetTimestamp(),
		"response_time": int(responseTime),
	}).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update response time: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) UpdateBalance(balance float64) {
	err := DB.Model(&Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
		"balance_updated_time": common.GetTimestamp(),
		"balance":              balance,
	}).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update balance: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) Delete() error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(channel).Error; err != nil {
			return err
		}
		return tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	})
	if err != nil {
		return err
	}
	channelPollingCursors.Delete(channel.Id)
	return nil
}

const channelPollingLockSlots = 256

var channelStatusLock sync.Mutex

// channelPollingLocks uses fixed striped mutexes to bound memory usage regardless
// of channel creation/deletion churn while preserving per-channel serialization.
var channelPollingLocks [channelPollingLockSlots]sync.Mutex

// GetChannelPollingLock returns the striped mutex for the given channel ID.
func GetChannelPollingLock(channelId int) *sync.Mutex {
	return &channelPollingLocks[uint(channelId)%channelPollingLockSlots]
}

// CleanupChannelPollingLocks removes stale polling cursors for channels that no longer exist.
func CleanupChannelPollingLocks() {
	var activeChannelIds []int
	if err := DB.Model(&Channel{}).Pluck("id", &activeChannelIds).Error; err != nil {
		return
	}

	activeChannelSet := make(map[int]struct{}, len(activeChannelIds))
	for _, id := range activeChannelIds {
		activeChannelSet[id] = struct{}{}
	}

	channelPollingCursors.Range(func(key, _ any) bool {
		if channelId, ok := key.(int); ok {
			if _, alive := activeChannelSet[channelId]; !alive {
				channelPollingCursors.Delete(channelId)
			}
		}
		return true
	})
}

func handlerMultiKeyUpdate(channel *Channel, usingKey string, status int, reason string) {
	keys := channel.GetKeys()
	if len(keys) == 0 {
		channel.Status = status
	} else {
		keyIndex := -1
		for i, key := range keys {
			if key == usingKey {
				keyIndex = i
				break
			}
		}
		if keyIndex < 0 {
			if usingKey != "" {
				common.SysLog(common.LogText("failed to update multi-key status: channel_id=%d, using key not found", channel.Id))
				return
			}
			// 渠道级启用时，如果一把密钥都不可用，渠道会重新进路由却立刻报 no enabled keys。
			// 管理员打开渠道，就把密钥禁用标记清掉，让选路能拿到密钥。已经有可用密钥时保留各密钥自己的禁用状态。
			if status == common.ChannelStatusEnabled && !hasEnabledMultiKey(keys, channel.ChannelInfo.MultiKeyStatusList) {
				channel.ChannelInfo.MultiKeyStatusList = map[int]int{}
				channel.ChannelInfo.MultiKeyDisabledTime = map[int]int64{}
				channel.ChannelInfo.MultiKeyDisabledReason = map[int]string{}
			}
			channel.Status = status
			info := channel.GetOtherInfo()
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			return
		}
		if channel.ChannelInfo.MultiKeyStatusList == nil {
			channel.ChannelInfo.MultiKeyStatusList = make(map[int]int)
		}
		if status == common.ChannelStatusEnabled {
			delete(channel.ChannelInfo.MultiKeyStatusList, keyIndex)
		} else {
			channel.ChannelInfo.MultiKeyStatusList[keyIndex] = status
			if channel.ChannelInfo.MultiKeyDisabledReason == nil {
				channel.ChannelInfo.MultiKeyDisabledReason = make(map[int]string)
			}
			if channel.ChannelInfo.MultiKeyDisabledTime == nil {
				channel.ChannelInfo.MultiKeyDisabledTime = make(map[int]int64)
			}
			channel.ChannelInfo.MultiKeyDisabledReason[keyIndex] = reason
			channel.ChannelInfo.MultiKeyDisabledTime[keyIndex] = common.GetTimestamp()
		}
		if !hasEnabledMultiKey(keys, channel.ChannelInfo.MultiKeyStatusList) {
			channel.Status = common.ChannelStatusAutoDisabled
			info := channel.GetOtherInfo()
			info["status_reason"] = ChannelStatusReasonAllKeysDisabled
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
		} else if status == common.ChannelStatusEnabled {
			channel.Status = common.ChannelStatusEnabled
		}
	}
}

func hasEnabledMultiKey(keys []string, statusList map[int]int) bool {
	for i := range keys {
		if statusList == nil {
			return true
		}
		status, ok := statusList[i]
		if !ok || status == common.ChannelStatusEnabled {
			return true
		}
	}
	return false
}

// ErrChannelNoGroup is returned when attempting to enable a channel that has no assigned groups.
var ErrChannelNoGroup = common.NewMessage("Cannot enable a channel without any group")

// ErrChannelChangedConcurrently is returned when a multi-key action was prepared from a snapshot of the
// channel that another request (possibly on another replica) has since changed. Nothing is written.
var ErrChannelChangedConcurrently = common.NewMessage("The channel was changed by another request. Refresh and try again.")

func UpdateChannelStatus(channelId int, usingKey string, status int, reason string) bool {
	changed, _ := UpdateChannelStatusWithError(channelId, usingKey, status, reason)
	return changed
}

func UpdateChannelStatusWithError(channelId int, usingKey string, status int, reason string) (bool, error) {
	if common.MemoryCacheEnabled {
		channelStatusLock.Lock()
		defer channelStatusLock.Unlock()
	}

	// ChannelInfo stores both multi-key status and the polling cursor. Hold the
	// same per-channel lock from the first read through persistence so neither
	// writer can save a stale JSON snapshot over the other.
	pollingLock := GetChannelPollingLock(channelId)
	pollingLock.Lock()
	defer pollingLock.Unlock()

	refreshNeeded := false
	defer func() {
		// A periodic reload may have observed the old row after the early
		// cache update. Invalidate again after both persistence stages.
		if refreshNeeded {
			_ = RefreshChannelCache()
		}
	}()
	var channel *Channel
	var changed bool
	txErr := DB.Transaction(func(tx *gorm.DB) error {
		var locked Channel
		if err := lockForUpdate(tx).First(&locked, "id = ?", channelId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		channel = &locked
		if status == common.ChannelStatusEnabled && len(channel.GetGroups()) == 0 {
			return ErrChannelNoGroup
		}
		// Check the stored row too, since this node's cache may be stale.
		if status == common.ChannelStatusAutoDisabled && channel.Status == common.ChannelStatusManuallyDisabled {
			// Refresh from the stored row so auto-probe cannot reopen it.
			refreshNeeded = common.MemoryCacheEnabled
			return nil
		}
		// A manual channel operation must replace the exhaustion reason even
		// when the status value is already manually disabled.
		overridesKeyExhaustion := channel.ChannelInfo.IsMultiKey && usingKey == "" &&
			status == common.ChannelStatusManuallyDisabled && reason != ChannelStatusReasonAllKeysDisabled &&
			channel.GetOtherInfo()["status_reason"] == ChannelStatusReasonAllKeysDisabled
		multiKeyTargetNeedsUpdate := false
		if channel.ChannelInfo.IsMultiKey {
			keys := channel.GetKeys()
			if usingKey != "" {
				for i, key := range keys {
					if key == usingKey {
						curStatus := common.ChannelStatusEnabled
						if channel.ChannelInfo.MultiKeyStatusList != nil {
							if s, ok := channel.ChannelInfo.MultiKeyStatusList[i]; ok && s != 0 {
								curStatus = s
							}
						}
						multiKeyTargetNeedsUpdate = curStatus != status
						break
					}
				}
			} else if status == common.ChannelStatusEnabled && !hasEnabledMultiKey(keys, channel.ChannelInfo.MultiKeyStatusList) {
				multiKeyTargetNeedsUpdate = true
			}
		}
		if channel.Status == status && !overridesKeyExhaustion && !multiKeyTargetNeedsUpdate {
			return nil
		}

		shouldUpdateAbilities := false
		if channel.ChannelInfo.IsMultiKey {
			beforeStatus := channel.Status
			handlerMultiKeyUpdate(channel, usingKey, status, reason)
			if beforeStatus != channel.Status {
				shouldUpdateAbilities = true
			}
		} else {
			info := channel.GetOtherInfo()
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			channel.Status = status
			shouldUpdateAbilities = true
		}
		updates := map[string]any{
			"status":     channel.Status,
			"other_info": channel.OtherInfo,
		}
		if channel.ChannelInfo.IsMultiKey {
			updates["channel_info"] = channel.ChannelInfo
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Updates(updates).Error; err != nil {
			return err
		}
		if shouldUpdateAbilities {
			if err := tx.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", channel.Status == common.ChannelStatusEnabled).Error; err != nil {
				return err
			}
		}
		changed = true
		refreshNeeded = true
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, ErrChannelNoGroup) {
			return false, txErr
		}
		common.SysLog(common.LogText("failed to update channel status: channel_id=%d, status=%d, error=%v", channelId, status, txErr))
		return false, txErr
	}
	if !changed || channel == nil {
		if channel != nil && common.MemoryCacheEnabled {
			if channelCache, _ := CacheGetChannel(channelId); channelCache == nil || channelCache.Status != channel.Status {
				refreshNeeded = true
			}
		}
		return false, nil
	}
	if common.MemoryCacheEnabled {
		CacheUpdateChannel(channel)
		if channel.Status != common.ChannelStatusEnabled {
			CacheUpdateChannelStatus(channelId, channel.Status)
		}
	}
	return true, nil
}

// BatchUpdateChannelsStatus updates multiple channels' status in a single DB
// transaction (sorted by ID to prevent lock-order deadlocks) and refreshes the
// channel cache once instead of per-channel.
func BatchUpdateChannelsStatus(ids []int, status int, reason string) ([]int, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	uniqueIDs := make([]int, 0, len(ids))
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return nil, nil
	}
	slices.Sort(uniqueIDs)

	if common.MemoryCacheEnabled {
		channelStatusLock.Lock()
		defer channelStatusLock.Unlock()
	}

	var changedIDs []int
	txErr := DB.Transaction(func(tx *gorm.DB) error {
		var channels []Channel
		if err := lockForUpdate(tx).Where("id IN ?", uniqueIDs).Order("id ASC").Find(&channels).Error; err != nil {
			return err
		}
		if status == common.ChannelStatusEnabled {
			for i := range channels {
				if len(channels[i].GetGroups()) == 0 {
					return ErrChannelNoGroup
				}
			}
		}
		now := common.GetTimestamp()
		for i := range channels {
			ch := &channels[i]
			overridesKeyExhaustion := ch.ChannelInfo.IsMultiKey &&
				status == common.ChannelStatusManuallyDisabled && reason != ChannelStatusReasonAllKeysDisabled &&
				ch.GetOtherInfo()["status_reason"] == ChannelStatusReasonAllKeysDisabled
			multiKeyTargetNeedsUpdate := ch.ChannelInfo.IsMultiKey &&
				status == common.ChannelStatusEnabled && !hasEnabledMultiKey(ch.GetKeys(), ch.ChannelInfo.MultiKeyStatusList)
			if ch.Status == status && !overridesKeyExhaustion && !multiKeyTargetNeedsUpdate {
				continue
			}
			shouldUpdateAbilities := false
			if ch.ChannelInfo.IsMultiKey {
				beforeStatus := ch.Status
				handlerMultiKeyUpdate(ch, "", status, reason)
				if beforeStatus != ch.Status {
					shouldUpdateAbilities = true
				}
			} else {
				info := ch.GetOtherInfo()
				info["status_reason"] = reason
				info["status_time"] = now
				ch.SetOtherInfo(info)
				ch.Status = status
				shouldUpdateAbilities = true
			}
			updates := map[string]any{
				"status":     ch.Status,
				"other_info": ch.OtherInfo,
			}
			if ch.ChannelInfo.IsMultiKey {
				updates["channel_info"] = ch.ChannelInfo
			}
			if err := tx.Model(&Channel{}).Where("id = ?", ch.Id).Updates(updates).Error; err != nil {
				return err
			}
			if shouldUpdateAbilities {
				if err := tx.Model(&Ability{}).Where("channel_id = ?", ch.Id).Select("enabled").Update("enabled", ch.Status == common.ChannelStatusEnabled).Error; err != nil {
					return err
				}
			}
			changedIDs = append(changedIDs, ch.Id)
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if len(changedIDs) > 0 {
		_ = RefreshChannelCache()
	}
	return changedIDs, nil
}

func EnableChannelByTag(tag string) error {
	defer func() { _ = RefreshChannelCache() }()
	return DB.Transaction(func(tx *gorm.DB) error {
		// R7-20: Lock matching channels inside one transaction and update both
		// channels and abilities by locked channel IDs to prevent tag race drift.
		var channels []Channel
		if err := lockForUpdate(tx).Where("tag = ?", tag).Order("id ASC").Find(&channels).Error; err != nil {
			return err
		}
		for i := range channels {
			if len(channels[i].GetGroups()) == 0 {
				return ErrChannelNoGroup
			}
		}
		for i := range channels {
			ch := &channels[i]
			if ch.ChannelInfo.IsMultiKey {
				handlerMultiKeyUpdate(ch, "", common.ChannelStatusEnabled, "manual tag operation")
			} else {
				info := ch.GetOtherInfo()
				info["status_reason"] = "manual tag operation"
				info["status_time"] = common.GetTimestamp()
				ch.SetOtherInfo(info)
				ch.Status = common.ChannelStatusEnabled
			}
			updates := map[string]any{
				"status":     ch.Status,
				"other_info": ch.OtherInfo,
			}
			if ch.ChannelInfo.IsMultiKey {
				updates["channel_info"] = ch.ChannelInfo
			}
			if err := tx.Model(&Channel{}).Where("id = ?", ch.Id).Updates(updates).Error; err != nil {
				return err
			}
			if err := tx.Model(&Ability{}).Where("channel_id = ?", ch.Id).Select("enabled").Update("enabled", ch.Status == common.ChannelStatusEnabled).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func DisableChannelByTag(tag string) error {
	// Explicit tag-level disable also cancels automatic restoration for
	// channels that were already disabled because all keys were unavailable.
	defer func() { _ = RefreshChannelCache() }()
	return DB.Transaction(func(tx *gorm.DB) error {
		// R7-20: Atomically lock channels by tag and disable both channels and abilities
		// by locked channel IDs in the same transaction.
		var channels []Channel
		if err := lockForUpdate(tx).Where("tag = ?", tag).Order("id ASC").Find(&channels).Error; err != nil {
			return err
		}
		for i := range channels {
			ch := &channels[i]
			if ch.ChannelInfo.IsMultiKey {
				handlerMultiKeyUpdate(ch, "", common.ChannelStatusManuallyDisabled, "manual tag operation")
			} else {
				info := ch.GetOtherInfo()
				info["status_reason"] = "manual tag operation"
				info["status_time"] = common.GetTimestamp()
				ch.SetOtherInfo(info)
				ch.Status = common.ChannelStatusManuallyDisabled
			}
			updates := map[string]any{
				"status":     ch.Status,
				"other_info": ch.OtherInfo,
			}
			if ch.ChannelInfo.IsMultiKey {
				updates["channel_info"] = ch.ChannelInfo
			}
			if err := tx.Model(&Channel{}).Where("id = ?", ch.Id).Updates(updates).Error; err != nil {
				return err
			}
			if err := tx.Model(&Ability{}).Where("channel_id = ?", ch.Id).Select("enabled").Update("enabled", false).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func EditChannelByTag(tag string, newTag *string, modelMapping *string, models *string, group *string, paramOverride *string, headerOverride *string) error {
	if err := (&Channel{ParamOverride: paramOverride}).ValidateParamOverride(); err != nil {
		return err
	}
	updateData := Channel{}
	shouldReCreateAbilities := false
	// 如果 newTag 不为空且不等于 tag，则更新 tag
	if newTag != nil && *newTag != tag {
		updateData.Tag = newTag
	}
	if modelMapping != nil {
		updateData.ModelMapping = modelMapping
	}
	if models != nil && *models != "" {
		shouldReCreateAbilities = true
		updateData.Models = *models
	}
	var normalizedGroups []string
	if group != nil {
		tmp := Channel{Group: *group}
		tmp.NormalizeGroup()
		normalizedGroups = tmp.GetGroups()
		if *group != "" && len(normalizedGroups) == 0 {
			return ErrChannelNoGroup
		}
		if len(normalizedGroups) > 0 {
			shouldReCreateAbilities = true
			updateData.Group = tmp.Group
		}
	}
	if paramOverride != nil {
		updateData.ParamOverride = paramOverride
	}
	if headerOverride != nil {
		updateData.HeaderOverride = headerOverride
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		if len(normalizedGroups) > 0 {
			if err := lockAssignableAdtyGroupsTx(tx, normalizedGroups); err != nil {
				return err
			}
		}
		var lockedChannels []Channel
		if err := lockForUpdate(tx).Select("id").Where("tag = ?", tag).Order("id ASC").Find(&lockedChannels).Error; err != nil {
			return err
		}
		channelIDs := make([]int, 0, len(lockedChannels))
		for _, ch := range lockedChannels {
			channelIDs = append(channelIDs, ch.Id)
		}
		if len(channelIDs) == 0 {
			return nil
		}
		if err := tx.Model(&Channel{}).Where("id IN ?", channelIDs).Updates(&updateData).Error; err != nil {
			return err
		}
		if !shouldReCreateAbilities {
			return updateAbilityByChannelIDs(tx, channelIDs, newTag)
		}
		var channels []*Channel
		if err := tx.Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
			return err
		}
		for _, channel := range channels {
			if err := channel.UpdateAbilities(tx); err != nil {
				return fmt.Errorf("failed to update abilities: channel_id=%d, tag=%s: %w", channel.Id, channel.GetTag(), err)
			}
		}
		return nil
	})
}

func UpdateChannelUsedQuota(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeChannelUsedQuota, id, quota)
		return
	}
	updateChannelUsedQuota(id, quota)
}

func updateChannelUsedQuota(id int, quota int) error {
	err := DB.Model(&Channel{}).Where("id = ?", id).Update("used_quota", gorm.Expr("used_quota + ?", quota)).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update channel used quota: channel_id=%d, delta_quota=%d, error=%v", id, quota, err))
	}
	return err
}

func DeleteDisabledChannel() (int64, error) {
	var rows int64
	var deletedIDs []int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var locked []Channel
		if err := lockForUpdate(tx).Select("id").
			Where("status = ? OR status = ?", common.ChannelStatusAutoDisabled, common.ChannelStatusManuallyDisabled).
			Order("id ASC").
			Find(&locked).Error; err != nil {
			return err
		}
		if len(locked) == 0 {
			return nil
		}
		ids := make([]int, 0, len(locked))
		for _, ch := range locked {
			ids = append(ids, ch.Id)
		}
		if err := tx.Where("channel_id IN ?", ids).Delete(&Ability{}).Error; err != nil {
			return err
		}
		result := tx.Where("id IN ?", ids).Delete(&Channel{})
		rows = result.RowsAffected
		deletedIDs = ids
		return result.Error
	})
	if err == nil {
		for _, id := range deletedIDs {
			channelPollingCursors.Delete(id)
		}
	}
	return rows, err
}

func BatchSetChannelTag(ids []int, tag *string) error {
	if len(ids) == 0 {
		return nil
	}
	// 渠道行和能力表必须在同一个事务里读到刚写上的标签。用全局 DB 再查一次
	// 会落到另一条连接，读到提交前的旧标签，能力表就和渠道行分开了。
	return DB.Transaction(func(tx *gorm.DB) error {
		var locked []Channel
		if err := lockForUpdate(tx).Select("id").Where("id IN ?", ids).Order("id ASC").Find(&locked).Error; err != nil {
			return err
		}
		if len(locked) == 0 {
			return nil
		}
		lockedIDs := make([]int, 0, len(locked))
		for _, ch := range locked {
			lockedIDs = append(lockedIDs, ch.Id)
		}
		if err := tx.Model(&Channel{}).Where("id IN ?", lockedIDs).Update("tag", tag).Error; err != nil {
			return err
		}
		var channels []*Channel
		if err := tx.Where("id IN ?", lockedIDs).Order("id ASC").Find(&channels).Error; err != nil {
			return err
		}
		for _, channel := range channels {
			if err := channel.UpdateAbilities(tx); err != nil {
				return err
			}
		}
		return nil
	})
}
