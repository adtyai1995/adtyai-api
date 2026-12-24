package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	adtySiteWithdrawMinKey    = "adty_site_withdraw.min_usd"
	adtySiteWithdrawFeeKey    = "adty_site_withdraw.fee_usd"
	adtySiteWithdrawConfigKey = model.AdtyStoreOptionPrefix + "site_withdraw.rules"
	adtySiteWithdrawParity    = "1"
)

var (
	ErrAdtyWithdrawPolicyChanged    = common.NewMessage("These settings have changed")
	ErrAdtySiteWithdrawUnset        = errors.New("site withdrawal rules are not configured")
	ErrAdtySiteWithdrawLocked       = errors.New("withdrawal can no longer be cancelled")
	adtySiteWithdrawUSDTNetworks    = adty_setting.AllReferralWithdrawUSDTNetworks()
	ErrAdtySiteWithdrawQuoteChanged = common.NewMessage("Withdrawal quote changed. Confirm the updated amount.")
)

func IsAllowedAdtySiteWithdrawNetwork(network string) bool {
	return slices.Contains(adtySiteWithdrawUSDTNetworks, network)
}

// AdtySiteWithdrawRules configures a positive minimum and independent fixed fees per USDT network.
type AdtySiteWithdrawRules struct {
	ExpectedRevision int64                  `json:"expected_revision"`
	MinUSD           string                 `json:"min_usd"`
	Networks         []string               `json:"networks"`
	USDTNetworkFees  common.USDTNetworkFees `json:"usdt_network_fees"`
}

type AdtySiteWithdrawInput struct {
	ExpectedFee    *decimal.Decimal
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

func (in AdtySiteWithdrawInput) replayRate() decimal.Decimal {
	if in.ExpectedRate.IsZero() {
		return decimal.NewFromInt(1)
	}
	return in.ExpectedRate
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
	Revision        int64                  `json:"revision"`
	Min             decimal.Decimal        `json:"min_usd"`
	Networks        []string               `json:"networks"`
	USDTNetworkFees common.USDTNetworkFees `json:"usdt_network_fees"`
}

func (rules AdtySiteWithdrawRules) Normalize() (adtySiteWithdrawConfig, error) {
	minUSD, _, err := requiredPositiveDecimal(rules.MinUSD)
	networks, valid := adty_setting.NormalizeReferralWithdrawUSDTNetworks(rules.Networks)
	if err != nil || !valid || rules.Networks == nil {
		return adtySiteWithdrawConfig{}, common.NewMessage("Invalid parameters")
	}
	fees, err := rules.USDTNetworkFees.Normalize()
	if err != nil {
		return adtySiteWithdrawConfig{}, common.NewMessage("Invalid parameters")
	}
	cfg := adtySiteWithdrawConfig{Min: minUSD, Networks: networks, USDTNetworkFees: fees}
	return cfg, nil
}

func SaveAdtySiteWithdrawRulesWithAudit(rules AdtySiteWithdrawRules, operatorID int, clientIP ...string) (string, error) {
	cfg, err := rules.Normalize()
	if err != nil {
		return "", err
	}
	var auditEvent *model.AuditLog
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		var before any = map[string]any{"configured": false}
		prev, cfgErr := loadAdtySiteWithdrawConfigTx(tx, true)
		if cfgErr == nil {
			before = prev
		} else if !errors.Is(cfgErr, ErrAdtySiteWithdrawUnset) {
			return cfgErr
		}
		if err := cfg.USDTNetworkFees.ValidateChanges(prev.USDTNetworkFees); err != nil {
			return common.NewMessage("Invalid parameters")
		}
		if !prev.Min.Equal(cfg.Min) || !slices.Equal(prev.Networks, cfg.Networks) || !maps.Equal(prev.USDTNetworkFees, cfg.USDTNetworkFees) {
			if rules.ExpectedRevision != prev.Revision {
				return ErrAdtyWithdrawPolicyChanged
			}
			cfg.Revision = prev.Revision + 1
		} else {
			cfg.Revision = prev.Revision
		}
		if err := model.WriteOptionStoreJSON(tx, adtySiteWithdrawConfigKey, cfg); err != nil {
			return err
		}
		var err error
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, operatorID, 0, "site_withdraw_rules", "global", "adty.site_withdraw.rules.update", "", "", firstAdtyAuditIP(clientIP...), before, cfg, model.AuditResultSuccess)
		return err
	}); err != nil {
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
	if !lock {
		found, err := model.ReadOptionStoreJSON(tx, adtySiteWithdrawConfigKey, &cfg)
		if err != nil || found {
			return cfg, err
		}
		err = tx.Transaction(func(inner *gorm.DB) error {
			var loadErr error
			cfg, loadErr = loadAdtySiteWithdrawConfigTx(inner, true)
			return loadErr
		})
		return cfg, err
	}
	found, err := model.ReadOptionStoreJSONForUpdate(tx, adtySiteWithdrawConfigKey, &cfg)
	if err != nil || found {
		return cfg, err
	}
	// Before this setting existed, every configured owner site accepted all four
	// chains. Snapshot that legacy policy exactly once under the new row lock.
	rawFee, _, err := model.ReadOptionForUpdate(tx, adtySiteWithdrawFeeKey)
	if err != nil {
		return cfg, err
	}
	fee := decimal.Zero
	if strings.TrimSpace(rawFee) != "" {
		fee, _, err = requiredNonNegativeDecimal(rawFee)
		if err != nil {
			return cfg, err
		}
	}
	rawMin, ok, err := model.ReadOptionForUpdate(tx, adtySiteWithdrawMinKey)
	if err != nil {
		return cfg, err
	}
	if !ok {
		return cfg, ErrAdtySiteWithdrawUnset
	}
	cfg.Min, _, err = requiredPositiveDecimal(rawMin)
	if err != nil {
		return cfg, err
	}
	if !fee.LessThan(cfg.Min) {
		return cfg, ErrAdtySiteWithdrawUnset
	}
	cfg.Networks = slices.Clone(adtySiteWithdrawUSDTNetworks)
	cfg.USDTNetworkFees = common.LegacyUSDTNetworkFees(cfg.Networks, fee)
	return cfg, model.WriteOptionStoreJSON(tx, adtySiteWithdrawConfigKey, cfg)
}

