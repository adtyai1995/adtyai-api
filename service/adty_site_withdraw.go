package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	adtySiteWithdrawMinKey  = "adty_site_withdraw.min_usd"
	adtySiteWithdrawFeeKey  = "adty_site_withdraw.fee_usd"
	adtySiteWithdrawUSDTKey = "adty_site_withdraw.usdt_usd_rate"
)

var (
	ErrAdtySiteWithdrawUnset     = errors.New("site withdrawal rules are not configured")
	ErrAdtySiteWithdrawLocked    = errors.New("withdrawal can no longer be cancelled")
	adtySiteWithdrawUSDTNetworks = []string{"TRC20", "BEP20", "POLYGON", "XLAYER"}
	adtySiteWithdrawMinUSDTRate  = decimal.RequireFromString("0.95")
	adtySiteWithdrawMaxUSDTRate  = decimal.RequireFromString("1.05")
)

func isAllowedAdtySiteWithdrawNetwork(network string) bool {
	switch network {
	case "TRC20", "BEP20", "POLYGON", "XLAYER":
		return true
	default:
		return false
	}
}

// AdtySiteWithdrawRules is Root configuration. Empty or non-positive values are unset.
type AdtySiteWithdrawRules struct {
	MinUSD      string `json:"min_usd"`
	FeeUSD      string `json:"fee_usd"`
	USDTUSDRate string `json:"usdt_usd_rate"`
}

type AdtySiteWithdrawInput struct {
	ExpectedPayout *decimal.Decimal
	SiteID         int
	OwnerID        int
	AmountUSD      decimal.Decimal
	Method         string
	Network        string
	AccountNo      string
	AccountName    string
	QRImageURL     string
	ExpectedRate   decimal.Decimal
	IdempotencyKey string
	ClientIP       string
}

// CanonicalReferralAssetURL strips signed query parameters and returns the
// canonical /api/referral-assets/<name> path when raw is a valid asset URL.
func CanonicalReferralAssetURL(raw string) (string, bool) {
	name, ok := extractReferralAssetName(raw)
	if !ok {
		return "", false
	}
	return "/api/referral-assets/" + name, true
}

func resignSiteWithdrawalQR(row *model.AdtySiteWithdrawal, now time.Time) {
	if row == nil || strings.TrimSpace(row.QRImageURL) == "" {
		return
	}
	row.QRImageURL = ResignReferralAssetURLForWithdrawal(row.QRImageURL, row.OwnerUserId, model.ReferralAssetPurposeWithdrawalQR, now)
}

type adtySiteWithdrawConfig struct {
	Min         decimal.Decimal
	Fee         decimal.Decimal
	USDTUSDRate decimal.Decimal
	USDTUSDRaw  string
}

func SaveAdtySiteWithdrawRulesWithAudit(rules AdtySiteWithdrawRules, operatorID int, clientIP ...string) (string, error) {
	minDec, minRaw, err := requiredPositiveDecimal(rules.MinUSD)
	if err != nil {
		return "", common.NewMessage("Invalid parameters")
	}
	// GAP-P1-15: Allow fee_usd >= 0 (including 0) while strictly requiring fee_usd < min_usd.
	feeDec, feeRaw, err := requiredNonNegativeDecimal(rules.FeeUSD)
	if err != nil {
		return "", common.NewMessage("Invalid parameters")
	}
	if !feeDec.LessThan(minDec) {
		return "", common.NewMessage("Withdrawal fee must be less than minimum withdrawal amount")
	}
	usdtDec, usdtRaw, err := requiredPositiveDecimal(rules.USDTUSDRate)
	if err != nil {
		return "", common.NewMessage("Invalid parameters")
	}
	if usdtDec.LessThan(adtySiteWithdrawMinUSDTRate) || usdtDec.GreaterThan(adtySiteWithdrawMaxUSDTRate) {
		return "", common.NewMessage("USDT/USD rate must be between 0.95 and 1.05")
	}
	values := map[string]string{
		adtySiteWithdrawMinKey:  minRaw,
		adtySiteWithdrawFeeKey:  feeRaw,
		adtySiteWithdrawUSDTKey: usdtRaw,
	}
	after := map[string]any{
		"configured":    true,
		"min_usd":       minRaw,
		"fee_usd":       feeRaw,
		"usdt_usd_rate": usdtRaw,
	}
	var auditEvent *model.AuditLog
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		before := map[string]any{"configured": false}
		if prev, cfgErr := loadAdtySiteWithdrawConfigTx(tx, true); cfgErr == nil {
			before = map[string]any{
				"configured":    true,
				"min_usd":       prev.Min.String(),
				"fee_usd":       prev.Fee.String(),
				"usdt_usd_rate": prev.USDTUSDRaw,
			}
		} else if !errors.Is(cfgErr, ErrAdtySiteWithdrawUnset) {
			return cfgErr
		}
		if err := model.SaveOptionsTx(tx, values); err != nil {
			return err
		}
		var err error
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, operatorID, 0, "site_withdraw_rules", "global", "adty.site_withdraw.rules.update", "", "", firstAdtyAuditIP(clientIP...), before, after, model.AuditResultSuccess)
		return err
	}); err != nil {
		return "", err
	}
	if err := model.ApplyOptionValues(values); err != nil {
		return "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return eventID, nil
}

func siteWithdrawalAuditSnapshot(row *model.AdtySiteWithdrawal) map[string]any {
	if row == nil {
		return nil
	}
	snap := map[string]any{
		"withdrawal_id":   row.Id,
		"site_id":         row.SiteId,
		"owner_user_id":   row.OwnerUserId,
		"amount_usd":      row.AmountUSD.String(),
		"fee_usd":         row.FeeUSD.String(),
		"net_usd":         row.NetUSD.String(),
		"method":          row.Method,
		"payout_amount":   row.PayoutAmount,
		"payout_currency": row.PayoutCurrency,
		"status":          row.Status,
		"attempt_number":  row.AttemptNumber,
		"attempt_open":    row.AttemptOpen,
	}
	if row.Network != "" {
		snap["network"] = row.Network
	}
	if row.TxID != "" {
		snap["tx_id"] = row.TxID
	}
	if row.QRImageURL != "" {
		snap["qr_image_url"] = row.QRImageURL
	}
	return snap
}

func requiredPositiveDecimal(raw string) (decimal.Decimal, string, error) {
	trimmed := strings.TrimSpace(raw)
	value, err := common.ParseBoundedDecimalString(trimmed, 12, 8)
	if err != nil || !value.IsPositive() {
		return decimal.Zero, "", ErrAdtySiteWithdrawUnset
	}
	return value, trimmed, nil
}

func requiredNonNegativeDecimal(raw string) (decimal.Decimal, string, error) {
	trimmed := strings.TrimSpace(raw)
	value, err := common.ParseBoundedDecimalString(trimmed, 12, 8)
	if err != nil || value.IsNegative() {
		return decimal.Zero, "", ErrAdtySiteWithdrawUnset
	}
	return value, trimmed, nil
}

func loadAdtySiteWithdrawConfigTx(tx *gorm.DB, lock bool) (adtySiteWithdrawConfig, error) {
	var cfg adtySiteWithdrawConfig
	var err error
	// Lock/read keys in strict lexicographical order matching SaveOptionsTx
	// (fee_usd < min_usd < usdt_usd_rate) to avoid deadlocks.
	// GAP-P1-15: Enforce fee_usd >= 0, fee_usd < min_usd, and mandatory
	// usdt_usd_rate in [0.95, 1.05] symmetrically on read as well as write.
	if cfg.Fee, _, err = readNonNegativeOptionTx(tx, adtySiteWithdrawFeeKey, lock); err != nil {
		return cfg, err
	}
	if cfg.Min, _, err = readPositiveOptionTx(tx, adtySiteWithdrawMinKey, lock); err != nil {
		return cfg, err
	}
	if cfg.USDTUSDRate, cfg.USDTUSDRaw, err = readPositiveOptionTx(tx, adtySiteWithdrawUSDTKey, lock); err != nil {
		return cfg, err
	}
	if !cfg.Fee.LessThan(cfg.Min) {
		return cfg, ErrAdtySiteWithdrawUnset
	}
	if cfg.USDTUSDRate.LessThan(adtySiteWithdrawMinUSDTRate) || cfg.USDTUSDRate.GreaterThan(adtySiteWithdrawMaxUSDTRate) {
		return cfg, ErrAdtySiteWithdrawUnset
	}
	return cfg, nil
}

func readNonNegativeOptionTx(tx *gorm.DB, key string, lock bool) (decimal.Decimal, string, error) {
	var (
		raw string
		ok  bool
		err error
	)
	if lock {
		raw, ok, err = model.ReadOptionForUpdate(tx, key)
	} else {
		raw, ok, err = model.ReadOptionInTx(tx, key)
	}
	if err != nil {
		return decimal.Zero, "", err
	}
	if !ok {
		return decimal.Zero, "", ErrAdtySiteWithdrawUnset
	}
	return requiredNonNegativeDecimal(raw)
}

