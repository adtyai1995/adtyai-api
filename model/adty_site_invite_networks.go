package model

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

func parseSiteWithdrawList(raw *string) ([]string, bool) {
	if raw == nil {
		return nil, false
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" || trimmed == "[]" {
		return []string{}, true
	}
	if strings.HasPrefix(trimmed, "[") {
		var items []string
		if err := common.UnmarshalJsonStr(trimmed, &items); err == nil {
			if items == nil {
				return []string{}, true
			}
			return items, true
		}
		return []string{}, true
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if item := strings.TrimSpace(part); item != "" {
			out = append(out, item)
		}
	}
	return out, true
}

func (policy AdtySiteMarketingPolicy) InviteWithdrawConfig() (methods []string, networks []string) {
	if policy.WithdrawMethods == nil {
		if policy.MinUSD != nil && policy.FeeUSD != nil && policy.CNYRate != nil {
			methods = []string{adty_setting.ReferralWithdrawMethodUSDT, adty_setting.ReferralWithdrawMethodAlipay}
			if rawNets, ok := parseSiteWithdrawList(policy.WithdrawUSDTNetworks); ok {
				if normNets, valid := adty_setting.NormalizeReferralWithdrawUSDTNetworks(rawNets); valid {
					networks = normNets
				} else {
					networks = []string{}
				}
			} else {
				networks = adty_setting.AllReferralWithdrawUSDTNetworks()
			}
			return methods, networks
		}
		return []string{}, []string{}
	}
	rawMethods, _ := parseSiteWithdrawList(policy.WithdrawMethods)
	methods = []string{}
	if normMethods, ok := adty_setting.NormalizeReferralWithdrawMethods(rawMethods); ok {
		methods = normMethods
	} else {
		seen := map[string]struct{}{}
		for _, raw := range rawMethods {
			m := strings.ToLower(strings.TrimSpace(raw))
			if m == adty_setting.ReferralWithdrawMethodUSDT || m == adty_setting.ReferralWithdrawMethodAlipay {
				seen[m] = struct{}{}
			}
		}
		for _, m := range []string{adty_setting.ReferralWithdrawMethodUSDT, adty_setting.ReferralWithdrawMethodAlipay} {
			if _, ok := seen[m]; ok {
				methods = append(methods, m)
			}
		}
	}
	networks = []string{}
	if rawNets, ok := parseSiteWithdrawList(policy.WithdrawUSDTNetworks); ok {
		if normNets, valid := adty_setting.NormalizeReferralWithdrawUSDTNetworks(rawNets); valid {
			networks = normNets
		} else {
			allowed := adty_setting.AllReferralWithdrawUSDTNetworks()
			seen := map[string]struct{}{}
			for _, raw := range rawNets {
				n := strings.ToUpper(strings.TrimSpace(raw))
				if slices.Contains(allowed, n) {
					seen[n] = struct{}{}
				}
			}
			for _, n := range allowed {
				if _, ok := seen[n]; ok {
					networks = append(networks, n)
				}
			}
		}
	}
	return methods, networks
}

func (policy AdtySiteMarketingPolicy) InviteNetworkFees() common.USDTNetworkFees {
	if policy.USDTNetworkFees != nil {
		return policy.USDTNetworkFees
	}
	methods, networks := policy.InviteWithdrawConfig()
	if policy.FeeUSD == nil || !slices.Contains(methods, adty_setting.ReferralWithdrawMethodUSDT) {
		return common.USDTNetworkFees{}
	}
	return common.LegacyUSDTNetworkFees(networks, *policy.FeeUSD)
}

// Only a NULL schedule still needs to inherit the historical flat fee.
func migrateSiteInviteNetworkFees(db *gorm.DB) error {
	var sites []AdtySite
	return db.Where("invite_usdt_network_fees IS NULL").FindInBatches(&sites, 100, func(batch *gorm.DB, _ int) error {
		for _, site := range sites {
			encoded, err := common.Marshal(site.MarketingPolicy.InviteNetworkFees())
			if err != nil {
				return err
			}
			if err := batch.Model(&AdtySite{}).Where("id = ? AND invite_usdt_network_fees IS NULL", site.Id).UpdateColumn("invite_usdt_network_fees", string(encoded)).Error; err != nil {
				return err
			}
		}
		return nil
	}).Error
}