// AdtySiteWithdrawRulesView is what the owner page may show. Unset rules stay blank.
type AdtySiteWithdrawRulesView struct {
	Revision        int64                  `json:"revision"`
	Configured      bool                   `json:"configured"`
	MinUSD          string                 `json:"min_usd,omitempty"`
	USDTNetworkFees common.USDTNetworkFees `json:"usdt_network_fees"`
	USDTUSDRate     string                 `json:"usdt_usd_rate,omitempty"`
	Methods         []string               `json:"methods"`
	Networks        []string               `json:"networks"`
}

func LoadAdtySiteWithdrawRules() (AdtySiteWithdrawRulesView, error) {
	view := AdtySiteWithdrawRulesView{
		Methods:  []string{"usdt"},
		Networks: []string{}, USDTNetworkFees: common.USDTNetworkFees{},
	}
	cfg, err := loadAdtySiteWithdrawConfigTx(model.DB, false)
	if errors.Is(err, ErrAdtySiteWithdrawUnset) {
		return view, nil
	}
	if err != nil {
		return view, err
	}
	view.Configured = true
	view.Revision = cfg.Revision
	view.MinUSD = cfg.Min.String()
	view.Networks = cfg.Networks
	view.USDTNetworkFees = cfg.USDTNetworkFees
	view.USDTUSDRate = adtySiteWithdrawParity // Read-only compatibility field for older owner clients.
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

// New owner withdrawals and margin refunds settle the net USD at parity to six USDT decimals.
func siteWithdrawalPayout(net decimal.Decimal) (decimal.Decimal, error) {
	payout := net.Round(6)
	if !payout.IsPositive() {
		return decimal.Zero, common.NewMessage("The payout amount is too small")
	}
	return payout, nil
}

// siteWithdrawalFinalPayout is the payout of a final full clearance: the exact net balance is rounded
// UP to whole six-decimal USDT and the platform funds the difference as a separate supplement, so the
// owner is never short-paid and the debited balance is never altered.
func siteWithdrawalFinalPayout(net decimal.Decimal) (payout, supplement decimal.Decimal, err error) {
	if !net.IsPositive() {
		return decimal.Zero, decimal.Zero, common.NewMessage("The payout amount is too small")
	}
	million := decimal.NewFromInt(1_000_000)
	payout = net.Mul(million).Ceil().Div(million)
	return payout, payout.Sub(net), nil
}

// confirmedSiteWithdrawalPayout checks the owner's confirmed quote against the server's own figures and
// returns the payout and the platform supplement (always zero unless final).
func confirmedSiteWithdrawalPayout(amount, fee decimal.Decimal, input AdtySiteWithdrawInput, final bool) (decimal.Decimal, decimal.Decimal, error) {
	if !input.ExpectedRate.IsZero() && !input.ExpectedRate.Equal(decimal.NewFromInt(1)) {
		return decimal.Zero, decimal.Zero, &RateChangedError{Change: ReferralRateChange{Rate: adtySiteWithdrawParity, UpdatedAt: time.Now().Unix()}}
	}
	if input.ExpectedFee == nil || !input.ExpectedFee.Equal(fee) {
		return decimal.Zero, decimal.Zero, ErrAdtySiteWithdrawQuoteChanged
	}
	var payout, supplement decimal.Decimal
	var err error
	if final {
		payout, supplement, err = siteWithdrawalFinalPayout(amount.Sub(fee))
	} else {
		payout, err = siteWithdrawalPayout(amount.Sub(fee))
	}
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	if input.ExpectedPayout == nil || !input.ExpectedPayout.Equal(payout) {
		return decimal.Zero, decimal.Zero, ErrAdtySiteWithdrawQuoteChanged
	}
	return payout, supplement, nil
}

// adtySiteFinalEarningsClearanceTx reports whether amount is the owner's whole remaining earnings of a
// formally closed site with nothing left to settle: no freeze, no unmatured spread, no negative balance,
// no unprojected earnings or open blockers. Only then may a withdrawal skip the ordinary minimum and
// carry sub-micro decimals. The server decides this; a client flag never does. When lock is true the
// caller already holds the site lock and locks the earnings wallet and offsets here.
func adtySiteFinalEarningsClearanceTx(tx *gorm.DB, site *model.AdtySite, ownerID int, amount decimal.Decimal, lock bool) (bool, error) {
	if site == nil || site.Status != model.AdtySiteStatusClosed || !amount.IsPositive() || !amount.Equal(amount.Round(8)) {
		return false, nil
	}
	query := tx.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletEarnings).Limit(1)
	if lock {
		query = model.AdtyLockForUpdate(query)
	}
	var wallet model.AdtySiteWallet
	res := query.Find(&wallet)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 0 || !wallet.Balance.Equal(amount) || wallet.FrozenUSD.IsPositive() || wallet.ExcessFrozenUSD.IsPositive() {
		return false, nil
	}
	available, _, err := ownerEarningsWalletWithLockTx(tx, site.Id, ownerID, &wallet, lock)
	if err != nil {
		return false, err
	}
	if !available.Equal(amount) {
		return false, nil
	}
	if maturing, _ := siteSpreadMaturity(&wallet, available, tx.NowFunc().Unix()); maturing.IsPositive() {
		return false, nil
	}
	if err := checkAdtySiteCloseBlockersTx(tx, site.Id, adtyAnomalyKindPartnerPayoutOverlap); err != nil {
		return false, ignoreAdtySiteCloseBlocked(err)
	}
	if err := checkAdtySiteMarginRefundPendingSettlementTx(tx, site.Id); err != nil {
		return false, ignoreAdtySiteCloseBlocked(err)
	}
	if hasRC, rcErr := model.AdtyTableExists(tx, &model.ReferralCommission{}); rcErr != nil {
		return false, rcErr
	} else if hasRC {
		var openSiteInviteComms int64
		if err := tx.Model(&model.ReferralCommission{}).
			Where("program_kind = ? AND site_id = ? AND status IN ?",
				model.ReferralProgramSiteInvite, site.Id,
				[]string{model.AdtySiteCommissionPendingCoverage, model.AdtySiteCommissionRiskHeld, model.AdtySiteCommissionCovered}).
			Count(&openSiteInviteComms).Error; err != nil {
			return false, err
		}
		if openSiteInviteComms > 0 {
			return false, nil
		}
		var pendingPartnerComms int64
		if err := tx.Model(&model.ReferralCommission{}).
			Where("program_kind = ? AND site_id = ? AND status = ?",
				model.ReferralProgramSitePartner, site.Id, model.ReferralCommissionStatusPending).
			Count(&pendingPartnerComms).Error; err != nil {
			return false, err
		}
		if pendingPartnerComms > 0 {
			return false, nil
		}
	}
	return true, nil
}

