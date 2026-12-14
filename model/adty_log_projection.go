package model

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// 客户看到的日志投影（任务 7.1）：清掉渠道和上游请求 ID，other 只留用量类字段（白名单），
// 倍率、价格和上游信息一律不给。按 json.RawMessage 处理，超过 JS 安全范围的大整数原样保留。

// adtyUserLogOtherKeys 是普通用户能看到的 other 键。
var adtyUserLogOtherKeys = map[string]bool{
	"cache_tokens": true, "cache_creation_tokens": true, "cache_creation_tokens_5m": true,
	"cache_creation_tokens_1h": true, "cache_creation_tokens_12h": true, "cache_write_tokens": true,
	"input_tokens_total": true, "audio_input": true, "audio_output": true, "text_input": true,
	"text_output": true, "audio_input_token_count": true, "image": true, "image_output": true,
	"image_count": true, "image_cache_tokens": true, "billing_tokens": true, "tool_surcharges": true,
	"billing_mode": true, "billing_unit": true, "billing_source": true, "usage_facts": true, "frt": true,
	"reasoning_effort": true, "request_path": true, "ws": true, "audio": true, "is_task": true,
	"task_sync": true, "task_id": true, "result_discarded": true, "reason": true,
	"pre_consumed_quota": true, "actual_quota": true, "error_type": true, "error_code": true,
	"topup_order": true, "status_code": true, "violation_fee": true, "violation_fee_code": true,
	logOtherContentPartsKey: true, "op": true, "stream_status": true,
}

// 投影时补的计费方式标记：去掉 model_price 后前端靠它区分按次和按 token。
const (
	AdtyBillingModePerCall  = "per_call"
	AdtyBillingModePerToken = "per_token"
)

const (
	adtyTopUpCreditedKeyWithPaid = "Top-up credited: {{face}} plus {{bonus}} bonus ({{quota}} credited in total), paid {{paid}} {{currency}}"
	adtyTopUpCreditedKeyNoPaid   = "Top-up credited: {{face}} plus {{bonus}} bonus ({{quota}} credited in total)"
)

// AdtyProjectUserLog 把一条日志改成客户能看的样子，列表和导出都调它。
func AdtyProjectUserLog(log *Log) {
	log.ChannelId = 0
	log.ChannelName = ""
	log.UpstreamRequestId = ""
	if log.Type == LogTypeTopup {
		log.Ip = ""
		log.Content = adtyScrubCNYTopUpContent(log.Content)
	}
	adtyScrubUnvalidatedTaskLog(log)
	log.Other = adtyProjectUserLogOther(log.Other, log.Type == LogTypeTopup, log.Type == LogTypeRefund)
}

// Old task logs contain unrestricted plugin facts in both structured content
// and its plain-text fallback. Only the host's private validation marker allows
// those facts to reach a customer; the persisted administrator record is kept.
func adtyScrubUnvalidatedTaskLog(log *Log) {
	var values map[string]json.RawMessage
	_ = common.UnmarshalJsonStr(log.Other, &values)
	var isTask bool
	_ = common.Unmarshal(values["is_task"], &isTask)
	var admin struct {
		Validated bool `json:"usage_facts_validated"`
	}
	_ = common.Unmarshal(values[logOtherAdminInfoKey], &admin)
	if isTask && admin.Validated {
		return
	}
	_, hasFacts := values["usage_facts"]
	delete(values, "usage_facts")
	changed := hasFacts
	if isTask || hasFacts || strings.HasPrefix(log.Content, "Action ") {
		var parts []*common.Message
		if raw, exists := values[logOtherContentPartsKey]; exists {
			if common.Unmarshal(raw, &parts) == nil {
				kept := make([]*common.Message, 0, len(parts))
				texts := make([]string, 0, len(parts))
				for _, part := range parts {
					if part == nil || part.Key == "Billing parameters: {{params}}" {
						continue
					}
					kept = append(kept, part)
					texts = append(texts, part.Error())
				}
				if len(kept) != len(parts) {
					values[logOtherContentPartsKey], _ = common.Marshal(kept)
					log.Content = strings.Join(texts, ", ")
					changed = true
				}
			} else {
				delete(values, logOtherContentPartsKey)
				changed = true
			}
		}
		if before, _, found := strings.Cut(log.Content, ", Billing parameters: "); found {
			log.Content = before
		} else if strings.HasPrefix(log.Content, "Billing parameters: ") {
			log.Content = ""
		}
	}
	if changed {
		encoded, err := common.Marshal(values)
		if err != nil {
			log.Other = "{}"
			return
		}
		log.Other = string(encoded)
	}
}

