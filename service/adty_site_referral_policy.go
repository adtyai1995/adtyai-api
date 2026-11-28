package service

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	ErrAdtySiteReferralUnset     = errors.New("site commission policy is not configured")
	ErrAdtySiteReferralRateLimit = common.NewMessage("Subsite referral commission rate cannot exceed 30%")
	adtySiteMaxReferralRate      = decimal.RequireFromString("0.30")
)

type AdtySiteReferralView struct {
	model.AdtySiteMarketingPolicy
	WithdrawMethods      []string `json:"withdraw_methods"`
	WithdrawUSDTNetworks []string `json:"withdraw_usdt_networks"`
	RateConfigured       bool     `json:"rate_configured"`
	Rate                 string   `json:"rate,omitempty"`
	Enabled              bool     `json:"enabled"`
}

type AdtySiteMarketingUpdate struct {
	Rate                     *string   `json:"rate"`
	Enabled                  *bool     `json:"enabled"`
	PendingCoverageCap       *string   `json:"pending_coverage_cap"`
	CancelWindowMinutes      *string   `json:"cancel_window_minutes"`
	ObservationDays          *string   `json:"observation_days"`
	CookieTTLDays            *string   `json:"cookie_ttl_days"`
	SelfInviteWindowDays     *string   `json:"self_invite_window_days"`
	BatchRegisterThreshold   *string   `json:"batch_register_threshold"`
	BatchRegisterWindowHours *string   `json:"batch_register_window_hours"`
	MinUSD                   *string   `json:"min_usd"`
	FeeUSD                   *string   `json:"fee_usd"`
	CNYRate                  *string   `json:"cny_rate"`
	WithdrawMethods          *[]string `json:"withdraw_methods"`
	WithdrawUSDTNetworks     *[]string `json:"withdraw_usdt_networks"`
	TrialGrantMaxUSD         *string   `json:"trial_grant_max_usd"`
	TrialGrantDailyUSD       *string   `json:"trial_grant_daily_usd"`
}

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

