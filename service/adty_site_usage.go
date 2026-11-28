package service

import (
	"github.com/QuantumNous/new-api/model"
)

// AdtyTurnstileLowSlots 是剩余名额提醒的阈值（方案 11.8：剩余少于 5 个时提醒）。
const AdtyTurnstileLowSlots = 5

// AdtySenderDomainUsage 保留兼容结构（托管 Resend 发件域名已退役，各项恒为 0）。
type AdtySenderDomainUsage struct {
	InUse       int64 `json:"in_use"`
	Verified    int64 `json:"verified"`
	Failed      int64 `json:"failed"`
	Disabled    int64 `json:"disabled"`
	QuotaFullAt int64 `json:"quota_full_at"`
}

// AdtyTurnstileWidgetUsage 是一个 widget 的用量。
type AdtyTurnstileWidgetUsage struct {
	Id      string `json:"id"`
	SiteKey string `json:"site_key"`
	Used    int    `json:"used"`
	Limit   int    `json:"limit"`
}

// AdtyResellerUsage 是后台设置页显示的用量。
type AdtyResellerUsage struct {
	Sender            AdtySenderDomainUsage      `json:"sender"`
	Widgets           []AdtyTurnstileWidgetUsage `json:"widgets"`
	WidgetSlotsLeft   int                        `json:"widget_slots_left"`
	WidgetSlotsLow    bool                       `json:"widget_slots_low"`
	UnassignedDomains int64                      `json:"unassigned_domains"` // active 但没登记进任何 widget（名额满时）的自定义域名
}

// GetAdtyResellerUsage 汇总 Turnstile widget 的用量。
// 第一个 widget 还要放主站域名和每个 root_domain（11.8），它们算进第一个 widget 的已用数。
func GetAdtyResellerUsage() (*AdtyResellerUsage, error) {
	usage := &AdtyResellerUsage{Widgets: []AdtyTurnstileWidgetUsage{}}

	var assigned []struct {
		TurnstileWidget string
		Total           int
	}
	if err := model.DB.Model(&model.AdtySiteDomain{}).Select("turnstile_widget, COUNT(*) AS total").
		Where("status = ? AND managed_by <> ? AND turnstile_widget <> ''", model.AdtySiteDomainActive, "platform").Group("turnstile_widget").Scan(&assigned).Error; err != nil {
		return nil, err
	}
	byWidget := map[string]int{}
	for _, row := range assigned {
		byWidget[row.TurnstileWidget] = row.Total
	}
	if err := model.DB.Model(&model.AdtySiteDomain{}).Where("status = ? AND desired_state IN ? AND managed_by <> ? AND turnstile_widget = ''", model.AdtySiteDomainActive, []string{"", "serve"}, "platform").
		Count(&usage.UnassignedDomains).Error; err != nil {
		return nil, err
	}
	cfg := resellerSetting()
	platformHosts := len(cfg.RootDomains)
	if adtyMainHost() != "" {
		platformHosts++
	}
	for i, widget := range cfg.TurnstileWidgets {
		used := byWidget[widget.Id]
		if i == 0 {
			used += platformHosts
		}
		usage.Widgets = append(usage.Widgets, AdtyTurnstileWidgetUsage{Id: widget.Id, SiteKey: widget.SiteKey, Used: used, Limit: adtyTurnstileDomainsPerWidget})
		usage.WidgetSlotsLeft += max(adtyTurnstileDomainsPerWidget-used, 0)
	}
	usage.WidgetSlotsLow = len(cfg.TurnstileWidgets) > 0 && usage.WidgetSlotsLeft < AdtyTurnstileLowSlots
	return usage, nil
}