func readPositiveOptionTx(tx *gorm.DB, key string, lock bool) (decimal.Decimal, string, error) {
	var (
		raw string
		ok  bool
		err error
	)
	if lock {
		raw, ok, err = model.ReadOptionForUpdate(tx, key)
	} else {
		raw, ok, err = model.ReadOptionInTx(tx, key)
	}
	if err != nil {
		return decimal.Zero, "", err
	}
	if !ok {
		return decimal.Zero, "", ErrAdtySiteWithdrawUnset
	}
	return requiredPositiveDecimal(raw)
}

// AdtySiteWithdrawRulesView is what the owner page may show. Unset rules stay blank.
type AdtySiteWithdrawRulesView struct {
	Configured  bool     `json:"configured"`
	MinUSD      string   `json:"min_usd,omitempty"`
	FeeUSD      string   `json:"fee_usd,omitempty"`
	USDTUSDRate string   `json:"usdt_usd_rate,omitempty"`
	Methods     []string `json:"methods"`
	Networks    []string `json:"networks"`
}

func LoadAdtySiteWithdrawRules() (AdtySiteWithdrawRulesView, error) {
	view := AdtySiteWithdrawRulesView{
		Methods:  []string{"usdt"},
		Networks: append([]string(nil), adtySiteWithdrawUSDTNetworks...),
	}
	cfg, err := loadAdtySiteWithdrawConfigTx(model.DB, false)
	if errors.Is(err, ErrAdtySiteWithdrawUnset) {
		return view, nil
	}
	if err != nil {
		return view, err
	}
	view.Configured = true
	view.MinUSD = cfg.Min.String()
	view.FeeUSD = cfg.Fee.String()
	view.USDTUSDRate = cfg.USDTUSDRaw
	return view, nil
}

func PageAdtySiteWithdrawals(siteID, ownerID int, status, number string, offset, limit int) ([]model.AdtySiteWithdrawal, int64, error) {
	q := model.DB.Model(&model.AdtyWithdrawal{}).Scopes(model.AdtyWithdrawalOwnerScope(siteID, ownerID))
	if status != "" {
		q = q.Where("status = ?", model.NormalizeAdtyWithdrawalStatus(status))
	}
	if number != "" {
		id, err := strconv.ParseInt(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(number)), "WD-SITE-"), 10, 64)
		if err != nil || id <= 0 {
			return nil, 0, common.NewMessage("Invalid parameters")
		}
		q = q.Where("id = ?", id)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rawRows []model.AdtyWithdrawal
	if err := q.Order("id DESC").Offset(offset).Limit(limit).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	now := time.Now()
	rows := make([]model.AdtySiteWithdrawal, 0, len(rawRows))
	for _, raw := range rawRows {
		row := raw.ToAdtySiteWithdrawal()
		resignSiteWithdrawalQR(&row, now)
		rows = append(rows, row)
	}
	return rows, total, nil
}

// AdtySiteWithdrawalAdminRow is one withdrawal in Root's review list. The
// subdomain lets the reviewer tell sites apart without opening each one.
type AdtySiteWithdrawalAdminRow struct {
	model.AdtySiteWithdrawal
	Subdomain string `json:"subdomain"`
}

