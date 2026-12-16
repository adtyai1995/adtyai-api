package model

import (
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func IsChannelEnabledForGroupModel(group string, modelName string, channelID int) bool {
	if group == "" || modelName == "" || channelID <= 0 {
		return false
	}
	if !common.MemoryCacheEnabled {
		return isChannelEnabledForGroupModelDB(group, modelName, channelID)
	}

	normalized := ratio_setting.RoutingMatchModelName(modelName)

	snap := loadChannelCacheSnapshot()
	if snap != nil && snap.invalid {
		return isChannelEnabledForGroupModelDB(group, modelName, channelID)
	}
	if snap == nil || snap.group2model2channels == nil {
		return false
	}
	if ch := snap.channelsIDM[channelID]; ch == nil || ch.Status != common.ChannelStatusEnabled || ch.ValidateRoutingConfiguration() != nil {
		return false
	}

	if isChannelIDInList(snap.group2model2channels[group][modelName], channelID) {
		return true
	}
	if normalized != "" && normalized != modelName {
		return isChannelIDInList(snap.group2model2channels[group][normalized], channelID)
	}
	return false
}

func isChannelEnabledForGroupModelDB(group string, modelName string, channelID int) bool {
	channel, err := GetChannelById(channelID, false)
	if err != nil || channel.Status != common.ChannelStatusEnabled || channel.ValidateRoutingConfiguration() != nil {
		return false
	}
	var count int64
	err = DB.Model(&Ability{}).
		Where(commonGroupCol+" = ? and model = ? and channel_id = ? and enabled = ?", group, modelName, channelID, true).
		Count(&count).Error
	if err == nil && count > 0 {
		return true
	}
	normalized := ratio_setting.RoutingMatchModelName(modelName)
	if normalized == "" || normalized == modelName {
		return false
	}
	count = 0
	err = DB.Model(&Ability{}).
		Where(commonGroupCol+" = ? and model = ? and channel_id = ? and enabled = ?", group, normalized, channelID, true).
		Count(&count).Error
	return err == nil && count > 0
}

func isChannelIDInList(list []int, channelID int) bool {
	return slices.Contains(list, channelID)
}
