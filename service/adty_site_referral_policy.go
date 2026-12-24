package service

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	DefaultAdtySiteInviteObservationDays int64 = 7
	MaxAdtySiteInviteObservationDays     int64 = 90
)

var (
	ErrAdtySiteReferralUnset     = errors.New("site commission policy is not configured")
	ErrAdtySiteReferralRateLimit = common.NewMessage("Subsite referral commission rate cannot exceed 30%")
	ErrAdtySiteReferralNoFunding = common.NewMessage("Add available referral funding before enabling commissions")
	adtySiteMaxReferralRate      = decimal.RequireFromString("0.30")
)

func effectiveSiteInviteObservationDays(policy model.AdtySiteMarketingPolicy) int64 {
	if policy.ObservationDays == nil {
		return DefaultAdtySiteInviteObservationDays
	}
	if *policy.ObservationDays < 0 {
		return 0
	}
	if *policy.ObservationDays > MaxAdtySiteInviteObservationDays {
		return MaxAdtySiteInviteObservationDays
	}
	return *policy.ObservationDays
}

type AdtySiteReferralView struct {
	model.AdtySiteMarketingPolicy
	WithdrawMethods          []string `json:"withdraw_methods"`
	WithdrawUSDTNetworks     []string `json:"withdraw_usdt_networks"`
	RateConfigured           bool     `json:"rate_configured"`
	Rate                     string   `json:"rate,omitempty"`
	Enabled                  bool     `json:"enabled"`
	AvailableEarningsUSD     string   `json:"available_earnings_usd"`
	AvailableMarginUSD       string   `json:"available_margin_usd"`
	AvailableFundingUSD      string   `json:"available_funding_usd"`
	ReservedFundingUSD       string   `json:"reserved_funding_usd"`
	FundingStatus            string   `json:"funding_status"`
	FundingPauseReason       string   `json:"funding_pause_reason"`
	FundingMode              string   `json:"funding_mode"`
	InviteFundingStartedAtUS int64    `json:"invite_funding_started_at_us"`
}

// Site settlement holds remain a separate guard, including when the owner has
// turned off the program and is deciding whether it can be enabled again.
func siteInviteFundingPauseReason(site *model.AdtySite) string {
	if site.HasAdtySettlementHold() {
		return "settlement_hold"
	}
	if site.InviteFundingPaused {
		return "insufficient_funding"
	}
	return ""
}

type AdtySiteMarketingUpdate struct {
	ExpectedRevision         int64                   `json:"expected_revision"`
	USDTNetworkFees          *common.USDTNetworkFees `json:"usdt_network_fees"`
	Rate                     *string                 `json:"rate"`
	Enabled                  *bool                   `json:"enabled"`
	PendingCoverageCap       *string                 `json:"-"`
	CancelWindowMinutes      *string                 `json:"cancel_window_minutes"`
	ObservationDays          *string                 `json:"observation_days"`
	CookieTTLDays            *string                 `json:"cookie_ttl_days"`
	SelfInviteWindowDays     *string                 `json:"self_invite_window_days"`
	BatchRegisterThreshold   *string                 `json:"batch_register_threshold"`
	BatchRegisterWindowHours *string                 `json:"batch_register_window_hours"`
	MinUSD                   *string                 `json:"min_usd"`
	FeeUSD                   *string                 `json:"fee_usd"`
	CNYRate                  *string                 `json:"cny_rate"`
	WithdrawMethods          *[]string               `json:"withdraw_methods"`
	WithdrawUSDTNetworks     *[]string               `json:"withdraw_usdt_networks"`
	TrialGrantMaxUSD         *string                 `json:"trial_grant_max_usd"`
	TrialGrantDailyUSD       *string                 `json:"trial_grant_daily_usd"`
}