// ListAdtySiteWithdrawalsForAdmin lists every site's withdrawals (earnings and
// archived margin refunds), newest first, optionally narrowed to one status/domain.
func ListAdtySiteWithdrawalsForAdmin(status string, offset, limit int, domainFilter ...string) ([]AdtySiteWithdrawalAdminRow, int64, error) {
	switch status {
	case "", model.AdtySiteWithdrawPending, model.AdtySiteWithdrawPaying, model.AdtySiteWithdrawPaid,
		model.AdtySiteWithdrawRejected, model.AdtySiteWithdrawCancelled, model.AdtyWithdrawalStatusCanceled:
	default:
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	domains := []string{model.AdtyWithdrawalDomainSiteOwner, model.AdtyWithdrawalDomainSiteOwnerMarginRefund}
	if len(domainFilter) > 0 && strings.TrimSpace(domainFilter[0]) != "" {
		switch strings.TrimSpace(domainFilter[0]) {
		case model.AdtyWithdrawalDomainSiteOwner:
			domains = []string{model.AdtyWithdrawalDomainSiteOwner}
		case model.AdtyWithdrawalDomainSiteOwnerMarginRefund:
			domains = []string{model.AdtyWithdrawalDomainSiteOwnerMarginRefund}
		default:
			return nil, 0, common.NewMessage("Invalid parameters")
		}
	}
	query := model.DB.Model(&model.AdtyWithdrawal{}).Where("domain IN ?", domains)
	if status != "" {
		query = query.Where("status = ?", model.NormalizeAdtyWithdrawalStatus(status))
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rawRows []model.AdtyWithdrawal
	if err := query.Order("id desc").Offset(offset).Limit(limit).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	siteIDs := make([]int, 0, len(rawRows))
	for _, raw := range rawRows {
		siteIDs = append(siteIDs, raw.SiteId)
	}
	subdomains := map[int]string{}
	if len(siteIDs) > 0 {
		var sites []model.AdtySite
		if err := model.DB.Select("id", "subdomain").Where("id IN ?", siteIDs).Find(&sites).Error; err != nil {
			return nil, 0, err
		}
		for _, site := range sites {
			subdomains[site.Id] = site.Subdomain
		}
	}
	now := time.Now()
	items := make([]AdtySiteWithdrawalAdminRow, 0, len(rawRows))
	for _, raw := range rawRows {
		row := raw.ToAdtySiteWithdrawal()
		resignSiteWithdrawalQR(&row, now)
		items = append(items, AdtySiteWithdrawalAdminRow{AdtySiteWithdrawal: row, Subdomain: subdomains[row.SiteId]})
	}
	return items, total, nil
}

func siteWithdrawalPayout(net, rate decimal.Decimal, method string) decimal.Decimal {
	precision := int32(2)
	if method == "usdt" {
		precision = 6
	}
	return net.Mul(rate).Round(precision)
}

func QuoteSiteWithdrawal(amount decimal.Decimal, method string) (decimal.Decimal, error) {
	normalized := strings.ToLower(strings.TrimSpace(method))
	if normalized == "" {
		normalized = "usdt"
	}
	if normalized != "usdt" {
		return decimal.Zero, common.NewMessage("Only USDT withdrawal is supported")
	}
	cfg, err := loadAdtySiteWithdrawConfigTx(model.DB, false)
	if err != nil {
		return decimal.Zero, err
	}
	if !amount.Equal(amount.Round(8)) || amount.LessThan(cfg.Min) || !amount.GreaterThan(cfg.Fee) {
		return decimal.Zero, common.NewMessage("Invalid parameters")
	}
	payout := siteWithdrawalPayout(amount.Sub(cfg.Fee), cfg.USDTUSDRate, normalized)
	if !payout.IsPositive() {
		return decimal.Zero, common.NewMessage("The payout amount is too small")
	}
	return payout, nil
}

func adtySiteWithdrawScopedKey(siteID int, rawKey string) string {
	return "s" + strconv.Itoa(siteID) + ":" + common.Sha1([]byte(rawKey))
}

func adtySiteWithdrawLedgerKey(prefix string, siteID int, storedKey string) string {
	full := prefix + storedKey
	if len(full) <= 128 {
		return full
	}
	return prefix + "s" + strconv.Itoa(siteID) + ":" + common.Sha1([]byte(storedKey))
}

func CreateAdtySiteWithdrawal(input AdtySiteWithdrawInput) (*model.AdtySiteWithdrawal, error) {
	method := strings.ToLower(strings.TrimSpace(input.Method))
	if method != "usdt" {
		return nil, common.NewMessage("Only USDT withdrawal is supported")
	}
	amount := input.AmountUSD
	if !amount.IsPositive() || !amount.Equal(amount.Round(8)) {
		return nil, common.NewMessage("Enter a withdrawal amount")
	}
	rawKey := strings.TrimSpace(input.IdempotencyKey)
	if rawKey == "" || len(rawKey) > 128 {
		return nil, common.NewMessage("Invalid idempotency key")
	}
	scopedKey := adtySiteWithdrawScopedKey(input.SiteID, rawKey)
	accountNo := strings.TrimSpace(input.AccountNo)
	accountName := ""
	normalizedQR := ""
	network := strings.ToUpper(strings.TrimSpace(input.Network))
	if !isAllowedAdtySiteWithdrawNetwork(network) {
		return nil, common.NewMessage("Unsupported USDT network")
	}
	if !ValidateUSDTAddress(network, accountNo) {
		return nil, common.NewMessage("The address does not match the {{network}} network", map[string]any{"network": network})
	}
	input.Network = network
	// P1-10: Before acquiring the withdrawal transaction's options lock, quickly
	// refresh auto-mode active sites so stale required_balance from earlier
	// margin changes never falsely blocks a legitimate withdrawal.
	if input.SiteID > 0 {
		var preSite model.AdtySite
		if preErr := model.DB.Select("id", "status", "tier_mode").
			Where("id = ?", input.SiteID).
			Limit(1).
			Find(&preSite).Error; preErr == nil && preSite.Id > 0 && preSite.Status == model.AdtySiteStatusActive {
			mode := strings.TrimSpace(preSite.TierMode)
			if mode == "" || mode == AdtySiteTierModeAuto {
				if _, refreshErr := RefreshAdtySiteAutoTier(input.SiteID, time.Now().Unix()); refreshErr != nil {
					common.SysLog(common.LogText("site tier: refresh before withdrawal site %d: %s", input.SiteID, refreshErr.Error()))
				}
			}
		}
	}
	var created *model.AdtySiteWithdrawal
	var auditEvent *model.AuditLog
	var replayed bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		created = nil
		auditEvent = nil
		replayed = false
		// B2-P1-06: Follow canonical global lock order options (key ASC) -> adty_sites
		// so concurrent SaveOptionsTx never forms an AB-BA deadlock cycle.
		cfg, err := loadAdtySiteWithdrawConfigTx(tx, true)
		if err != nil {
			return err
		}
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&site, input.SiteID).Error; err != nil {
			return err
		}
		if site.OwnerUserId != input.OwnerID {
			var count int64
			if err := ArchivedAdtyOwnerSites(tx, input.OwnerID).Where("id = ?", site.Id).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 || input.OwnerID <= 0 {
				return ErrAdtySiteNotOwner
			}
		}
		var existingRaw []model.AdtyWithdrawal
		if err := tx.Where("domain = ? AND (idempotency_key = ? OR (site_id = ? AND idempotency_key = ?))", model.AdtyWithdrawalDomainSiteOwner, scopedKey, input.SiteID, rawKey).Limit(1).Find(&existingRaw).Error; err != nil {
			return err
		}
		if len(existingRaw) > 0 {
			existingRow := existingRaw[0].ToAdtySiteWithdrawal()
			existingOwner, err := model.ResolveAdtySiteFinancialOwnerTx(tx, existingRow.SiteId, existingRow.OwnerUserId)
			if err != nil {
				return err
			}
			existingPayout, payoutErr := decimal.NewFromString(existingRow.PayoutAmount)
			if input.ExpectedPayout != nil && (payoutErr != nil || !input.ExpectedPayout.Equal(existingPayout)) {
				return model.ErrAdtyIdempotencyConflict
			}
			existingRate, rateErr := decimal.NewFromString(existingRow.Rate)
			existingQR := strings.TrimSpace(existingRow.QRImageURL)
			if canonical, ok := CanonicalReferralAssetURL(existingQR); ok {
				existingQR = canonical
			}
			if existingRow.SiteId != input.SiteID || existingOwner != input.OwnerID ||
				!existingRow.AmountUSD.Equal(amount) || existingRow.Method != method ||
				existingRow.Network != input.Network || existingRow.AccountNo != accountNo ||
				existingRow.AccountName != accountName || existingQR != normalizedQR ||
				rateErr != nil || !existingRate.Equal(input.ExpectedRate) {
				return model.ErrAdtyIdempotencyConflict
			}
			created = &existingRow
			replayed = true
			return nil
		}
		currentOwner := site.OwnerUserId == input.OwnerID
		if currentOwner && site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusClosing && site.Status != model.AdtySiteStatusClosed {
			return common.NewMessage("No permission to perform this action")
		}
		if strings.TrimSpace(site.SettleHoldReason) != "" {
			return ErrAdtySiteSettlementHeld
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: site.Id, AccountID: input.OwnerID}); err != nil {
			return err
		}
		if amount.LessThan(cfg.Min) || !amount.GreaterThan(cfg.Fee) {
			return common.NewMessage("The amount is below the configured withdrawal minimum")
		}
		rate := cfg.USDTUSDRate
		rateRaw := cfg.USDTUSDRaw
		currency := "USDT"
		if !rate.Equal(input.ExpectedRate) {
			return &RateChangedError{Change: ReferralRateChange{Rate: rate.String(), UpdatedAt: time.Now().Unix()}}
		}
		net := amount.Sub(cfg.Fee)
		payout := siteWithdrawalPayout(net, rate, method)
		if !payout.IsPositive() {
			return common.NewMessage("The payout amount is too small")
		}
		if input.ExpectedPayout != nil && !input.ExpectedPayout.Equal(payout) {
			return common.NewMessage("Withdrawal quote changed. Confirm the updated amount.")
		}
		if site.Status == model.AdtySiteStatusActive {
			if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
			var margin model.AdtySiteWallet
			if err := tx.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletMargin).First(&margin).Error; err != nil {
				return err
			}
			requiredFloor := margin.RequiredBalance
			if code := strings.TrimSpace(site.TierCode); code != "" {
				if hasTierTable, tErr := model.AdtyTableExists(tx, &model.AdtySiteTier{}); tErr != nil {
					return tErr
				} else if hasTierTable {
					var tier model.AdtySiteTier
					res := tx.Select("deposit_usd").Where("code = ? AND enabled = ?", code, true).Limit(1).Find(&tier)
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected > 0 && tier.DepositUSD.GreaterThan(requiredFloor) {
						requiredFloor = tier.DepositUSD
					}
				}
			}
			if requiredFloor.IsPositive() && margin.Balance.Sub(margin.ExcessFrozenUSD).LessThan(requiredFloor) {
				return common.NewMessage("Margin balance is below your current site level requirement; please top up margin first")
			}
		}
		// ISS-R1-0018: freeze earnings on application without decrementing Balance until paid.
		if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "earning_withdraw_freeze", HoldDelta: amount, IdempotencyKey: adtySiteWithdrawLedgerKey("site-withdraw:", site.Id, scopedKey), OperatorID: input.OwnerID, RefType: "site_withdraw", RefID: scopedKey,
		}); err != nil {
			return err
		}
		key := scopedKey
		row := &model.AdtySiteWithdrawal{
			SiteId: site.Id, OwnerUserId: input.OwnerID, AmountUSD: amount, FeeUSD: cfg.Fee, NetUSD: net,
			Method: method, Network: input.Network, AccountNo: accountNo, AccountName: accountName,
			QRImageURL: normalizedQR, Rate: rateRaw, PayoutAmount: payout.String(), PayoutCurrency: currency,
			Status: model.AdtySiteWithdrawPending, IdempotencyKey: key,
		}
		rawRow := model.FromAdtySiteWithdrawal(row)
		rawRow.OverlapCheckPending = true
		if err := tx.Create(&rawRow).Error; err != nil {
			return err
		}
		row.Id = rawRow.Id
		row.CreatedAt = rawRow.CreatedAt
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, input.OwnerID, site.Id, "site_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_withdraw.create", "", "", input.ClientIP, nil, siteWithdrawalAuditSnapshot(row), model.AuditResultSuccess)
		if err != nil {
			return err
		}
		created = row
		return nil
	})
	if err == nil && auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if err == nil && !replayed && created != nil {
		if overlapErr := completeAdtyWithdrawalOverlapCheck(model.DB, created.Id); overlapErr != nil {
			common.SysLog(common.LogText("partner payout overlap check site %d withdrawal %d: %s", created.SiteId, created.Id, overlapErr.Error()))
		}
	}
	return created, err
}

func detectAdtyPartnerPayoutOverlap(wd *model.AdtySiteWithdrawal, referrerSiteID int) error {
	return model.DB.Transaction(func(tx *gorm.DB) error {
		return detectAdtyPartnerPayoutOverlapTx(tx, wd, referrerSiteID)
	})
}

func retryAdtyWithdrawalOverlapChecks(ctx context.Context, _ int64) {
	db := model.DB.WithContext(ctx)
	var ids []int64
	if err := db.Model(&model.AdtyWithdrawal{}).Where("overlap_check_pending = ?", true).
		Order("id").Limit(200).Pluck("id", &ids).Error; err != nil {
		common.SysError(common.LogText("load pending withdrawal overlap checks: %s", err))
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if err := completeAdtyWithdrawalOverlapCheck(db, id); err != nil {
			common.SysError(common.LogText("withdrawal overlap check %d: %s", id, err))
		}
	}
}