func effectiveSiteInviteWithdrawConfig(policy model.AdtySiteMarketingPolicy) (methods []string, networks []string) {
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

func usableSiteInviteWithdrawConfig(policy model.AdtySiteMarketingPolicy) (methods []string, networks []string) {
	rawMethods, rawNetworks := effectiveSiteInviteWithdrawConfig(policy)
	methods = []string{}
	networks = []string{}
	if slices.Contains(rawMethods, adty_setting.ReferralWithdrawMethodUSDT) && policy.MinUSD != nil && policy.FeeUSD != nil && len(rawNetworks) > 0 {
		methods = append(methods, adty_setting.ReferralWithdrawMethodUSDT)
		networks = rawNetworks
	}
	if slices.Contains(rawMethods, adty_setting.ReferralWithdrawMethodAlipay) && policy.MinUSD != nil && policy.CNYRate != nil {
		methods = append(methods, adty_setting.ReferralWithdrawMethodAlipay)
	}
	return methods, networks
}

var siteMarketingDecimal = regexp.MustCompile(`^(?:[0-9]{1,12}(?:\.[0-9]{0,8})?|\.[0-9]{1,8})$`)

func parseSiteMarketingDecimal(raw string) (decimal.Decimal, error) {
	raw = strings.TrimSpace(raw)
	if !siteMarketingDecimal.MatchString(raw) {
		return decimal.Zero, common.NewMessage("Invalid parameters")
	}
	return decimal.NewFromString(raw)
}

func verifyOwnerSiteReadable(siteID, ownerID int) (*model.AdtySite, error) {
	var site model.AdtySite
	if err := model.DB.First(&site, siteID).Error; err != nil {
		return nil, err
	}
	if site.OwnerUserId != ownerID {
		return nil, common.NewMessage("No permission to perform this action")
	}
	if site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusPaused && site.Status != model.AdtySiteStatusClosing {
		return nil, common.NewMessage("Site is not open for registration")
	}
	return &site, nil
}

func verifyOwnerSiteActiveTx(tx *gorm.DB, siteID, ownerID int) (*model.AdtySite, error) {
	site, err := verifyOwnerSiteWritableTx(tx, siteID, ownerID)
	if err != nil {
		return nil, err
	}
	if site.Status != model.AdtySiteStatusActive {
		return nil, common.NewMessage("Site is not active")
	}
	return site, nil
}

func verifyOwnerSiteWritableTx(tx *gorm.DB, siteID, ownerID int) (*model.AdtySite, error) {
	db := tx
	if db == nil {
		db = model.DB
	} else {
		db = model.AdtyLockForUpdate(db)
	}
	var site model.AdtySite
	if err := db.First(&site, siteID).Error; err != nil {
		return nil, err
	}
	if site.OwnerUserId != ownerID {
		return nil, common.NewMessage("No permission to perform this action")
	}
	if site.Status == model.AdtySiteStatusClosing {
		return nil, ErrAdtySiteClosing
	}
	if site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusPaused {
		return nil, common.NewMessage("Site is not open for registration")
	}
	return &site, nil
}

// SaveAdtyOwnerSiteMarketing updates only the fields submitted by the owner.
func SaveAdtyOwnerSiteMarketing(siteID, ownerID int, input AdtySiteMarketingUpdate) error {
	return SaveAdtyOwnerSiteMarketingWithAudit(siteID, ownerID, input, "", "")
}

// SaveAdtyOwnerSiteMarketingWithAudit updates the owner's subsite referral settings
// and records an audit entry in adty_site_referral_audit_logs.
func SaveAdtyOwnerSiteMarketingWithAudit(siteID, ownerID int, input AdtySiteMarketingUpdate, ip, ua string) error {
	if input.TrialGrantMaxUSD != nil || input.TrialGrantDailyUSD != nil {
		return common.NewMessage("Trial credit budgets have been retired")
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		sitePtr, err := verifyOwnerSiteWritableTx(tx, siteID, ownerID)
		if err != nil {
			return err
		}
		site := *sitePtr
		policy := site.MarketingPolicy
		oldMethods, oldNetworks := effectiveSiteInviteWithdrawConfig(policy)
		oldSnap := map[string]any{
			"pending_coverage_cap":        policy.PendingCoverageCap,
			"observation_days":            policy.ObservationDays,
			"cancel_window_minutes":       policy.CancelWindowMinutes,
			"cookie_ttl_days":             policy.CookieTTLDays,
			"self_invite_window_days":     policy.SelfInviteWindowDays,
			"batch_register_threshold":    policy.BatchRegisterThreshold,
			"batch_register_window_hours": policy.BatchRegisterWindowHours,
			"min_usd":                     policy.MinUSD,
			"fee_usd":                     policy.FeeUSD,
			"cny_rate":                    policy.CNYRate,
			"withdraw_methods":            oldMethods,
			"withdraw_usdt_networks":      oldNetworks,
		}
		updates := map[string]any{}
		for _, field := range []struct {
			input     *string
			dest      **decimal.Decimal
			column    string
			allowZero bool
		}{
			{input.PendingCoverageCap, &policy.PendingCoverageCap, "pending_coverage_cap", false},
			{input.MinUSD, &policy.MinUSD, "invite_withdraw_min", false},
			{input.FeeUSD, &policy.FeeUSD, "invite_withdraw_fee", true},
			{input.CNYRate, &policy.CNYRate, "invite_withdraw_cny_rate", false},
		} {
			if field.input == nil {
				continue
			}
			if strings.TrimSpace(*field.input) == "" {
				*field.dest = nil
				updates[field.column] = nil
				continue
			}
			value, err := parseSiteMarketingDecimal(*field.input)
			if err != nil || (!field.allowZero && value.IsZero()) {
				return common.NewMessage("Invalid parameters")
			}
			*field.dest = &value
			updates[field.column] = value
		}
		if input.CancelWindowMinutes != nil {
			raw := strings.TrimSpace(*input.CancelWindowMinutes)
			policy.CancelWindowMinutes = nil
			if raw == "" {
				updates["invite_cancel_window_minutes"] = nil
			} else {
				minutes, err := strconv.ParseInt(raw, 10, 32)
				if err != nil || minutes < 0 {
					return common.NewMessage("Invalid parameters")
				}
				policy.CancelWindowMinutes = &minutes
				updates["invite_cancel_window_minutes"] = minutes
			}
		}
		for _, intField := range []struct {
			input  *string
			dest   **int64
			column string
			minVal int64
		}{
			{input.ObservationDays, &policy.ObservationDays, "observation_days", 0},
			{input.CookieTTLDays, &policy.CookieTTLDays, "invite_cookie_ttl_days", 1},
			{input.SelfInviteWindowDays, &policy.SelfInviteWindowDays, "invite_self_invite_window_days", 1},
			{input.BatchRegisterThreshold, &policy.BatchRegisterThreshold, "invite_batch_register_threshold", 0},
			{input.BatchRegisterWindowHours, &policy.BatchRegisterWindowHours, "invite_batch_register_window_hours", 1},
		} {
			if intField.input == nil {
				continue
			}
			raw := strings.TrimSpace(*intField.input)
			*intField.dest = nil
			if raw != "" {
				val, err := strconv.ParseInt(raw, 10, 32)
				if err != nil || val < intField.minVal {
					return common.NewMessage("Invalid parameters")
				}
				*intField.dest = &val
			}
			updates[intField.column] = *intField.dest
		}
		if input.WithdrawMethods != nil {
			methods, ok := adty_setting.NormalizeReferralWithdrawMethods(*input.WithdrawMethods)
			if !ok {
				return common.NewMessage("Unsupported withdrawal method")
			}
			encoded, err := common.Marshal(methods)
			if err != nil {
				return err
			}
			raw := string(encoded)
			policy.WithdrawMethods = &raw
			updates["invite_withdraw_methods"] = raw
		}
		if input.WithdrawUSDTNetworks != nil {
			networks, ok := adty_setting.NormalizeReferralWithdrawUSDTNetworks(*input.WithdrawUSDTNetworks)
			if !ok {
				return common.NewMessage("Invalid parameters")
			}
			encoded, err := common.Marshal(networks)
			if err != nil {
				return err
			}
			raw := string(encoded)
			policy.WithdrawUSDTNetworks = &raw
			updates["invite_withdraw_usdt_networks"] = raw
		}
		if input.MinUSD != nil || input.FeeUSD != nil || input.CNYRate != nil || input.WithdrawMethods != nil || input.WithdrawUSDTNetworks != nil {
			if policy.WithdrawMethods != nil {
				methods, networks := effectiveSiteInviteWithdrawConfig(policy)
				if slices.Contains(methods, adty_setting.ReferralWithdrawMethodUSDT) {
					if policy.MinUSD == nil || policy.FeeUSD == nil {
						return common.NewMessage("Set the minimum withdrawal and USDT fee before enabling USDT withdrawals")
					}
					if !policy.MinUSD.GreaterThan(*policy.FeeUSD) {
						return common.NewMessage("Minimum withdrawal must be greater than the USDT fee")
					}
					if len(networks) == 0 {
						return common.NewMessage("Select at least one USDT network")
					}
				}
				if slices.Contains(methods, adty_setting.ReferralWithdrawMethodAlipay) {
					if policy.MinUSD == nil || policy.CNYRate == nil {
						return common.NewMessage("Set the minimum withdrawal and CNY exchange rate before enabling Alipay withdrawals")
					}
				}
			} else {
				if (policy.MinUSD == nil) != (policy.FeeUSD == nil) || (policy.MinUSD == nil) != (policy.CNYRate == nil) {
					return common.NewMessage("Set the minimum, fee and exchange rate together to enable cash withdrawals")
				}
				if policy.MinUSD != nil && policy.FeeUSD != nil && !policy.MinUSD.GreaterThan(*policy.FeeUSD) {
					return common.NewMessage("Minimum withdrawal must be greater than the USDT fee")
				}
				if input.WithdrawUSDTNetworks != nil && policy.MinUSD != nil && policy.FeeUSD != nil && policy.CNYRate != nil {
					_, networks := effectiveSiteInviteWithdrawConfig(policy)
					if len(networks) == 0 {
						return common.NewMessage("Select at least one USDT network")
					}
				}
			}
		}
		var rate model.AdtySiteReferralRate
		lookup := tx.Where("site_id = ?", siteID).Limit(1).Find(&rate)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected > 0 {
			oldSnap["rate"] = rate.Rate.String()
			oldSnap["enabled"] = rate.Enabled
		}
		if input.Rate != nil {
			value, err := parseSiteMarketingDecimal(*input.Rate)
			if err != nil || value.IsNegative() || !value.Equal(value.Round(6)) {
				return common.NewMessage("Enter an invite rate between 0 and 0.3 with up to six decimal places")
			}
			if value.GreaterThan(adtySiteMaxReferralRate) {
				return ErrAdtySiteReferralRateLimit
			}
			rate.Rate = value
		}
		if input.Enabled != nil {
			rate.Enabled = *input.Enabled
		}
		if policy.ObservationDays == nil || rate.Enabled {
			zero := int64(0)
			if policy.ObservationDays == nil || *policy.ObservationDays != 0 {
				policy.ObservationDays = &zero
				updates["observation_days"] = zero
			}
		}
		if (input.Enabled != nil || input.Rate != nil || input.PendingCoverageCap != nil || input.ObservationDays != nil) && rate.Enabled &&
			((lookup.RowsAffected == 0 && input.Rate == nil) || policy.PendingCoverageCap == nil || !policy.PendingCoverageCap.IsPositive()) {
			return common.NewMessage("Set an invite rate and pending coverage cap before enabling commissions")
		}
		if len(updates) > 0 {
			if err := tx.Model(&site).Updates(updates).Error; err != nil {
				return err
			}
		}
		if input.Rate != nil || input.Enabled != nil {
			if lookup.RowsAffected > 0 || input.Rate != nil {
				rate.SiteId = siteID
				if err := tx.Save(&rate).Error; err != nil {
					return err
				}
			}
		}
		return recordSiteReferralAuditTx(tx, siteID, "settings_update", 0, ownerID, "", ip, ua, oldSnap, input)
	})
}