func adtyScrubCNYTopUpContent(content string) string {
	if !strings.HasPrefix(content, "Top-up credited:") {
		return content
	}
	idx := strings.Index(content, ", paid ")
	if idx < 0 {
		return content
	}
	tail := strings.TrimSpace(content[idx+len(", paid "):])
	if strings.HasSuffix(strings.ToUpper(tail), " CNY") || strings.EqualFold(tail, "CNY") {
		return content[:idx]
	}
	return content
}

func adtyScrubCNYContentParts(raw json.RawMessage) json.RawMessage {
	var parts []*common.Message
	if err := common.Unmarshal(raw, &parts); err != nil || len(parts) == 0 {
		return raw
	}
	changed := false
	for _, part := range parts {
		if part == nil || part.Key != adtyTopUpCreditedKeyWithPaid {
			continue
		}
		curr, _ := part.Params["currency"].(string)
		if !strings.EqualFold(strings.TrimSpace(curr), "CNY") {
			continue
		}
		part.Key = adtyTopUpCreditedKeyNoPaid
		delete(part.Params, "paid")
		delete(part.Params, "currency")
		changed = true
	}
	if !changed {
		return raw
	}
	encoded, err := common.Marshal(parts)
	if err != nil {
		return raw
	}
	return encoded
}

func adtyProjectUserLogOther(value string, isTopUp, scrubTaskRefund bool) string {
	if value == "" {
		return ""
	}
	var values map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &values); err != nil {
		return "{}"
	}
	out := make(map[string]json.RawMessage, len(values))
	for key, raw := range values {
		if !adtyUserLogOtherKeys[key] {
			continue
		}
		switch key {
		case "topup_order":
			if !isTopUp {
				continue
			}
			raw = adtyKeepFields(raw, false, "trade_no", "team_id")
		case "tool_surcharges":
			raw = adtyKeepFields(raw, true, "name", "count")
		case "stream_status":
			raw = adtyKeepFields(raw, false, "status", "end_reason")
		case "reason":
			var isTask bool
			_ = common.Unmarshal(values["is_task"], &isTask)
			if isTask {
				var reason string
				if common.Unmarshal(raw, &reason) != nil {
					continue
				}
				var admin struct {
					Validated          bool `json:"task_failure_reason_validated"`
					AddressesValidated bool `json:"task_failure_addresses_validated"`
				}
				_ = common.Unmarshal(values[logOtherAdminInfoKey], &admin)
				if scrubTaskRefund && (!admin.Validated || !admin.AddressesValidated) {
					// Old rows have no evidence that the original request key
					// was removed. Keep the refund facts and omit that free text.
					reason = "Task failed"
				}
				raw, _ = common.Marshal(PublicTaskFailureReason(reason))
			}
		case logOtherContentPartsKey:
			if isTopUp {
				raw = adtyScrubCNYContentParts(raw)
			}
		}
		if raw != nil {
			out[key] = raw
		}
	}
	if _, ok := out["billing_mode"]; !ok {
		mode := AdtyBillingModePerToken
		var price float64
		if raw, ok := values["model_price"]; ok && common.Unmarshal(raw, &price) == nil && price > 0 {
			mode = AdtyBillingModePerCall
		}
		if encoded, err := common.Marshal(mode); err == nil {
			out["billing_mode"] = encoded
		}
	}
	formatted, err := common.Marshal(out)
	if err != nil {
		return "{}"
	}
	return string(formatted)
}

// adtyKeepFields 只保留对象（list 为真时是对象数组里每一项）的几个字段；格式不对时整项去掉。
func adtyKeepFields(raw json.RawMessage, list bool, fields ...string) json.RawMessage {
	var encoded []byte
	var err error
	if list {
		var items []map[string]json.RawMessage
		if common.Unmarshal(raw, &items) != nil {
			return nil
		}
		for i := range items {
			items[i] = adtyPickFields(items[i], fields)
		}
		encoded, err = common.Marshal(items)
	} else {
		var item map[string]json.RawMessage
		if common.Unmarshal(raw, &item) != nil {
			return nil
		}
		encoded, err = common.Marshal(adtyPickFields(item, fields))
	}
	if err != nil {
		return nil
	}
	return encoded
}

func adtyPickFields(item map[string]json.RawMessage, fields []string) map[string]json.RawMessage {
	kept := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		if value, ok := item[field]; ok {
			kept[field] = value
		}
	}
	return kept
}