// ignoreAdtySiteCloseBlocked turns "something still blocks the final clearance" into plain
// ineligibility (the ordinary rules then apply) while real failures still surface.
func ignoreAdtySiteCloseBlocked(err error) error {
	if errors.Is(err, ErrAdtySiteCloseBlocked) {
		return nil
	}
	return err
}

type AdtySiteWithdrawalQuote struct {
	Network      string          `json:"network"`
	FeeUSD       decimal.Decimal `json:"fee_usd"`
	PayoutAmount decimal.Decimal `json:"payout_amount"`
	// Final marks a server-confirmed final full clearance of a closed site; the platform supplement
	// is then the top-up that rounds the payout up to whole six-decimal USDT.
	Final                 bool            `json:"final"`
	PlatformSupplementUSD decimal.Decimal `json:"platform_supplement_usd"`
}

func QuoteSiteWithdrawal(amount decimal.Decimal, method, network string) (AdtySiteWithdrawalQuote, error) {
	return quoteSiteWithdrawal(amount, method, network, false)
}

// QuoteSiteWithdrawalForOwner quotes with the server's own judgement of whether amount is a final full
// clearance of this closed site, so the quote and the later acceptance agree.
func QuoteSiteWithdrawalForOwner(siteID, ownerID int, amount decimal.Decimal, method, network string) (AdtySiteWithdrawalQuote, error) {
	var site model.AdtySite
	if err := model.DB.First(&site, siteID).Error; err != nil {
		return AdtySiteWithdrawalQuote{}, err
	}
	final, err := adtySiteFinalEarningsClearanceTx(model.DB, &site, ownerID, amount, false)
	if err != nil {
		return AdtySiteWithdrawalQuote{}, err
	}
	return quoteSiteWithdrawal(amount, method, network, final)
}