func equalOptionalWithdrawAmount(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func usableSiteInviteWithdrawConfig(policy model.AdtySiteMarketingPolicy) (methods []string, networks []string) {
	rawMethods, rawNetworks := policy.InviteWithdrawConfig()
	methods = []string{}
	networks = []string{}
	if slices.Contains(rawMethods, adty_setting.ReferralWithdrawMethodUSDT) && policy.MinUSD != nil && len(rawNetworks) > 0 {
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
	return readOwnerSiteReferralSite(model.DB, siteID, ownerID)
}

func readOwnerSiteReferralSite(db *gorm.DB, siteID, ownerID int) (*model.AdtySite, error) {
	var site model.AdtySite
	if err := db.First(&site, siteID).Error; err != nil {
		return nil, err
	}
	if site.OwnerUserId != ownerID {
		return nil, common.NewMessage("No permission to perform this action")
	}
	if site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusClosing {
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
	if site.Status != model.AdtySiteStatusActive {
		return nil, common.NewMessage("Site is not open for registration")
	}
	return &site, nil
}

// verifyOwnerSiteActiveOrClosingTx allows owners of active or closing subsites
// to dispose of existing risk-held invite commissions before closure completes (R7-P1-02).
func verifyOwnerSiteActiveOrClosingTx(tx *gorm.DB, siteID, ownerID int) (*model.AdtySite, error) {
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
	if site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusClosing {
		return nil, common.NewMessage("Site is not active")
	}
	return &site, nil
}

// SaveAdtyOwnerSiteMarketing updates only the fields submitted by the owner.
func SaveAdtyOwnerSiteMarketing(siteID, ownerID int, input AdtySiteMarketingUpdate) error {
	return SaveAdtyOwnerSiteMarketingWithAudit(siteID, ownerID, input, "", "")
}

func (input AdtySiteMarketingUpdate) ValidateRequest() error {
	if input.TrialGrantMaxUSD != nil || input.TrialGrantDailyUSD != nil {
		return common.NewMessage("Trial credit budgets have been retired")
	}
	if input.ObservationDays != nil {
		if raw := strings.TrimSpace(*input.ObservationDays); raw != "" {
			days, err := strconv.ParseInt(raw, 10, 32)
			if err != nil {
				return common.NewMessage("Invalid parameters")
			}
			if days < 0 || days > MaxAdtySiteInviteObservationDays {
				return common.NewMessage("Freeze days must be between 0 and 90")
			}
		}
	}
	if input.Rate != nil {
		value, err := parseSiteMarketingDecimal(*input.Rate)
		if err != nil || value.IsNegative() || !value.Equal(value.Round(6)) {
			return common.NewMessage("Enter an invite rate between 0 and 0.3 with up to six decimal places")
		}
		if value.GreaterThan(adtySiteMaxReferralRate) {
			return ErrAdtySiteReferralRateLimit
		}
	}
	return nil
}

// SaveAdtyOwnerSiteMarketingWithAudit updates the owner's subsite referral settings
// and records an audit entry in adty_site_referral_audit_logs.
func SaveAdtyOwnerSiteMarketingWithAudit(siteID, ownerID int, input AdtySiteMarketingUpdate, ip, ua string) error {
	if input.TrialGrantMaxUSD != nil || input.TrialGrantDailyUSD != nil {
		return common.NewMessage("Trial credit budgets have been retired")
	}
	var lockedSite model.AdtySite
	var notifyTitleZh, notifyTitleEn, notifyBodyZh, notifyBodyEn string
	var shouldNotify bool
	var fundingCutoverAtUS int64
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		sitePtr, err := verifyOwnerSiteWritableTx(tx, siteID, ownerID)
		if err != nil {
			return err
		}
		site := *sitePtr
		lockedSite = site
		policy := site.MarketingPolicy
		oldMethods, oldNetworks := policy.InviteWithdrawConfig()
		oldSnap := map[string]any{
			"pending_coverage_cap":        policy.PendingCoverageCap,
			"observation_days":            policy.ObservationDays,
			"cancel_window_minutes":       policy.CancelWindowMinutes,
			"cookie_ttl_days":             policy.CookieTTLDays,
			"self_invite_window_days":     policy.SelfInviteWindowDays,
			"batch_register_threshold":    policy.BatchRegisterThreshold,
			"batch_register_window_hours": policy.BatchRegisterWindowHours,
			"usdt_network_fees":           policy.InviteNetworkFees(),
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
			maxVal int64
		}{
			{input.ObservationDays, &policy.ObservationDays, "observation_days", 0, MaxAdtySiteInviteObservationDays},
			{input.CookieTTLDays, &policy.CookieTTLDays, "invite_cookie_ttl_days", 1, 0},
			{input.SelfInviteWindowDays, &policy.SelfInviteWindowDays, "invite_self_invite_window_days", 1, 0},
			{input.BatchRegisterThreshold, &policy.BatchRegisterThreshold, "invite_batch_register_threshold", 1, 0},
			{input.BatchRegisterWindowHours, &policy.BatchRegisterWindowHours, "invite_batch_register_window_hours", 1, 0},
		} {
			if intField.input == nil {
				continue
			}
			raw := strings.TrimSpace(*intField.input)
			*intField.dest = nil
			if raw != "" {
				val, err := strconv.ParseInt(raw, 10, 32)
				if err != nil || val < intField.minVal || (intField.maxVal > 0 && val > intField.maxVal) {
					if intField.column == "observation_days" && err == nil {
						return common.NewMessage("Freeze days must be between 0 and 90")
					}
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
		if input.USDTNetworkFees == nil && site.MarketingPolicy.USDTNetworkFees != nil && input.FeeUSD != nil {
			methods, _ := policy.InviteWithdrawConfig()
			previous := site.MarketingPolicy.FeeUSD
			changed := (previous == nil) != (policy.FeeUSD == nil) || (previous != nil && policy.FeeUSD != nil && !previous.Equal(*policy.FeeUSD))
			if changed && slices.Contains(methods, adty_setting.ReferralWithdrawMethodUSDT) {
				return common.NewMessage("Refresh the settings page to edit fees by network.")
			}
		}
		if input.USDTNetworkFees != nil {
			fees, err := input.USDTNetworkFees.Normalize()
			if err != nil {
				return common.NewMessage("Invalid parameters")
			}
			if err := fees.ValidateChanges(site.MarketingPolicy.InviteNetworkFees()); err != nil {
				return common.NewMessage("Invalid parameters")
			}
			policy.USDTNetworkFees = fees
		} else if policy.USDTNetworkFees == nil && input.FeeUSD != nil {
			// A legacy form can initialize a site before it has a network fee schedule.
			policy.USDTNetworkFees = policy.InviteNetworkFees()
			if err := policy.USDTNetworkFees.ValidateChanges(site.MarketingPolicy.InviteNetworkFees()); err != nil {
				return common.NewMessage("Invalid parameters")
			}
		} else if policy.USDTNetworkFees == nil {
			policy.USDTNetworkFees = site.MarketingPolicy.InviteNetworkFees()
		}
		if input.USDTNetworkFees != nil || site.MarketingPolicy.USDTNetworkFees == nil {
			encoded, err := common.Marshal(policy.USDTNetworkFees)
			if err != nil {
				return err
			}
			updates["invite_usdt_network_fees"] = string(encoded)
		}
		if input.USDTNetworkFees != nil || input.MinUSD != nil || input.FeeUSD != nil || input.CNYRate != nil || input.WithdrawMethods != nil || input.WithdrawUSDTNetworks != nil {
			methods, networks := policy.InviteWithdrawConfig()
			prev := site.MarketingPolicy
			if !slices.Equal(methods, oldMethods) || !slices.Equal(networks, oldNetworks) ||
				!maps.Equal(policy.InviteNetworkFees(), prev.InviteNetworkFees()) ||
				!equalOptionalWithdrawAmount(prev.MinUSD, policy.MinUSD) ||
				!equalOptionalWithdrawAmount(prev.CNYRate, policy.CNYRate) ||
				!equalOptionalWithdrawAmount(prev.FeeUSD, policy.FeeUSD) {
				if input.ExpectedRevision != prev.WithdrawRevision {
					return ErrAdtyWithdrawPolicyChanged
				}
				updates["invite_withdraw_revision"] = prev.WithdrawRevision + 1
			}
			if policy.WithdrawMethods != nil {
				methods, networks := policy.InviteWithdrawConfig()
				if slices.Contains(methods, adty_setting.ReferralWithdrawMethodUSDT) {
					if policy.MinUSD == nil {
						return common.NewMessage("Set the minimum withdrawal before enabling USDT withdrawals")
					}
					if site.MarketingPolicy.USDTNetworkFees == nil && input.USDTNetworkFees == nil && input.FeeUSD != nil && policy.FeeUSD != nil && !policy.MinUSD.GreaterThan(*policy.FeeUSD) {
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
					_, networks := policy.InviteWithdrawConfig()
					if len(networks) == 0 {
						return common.NewMessage("Select at least one USDT network")
					}
				}
			}
		}
		rate, rateFound, err := model.GetAdtySiteReferralRate(tx, siteID)
		if err != nil {
			return err
		}
		oldEnabled := rateFound && rate.Enabled
		oldRate := rate.Rate
		if rateFound {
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
		var newSnap any = input
		if input.Enabled != nil && *input.Enabled {
			if site.InviteFundingStartedAtUS == 0 {
				fundingCutoverAtUS = time.Now().UTC().UnixMicro()
				updates["invite_funding_started_at_us"] = fundingCutoverAtUS
				oldSnap["funding_started_at_us"] = int64(0)
			}
			if !rateFound && input.Rate == nil {
				return common.NewMessage("Set an invite rate before enabling commissions")
			}
			if site.HasAdtySettlementHold() {
				return ErrAdtySiteSettlementHeld
			}
			funding, err := loadAdtySiteReferralFunding(tx, siteID, true)
			if err != nil {
				return err
			}
			if !funding.AvailableFundingUSD.IsPositive() {
				return ErrAdtySiteReferralNoFunding
			}
			if site.InviteFundingPaused {
				updates["invite_funding_paused"] = false
				oldSnap["funding_paused"] = true
				newSnap = struct {
					AdtySiteMarketingUpdate
					FundingPaused bool `json:"funding_paused"`
				}{AdtySiteMarketingUpdate: input, FundingPaused: false}
			}
		}
		if len(updates) > 0 {
			if err := tx.Model(&site).Updates(updates).Error; err != nil {
				return err
			}
		}
		if input.Rate != nil || input.Enabled != nil {
			if rateFound || input.Rate != nil {
				rate.SiteId = siteID
				if err := model.SaveAdtySiteReferralRateTx(tx, rate); err != nil {
					return err
				}
			}
		}
		if fundingCutoverAtUS > 0 {
			newSnap = map[string]any{
				"settings":              newSnap,
				"funding_started_at_us": fundingCutoverAtUS,
				"funding_paused":        false,
			}
		}
		programDisabled := oldEnabled && !rate.Enabled
		rateReduced := rateFound && input.Rate != nil && rate.Rate.LessThan(oldRate)
		if programDisabled || rateReduced {
			shouldNotify = true
			if programDisabled {
				notifyTitleZh = "推广返佣计划已停用"
				notifyTitleEn = "Referral commission program paused"
				notifyBodyZh = "本站推广返佣计划已停用，停用后产生的新消费不再计提邀请佣金，已结算的可用佣金不受影响。"
				notifyBodyEn = "This site's referral commission program has been disabled. New consumption after this change will not accrue referral commissions; already-settled available commissions remain unaffected."
			} else {
				oldPct := oldRate.Mul(decimal.NewFromInt(100)).Round(4).String()
				newPct := rate.Rate.Mul(decimal.NewFromInt(100)).Round(4).String()
				notifyTitleZh = "推广返佣比例已调整"
				notifyTitleEn = "Referral commission rate updated"
				notifyBodyZh = fmt.Sprintf("本站推广返佣比例已由 %s%% 调整为 %s%%，仅影响调整后的新结算周期，已结算佣金不受影响。", oldPct, newPct)
				notifyBodyEn = fmt.Sprintf("This site's referral commission rate has been lowered from %s%% to %s%%. Only new settlement periods after this change are affected; already-settled commissions remain unchanged.", oldPct, newPct)
			}
			if hasNoticeTable, nErr := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{}); nErr == nil && hasNoticeTable {
				now := time.Now().Unix()
				notice := model.AdtyNotificationPublication{
					IssuerSiteId:    siteID,
					PublisherId:     ownerID,
					PublisherName:   "site_owner",
					Title:           notifyTitleZh + " / " + notifyTitleEn,
					Content:         notifyBodyZh + "\n\n" + notifyBodyEn,
					Kind:            "system",
					Audience:        "site_users",
					TargetAudiences: `["site_users"]`,
					TargetSiteId:    siteID,
					TargetSiteIDs:   fmt.Sprintf("[%d]", siteID),
					TargetSiteName:  AdtyBrandFor(&site).Name,
					Business:        "site_referral_policy_change",
					Status:          "published",
					Revision:        1,
					PublishedAt:     now,
					UpdatedAt:       now,
					UpdatedBy:       ownerID,
					ReadKey:         adtyNotificationVersion("site-ref-policy:" + strconv.Itoa(siteID) + ":" + common.GetUUID()),
				}
				if err := tx.Create(&notice).Error; err != nil {
					return err
				}
			}
		}
		return recordSiteReferralAuditTx(tx, siteID, "settings_update", 0, ownerID, "", ip, ua, oldSnap, newSnap)
	})
	if err != nil {
		return err
	}
	if shouldNotify && AdtySendSiteEmailAsync != nil && EnsureAdtySiteMailConfigured(&lockedSite) == nil {
		brandName := AdtyBrandFor(&lockedSite).Name
		const inviterPageSize = 200
		lastInviterID := 0
		for {
			var inviterIDs []int
			if bErr := model.DB.Model(&model.ReferralBinding{}).
				Where("site_id = ? AND inviter_user_id > ?", siteID, lastInviterID).
				Distinct("inviter_user_id").
				Order("inviter_user_id ASC").
				Limit(inviterPageSize).
				Pluck("inviter_user_id", &inviterIDs).Error; bErr != nil || len(inviterIDs) == 0 {
				break
			}
			lastInviterID = inviterIDs[len(inviterIDs)-1]
			var users []model.User
			if uErr := model.DB.Select("id", "email", "setting").
				Where("id IN ? AND status = ? AND email <> ''", inviterIDs, common.UserStatusEnabled).
				Find(&users).Error; uErr == nil {
				for i := range users {
					u := users[i]
					email := strings.TrimSpace(u.Email)
					if email == "" {
						continue
					}
					var subject string
					var msg AdtyMailMessage
					if AccountMailLanguageForUser(&u) == i18n.LangZhCN {
						subject = brandName + "：" + notifyTitleZh
						msg = AdtyMailMessage{Title: notifyTitleZh, Intro: notifyBodyZh}
					} else {
						subject = brandName + ": " + notifyTitleEn
						msg = AdtyMailMessage{Title: notifyTitleEn, Intro: notifyBodyEn}
					}
					AdtySendSiteEmailAsync(&lockedSite, subject, email, AdtyRenderMail(&lockedSite, msg))
				}
			}
			if len(inviterIDs) < inviterPageSize {
				break
			}
		}
	}
	return nil
}

// Legacy callers receive the same migration message as the retired HTTP endpoints.
var ErrSiteMarketingOwnerOnly = common.NewMessage("Site marketing rules are managed by the site owner")

func LoadAdtyOwnerSiteReferral(siteID, ownerID int) (AdtySiteReferralView, error) {
	var site *model.AdtySite
	var funding adtySiteReferralFunding
	var reserved decimal.Decimal
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		site, err = readOwnerSiteReferralSite(tx, siteID, ownerID)
		if err != nil {
			return err
		}
		funding, err = loadAdtySiteReferralFunding(tx, siteID, false)
		if err != nil || site.InviteFundingStartedAtUS == 0 {
			return err
		}
		hasBillingOperations, err := model.AdtyTableExists(tx, &model.BillingOperation{})
		if err != nil || !hasBillingOperations {
			return err
		}
		// A posted commitment is carried by the commission's own holds.
		// Count neither those funds twice nor money already released on refund.
		return tx.Model(&model.BillingOperation{}).
			Where("site_id = ? AND kind IN ?", siteID, []string{"request", "mj_charge"}).
			Where("state NOT IN ?", []string{model.BillingRefunded, model.BillingCanceled}).
			Where("site_invite_funding IS NOT NULL AND COALESCE(site_invite_funding ->> 'reason', '') = '' AND COALESCE(site_invite_funding ->> 'posted', 'false') <> 'true'").
			Select("COALESCE(SUM(CAST(site_invite_funding ->> 'earnings_usd' AS NUMERIC) + CAST(site_invite_funding ->> 'margin_usd' AS NUMERIC)), 0)").
			Scan(&reserved).Error
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return AdtySiteReferralView{}, err
	}
	methods, networks := site.MarketingPolicy.InviteWithdrawConfig()
	policy := site.MarketingPolicy
	effectiveDays := effectiveSiteInviteObservationDays(policy)
	policy.ObservationDays = &effectiveDays
	policy.USDTNetworkFees = policy.InviteNetworkFees()
	fundingMode := "pre_cutover"
	if site.InviteFundingStartedAtUS > 0 {
		fundingMode = "funded"
	}
	view := AdtySiteReferralView{
		AdtySiteMarketingPolicy:  policy,
		WithdrawMethods:          methods,
		WithdrawUSDTNetworks:     networks,
		AvailableEarningsUSD:     funding.AvailableEarningsUSD.String(),
		AvailableMarginUSD:       funding.AvailableMarginUSD.String(),
		AvailableFundingUSD:      funding.AvailableFundingUSD.String(),
		ReservedFundingUSD:       reserved.String(),
		FundingStatus:            "disabled",
		FundingPauseReason:       siteInviteFundingPauseReason(site),
		FundingMode:              fundingMode,
		InviteFundingStartedAtUS: site.InviteFundingStartedAtUS,
	}
	if row := site.ReferralRateConfig.Data; row != nil {
		view.RateConfigured = true
		view.Rate = row.Rate.String()
		view.Enabled = row.Enabled
	}
	if view.Enabled {
		view.FundingStatus = "ready"
		if view.FundingPauseReason != "" {
			view.FundingStatus = "paused"
		}
	} else if view.FundingPauseReason == "insufficient_funding" {
		view.FundingPauseReason = ""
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
	var team model.AdtyTeam
	if err := model.DB.Select("id", "pricing_version").Where("id = ?", teamID).First(&team).Error; err != nil {
		return err
	}
	_, err = SaveAdtyTeamPricing(AdtyTeamPricingInput{
		TeamID:          teamID,
		ActorID:         ownerID,
		SiteID:          siteID,
		DefaultPayRatio: &value,
		ExpectedVersion: team.PricingVersion,
	})
	return err
}

// ListAdtySiteInvites returns the owner's direct site invites. It does not create any.
func ListAdtySiteInvites(siteID, ownerID int) ([]model.AdtySiteInvite, error) {
	if _, err := verifyOwnerSiteReadable(siteID, ownerID); err != nil {
		return nil, err
	}
	var rawRows []model.ReferralBinding
	if err := model.DB.Where("site_id = ?", siteID).Order("id desc").Limit(50).Find(&rawRows).Error; err != nil {
		return nil, err
	}
	rows := make([]model.AdtySiteInvite, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtySiteInvite())
	}
	return rows, nil
}

const adtySiteCustomerInviteAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