func completeAdtyWithdrawalOverlapCheck(db *gorm.DB, id int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var row model.AdtyWithdrawal
		res := model.AdtyLockForUpdate(tx).Where("id = ? AND overlap_check_pending = ?", id, true).Limit(1).Find(&row)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		wd := row.ToAdtySiteWithdrawal()
		if err := detectAdtyPartnerPayoutOverlapTx(tx, &wd, 0); err != nil {
			return err
		}
		return tx.Model(&row).Update("overlap_check_pending", false).Error
	})
}

func detectAdtyPartnerPayoutOverlapTx(tx *gorm.DB, wd *model.AdtySiteWithdrawal, referrerSiteID int) error {
	if wd == nil || wd.SiteId <= 0 {
		return nil
	}
	normalizedAccount := strings.ToLower(strings.TrimSpace(wd.AccountNo))
	if normalizedAccount == "" {
		return nil
	}
	// P1-13: Match idx_adty_withdrawals_site_owner_acct_norm_v2 partial predicate verbatim
	// and deduplicate per site_id (latest withdrawal per distinct site) so high-frequency
	// withdrawals from an unrelated site cannot evict partner-tree matches past LIMIT 200.
	const (
		maxCandidateSites  = 200
		maxEvidenceMatches = 20
		maxRelationHops    = 5
	)
	const matchWhere = "domain IN ('site_owner', 'site_owner_margin_refund') AND account_no <> '' AND status NOT IN ('canceled', 'cancelled', 'rejected') AND LOWER(TRIM(account_no)) = ? AND site_id <> ?"
	var latestBySite []struct {
		SiteId int   `gorm:"column:site_id"`
		MaxId  int64 `gorm:"column:max_id"`
	}
	if err := tx.Model(&model.AdtyWithdrawal{}).
		Select("site_id, MAX(id) AS max_id").
		Where(matchWhere, normalizedAccount, wd.SiteId).
		Group("site_id").
		Order("max_id DESC").
		Limit(maxCandidateSites).
		Scan(&latestBySite).Error; err != nil {
		return err
	}
	if len(latestBySite) == 0 {
		return nil
	}
	candidateIDs := make([]int64, 0, len(latestBySite))
	for _, row := range latestBySite {
		if row.MaxId > 0 {
			candidateIDs = append(candidateIDs, row.MaxId)
		}
	}
	if len(candidateIDs) == 0 {
		return nil
	}
	var candidates []model.AdtyWithdrawal
	if err := tx.Select("id", "site_id", "domain", "status", "account_no").
		Where("id IN ?", candidateIDs).
		Order("id DESC").
		Find(&candidates).Error; err != nil {
		return err
	}
	if len(candidates) == 0 {
		return nil
	}
	parentOf := make(map[int]int, len(candidates)+maxRelationHops+1)
	frontier := make([]int, 0, len(candidates)+2)
	queued := make(map[int]struct{}, len(candidates)+2)
	enqueue := func(id int) {
		if id <= 0 {
			return
		}
		if _, loaded := parentOf[id]; loaded {
			return
		}
		if _, dup := queued[id]; dup {
			return
		}
		queued[id] = struct{}{}
		frontier = append(frontier, id)
	}
	if referrerSiteID > 0 && referrerSiteID != wd.SiteId {
		parentOf[wd.SiteId] = referrerSiteID
		enqueue(referrerSiteID)
	} else {
		enqueue(wd.SiteId)
	}
	for _, c := range candidates {
		enqueue(c.SiteId)
	}
	for range maxRelationHops {
		if len(frontier) == 0 {
			break
		}
		batch := frontier
		frontier = nil
		var rows []struct {
			Id             int
			ReferrerSiteId int
		}
		if err := tx.Model(&model.AdtySite{}).
			Select("id", "referrer_site_id").
			Where("id IN ?", batch).
			Find(&rows).Error; err != nil {
			return err
		}
		for _, id := range batch {
			parentOf[id] = 0
		}
		for _, row := range rows {
			if row.ReferrerSiteId > 0 && row.ReferrerSiteId != row.Id {
				parentOf[row.Id] = row.ReferrerSiteId
				enqueue(row.ReferrerSiteId)
			}
		}
	}

	currentAncestors := make(map[int]struct{}, maxRelationHops)
	seenCurrent := map[int]struct{}{wd.SiteId: {}}
	cur := wd.SiteId
	for range maxRelationHops {
		next := parentOf[cur]
		if next <= 0 {
			break
		}
		if _, loop := seenCurrent[next]; loop {
			break
		}
		seenCurrent[next] = struct{}{}
		currentAncestors[next] = struct{}{}
		cur = next
	}
	currentDirectParent := parentOf[wd.SiteId]

	relatedSiteCache := make(map[int]bool, len(candidates))
	matches := make([]model.AdtyWithdrawal, 0, min(len(candidates), maxEvidenceMatches))
	for _, c := range candidates {
		if c.SiteId <= 0 || c.SiteId == wd.SiteId {
			continue
		}
		related, checked := relatedSiteCache[c.SiteId]
		if !checked {
			if _, isAnc := currentAncestors[c.SiteId]; isAnc {
				related = true
			} else if currentDirectParent > 0 && parentOf[c.SiteId] == currentDirectParent {
				related = true
			} else {
				seenCand := map[int]struct{}{c.SiteId: {}}
				node := c.SiteId
				for range maxRelationHops {
					next := parentOf[node]
					if next <= 0 {
						break
					}
					if next == wd.SiteId {
						related = true
						break
					}
					if _, loop := seenCand[next]; loop {
						break
					}
					seenCand[next] = struct{}{}
					node = next
				}
			}
			relatedSiteCache[c.SiteId] = related
		}
		if related {
			matches = append(matches, c)
			if len(matches) >= maxEvidenceMatches {
				break
			}
		}
	}
	if len(matches) == 0 {
		return nil
	}
	hasTable, err := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{})
	if err != nil || !hasTable {
		return err
	}
	matchedSiteIDs := make([]int, 0, len(matches))
	matchedWithdrawalIDs := make([]int64, 0, len(matches))
	seenSite := make(map[int]struct{}, len(matches))
	for _, m := range matches {
		matchedWithdrawalIDs = append(matchedWithdrawalIDs, m.Id)
		if _, ok := seenSite[m.SiteId]; !ok {
			seenSite[m.SiteId] = struct{}{}
			matchedSiteIDs = append(matchedSiteIDs, m.SiteId)
		}
	}
	return upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
		Kind:       "partner_payout_overlap",
		Ref:        fmt.Sprintf("site:%d:wd:%d", wd.SiteId, wd.Id),
		OrderRef:   fmt.Sprintf("WD-SITE-%d", wd.Id),
		SiteID:     wd.SiteId,
		AccountID:  wd.OwnerUserId,
		Difference: wd.AmountUSD.String(),
		Evidence: mustAnomalyEvidence(map[string]any{
			"site_id":                wd.SiteId,
			"withdrawal_id":          wd.Id,
			"owner_user_id":          wd.OwnerUserId,
			"network":                wd.Network,
			"account_no":             wd.AccountNo,
			"matched_site_ids":       matchedSiteIDs,
			"matched_withdrawal_ids": matchedWithdrawalIDs,
		}),
	})
}

func adtySiteWithdrawalWalletParams(row *model.AdtySiteWithdrawal) (walletKind, paidType, releaseType, paidPrefix, releasePrefix, refType string, skipCycle bool) {
	if row != nil && row.Domain == model.AdtyWithdrawalDomainSiteOwnerMarginRefund {
		return model.AdtySiteWalletMargin, "margin_refund_paid", "margin_refund_release",
			"site-margin-refund-paid:", "site-margin-refund-release:", "site_margin_refund", true
	}
	return model.AdtySiteWalletEarnings, "earning_withdraw_paid", "earning_withdraw_release",
		"site-withdraw-paid:", "site-withdraw-release:", "site_withdraw", false
}

// PageAdtySiteMarginRefunds lists archived-site full margin refund requests for siteID.
func PageAdtySiteMarginRefunds(siteID, ownerID int, status string, offset, limit int) ([]model.AdtySiteWithdrawal, int64, error) {
	q := model.DB.Model(&model.AdtyWithdrawal{}).
		Where("domain = ? AND site_id = ? AND user_id = ?", model.AdtyWithdrawalDomainSiteOwnerMarginRefund, siteID, ownerID)
	if status != "" {
		q = q.Where("status = ?", model.NormalizeAdtyWithdrawalStatus(status))
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rawRows []model.AdtyWithdrawal
	if err := q.Order("id DESC").Offset(offset).Limit(limit).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]model.AdtySiteWithdrawal, 0, len(rawRows))
	for _, raw := range rawRows {
		rows = append(rows, raw.ToAdtySiteWithdrawal())
	}
	return rows, total, nil
}

