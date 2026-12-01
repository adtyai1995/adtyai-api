package adty_setting

import (
	"maps"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// TopupSetting 是充值加赠和订单有效期（任务 3.1）。键名是 adty_topup_setting.<json 标签>。
type TopupSetting struct {
	MethodBonus           map[string]MethodBonusRule         `json:"method_bonus"`             // 主站充值赠送开关和比例（现行仅 USDT）
	SiteMethodBonus       map[int]map[string]MethodBonusRule `json:"site_method_bonus"`        // 分站站长配置的本站充值赠送规则（现行仅 USDT）
	SiteBonusMarginFill   map[int]bool                       `json:"site_bonus_margin_fill"`   // Root 授权用保证金补位分站赠金
	USDTOrderMinutes      int                                `json:"usdt_order_minutes"`       // USDT 订单有效期
	EpayOrderMinutes      int                                `json:"epay_order_minutes"`       // 易支付订单有效期
	MaxBonusPendingOrders int                                `json:"max_bonus_pending_orders"` // 单用户活跃含赠金待付单上限（GAP-P1-19 #2）
}

const (
	TopupSettingKeyUSDTOrderMinutes      = "adty_topup_setting.usdt_order_minutes"
	TopupSettingKeyEpayOrderMinutes      = "adty_topup_setting.epay_order_minutes"
	TopupSettingKeyMaxBonusPendingOrders = "adty_topup_setting.max_bonus_pending_orders"

	// Official BEpusdt CalcTradeExpiredAt accepts 180..3600 seconds (3..60 minutes).
	MinUSDTOrderMinutes      = 3
	MaxUSDTOrderMinutes      = 60
	MinEpayOrderMinutes      = 1
	MaxEpayOrderMinutes      = 120
	MinBonusPendingOrders    = 1
	MaxBonusPendingOrdersCap = 10
)

// ValidateMaxBonusPendingOrders validates adty_topup_setting.max_bonus_pending_orders in [1, 10].
func ValidateMaxBonusPendingOrders(raw string) (string, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < MinBonusPendingOrders || n > MaxBonusPendingOrdersCap {
		return "", common.NewMessage("Max active bonus pending orders must be an integer between 1 and 10")
	}
	return strconv.Itoa(n), nil
}

// ValidateUSDTOrderMinutes validates adty_topup_setting.usdt_order_minutes in [3, 60].
func ValidateUSDTOrderMinutes(raw string) (string, error) {
	minutes, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || minutes < MinUSDTOrderMinutes || minutes > MaxUSDTOrderMinutes {
		return "", common.NewMessage("USDT order validity must be an integer between 3 and 60 minutes")
	}
	return strconv.Itoa(minutes), nil
}

// ValidateEpayOrderMinutes validates adty_topup_setting.epay_order_minutes in [1, 120].
func ValidateEpayOrderMinutes(raw string) (string, error) {
	minutes, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || minutes < MinEpayOrderMinutes || minutes > MaxEpayOrderMinutes {
		return "", common.NewMessage("Epay order validity must be an integer between 1 and 120 minutes")
	}
	return strconv.Itoa(minutes), nil
}

// 加赠没有内置档位（约定 I）：后台没设时不加赠，档位金额沿用上游的 payment_setting.amount_options。
var topupSetting = TopupSetting{
	USDTOrderMinutes:      15,
	EpayOrderMinutes:      10,
	MaxBonusPendingOrders: 2,
}

func init() {
	config.GlobalConfig.Register("adty_topup_setting", &topupSetting)
}

// GetTopupSetting 返回当前充值设置的深拷贝快照，防止与并发配置更新产生 map 读写竞争。
func GetTopupSetting() *TopupSetting {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	maxBonusPending := topupSetting.MaxBonusPendingOrders
	if maxBonusPending < MinBonusPendingOrders || maxBonusPending > MaxBonusPendingOrdersCap {
		maxBonusPending = 2
	}
	snap := TopupSetting{
		USDTOrderMinutes:      topupSetting.USDTOrderMinutes,
		EpayOrderMinutes:      topupSetting.EpayOrderMinutes,
		MaxBonusPendingOrders: maxBonusPending,
	}
	if topupSetting.MethodBonus != nil {
		snap.MethodBonus = maps.Clone(topupSetting.MethodBonus)
	}
	if topupSetting.SiteMethodBonus != nil {
		snap.SiteMethodBonus = make(map[int]map[string]MethodBonusRule, len(topupSetting.SiteMethodBonus))
		for k, v := range topupSetting.SiteMethodBonus {
			snap.SiteMethodBonus[k] = maps.Clone(v)
		}
	}
	if topupSetting.SiteBonusMarginFill != nil {
		snap.SiteBonusMarginFill = maps.Clone(topupSetting.SiteBonusMarginFill)
	}
	return &snap
}
