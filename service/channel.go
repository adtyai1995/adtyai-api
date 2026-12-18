package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

func formatNotifyType(channelId int, status int) string {
	return fmt.Sprintf("%s_%d_%d", dto.NotifyTypeChannelUpdate, channelId, status)
}

func shouldCloseActiveWebSocketsAfterDisable(channelId int) bool {
	channel, err := model.GetChannelById(channelId, true)
	if err != nil {
		common.SysLog(common.LogText("failed to check channel status before closing active websockets: channel_id=%d, error=%v", channelId, err))
		return true
	}
	return channel.Status != common.ChannelStatusEnabled
}

// disable & notify
func DisableChannel(channelError types.ChannelError, reason string) {
	if disableChannelStatus(channelError, reason) {
		notifyChannelDisabled(channelError, reason)
	}
}

func disableChannelStatus(channelError types.ChannelError, reason string) bool {
	common.SysLog(common.LogText("channel %q (#%d) failed, disabling it, reason: %s", channelError.ChannelName, channelError.ChannelId, common.LocalLogPreview(reason)))

	// 检查是否启用自动禁用功能
	if !channelError.AutoBan {
		common.SysLog(common.LogText("channel %q (#%d) has automatic disabling turned off, skipping", channelError.ChannelName, channelError.ChannelId))
		return false
	}

	success := model.UpdateChannelStatus(channelError.ChannelId, channelError.UsingKey, common.ChannelStatusAutoDisabled, reason)
	if success {
		if shouldCloseActiveWebSocketsAfterDisable(channelError.ChannelId) {
			CloseActiveWebSocketsForChannel(channelError.ChannelId, ChannelDisabledCloseReason)
		}
	}
	return success
}

func notifyChannelDisabled(channelError types.ChannelError, reason string) {
	params := map[string]any{"Name": channelError.ChannelName, "Id": channelError.ChannelId, "Reason": reason}
	NotifyChannelWatchersWithEventID(channelStatusEventID(channelError.ChannelId, common.ChannelStatusAutoDisabled), formatNotifyType(channelError.ChannelId, common.ChannelStatusAutoDisabled), func(lang string) (string, string) {
		subj := i18n.Translate(lang, i18n.MsgChannelNotifyDisabledSubject, params)
		body := i18n.Translate(lang, i18n.MsgChannelNotifyDisabledContent, params)
		return ResolveAdtyNoticeTemplateForNotify("channel_disabled", lang, subj, body, []any{channelError.ChannelName, channelError.ChannelId, reason})
	})
}

func EnableChannel(channelId int, usingKey string, channelName string) {
	success := model.UpdateChannelStatus(channelId, usingKey, common.ChannelStatusEnabled, "")
	if success {
		params := map[string]any{"Name": channelName, "Id": channelId}
		NotifyChannelWatchersWithEventID(channelStatusEventID(channelId, common.ChannelStatusEnabled), formatNotifyType(channelId, common.ChannelStatusEnabled), func(lang string) (string, string) {
			subj := i18n.Translate(lang, i18n.MsgChannelNotifyEnabledSubject, params)
			body := i18n.Translate(lang, i18n.MsgChannelNotifyEnabledContent, params)
			return ResolveAdtyNoticeTemplateForNotify("channel_enabled", lang, subj, body, []any{channelName, channelId})
		})
	}
}

func ShouldDisableChannel(err *types.NewAPIError) bool {
	if !common.GetAutomaticDisableChannelEnabled() {
		return false
	}
	if err == nil || err.GetErrorCode() == types.ErrorCodeChannelEndpointUnsupported {
		return false
	}
	// Channel key and config errors fail for every request, so they disable.
	// Errors new-api raised itself never do: the request may not have reached
	// the upstream, and their message can carry client input that would
	// otherwise match a disable keyword.
	switch RelayErrorSource(err) {
	case "channel":
		return true
	case "local":
		return false
	}
	if types.IsSkipRetryError(err) {
		return false
	}
	if operation_setting.ShouldDisableByStatusCode(err.StatusCode) {
		return true
	}

	lowerMessage := strings.ToLower(err.Error())
	search, _ := AcSearch(lowerMessage, operation_setting.GetAutomaticDisableKeywords(), true)
	return search
}

func ShouldEnableChannel(newAPIError *types.NewAPIError, status int) bool {
	if !common.GetAutomaticEnableChannelEnabled() {
		return false
	}
	if newAPIError != nil {
		return false
	}
	if status != common.ChannelStatusAutoDisabled {
		return false
	}
	return true
}