// CreateAdtySiteMarginRefund submits a one-shot full USDT 4-chain margin refund
// for an archived (closed) subsite once all freezes, negative offsets, pending
// vouchers, pending site-invite withdrawals, and open anomalies/orphans are cleared
// (GAP-P1-12 / A.16.6). Exempt from the 0.1T margin floor.
func CreateAdtySiteMarginRefund(input AdtySiteWithdrawInput) (*model.AdtySiteWithdrawal, error) {
	method := strings.ToLower(strings.TrimSpace(input.Method))
	if method == "" {
		method = "usdt"
	}
	if method != "usdt" {
		return nil, common.NewMessage("Only USDT withdrawal is supported")
	}
	rawKey := strings.TrimSpace(input.IdempotencyKey)
	if rawKey == "" || len(rawKey) > 128 {
		return nil, common.NewMessage("Invalid idempotency key")
	}
	scopedKey := adtySiteWithdrawScopedKey(input.SiteID, rawKey)
	accountNo := strings.TrimSpace(input.AccountNo)
	network := strings.ToUpper(strings.TrimSpace(input.Network))
	if !isAllowedAdtySiteWithdrawNetwork(network) {
		return nil, common.NewMessage("Unsupported USDT network")
	}
	if !ValidateUSDTAddress(network, accountNo) {
		return nil, common.NewMessage("The address does not match the {{network}} network", map[string]any{"network": network})
	}

	var created *model.AdtySiteWithdrawal
	var auditEvent *model.AuditLog
	var replayed bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		created = nil
		auditEvent = nil
		replayed = false
		cfg, err := loadAdtySiteWithdrawConfigTx(tx, true)
		if err != nil {
			return err
		}
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&site, input.SiteID).Error; err != nil {
			return err
		}
		if site.Status != model.AdtySiteStatusClosed {
			return common.NewMessage("Margin refund is only available after the site is closed")
		}
		var archCount int64
		if err := ArchivedAdtyOwnerSites(tx, input.OwnerID).Where("id = ?", site.Id).Count(&archCount).Error; err != nil {
			return err
		}
		if archCount == 0 || input.OwnerID <= 0 {
			return ErrAdtySiteNotOwner
		}

		// Idempotency replay check before live balance checks.
		var existingRaw []model.AdtyWithdrawal
		if err := tx.Where("domain = ? AND (idempotency_key = ? OR (site_id = ? AND idempotency_key = ?))",
			model.AdtyWithdrawalDomainSiteOwnerMarginRefund, scopedKey, input.SiteID, rawKey).
			Limit(1).Find(&existingRaw).Error; err != nil {
			return err
		}
		if len(existingRaw) > 0 {
			existingRow := existingRaw[0].ToAdtySiteWithdrawal()
			existingPayout, payoutErr := decimal.NewFromString(existingRow.PayoutAmount)
			if input.ExpectedPayout != nil && (payoutErr != nil || !input.ExpectedPayout.Equal(existingPayout)) {
				return model.ErrAdtyIdempotencyConflict
			}
			existingRate, rateErr := decimal.NewFromString(existingRow.Rate)
			if existingRow.SiteId != input.SiteID || existingRow.OwnerUserId != input.OwnerID ||
				existingRow.Network != network || existingRow.AccountNo != accountNo ||
				rateErr != nil || !existingRate.Equal(input.ExpectedRate) ||
				(input.AmountUSD.IsPositive() && !existingRow.AmountUSD.Equal(input.AmountUSD)) {
				return model.ErrAdtyIdempotencyConflict
			}
			created = &existingRow
			replayed = true
			return nil
		}

		if strings.TrimSpace(site.SettleHoldReason) != "" {
			return ErrAdtySiteSettlementHeld
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: site.Id, AccountID: input.OwnerID}); err != nil {
			return err
		}
		if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		var margin model.AdtySiteWallet
		if err := tx.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletMargin).First(&margin).Error; err != nil {
			return err
		}
		if !margin.Balance.IsPositive() {
			return common.NewMessage("Margin wallet balance is zero")
		}
		if margin.FrozenUSD.IsPositive() || margin.ExcessFrozenUSD.IsPositive() {
			return common.NewMessage("Margin wallet still has frozen funds; wait until all freezes are released")
		}
		negTotal, negErr := adtySiteOwnerPendingNegativeTx(tx, site.Id, true)
		if negErr != nil {
			return negErr
		}
		if negTotal.IsPositive() {
			return common.NewMessage("Outstanding negative balance must be cleared before margin refund")
		}
		if hasVoucher, vErr := model.AdtyTableExists(tx, &model.AdtyVoucher{}); vErr != nil {
			return vErr
		} else if hasVoucher {
			var openVouchers int64
			if err := tx.Model(&model.AdtyVoucher{}).
				Where("source_site_id = ? AND purpose = ? AND status IN ?", site.Id, model.AdtyVoucherPurposeSiteCustomer, []string{model.AdtyVoucherStatusPending, model.AdtyVoucherStatusFrozen}).
				Count(&openVouchers).Error; err != nil {
				return err
			}
			if openVouchers > 0 {
				return common.NewMessage("Unredeemed customer vouchers must be resolved before margin refund")
			}
		}
		var openInviteWds int64
		if err := tx.Model(&model.AdtyWithdrawal{}).
			Where("domain = ? AND site_id = ? AND status IN ?", model.AdtyWithdrawalDomainSiteInvite, site.Id, []string{model.AdtyWithdrawalStatusPending, model.AdtyWithdrawalStatusApproved}).
			Count(&openInviteWds).Error; err != nil {
			return err
		}
		if openInviteWds > 0 {
			return common.NewMessage("Pending site invite withdrawals must be resolved before margin refund")
		}
		if hasRC, rcErr := model.AdtyTableExists(tx, &model.ReferralCommission{}); rcErr != nil {
			return rcErr
		} else if hasRC {
			var openSiteInviteComms int64
			if err := tx.Model(&model.ReferralCommission{}).
				Where("program_kind = ? AND site_id = ? AND status IN ?",
					model.ReferralProgramSiteInvite, site.Id,
					[]string{model.AdtySiteCommissionPendingCoverage, model.AdtySiteCommissionRiskHeld, model.AdtySiteCommissionCovered}).
				Count(&openSiteInviteComms).Error; err != nil {
				return err
			}
			if openSiteInviteComms > 0 {
				return common.NewMessage("Pending site invite commissions must be resolved before margin refund")
			}
			var pendingPartnerComms int64
			if err := tx.Model(&model.ReferralCommission{}).
				Where("program_kind = ? AND site_id = ? AND status = ?",
					model.ReferralProgramSitePartner, site.Id, model.ReferralCommissionStatusPending).
				Count(&pendingPartnerComms).Error; err != nil {
				return err
			}
			if pendingPartnerComms > 0 {
				return common.NewMessage("Pending partner referral commissions must be resolved before margin refund")
			}
		}
		var openRefunds int64
		if err := tx.Model(&model.AdtyWithdrawal{}).
			Where("domain = ? AND site_id = ? AND status IN ?", model.AdtyWithdrawalDomainSiteOwnerMarginRefund, site.Id, []string{model.AdtyWithdrawalStatusPending, model.AdtyWithdrawalStatusPaying}).
			Count(&openRefunds).Error; err != nil {
			return err
		}
		if openRefunds > 0 {
			return common.NewMessage("A margin refund request is already in progress")
		}
		if err := checkAdtySiteCloseBlockersTx(tx, site.Id); err != nil {
			return err
		}
		if err := checkAdtySiteMarginRefundPendingSettlementTx(tx, site.Id); err != nil {
			return err
		}

		// One-shot full refund of the entire remaining margin balance.
		amount := margin.Balance
		if input.AmountUSD.IsPositive() && !input.AmountUSD.Equal(amount) {
			return common.NewMessage("Margin refund must request the full remaining margin balance")
		}
		if !amount.GreaterThan(cfg.Fee) {
			return common.NewMessage("The amount must be larger than the withdrawal fee")
		}
		rate := cfg.USDTUSDRate
		rateRaw := cfg.USDTUSDRaw
		if !rate.Equal(input.ExpectedRate) {
			return &RateChangedError{Change: ReferralRateChange{Rate: rate.String(), UpdatedAt: time.Now().Unix()}}
		}
		net := amount.Sub(cfg.Fee)
		payout := siteWithdrawalPayout(net, rate, method)
		if !payout.IsPositive() {
			return common.NewMessage("The payout amount is too small")
		}
		if input.ExpectedPayout != nil && !input.ExpectedPayout.Equal(payout) {
			return common.NewMessage("Withdrawal quote changed. Confirm the updated amount.")
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletMargin, decimal.Zero, AdtySiteWalletChange{
			Type: "margin_refund_freeze", HoldDelta: amount, SkipMarginCycleCheck: true,
			IdempotencyKey: adtySiteWithdrawLedgerKey("site-margin-refund:", site.Id, scopedKey),
			OperatorID:     input.OwnerID, RefType: "site_margin_refund", RefID: scopedKey,
		}); err != nil {
			return err
		}
		row := &model.AdtySiteWithdrawal{
			Domain: model.AdtyWithdrawalDomainSiteOwnerMarginRefund,
			SiteId: site.Id, OwnerUserId: input.OwnerID, AmountUSD: amount, FeeUSD: cfg.Fee, NetUSD: net,
			Method: method, Network: network, AccountNo: accountNo,
			Rate: rateRaw, PayoutAmount: payout.String(), PayoutCurrency: "USDT",
			Status: model.AdtySiteWithdrawPending, IdempotencyKey: scopedKey,
		}
		rawRow := model.FromAdtySiteWithdrawal(row)
		rawRow.OverlapCheckPending = true
		if err := tx.Create(&rawRow).Error; err != nil {
			return err
		}
		row.Id = rawRow.Id
		row.CreatedAt = rawRow.CreatedAt
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, input.OwnerID, site.Id, "site_margin_refund", strconv.FormatInt(row.Id, 10),
			"adty.site_margin_refund.create", "", "", input.ClientIP, nil, siteWithdrawalAuditSnapshot(row), model.AuditResultSuccess)
		if err != nil {
			return err
		}
		created = row
		return nil
	})
	if err == nil && auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if err == nil && !replayed && created != nil {
		if overlapErr := completeAdtyWithdrawalOverlapCheck(model.DB, created.Id); overlapErr != nil {
			common.SysLog(common.LogText("partner payout overlap check site %d margin refund %d: %s", created.SiteId, created.Id, overlapErr.Error()))
		}
	}
	return created, err
}

