package adty_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// SiteSetting 是站点的公开配置（任务 8.3），键名 adty_site_setting.<json 标签>，GET /api/adty/site 原样返回。
// 键名不能以 Key、Secret、Token 结尾，否则 GET /api/option/ 会把它们过滤掉，后台表单读不回来。
// APIBaseURL 为空表示没有可用调用地址；客户端不得使用旧页面中的地址。
type SiteSetting struct {
	APIBaseURL         string `json:"api_base_url"`
	SupportEmail       string `json:"support_email"`
	TelegramURL        string `json:"telegram_url"`
	SupportHours       string `json:"support_hours"`
	ChatProvider       string `json:"chat_provider"`
	SalesmartlyProject string `json:"salesmartly_project"`
	TawkPropertyID     string `json:"tawk_property_id"`
	TawkWidgetID       string `json:"tawk_widget_id"`
	WalletNotice       string `json:"wallet_notice"`
	VoucherPurchaseURL string `json:"voucher_purchase_url"`
}

var siteSetting = DefaultSiteSetting()

// DefaultSiteSetting supplies the effective values of options with no database row.
func DefaultSiteSetting() SiteSetting {
	return SiteSetting{
		TawkPropertyID: "6b0d72a2425b743d02ff24f0",
		TawkWidgetID:   "1k8m8firu",
	}
}

func init() {
	config.GlobalConfig.Register("adty_site_setting", &siteSetting)
}

// GetSiteSetting 返回当前站点配置的线程安全快照。
func GetSiteSetting() *SiteSetting {
	common.OptionMapRWMutex.RLock()
	snap := siteSetting
	common.OptionMapRWMutex.RUnlock()
	return &snap
}