func quoteSiteWithdrawal(amount decimal.Decimal, method, network string, final bool) (AdtySiteWithdrawalQuote, error) {
	var quote AdtySiteWithdrawalQuote
	if method != "" && !strings.EqualFold(strings.TrimSpace(method), "usdt") {
		return quote, common.NewMessage("Only USDT withdrawal is supported")
	}
	cfg, err := loadAdtySiteWithdrawConfigTx(model.DB, false)
	if err != nil {
		return quote, err
	}
	quote.Network = strings.ToUpper(strings.TrimSpace(network))
	if !slices.Contains(cfg.Networks, quote.Network) {
		return quote, common.NewMessage("Unsupported USDT network")
	}
	quote.FeeUSD = cfg.USDTNetworkFees.Fee(quote.Network)
	if !amount.IsPositive() || !amount.Equal(amount.Round(8)) || !amount.GreaterThan(quote.FeeUSD) || !quote.FeeUSD.Equal(quote.FeeUSD.Round(6)) {
		return quote, common.NewMessage("Invalid parameters")
	}
	// B02: a new ordinary order is six-decimal and meets the minimum; only a server-confirmed final
	// full clearance may carry sub-micro decimals or fall below the minimum. An eight-decimal legacy fee
	// is not quotable until an admin re-saves it.
	if !final && (!amount.Equal(amount.Round(6)) || amount.LessThan(cfg.Min)) {
		return quote, common.NewMessage("Invalid parameters")
	}
	if final {
		quote.Final = true
		quote.PayoutAmount, quote.PlatformSupplementUSD, err = siteWithdrawalFinalPayout(amount.Sub(quote.FeeUSD))
		return quote, err
	}
	quote.PayoutAmount, err = siteWithdrawalPayout(amount.Sub(quote.FeeUSD))
	return quote, err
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
	if !IsAllowedAdtySiteWithdrawNetwork(network) {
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
		cfg, configErr := loadAdtySiteWithdrawConfigTx(tx, true)
		if configErr != nil && !errors.Is(configErr, ErrAdtySiteWithdrawUnset) {
			return configErr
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
			if input.ExpectedFee != nil && !input.ExpectedFee.Equal(existingRow.FeeUSD) {
				return model.ErrAdtyIdempotencyConflict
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
				rateErr != nil || !existingRate.Equal(input.replayRate()) {
				return model.ErrAdtyIdempotencyConflict
			}
			created = &existingRow
			replayed = true
			return nil
		}
		if configErr != nil {
			return configErr
		}
		if !slices.Contains(cfg.Networks, network) {
			return ErrAdtySiteWithdrawQuoteChanged
		}
		fee := cfg.USDTNetworkFees.Fee(network)
		// B02: precision is checked only after the historical-replay branch above, so an
		// old eight-decimal order still replays; a new order must be six-decimal.
		if !fee.Equal(fee.Round(6)) {
			return common.NewMessage("Unsupported USDT network")
		}
		currentOwner := site.OwnerUserId == input.OwnerID
		if currentOwner && site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusClosing && site.Status != model.AdtySiteStatusClosed {
			return common.NewMessage("No permission to perform this action")
		}
		if site.HasAdtySettlementHold() {
			return ErrAdtySiteSettlementHeld
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: site.Id, AccountID: input.OwnerID}); err != nil {
			return err
		}
		// Only the server decides that this is a final full clearance of a closed site; it alone may
		// fall below the ordinary minimum, carry sub-micro decimals and be topped up to six decimals.
		final := false
		if site.Status == model.AdtySiteStatusClosed {
			if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings); err != nil {
				return err
			}
			var finalErr error
			if final, finalErr = adtySiteFinalEarningsClearanceTx(tx, &site, input.OwnerID, amount, true); finalErr != nil {
				return finalErr
			}
		}
		if !final {
			if !amount.Equal(amount.Round(6)) {
				return common.NewMessage("Amount can have at most 6 decimal places")
			}
			if amount.LessThan(cfg.Min) {
				return common.NewMessage("The amount is below the configured withdrawal minimum")
			}
		}
		net := amount.Sub(fee)
		payout, supplement, err := confirmedSiteWithdrawalPayout(amount, fee, input, final)
		if err != nil {
			return err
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
			if requiredFloor.IsPositive() && margin.Balance.LessThan(requiredFloor) {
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
			SiteId: site.Id, OwnerUserId: input.OwnerID, AmountUSD: amount, FeeUSD: fee, NetUSD: net,
			Method: method, Network: input.Network, AccountNo: accountNo, AccountName: accountName,
			QRImageURL: normalizedQR, Rate: adtySiteWithdrawParity, PayoutAmount: payout.String(), PayoutCurrency: "USDT",
			Status: model.AdtySiteWithdrawPending, IdempotencyKey: key, PlatformSupplementUSD: supplement,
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

// adtyAnomalyKindPartnerPayoutOverlap is a back-office risk hint for Root review
// (FP-C12). It never blocks a payout; only the site close path still counts it.
const adtyAnomalyKindPartnerPayoutOverlap = "partner_payout_overlap"

func detectAdtyPartnerPayoutOverlapTx(tx *gorm.DB, wd *model.AdtySiteWithdrawal, referrerSiteID int) error {
	if wd == nil || wd.SiteId <= 0 {
		return nil
	}
	normalizedAccount := strings.ToLower(strings.TrimSpace(wd.AccountNo))
	if normalizedAccount == "" {
		return nil
	}
	// Select relatives before limiting evidence so unrelated users sharing an
	// exchange deposit address cannot crowd out a genuine match. UNION also
	// terminates traversal if old referral data contains a cycle.
	const relatedWithdrawals = `
WITH RECURSIVE direct_parent(id) AS (
    SELECT COALESCE(NULLIF(CAST(? AS bigint), 0), referrer_site_id) FROM adty_sites WHERE id = ?
), ancestors(id) AS (
    SELECT id FROM direct_parent WHERE id > 0
    UNION
    SELECT s.referrer_site_id FROM adty_sites s JOIN ancestors a ON a.id = s.id WHERE s.referrer_site_id > 0
), descendants(id) AS (
    SELECT id FROM adty_sites WHERE referrer_site_id = ?
    UNION
    SELECT s.id FROM adty_sites s JOIN descendants d ON s.referrer_site_id = d.id
), relatives(id) AS (
    SELECT id FROM ancestors UNION SELECT id FROM descendants UNION
    SELECT s.id FROM adty_sites s JOIN direct_parent p ON s.referrer_site_id = p.id WHERE p.id > 0
)
SELECT site_id, MAX(id) AS id FROM adty_withdrawals
WHERE domain IN ('site_owner', 'site_owner_margin_refund') AND account_no <> ''
  AND status NOT IN ('canceled', 'cancelled', 'rejected') AND LOWER(TRIM(account_no)) = ?
  AND site_id <> ? AND site_id IN (SELECT id FROM relatives)
GROUP BY site_id ORDER BY MAX(id) DESC LIMIT 20`
	var matches []model.AdtyWithdrawal
	if err := tx.Raw(relatedWithdrawals, referrerSiteID, wd.SiteId, wd.SiteId, normalizedAccount, wd.SiteId).Scan(&matches).Error; err != nil {
		return err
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
		Kind:       adtyAnomalyKindPartnerPayoutOverlap,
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

func adtySiteWithdrawalWalletParams(row *model.AdtySiteWithdrawal) (walletKind, paidType, releaseType, paidPrefix, releasePrefix, supplementPrefix, refType string, skipCycle bool) {
	if row != nil && row.Domain == model.AdtyWithdrawalDomainSiteOwnerMarginRefund {
		return model.AdtySiteWalletMargin, "margin_refund_paid", "margin_refund_release",
			"site-margin-refund-paid:", "site-margin-refund-release:", "site-margin-refund-supplement:", "site_margin_refund", true
	}
	return model.AdtySiteWalletEarnings, "earning_withdraw_paid", "earning_withdraw_release",
		"site-withdraw-paid:", "site-withdraw-release:", "site-withdraw-supplement:", "site_withdraw", false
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
	if !IsAllowedAdtySiteWithdrawNetwork(network) {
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
		cfg, configErr := loadAdtySiteWithdrawConfigTx(tx, true)
		if configErr != nil && !errors.Is(configErr, ErrAdtySiteWithdrawUnset) {
			return configErr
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
			if input.ExpectedFee != nil && !input.ExpectedFee.Equal(existingRow.FeeUSD) {
				return model.ErrAdtyIdempotencyConflict
			}
			existingPayout, payoutErr := decimal.NewFromString(existingRow.PayoutAmount)
			if input.ExpectedPayout != nil && (payoutErr != nil || !input.ExpectedPayout.Equal(existingPayout)) {
				return model.ErrAdtyIdempotencyConflict
			}
			existingRate, rateErr := decimal.NewFromString(existingRow.Rate)
			if existingRow.SiteId != input.SiteID || existingRow.OwnerUserId != input.OwnerID ||
				existingRow.Network != network || existingRow.AccountNo != accountNo ||
				rateErr != nil || !existingRate.Equal(input.replayRate()) ||
				(input.AmountUSD.IsPositive() && !existingRow.AmountUSD.Equal(input.AmountUSD)) {
				return model.ErrAdtyIdempotencyConflict
			}
			created = &existingRow
			replayed = true
			return nil
		}
		if configErr != nil {
			return configErr
		}
		if !slices.Contains(cfg.Networks, network) {
			return ErrAdtySiteWithdrawQuoteChanged
		}
		fee := cfg.USDTNetworkFees.Fee(network)
		if !fee.Equal(fee.Round(6)) {
			return common.NewMessage("Unsupported USDT network")
		}

		if site.HasAdtySettlementHold() {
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
		if !input.AmountUSD.IsPositive() || !input.AmountUSD.Equal(margin.Balance) {
			return ErrAdtySiteWithdrawQuoteChanged
		}
		if !margin.Balance.IsPositive() {
			return common.NewMessage("Margin wallet balance is zero")
		}
		if margin.FrozenUSD.IsPositive() || margin.ExcessFrozenUSD.IsPositive() {
			return common.NewMessage("Margin wallet still has frozen funds; wait until all freezes are released")
		}
		if err := checkSiteMarginRefundMaturity(&margin, decimal.Zero, tx.NowFunc().Unix()); err != nil {
			return err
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
		if err := checkAdtySiteCloseBlockersTx(tx, site.Id, adtyAnomalyKindPartnerPayoutOverlap); err != nil {
			return err
		}
		if err := checkAdtySiteMarginRefundPendingSettlementTx(tx, site.Id); err != nil {
			return err
		}

		// One-shot full refund of the entire remaining margin balance: always a final full clearance,
		// paid up to whole six-decimal USDT with the difference funded by the platform.
		amount := margin.Balance
		net := amount.Sub(fee)
		payout, supplement, err := confirmedSiteWithdrawalPayout(amount, fee, input, true)
		if err != nil {
			return err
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
			SiteId: site.Id, OwnerUserId: input.OwnerID, AmountUSD: amount, FeeUSD: fee, NetUSD: net,
			Method: method, Network: network, AccountNo: accountNo,
			Rate: adtySiteWithdrawParity, PayoutAmount: payout.String(), PayoutCurrency: "USDT",
			Status: model.AdtySiteWithdrawPending, IdempotencyKey: scopedKey, PlatformSupplementUSD: supplement,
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

// A pending top-up can reserve only earnings. The margin wallet alone
// does not show that obligation. Released orders retain their snapshots.
func pendingSiteGiftReserve(tx *gorm.DB, siteID int) (bool, error) {
	if hasOrders, err := model.AdtyTableExists(tx, &model.PaymentOrder{}); err != nil || !hasOrders {
		return false, err
	}
	var order model.PaymentOrder
	res := tx.Select("id").Where("site_id = ? AND status = ? AND (gift_reserve_earning > 0 OR gift_reserve_margin > 0)", siteID, common.TopUpStatusPending).Limit(1).Find(&order)
	return res.RowsAffected > 0, res.Error
}

// checkAdtySiteMarginRefundPendingSettlementTx blocks final full margin refund
// while any unsettled earnings, daily rows, principal events, or in-flight billing
// operations for the closed site (or unprojected negative child-site earnings where
// this site is the referrer) remain unresolved (R5-P1-12).
func checkAdtySiteMarginRefundPendingSettlementTx(tx *gorm.DB, siteID int) error {
	if tx == nil || siteID <= 0 {
		return nil
	}
	if pending, err := pendingSiteGiftReserve(tx, siteID); err != nil {
		return err
	} else if pending {
		return ErrAdtySiteCloseBlocked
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
// close blockers (a partner_payout_overlap risk hint is left to Root's judgement), and
// zero pending/in-flight settlements before moving to paying/paid.
// Callers must already hold AdtySite -> AdtyWithdrawal locks in canonical order.
func verifyAdtySiteMarginRefundPayoutTx(tx *gorm.DB, site *model.AdtySite) error {
	if tx == nil || site == nil || site.Id <= 0 {
		return nil
	}
	if site.HasAdtySettlementHold() {
		return ErrAdtySiteSettlementHeld
	}
	if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return err
	}
	var margin model.AdtySiteWallet
	if err := tx.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletMargin).First(&margin).Error; err != nil {
		return err
	}
	if err := checkSiteMarginRefundMaturity(&margin, margin.Balance.Sub(margin.FrozenUSD).Sub(margin.ExcessFrozenUSD), tx.NowFunc().Unix()); err != nil {
		return err
	}
	negTotal, negErr := adtySiteOwnerPendingNegativeTx(tx, site.Id, true)
	if negErr != nil {
		return negErr
	}
	if negTotal.IsPositive() {
		return common.NewMessage("Outstanding negative balance must be cleared before margin refund")
	}
	if err := checkAdtySiteCloseBlockersTx(tx, site.Id, adtyAnomalyKindPartnerPayoutOverlap); err != nil {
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
	if site.HasAdtySettlementHold() {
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
		attempt := model.AdtySitePayoutAttempt{
			Id: int64(len(row.PayoutAttempts) + 1), WithdrawalId: row.Id, Number: previous + 1,
			AmountUSD: row.AmountUSD, FeeUSD: &row.FeeUSD, PayoutAmount: row.PayoutAmount,
			PlatformSupplementUSD: &row.PlatformSupplementUSD,
			Status:                "unknown", StartedBy: reviewerID, CreatedAt: now,
		}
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
		if row.Status == model.AdtySiteWithdrawPaid && canonicalWithdrawalReference(row.Method, row.TxID) == canonicalWithdrawalReference(row.Method, txID) && row.ProofNote == proof {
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
		if err := checkAdtyWithdrawalReceiptUniqueTx(tx, row.Method, row.Network, reference, row.Id); err != nil {
			return err
		}
		before := siteWithdrawalAuditSnapshot(&row)
		if err := resolveSitePayoutAttempt(tx, &row, reviewerID, "paid", txID, proof); err != nil {
			return err
		}
		walletKind, paidType, _, paidPrefix, _, supplementPrefix, refType, skipCycle := adtySiteWithdrawalWalletParams(&row)
		if _, err := applyAdtySiteWalletChangeTx(tx, row.SiteId, walletKind, row.AmountUSD.Neg(), AdtySiteWalletChange{
			Type: paidType, HoldDelta: row.AmountUSD.Neg(), SkipMarginCycleCheck: skipCycle,
			IdempotencyKey: adtySiteWithdrawLedgerKey(paidPrefix, row.SiteId, row.IdempotencyKey),
			OperatorID:     reviewerID, Reason: proof, RefType: refType, RefID: row.IdempotencyKey,
		}); err != nil {
			return err
		}
		if err := appendAdtySitePlatformSupplementTx(tx, &row, walletKind, supplementPrefix, refType, reviewerID); err != nil {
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

// appendAdtySitePlatformSupplementTx records, once per withdrawal, the platform-funded top-up paid on
// a final full clearance. The owner's wallet does not move: it is a zero-delta ledger line that carries
// the supplement, keyed by the withdrawal so a replayed payment can never record it twice.
func appendAdtySitePlatformSupplementTx(tx *gorm.DB, row *model.AdtySiteWithdrawal, walletKind, supplementPrefix, refType string, operatorID int) error {
	if !row.PlatformSupplementUSD.IsPositive() {
		return nil
	}
	key := adtySiteWithdrawLedgerKey(supplementPrefix, row.SiteId, row.IdempotencyKey)
	var existing model.AdtySiteWalletLedger
	lookup := tx.Where("idempotency_key = ?", key).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected > 0 {
		if existing.WithdrawalId != row.Id || !existing.PlatformSupplementUSD.Equal(row.PlatformSupplementUSD) {
			return ErrAdtySiteWalletIdempotencyConflict
		}
		return nil
	}
	var wallet model.AdtySiteWallet
	if err := tx.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, row.SiteId, walletKind).First(&wallet).Error; err != nil {
		return err
	}
	return tx.Create(&model.AdtySiteWalletLedger{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: row.SiteId, WalletId: wallet.Id, WalletKind: walletKind,
		BalanceBefore: wallet.Balance, BalanceAfter: wallet.Balance, Type: "withdraw_platform_supplement",
		RefType: refType, RefId: row.IdempotencyKey, WithdrawalId: row.Id, OperatorId: operatorID,
		PlatformSupplementUSD: row.PlatformSupplementUSD, IdempotencyKey: key,
	}).Error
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
		walletKind, _, releaseType, _, releasePrefix, _, refType, skipCycle := adtySiteWithdrawalWalletParams(&row)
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
		walletKind, _, releaseType, _, releasePrefix, _, refType, skipCycle := adtySiteWithdrawalWalletParams(&row)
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