// checkAdtySiteMarginRefundPendingSettlementTx blocks final full margin refund
// while any unsettled earnings, daily rows, principal events, or in-flight billing
// operations for the closed site (or unprojected negative child-site earnings where
// this site is the referrer) remain unresolved (R5-P1-12).
func checkAdtySiteMarginRefundPendingSettlementTx(tx *gorm.DB, siteID int) error {
	if tx == nil || siteID <= 0 {
		return nil
	}
	if hasEarn, err := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{}); err != nil {
		return err
	} else if hasEarn {
		var unprojected int64
		if err := tx.Model(&model.AdtySiteEarningEvent{}).
			Where("site_id = ? AND projected = ?", siteID, false).
			Count(&unprojected).Error; err != nil {
			return err
		}
		if unprojected > 0 {
			return ErrAdtySiteCloseBlocked
		}
		if hasSite, sErr := model.AdtyTableExists(tx, &model.AdtySite{}); sErr != nil {
			return sErr
		} else if hasSite {
			hasChildNeg, childErr := model.HasAdtyEligibleUnprojectedChildNegativesTx(tx, []int{siteID})
			if childErr != nil {
				return childErr
			}
			if hasChildNeg {
				return ErrAdtySiteCloseBlocked
			}
		}
	}
	if hasDaily, err := model.AdtyTableExists(tx, &model.AdtySiteEarningDaily{}); err != nil {
		return err
	} else if hasDaily {
		var pendingDaily int64
		if err := tx.Model(&model.AdtySiteEarningDaily{}).
			Where("site_id = ? AND status = ? AND kind IN ?", siteID, model.AdtySiteEarningPending, []string{model.AdtySiteEarningUsage, model.AdtySiteEarningRefund}).
			Count(&pendingDaily).Error; err != nil {
			return err
		}
		if pendingDaily > 0 {
			return ErrAdtySiteCloseBlocked
		}
	}
	if hasOp, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{}); err != nil {
		return err
	} else if hasOp {
		var unsettledOp int64
		if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
			Where("site_id = ? AND settled = ?", siteID, false).
			Count(&unsettledOp).Error; err != nil {
			return err
		}
		if unsettledOp > 0 {
			return ErrAdtySiteCloseBlocked
		}
	}
	if hasBO, err := model.AdtyTableExists(tx, &model.BillingOperation{}); err != nil {
		return err
	} else if hasBO {
		var inFlight int64
		if err := tx.Model(&model.BillingOperation{}).
			Where("site_id = ? AND state IN ?", siteID, []string{
				model.BillingReserved,
				model.BillingSettlePending,
				model.BillingRefundPending,
				model.BillingDead,
			}).
			Count(&inFlight).Error; err != nil {
			return err
		}
		if inFlight > 0 {
			return ErrAdtySiteCloseBlocked
		}
	}
	return nil
}

// verifyAdtySiteMarginRefundPayoutTx re-validates that an archived full margin refund
// still has zero settle holds, zero cross-bucket pending negative balance, zero open
// close blockers, and zero pending/in-flight settlements before moving to paying/paid.
// Callers must already hold AdtySite -> AdtyWithdrawal locks in canonical order.
func verifyAdtySiteMarginRefundPayoutTx(tx *gorm.DB, site *model.AdtySite) error {
	if tx == nil || site == nil || site.Id <= 0 {
		return nil
	}
	if strings.TrimSpace(site.SettleHoldReason) != "" {
		return ErrAdtySiteSettlementHeld
	}
	if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return err
	}
	negTotal, negErr := adtySiteOwnerPendingNegativeTx(tx, site.Id, true)
	if negErr != nil {
		return negErr
	}
	if negTotal.IsPositive() {
		return common.NewMessage("Outstanding negative balance must be cleared before margin refund")
	}
	if err := checkAdtySiteCloseBlockersTx(tx, site.Id); err != nil {
		return err
	}
	return checkAdtySiteMarginRefundPendingSettlementTx(tx, site.Id)
}

// verifyAdtySiteOwnerWithdrawalPayoutTx re-validates that a regular site_owner
// earnings withdrawal still has zero settle holds (e.g. operating_shortfall or
// earning_needs_review) and that remaining unfrozen earnings collateral covers
// cross-bucket PendingNegativeUSD before moving to paying or paid (R8-P1-01).
// Callers must already hold AdtySite -> AdtyWithdrawal locks in canonical Lock Order #8.
func verifyAdtySiteOwnerWithdrawalPayoutTx(tx *gorm.DB, site *model.AdtySite) error {
	if tx == nil || site == nil || site.Id <= 0 {
		return nil
	}
	if strings.TrimSpace(site.SettleHoldReason) != "" {
		return ErrAdtySiteSettlementHeld
	}
	if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings); err != nil {
		return err
	}
	negTotal, negErr := adtySiteOwnerPendingNegativeTx(tx, site.Id, true)
	if negErr != nil {
		return negErr
	}
	if negTotal.IsPositive() {
		var earnWallet model.AdtySiteWallet
		res := tx.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).Limit(1).Find(&earnWallet)
		if res.Error != nil {
			return res.Error
		}
		freeEarn := decimal.Zero
		if res.RowsAffected > 0 {
			freeEarn = earnWallet.Balance.Sub(earnWallet.FrozenUSD).Sub(earnWallet.ExcessFrozenUSD).Round(8)
			if freeEarn.IsNegative() {
				freeEarn = decimal.Zero
			}
		}
		if freeEarn.LessThan(negTotal) {
			return common.NewMessage("Outstanding negative balance must be cleared before withdrawal payout")
		}
	}
	return nil
}

func CancelAdtySiteMarginRefund(siteID, ownerID int, id int64, clientIP ...string) error {
	return releaseAdtySiteWithdrawalWithDomain(id, siteID, ownerID, model.AdtySiteWithdrawCancelled, true, model.AdtyWithdrawalDomainSiteOwnerMarginRefund, firstAdtyAuditIP(clientIP...))
}

func MarkAdtySiteWithdrawalPayingWithAudit(id int64, reviewerID int, expected ...int) (string, bool, error) {
	return MarkAdtySiteWithdrawalPayingWithAuditIP(id, reviewerID, "", expected...)
}