// Legacy callers receive the same migration message as the retired HTTP endpoints.
var ErrSiteMarketingOwnerOnly = common.NewMessage("Site marketing rules are managed by the site owner")

func LoadAdtyOwnerSiteReferral(siteID, ownerID int) (AdtySiteReferralView, error) {
	site, err := verifyOwnerSiteReadable(siteID, ownerID)
	if err != nil {
		return AdtySiteReferralView{}, err
	}
	methods, networks := effectiveSiteInviteWithdrawConfig(site.MarketingPolicy)
	view := AdtySiteReferralView{
		AdtySiteMarketingPolicy: site.MarketingPolicy,
		WithdrawMethods:         methods,
		WithdrawUSDTNetworks:    networks,
	}
	var row model.AdtySiteReferralRate
	lookup := model.DB.Where("site_id = ?", siteID).Limit(1).Find(&row)
	if lookup.Error != nil {
		return view, lookup.Error
	}
	if lookup.RowsAffected > 0 {
		view.RateConfigured = true
		view.Rate = row.Rate.String()
		view.Enabled = row.Enabled
	}
	return view, nil
}

// BindAdtyOwnerSiteInviteFromIPWithAudit binds an invite for the owner's site and logs an audit entry atomically.
func BindAdtyOwnerSiteInviteFromIPWithAudit(siteID, ownerID, inviterID, inviteeID int, ipHash, ip, ua string) error {
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if _, err := verifyOwnerSiteWritableTx(tx, siteID, ownerID); err != nil {
			return err
		}
		if err := bindSiteInviteFromIPTx(tx, siteID, inviterID, inviteeID, ipHash); err != nil {
			return err
		}
		return recordSiteReferralAuditTx(tx, siteID, "invite_bind", inviteeID, ownerID, "", ip, ua, nil, map[string]any{
			"inviter_id": inviterID,
			"invitee_id": inviteeID,
		})
	})
	if err == errSiteInviteNeedsReview {
		if writeErr := recordSiteInviteBatchAnomaly(siteID, inviterID); writeErr != nil {
			return writeErr
		}
	}
	return err
}