func MarkAdtySiteWithdrawalPayingWithAuditIP(id int64, reviewerID int, clientIP string, expected ...int) (string, bool, error) {
	var auditEvent *model.AuditLog
	replayed := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Pre-lock AdtySite BEFORE AdtyWithdrawal for all site withdrawals (earnings &
		// margin refunds) so canonical Lock Order #8 (AdtySite -> AdtyWithdrawal ->
		// AdtySiteWallet -> AdtyCommissionOffset) holds.
		var peek struct {
			Domain string
			SiteId int
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Select("domain", "site_id").Where("id = ?", id).Limit(1).Scan(&peek).Error; err != nil {
			return err
		}
		var lockedSite *model.AdtySite
		if peek.SiteId > 0 {
			var s model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&s, peek.SiteId).Error; err != nil {
				return err
			}
			lockedSite = &s
		}
		lockedRaw, err := findAdtyOwnerWithdrawalTx(tx, id, true)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteWithdrawal()
		previous := 0
		if len(expected) > 0 {
			previous = expected[0]
		}
		if row.Status == model.AdtySiteWithdrawPaying && row.AttemptNumber == previous+1 {
			replayed = true
			return nil
		}
		if row.Status != model.AdtySiteWithdrawPending || row.AttemptNumber != previous || row.AttemptOpen {
			return ErrAdtySiteWithdrawLocked
		}
		ownerID, ownerErr := model.ResolveAdtySiteFinancialOwnerTx(tx, row.SiteId, row.OwnerUserId)
		if ownerErr != nil {
			return ownerErr
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: ownerID}); err != nil {
			return err
		}
		if row.SiteId > 0 {
			if lockedSite == nil || lockedSite.Id != row.SiteId {
				return ErrAdtySiteWithdrawLocked
			}
			if row.Domain == model.AdtyWithdrawalDomainSiteOwnerMarginRefund {
				if err := verifyAdtySiteMarginRefundPayoutTx(tx, lockedSite); err != nil {
					return err
				}
			} else if err := verifyAdtySiteOwnerWithdrawalPayoutTx(tx, lockedSite); err != nil {
				return err
			}
		}
		before := siteWithdrawalAuditSnapshot(&row)
		now := time.Now().Unix()
		attempt := model.AdtySitePayoutAttempt{Id: int64(len(row.PayoutAttempts) + 1), WithdrawalId: row.Id, Number: previous + 1, AmountUSD: row.AmountUSD, Status: "unknown", StartedBy: reviewerID, CreatedAt: now}
		attempts := append(model.AdtyJSONSlice[model.AdtySitePayoutAttempt](nil), row.PayoutAttempts...)
		attempts = append(attempts, attempt)
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(map[string]any{"status": model.AdtySiteWithdrawPaying, "attempt_number": attempt.Number, "attempt_open": true, "payout_attempts": attempts, "reviewed_by": reviewerID, "reviewed_at": now}).Error; err != nil {
			return err
		}
		row.Status = model.AdtySiteWithdrawPaying
		row.AttemptNumber = attempt.Number
		row.AttemptOpen = true
		row.PayoutAttempts = attempts
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, reviewerID, row.SiteId, "site_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_withdraw.paying", "", "", clientIP, before, siteWithdrawalAuditSnapshot(&row), model.AuditResultSuccess)
		return auditErr
	})
	eventID := ""
	if err == nil && auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return eventID, replayed, err
}

func RecallAdtySiteWithdrawalToPendingWithAudit(id int64, reviewerID int, reason string, expected ...int) (string, bool, error) {
	return RecallAdtySiteWithdrawalToPendingWithAuditIP(id, reviewerID, reason, "", expected...)
}

func RecallAdtySiteWithdrawalToPendingWithAuditIP(id int64, reviewerID int, reason, clientIP string, expected ...int) (string, bool, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", false, common.NewMessage("Recall reason is required")
	}
	var auditEvent *model.AuditLog
	replayed := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		lockedRaw, err := findAdtyOwnerWithdrawalTx(tx, id, true)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteWithdrawal()
		if len(expected) > 0 && expected[0] != row.AttemptNumber {
			return ErrAdtySiteWithdrawLocked
		}
		if row.Status == model.AdtySiteWithdrawPending && row.AttemptOpen && row.ProofNote == reason {
			replayed = true
			return nil
		}
		if row.Status != model.AdtySiteWithdrawPaying {
			return ErrAdtySiteWithdrawLocked
		}
		before := siteWithdrawalAuditSnapshot(&row)
		now := time.Now().Unix()
		updates := map[string]any{"status": model.AdtySiteWithdrawPending, "attempt_open": true, "reviewed_by": reviewerID, "reviewed_at": now, "proof_note": reason}
		if row.AttemptNumber > 0 {
			attempts := append(model.AdtyJSONSlice[model.AdtySitePayoutAttempt](nil), row.PayoutAttempts...)
			for i := range attempts {
				if attempts[i].Number == row.AttemptNumber && attempts[i].Status == "unknown" {
					attempts[i].RecalledBy = reviewerID
					attempts[i].RecalledAt = now
					attempts[i].RecallReason = reason
				}
			}
			row.PayoutAttempts = attempts
			updates["payout_attempts"] = attempts
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
			return err
		}
		row.Status = model.AdtySiteWithdrawPending
		row.AttemptOpen = true
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, reviewerID, row.SiteId, "site_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_withdraw.recall", reason, "", clientIP, before, siteWithdrawalAuditSnapshot(&row), model.AuditResultSuccess)
		return auditErr
	})
	eventID := ""
	if err == nil && auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return eventID, replayed, err
}

func ConfirmAdtySiteWithdrawalFailedWithAudit(id int64, reviewerID, attempt int, reason, reference string, clientIP ...string) (string, error) {
	reason, reference = strings.TrimSpace(reason), strings.TrimSpace(reference)
	if reason == "" || reference == "" {
		return "", common.NewMessage("Enter the failed payout reference")
	}
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		lockedRaw, err := findAdtyOwnerWithdrawalTx(tx, id, true)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteWithdrawal()
		if (row.Status != model.AdtySiteWithdrawPaying && !(row.Status == model.AdtySiteWithdrawPending && row.AttemptOpen)) || attempt != row.AttemptNumber {
			return ErrAdtySiteWithdrawLocked
		}
		before := siteWithdrawalAuditSnapshot(&row)
		if err := resolveSitePayoutAttempt(tx, &row, reviewerID, "failed", reference, reason); err != nil {
			return err
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(map[string]any{"status": model.AdtySiteWithdrawPending, "attempt_open": false, "reviewed_by": reviewerID, "reviewed_at": time.Now().Unix(), "proof_note": reason}).Error; err != nil {
			return err
		}
		row.Status = model.AdtySiteWithdrawPending
		row.AttemptOpen = false
		after := siteWithdrawalAuditSnapshot(&row)
		after["failed_reference"] = reference
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, reviewerID, row.SiteId, "site_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_withdraw.failed", reason, "", firstAdtyAuditIP(clientIP...), before, after, model.AuditResultSuccess)
		return auditErr
	})
	eventID := ""
	if err == nil && auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return eventID, err
}

func resolveSitePayoutAttempt(tx *gorm.DB, row *model.AdtySiteWithdrawal, reviewerID int, status, reference, proof string) error {
	now := time.Now().Unix()
	attempts := append(model.AdtyJSONSlice[model.AdtySitePayoutAttempt](nil), row.PayoutAttempts...)
	if row.AttemptNumber == 0 {
		// An old paying withdrawal predates attempt numbering.
		attempts = append(attempts, model.AdtySitePayoutAttempt{
			Id: int64(len(attempts) + 1), WithdrawalId: row.Id, Number: 0, AmountUSD: row.AmountUSD,
			Status: status, StartedBy: row.ReviewerId, CreatedAt: row.ReviewedAt,
			ResolvedBy: reviewerID, ResolvedAt: now, Reference: reference, Proof: proof,
		})
		row.PayoutAttempts = attempts
		return tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Update("payout_attempts", attempts).Error
	}
	matched := false
	for i := range attempts {
		if attempts[i].Number == row.AttemptNumber && attempts[i].Status == "unknown" {
			attempts[i].Status = status
			attempts[i].ResolvedBy = reviewerID
			attempts[i].ResolvedAt = now
			attempts[i].Reference = reference
			attempts[i].Proof = proof
			matched = true
			break
		}
	}
	if !matched {
		return ErrAdtySiteWithdrawLocked
	}
	row.PayoutAttempts = attempts
	return tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Update("payout_attempts", attempts).Error
}

func MarkAdtySiteWithdrawalPaidWithAudit(id int64, reviewerID int, txID, proof string, attempt ...int) (string, bool, error) {
	return MarkAdtySiteWithdrawalPaidWithAuditIP(id, reviewerID, txID, proof, "", attempt...)
}