// SaveAdtyOwnerSiteTeamDiscount updates one site team's supply-price multiplier.
// Subsite teams use team_price = max(supply_price, supply_price * discount) with 1 <= discount <= 10.
// Shared quota is not changed.
func SaveAdtyOwnerSiteTeamDiscount(siteID, ownerID int, teamID int64, raw string) error {
	value, err := common.ParseBoundedDecimalString(raw, 4, 4)
	if teamID <= 0 || err != nil {
		return common.NewMessage("Invalid parameters")
	}
	if err := validateAdtyTeamDiscountForSite(siteID, value); err != nil {
		return err
	}
	var event model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if _, err := verifyOwnerSiteActiveTx(tx, siteID, ownerID); err != nil {
			return err
		}
		var team model.AdtyTeam
		if err := model.AdtyLockForUpdate(tx).First(&team, teamID).Error; err != nil {
			return err
		}
		if team.SiteId != siteID || team.Status != model.AdtyTeamStatusActive {
			return common.NewMessage("No permission to perform this action")
		}
		before := team.Discount.String()
		if err := tx.Model(&team).Update("discount", value).Error; err != nil {
			return err
		}
		event, err = appendAdtyTeamAuditTx(tx, ownerID, siteID, "team", strconv.FormatInt(teamID, 10), "adty.team.discount.update",
			map[string]any{"team_id": teamID, "before": before},
			map[string]any{"team_id": teamID, "before": before, "after": value.String()})
		return err
	})
	if err != nil {
		return err
	}
	deliverAdtyCommittedAudit(event)
	return nil
}

// ListAdtySiteInvites returns the owner's direct site invites. It does not create any.
func ListAdtySiteInvites(siteID, ownerID int) ([]model.AdtySiteInvite, error) {
	if _, err := verifyOwnerSiteReadable(siteID, ownerID); err != nil {
		return nil, err
	}
	var rows []model.AdtySiteInvite
	err := model.DB.Where("site_id = ?", siteID).Order("id desc").Limit(50).Find(&rows).Error
	return rows, err
}

const adtySiteCustomerInviteAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