func MarkAdtySiteWithdrawalPaidWithAuditIP(id int64, reviewerID int, txID, proof, clientIP string, attempt ...int) (string, bool, error) {
	txID = strings.TrimSpace(txID)
	proof = strings.TrimSpace(proof)
	if txID == "" && proof == "" {
		return "", false, common.NewMessage("Enter the payout reference")
	}
	var auditEvent *model.AuditLog
	replayed := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Pre-lock AdtySite BEFORE AdtyWithdrawal for all site withdrawals (earnings &
		// margin refunds) so canonical Lock Order #8 (AdtySite -> AdtyWithdrawal ->
		// AdtySiteWallet -> AdtyCommissionOffset) holds.
		var peek struct {
			Domain string
			SiteId int
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Select("domain", "site_id").Where("id = ?", id).Limit(1).Scan(&peek).Error; err != nil {
			return err
		}
		var lockedSite *model.AdtySite
		if peek.SiteId > 0 {
			var s model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&s, peek.SiteId).Error; err != nil {
				return err
			}
			lockedSite = &s
		}
		lockedRaw, err := findAdtyOwnerWithdrawalTx(tx, id, true)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteWithdrawal()
		number := 0
		if len(attempt) > 0 {
			number = attempt[0]
		}
		if number != row.AttemptNumber {
			return ErrAdtySiteWithdrawLocked
		}
		if row.Status == model.AdtySiteWithdrawPaid && row.TxID == txID && row.ProofNote == proof {
			replayed = true
			return nil
		}
		if row.Status != model.AdtySiteWithdrawPaying && !(row.Status == model.AdtySiteWithdrawPending && row.AttemptOpen) {
			return ErrAdtySiteWithdrawLocked
		}
		if row.Method == "usdt" && txID == "" {
			return common.NewMessage("Enter the payout reference")
		}
		ownerID, ownerErr := model.ResolveAdtySiteFinancialOwnerTx(tx, row.SiteId, row.OwnerUserId)
		if ownerErr != nil {
			return ownerErr
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: ownerID}); err != nil {
			return err
		}
		if row.SiteId > 0 {
			if lockedSite == nil || lockedSite.Id != row.SiteId {
				return ErrAdtySiteWithdrawLocked
			}
			if row.Domain == model.AdtyWithdrawalDomainSiteOwnerMarginRefund {
				if err := verifyAdtySiteMarginRefundPayoutTx(tx, lockedSite); err != nil {
					return err
				}
			} else if err := verifyAdtySiteOwnerWithdrawalPayoutTx(tx, lockedSite); err != nil {
				return err
			}
		}
		reference := txID
		if reference == "" {
			if canonical, ok := CanonicalReferralAssetURL(proof); ok {
				reference = canonical
			} else {
				reference = proof
			}
		}
		rk := adtyWithdrawalReceiptKey(row.Method, row.Network, reference)
		if err := checkAdtyWithdrawalReceiptUniqueTx(tx, rk, row.Id); err != nil {
			return err
		}
		before := siteWithdrawalAuditSnapshot(&row)
		if err := resolveSitePayoutAttempt(tx, &row, reviewerID, "paid", txID, proof); err != nil {
			return err
		}
		walletKind, paidType, _, paidPrefix, _, refType, skipCycle := adtySiteWithdrawalWalletParams(&row)
		if _, err := applyAdtySiteWalletChangeTx(tx, row.SiteId, walletKind, row.AmountUSD.Neg(), AdtySiteWalletChange{
			Type: paidType, HoldDelta: row.AmountUSD.Neg(), SkipMarginCycleCheck: skipCycle,
			IdempotencyKey: adtySiteWithdrawLedgerKey(paidPrefix, row.SiteId, row.IdempotencyKey),
			OperatorID:     reviewerID, Reason: proof, RefType: refType, RefID: row.IdempotencyKey,
		}); err != nil {
			return err
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(map[string]any{
			"status": model.AdtySiteWithdrawPaid, "attempt_open": false, "reviewed_by": reviewerID, "tx_id": txID, "proof_note": proof, "receipt_key": &rk, "paid_at": time.Now().Unix(),
		}).Error; err != nil {
			if isAdtyUniqueConflictError(err) {
				return common.NewMessage("This payout reference was already used for another withdrawal")
			}
			return err
		}
		row.Status = model.AdtySiteWithdrawPaid
		row.AttemptOpen = false
		row.TxID = txID
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, reviewerID, row.SiteId, "site_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_withdraw.paid", proof, "", clientIP, before, siteWithdrawalAuditSnapshot(&row), model.AuditResultSuccess)
		return auditErr
	})
	eventID := ""
	if err == nil && auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return eventID, replayed, err
}

func CancelAdtySiteWithdrawal(siteID, ownerID int, id int64, clientIP ...string) error {
	return releaseAdtySiteWithdrawal(id, siteID, ownerID, model.AdtySiteWithdrawCancelled, true, firstAdtyAuditIP(clientIP...))
}

func RejectAdtySiteWithdrawalWithAudit(id int64, reviewerID int, reason string, clientIP ...string) (string, error) {
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		lockedRaw, err := findAdtyOwnerWithdrawalTx(tx, id, true)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteWithdrawal()
		if row.Status != model.AdtySiteWithdrawPending || row.AttemptOpen {
			return ErrAdtySiteWithdrawLocked
		}
		frozenOwner, err := model.ResolveAdtySiteFinancialOwnerTx(tx, row.SiteId, row.OwnerUserId)
		if err != nil {
			return err
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: frozenOwner}); err != nil {
			return err
		}
		before := siteWithdrawalAuditSnapshot(&row)
		walletKind, _, releaseType, _, releasePrefix, refType, skipCycle := adtySiteWithdrawalWalletParams(&row)
		if _, err := applyAdtySiteWalletChangeTx(tx, row.SiteId, walletKind, decimal.Zero, AdtySiteWalletChange{
			Type: releaseType, HoldDelta: row.AmountUSD.Neg(), SkipMarginCycleCheck: skipCycle,
			IdempotencyKey: adtySiteWithdrawLedgerKey(releasePrefix, row.SiteId, row.IdempotencyKey),
			OperatorID:     reviewerID, Reason: reason, RefType: refType, RefID: row.IdempotencyKey,
		}); err != nil {
			return err
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(map[string]any{
			"status": model.AdtySiteWithdrawRejected, "reviewed_by": reviewerID, "reviewed_at": time.Now().Unix(), "proof_note": reason,
		}).Error; err != nil {
			return err
		}
		row.Status = model.AdtySiteWithdrawRejected
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, reviewerID, row.SiteId, "site_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_withdraw.reject", reason, "", firstAdtyAuditIP(clientIP...), before, siteWithdrawalAuditSnapshot(&row), model.AuditResultSuccess)
		return auditErr
	})
	eventID := ""
	if err == nil && auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
		if auditEvent.SiteId != nil && *auditEvent.SiteId > 0 {
			if netErr := settleClosedSitesPendingInviteOffsets(*auditEvent.SiteId, fmt.Sprintf("wd-rej-%d-%d", id, time.Now().UnixNano())); netErr != nil {
				common.SysError(common.LogText("withdrawal reject closed-site offset settle failed site=%d wd=%d: %s", *auditEvent.SiteId, id, netErr.Error()))
			}
		}
	}
	return eventID, err
}

func releaseAdtySiteWithdrawal(id int64, siteID, ownerID int, status string, ownerOnly bool, clientIP string) error {
	return releaseAdtySiteWithdrawalWithDomain(id, siteID, ownerID, status, ownerOnly, model.AdtyWithdrawalDomainSiteOwner, clientIP)
}

func releaseAdtySiteWithdrawalWithDomain(id int64, siteID, ownerID int, status string, ownerOnly bool, domain, clientIP string) error {
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		lockedRaw, err := findAdtyWithdrawalTx(tx, domain, id, true)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteWithdrawal()
		frozenOwner, err := model.ResolveAdtySiteFinancialOwnerTx(tx, row.SiteId, row.OwnerUserId)
		if err != nil {
			return err
		}
		if row.SiteId != siteID || (ownerOnly && frozenOwner != ownerID) {
			return common.NewMessage("No permission to perform this action")
		}
		if row.Status != model.AdtySiteWithdrawPending || row.AttemptOpen {
			return ErrAdtySiteWithdrawLocked
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: frozenOwner}); err != nil {
			return err
		}
		before := siteWithdrawalAuditSnapshot(&row)
		walletKind, _, releaseType, _, releasePrefix, refType, skipCycle := adtySiteWithdrawalWalletParams(&row)
		if _, err := applyAdtySiteWalletChangeTx(tx, row.SiteId, walletKind, decimal.Zero, AdtySiteWalletChange{
			Type: releaseType, HoldDelta: row.AmountUSD.Neg(), SkipMarginCycleCheck: skipCycle,
			IdempotencyKey: adtySiteWithdrawLedgerKey(releasePrefix, row.SiteId, row.IdempotencyKey),
			OperatorID:     ownerID, RefType: refType, RefID: row.IdempotencyKey,
		}); err != nil {
			return err
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Update("status", model.NormalizeAdtyWithdrawalStatus(status)).Error; err != nil {
			return err
		}
		row.Status = status
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, ownerID, row.SiteId, "site_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_withdraw.cancel", "", "", clientIP, before, siteWithdrawalAuditSnapshot(&row), model.AuditResultSuccess)
		return auditErr
	})
	if err == nil && auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
		if siteID > 0 {
			if netErr := settleClosedSitesPendingInviteOffsets(siteID, fmt.Sprintf("wd-cancel-%d-%d", id, time.Now().UnixNano())); netErr != nil {
				common.SysError(common.LogText("withdrawal cancel closed-site offset settle failed site=%d wd=%d: %s", siteID, id, netErr.Error()))
			}
		}
	}
	return err
}
