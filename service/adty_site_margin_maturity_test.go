package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSiteMarginRefundSpreadMaturity(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		db := setupSiteFinanceMarginOverdraftTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditIntent{}, &model.AdtyWithdrawal{},
			&model.AdtySiteEarningDaily{}, &model.AdtyGiftFulfillment{}, &model.ReferralCommission{}))
		checkSiteMarginRefundSpreadMaturity(t, db)
	})
	t.Run("postgres18", func(t *testing.T) {
		checkSiteMarginRefundSpreadMaturity(t, openIsolatedServicePG18DB(t))
	})
}

func TestSiteMarginRefundConfirmsExactFinalBalancePG18(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawMinKey: "1", adtySiteWithdrawFeeKey: "0"}))
	root := model.User{Username: "refund_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "refund_owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, Subdomain: "exact-margin"}
	require.NoError(t, db.Create(&site).Error)
	balance := decimal.RequireFromString("10.00000002")
	payout := decimal.RequireFromString("10.000001")
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletMargin, balance, AdtySiteWalletChange{Type: "margin_root_credit", IdempotencyKey: "initial-deposit"})
	require.NoError(t, err)
	require.NoError(t, db.Model(&site).Updates(map[string]any{"status": model.AdtySiteStatusClosed, "closed_at": time.Now().Unix()}).Error)
	input := AdtySiteWithdrawInput{SiteID: site.Id, OwnerID: owner.Id, Method: "usdt", Network: "TRC20",
		AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE", IdempotencyKey: "final-margin", ExpectedPayout: &payout, ExpectedFee: &decimal.Zero}

	for _, unconfirmed := range []decimal.Decimal{decimal.RequireFromString("10.00000001"), decimal.Zero} {
		input.AmountUSD = unconfirmed
		_, err = CreateAdtySiteMarginRefund(input)
		assert.Error(t, err, "confirmed original balance %s", unconfirmed)
		var orders int64
		require.NoError(t, db.Model(&model.AdtyWithdrawal{}).Where("site_id = ? AND domain = ?", site.Id, model.AdtyWithdrawalDomainSiteOwnerMarginRefund).Count(&orders).Error)
		assert.Zero(t, orders)
		var margin model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&margin).Error)
		assert.True(t, margin.FrozenUSD.IsZero())
	}

	input.AmountUSD = balance
	order, err := CreateAdtySiteMarginRefund(input)
	require.NoError(t, err)
	assert.Equal(t, "10.00000002", order.AmountUSD.String())
	assert.Equal(t, "10.000001", order.PayoutAmount)
	assert.Equal(t, "0.00000098", order.PlatformSupplementUSD.String())
	input.AmountUSD = decimal.Zero
	replay, err := CreateAdtySiteMarginRefund(input)
	require.NoError(t, err)
	assert.Equal(t, order.Id, replay.Id)
	assert.Equal(t, "10.00000002", replay.AmountUSD.String())
	assert.Equal(t, order.PayoutAmount, replay.PayoutAmount)
	assert.Equal(t, "0.00000098", replay.PlatformSupplementUSD.String())

	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(order.Id, root.Id, 0)
	require.NoError(t, err)
	var attempts []byte
	require.NoError(t, db.Model(&model.AdtyWithdrawal{}).Select("payout_attempts").Where("id = ?", order.Id).Row().Scan(&attempts))
	var snapshots []map[string]any
	require.NoError(t, common.Unmarshal(attempts, &snapshots))
	require.Len(t, snapshots, 1)
	assert.Equal(t, "10.00000002", snapshots[0]["amount_usd"])
	assert.Equal(t, "10.000001", snapshots[0]["payout_amount"])
	assert.Equal(t, "0.00000098", snapshots[0]["platform_supplement_usd"])
}

func TestSiteMarginSpreadMigrationPG18(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	margin := model.AdtySiteWallet{SiteId: 42, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(17)}
	require.NoError(t, db.Create(&margin).Error)
	ledger := model.AdtySiteWalletLedger{SiteId: margin.SiteId, WalletId: margin.Id, WalletKind: margin.Kind,
		Type: "earning_to_margin", Delta: margin.Balance, IdempotencyKey: "old-transfer:margin"}
	require.NoError(t, db.Create(&ledger).Error)
	// Rows written before the platform-supplement columns existed must survive the upgrade unchanged.
	require.NoError(t, db.AutoMigrate(&model.AdtyWithdrawal{}))
	legacyKey := "legacy-final"
	legacyWithdrawal := model.AdtyWithdrawal{Domain: model.AdtyWithdrawalDomainSiteOwner, SiteId: margin.SiteId,
		AmountUSD: decimal.RequireFromString("5.00000049"), PayoutAmount: "5", Status: model.AdtyWithdrawalStatusPending, IdempotencyKey: &legacyKey}
	require.NoError(t, db.Create(&legacyWithdrawal).Error)
	require.NoError(t, db.Migrator().DropColumn(&legacyWithdrawal, "PlatformSupplementUSD"))
	require.NoError(t, db.Migrator().DropColumn(&ledger, "PlatformSupplementUSD"))
	require.NoError(t, db.Migrator().DropColumn(&margin, "SpreadMaturities"))
	require.NoError(t, db.Migrator().DropColumn(&ledger, "SpreadMaturities"))
	for range 2 {
		require.NoError(t, db.AutoMigrate(&model.AdtySiteWallet{}, &model.AdtySiteWalletLedger{}, &model.AdtyWithdrawal{}))
	}
	var upgradedWithdrawal model.AdtyWithdrawal
	require.NoError(t, db.First(&upgradedWithdrawal, legacyWithdrawal.Id).Error)
	assert.Equal(t, "5.00000049", upgradedWithdrawal.AmountUSD.String())
	assert.Equal(t, "5", upgradedWithdrawal.PayoutAmount)
	assert.True(t, upgradedWithdrawal.PlatformSupplementUSD.IsZero())
	var upgradedLedger model.AdtySiteWalletLedger
	require.NoError(t, db.First(&upgradedLedger, ledger.Id).Error)
	assert.True(t, upgradedLedger.PlatformSupplementUSD.IsZero())
	var existingMargin model.AdtySiteWallet
	require.NoError(t, db.First(&existingMargin, margin.Id).Error)
	assert.Equal(t, "17", existingMargin.Balance.String())
	assert.Empty(t, existingMargin.SpreadMaturities)
	var existingLedger model.AdtySiteWalletLedger
	require.NoError(t, db.First(&existingLedger, ledger.Id).Error)
	assert.Equal(t, "17", existingLedger.Delta.String())
	assert.Empty(t, existingLedger.SpreadMaturities)
	require.Error(t, db.Create(&model.AdtySiteWallet{SiteId: margin.SiteId, Kind: margin.Kind}).Error)
	require.Error(t, db.Create(&model.AdtySiteWalletLedger{IdempotencyKey: ledger.IdempotencyKey}).Error)
}

func checkSiteMarginRefundSpreadMaturity(t *testing.T, db *gorm.DB) {
	t.Helper()
	posted := time.Date(2026, 11, 6, 14, 25, 37, 0, time.UTC)
	now := posted
	db.Config.NowFunc = func() time.Time { return now }
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawMinKey: "1", adtySiteWithdrawFeeKey: "0"}))
	root := model.User{Username: "margin_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "margin_owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	tier := model.AdtySiteTier{Code: "zero", Enabled: true}
	require.NoError(t, db.Create(&tier).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, Subdomain: "margin-maturity", TierMode: AdtySiteTierModeManual, TierCode: tier.Code}
	require.NoError(t, db.Create(&site).Error)
	credit := func(kind, typ, key string, amount int64) {
		t.Helper()
		_, err := ApplyAdtySiteWalletChange(site.Id, kind, decimal.NewFromInt(amount), AdtySiteWalletChange{Type: typ, IdempotencyKey: key})
		require.NoError(t, err)
	}
	credit(model.AdtySiteWalletMargin, "margin_root_credit", "deposit", 20)
	// Historically an overdraft could leave an existing voucher hold above the
	// margin balance. Cancelling that hold may free subsequently transferred spread.
	wallet := db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).Session(&gorm.Session{})
	require.NoError(t, wallet.Update("excess_frozen_usd", 120).Error)
	credit(model.AdtySiteWalletEarnings, "site_referral_earning", "ordinary", 15)
	credit(model.AdtySiteWalletEarnings, "site_earning_settlement", "early", 50)
	now = posted.Add(2 * time.Hour)
	credit(model.AdtySiteWalletEarnings, "site_earning_settlement", "late", 35)
	now = posted.Add(3 * time.Hour)
	for range 2 {
		require.NoError(t, TransferAdtyEarningToMargin(site.Id, owner.Id, decimal.NewFromInt(100), "transfer"))
	}
	// A cancelled voucher restores the original date. A settled voucher consumes
	// the newest $35, leaving $50 due at the first credit's original unlock.
	marginVoucher := func(key, typ, ref string, delta, hold int64) {
		t.Helper()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletMargin, decimal.NewFromInt(delta), AdtySiteWalletChange{
				Type: typ, RefType: "voucher", RefID: ref, IdempotencyKey: key, MarginExcessOnly: true, HoldDelta: decimal.NewFromInt(hold),
			})
			return err
		}))
	}
	marginVoucher("legacy-release", "voucher_release", "legacy", 0, -120)
	marginVoucher("cancel-freeze", "voucher_freeze", "cancelled", 0, 85)
	marginVoucher("cancel-release", "voucher_release", "cancelled", 0, -85)
	readMarginUnlock := func() int64 {
		t.Helper()
		wallets, err := ListAdtyOwnerFundingWallets(site.Id)
		require.NoError(t, err)
		for _, row := range wallets {
			if row.Kind == model.AdtySiteWalletMargin {
				raw, err := common.Marshal(row)
				require.NoError(t, err)
				var view struct {
					RefundAt int64 `json:"full_refund_available_at"`
				}
				require.NoError(t, common.Unmarshal(raw, &view))
				return view.RefundAt
			}
		}
		t.Fatal("missing margin wallet")
		return 0
	}
	assert.Equal(t, posted.Add(26*time.Hour).Unix(), readMarginUnlock())
	marginVoucher("spent-freeze", "voucher_freeze", "spent", 0, 35)
	marginVoucher("spent", "voucher_spend", "spent", -35, -35)
	require.NoError(t, db.Model(&site).Updates(map[string]any{"status": model.AdtySiteStatusClosed, "closed_at": now.Unix()}).Error)
	amount := decimal.NewFromInt(85)
	input := AdtySiteWithdrawInput{SiteID: site.Id, OwnerID: owner.Id, AmountUSD: amount, ExpectedPayout: &amount, ExpectedFee: &decimal.Zero,
		Method: "usdt", Network: "TRC20", AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE", IdempotencyKey: "full-margin"}
	now = posted.Add(24*time.Hour - time.Second)
	assert.Equal(t, posted.Add(24*time.Hour).Unix(), readMarginUnlock())
	_, err := CreateAdtySiteMarginRefund(input)
	require.ErrorContains(t, err, "spread")
	now = posted.Add(24 * time.Hour)
	assert.Zero(t, readMarginUnlock())
	stale := input
	stale.AmountUSD = decimal.NewFromInt(90)
	_, err = CreateAdtySiteMarginRefund(stale)
	assert.ErrorIs(t, err, ErrAdtySiteWithdrawQuoteChanged)
	refund, err := CreateAdtySiteMarginRefund(input)
	require.NoError(t, err)
	assert.Equal(t, "85", refund.AmountUSD.String())

	// A legacy pending refund may already reserve funds whose date is still in
	// the future. Both payout transitions revalidate the locked margin wallet.
	unlock := now.Add(time.Hour)
	pending := model.AdtyJSONSlice[model.AdtySpreadMaturity]{{UnlockAt: unlock.Unix(), AmountUSD: decimal.NewFromInt(1)}}
	require.NoError(t, wallet.Update("spread_maturities", pending).Error)
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(refund.Id, root.Id, 0)
	require.ErrorContains(t, err, "spread")
	now = unlock
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(refund.Id, root.Id, 0)
	require.NoError(t, err)
	pending[0].UnlockAt = now.Add(time.Hour).Unix()
	require.NoError(t, wallet.Update("spread_maturities", pending).Error)
	_, _, err = MarkAdtySiteWithdrawalPaidWithAudit(refund.Id, root.Id, "tx-margin", "paid", 1)
	require.ErrorContains(t, err, "spread")
	// A later ordinary deposit can cover the refund. The last dollar of
	// immature spread must remain in the margin wallet after payment.
	credit(model.AdtySiteWalletMargin, "margin_root_credit", "late-deposit", 1)
	_, _, err = MarkAdtySiteWithdrawalPaidWithAudit(refund.Id, root.Id, "tx-margin", "paid", 1)
	require.NoError(t, err)
	var remaining model.AdtySiteWallet
	require.NoError(t, wallet.First(&remaining).Error)
	assert.Equal(t, "1", remaining.Balance.String())
	assert.True(t, remaining.FrozenUSD.IsZero())
	require.Len(t, remaining.SpreadMaturities, 1)
	assert.Equal(t, pending[0].UnlockAt, remaining.SpreadMaturities[0].UnlockAt)

	// Settling a previously underfunded hold can use the last transferred
	// dollar. A subsequent ordinary deposit is then eligible in full.
	require.NoError(t, wallet.Update("excess_frozen_usd", 1).Error)
	marginVoucher("legacy-spend", "voucher_spend", "other-legacy", -1, -1)
	credit(model.AdtySiteWalletMargin, "margin_root_credit", "ordinary-final", 5)
	input.AmountUSD = decimal.NewFromInt(5)
	input.ExpectedPayout = &input.AmountUSD
	input.IdempotencyKey = "ordinary-refund"
	_, err = CreateAdtySiteMarginRefund(input)
	require.NoError(t, err)
}

// The same-account payout hint is a Root risk note (FP-C12), not a close blocker
// for the archived owner's full margin refund. Real blockers still hold, and the
// site close path keeps treating every open anomaly as a blocker.
func TestSiteMarginRefundPayoutIgnoresPartnerPayoutOverlap(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		db := setupSiteFinanceMarginOverdraftTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditIntent{}, &model.AdtyWithdrawal{},
			&model.AdtySiteEarningDaily{}, &model.AdtyGiftFulfillment{}, &model.ReferralCommission{}))
		checkSiteMarginRefundPayoutIgnoresPartnerPayoutOverlap(t, db)
	})
	t.Run("postgres18", func(t *testing.T) {
		checkSiteMarginRefundPayoutIgnoresPartnerPayoutOverlap(t, openIsolatedServicePG18DB(t))
	})
}

func checkSiteMarginRefundPayoutIgnoresPartnerPayoutOverlap(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawMinKey: "1", adtySiteWithdrawFeeKey: "0"}))
	root := model.User{Username: "overlap_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "overlap_owner", Status: common.UserStatusEnabled}
	parentOwner := model.User{Username: "overlap_parent_owner", Status: common.UserStatusEnabled}
	for _, u := range []*model.User{&root, &owner, &parentOwner} {
		require.NoError(t, db.Create(u).Error)
	}
	require.NoError(t, db.Create(&model.AdtySiteTier{Code: "zero", Enabled: true}).Error)
	parent := model.AdtySite{OwnerUserId: parentOwner.Id, Status: model.AdtySiteStatusActive, Subdomain: "overlap-parent", TierMode: AdtySiteTierModeManual, TierCode: "zero"}
	require.NoError(t, db.Create(&parent).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, Subdomain: "overlap-child", ReferrerSiteId: parent.Id, TierMode: AdtySiteTierModeManual, TierCode: "zero"}
	require.NoError(t, db.Create(&site).Error)
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletMargin, decimal.NewFromInt(20), AdtySiteWalletChange{Type: "margin_root_credit", IdempotencyKey: "overlap-deposit"})
	require.NoError(t, err)
	require.NoError(t, db.Model(&site).Updates(map[string]any{"status": model.AdtySiteStatusClosed, "closed_at": time.Now().Unix()}).Error)

	// The upstream site already paid out to the very same address, so the refund
	// request below records a partner_payout_overlap anomaly for the closed site.
	addr := "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE"
	require.NoError(t, db.Create(&model.AdtyWithdrawal{SiteId: parent.Id, Domain: model.AdtyWithdrawalDomainSiteOwner, Status: "paid", AccountNo: addr}).Error)
	// An overlap hint opened earlier (for example by an earnings withdrawal) must
	// not stop the archived owner from requesting the refund either.
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{Kind: "partner_payout_overlap", Ref: "legacy-overlap", Status: adtyAnomalyDispositionOpen, SiteId: site.Id}).Error)
	amount := decimal.NewFromInt(20)
	refund, err := CreateAdtySiteMarginRefund(AdtySiteWithdrawInput{SiteID: site.Id, OwnerID: owner.Id, AmountUSD: amount,
		ExpectedPayout: &amount, ExpectedFee: &decimal.Zero, Method: "usdt", Network: "TRC20", AccountNo: addr, IdempotencyKey: "overlap-refund"})
	require.NoError(t, err)
	var overlap model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND site_id = ? AND status = ? AND ref LIKE ?", "partner_payout_overlap", site.Id, adtyAnomalyDispositionOpen, "site:%").First(&overlap).Error)

	// Site close keeps treating the open overlap record as a blocker.
	require.ErrorIs(t, checkAdtySiteCloseBlockersTx(db, site.Id), ErrAdtySiteCloseBlocked)

	// A genuine fund anomaly still blocks the payout transition.
	gap := model.AdtyAnomalyDisposition{Kind: "balance_ledger_gap", Ref: "overlap-gap", Status: adtyAnomalyDispositionOpen, SiteId: site.Id}
	require.NoError(t, db.Create(&gap).Error)
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(refund.Id, root.Id, 0)
	require.ErrorIs(t, err, ErrAdtySiteCloseBlocked)
	require.NoError(t, db.Model(&gap).Update("status", "resolved").Error)

	// With only the overlap hint left, Root can move the refund to paying and paid.
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(refund.Id, root.Id, 0)
	require.NoError(t, err)
	_, _, err = MarkAdtySiteWithdrawalPaidWithAudit(refund.Id, root.Id, "tx-overlap", "paid", 1)
	require.NoError(t, err)
	require.NoError(t, db.First(&overlap, overlap.Id).Error)
	assert.Equal(t, adtyAnomalyDispositionOpen, overlap.Status, "the risk record stays open for the Root review")
	var margin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.True(t, margin.Balance.IsZero())
}

// Root debits are untraceable like refunds: they take mature funds first, then
// the earliest unlocking spread, so a debit cannot erase the unlock dates that
// still protect the rest of the margin from an immediate full refund.
func TestRootMarginDebitSpreadMaturity(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		db := setupSiteFinanceMarginOverdraftTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditIntent{}, &model.AdtyWithdrawal{},
			&model.AdtySiteEarningDaily{}, &model.AdtyGiftFulfillment{}, &model.ReferralCommission{}))
		checkRootMarginDebitSpreadMaturity(t, db)
	})
	t.Run("postgres18", func(t *testing.T) {
		checkRootMarginDebitSpreadMaturity(t, openIsolatedServicePG18DB(t))
	})
}

func checkRootMarginDebitSpreadMaturity(t *testing.T, db *gorm.DB) {
	t.Helper()
	posted := time.Date(2026, 11, 6, 14, 25, 37, 0, time.UTC)
	now := posted
	db.Config.NowFunc = func() time.Time { return now }
	root := model.User{Username: "debit_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "debit_owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&model.AdtySiteTier{Code: "zero", Enabled: true}).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, Subdomain: "debit-maturity", TierMode: AdtySiteTierModeManual, TierCode: "zero"}
	require.NoError(t, db.Create(&site).Error)
	credit := func(kind, typ, key string, amount int64) {
		t.Helper()
		_, err := ApplyAdtySiteWalletChange(site.Id, kind, decimal.NewFromInt(amount), AdtySiteWalletChange{Type: typ, IdempotencyKey: key})
		require.NoError(t, err)
	}
	// Margin: $20 deposit and $15 ordinary earnings are mature; $50 and $35
	// of spread were transferred in and unlock 24h and 26h after posting.
	credit(model.AdtySiteWalletMargin, "margin_root_credit", "deposit", 20)
	credit(model.AdtySiteWalletEarnings, "site_referral_earning", "ordinary", 15)
	credit(model.AdtySiteWalletEarnings, "site_earning_settlement", "early", 50)
	now = posted.Add(2 * time.Hour)
	credit(model.AdtySiteWalletEarnings, "site_earning_settlement", "late", 35)
	now = posted.Add(3 * time.Hour)
	require.NoError(t, TransferAdtyEarningToMargin(site.Id, owner.Id, decimal.NewFromInt(100), "transfer"))
	unlocks := func(want ...model.AdtySpreadMaturity) {
		t.Helper()
		var wallet model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&wallet).Error)
		require.Len(t, wallet.SpreadMaturities, len(want))
		for i, entry := range want {
			assert.Equal(t, entry.UnlockAt, wallet.SpreadMaturities[i].UnlockAt)
			assert.Equal(t, entry.AmountUSD.String(), wallet.SpreadMaturities[i].AmountUSD.String())
		}
	}
	early := model.AdtySpreadMaturity{UnlockAt: posted.Add(24 * time.Hour).Unix(), AmountUSD: decimal.NewFromInt(50)}
	late := model.AdtySpreadMaturity{UnlockAt: posted.Add(26 * time.Hour).Unix(), AmountUSD: decimal.NewFromInt(35)}
	unlocks(early, late)

	debit := func(key string, amount int64) {
		t.Helper()
		_, _, _, err := DebitAdtySiteMarginByRootWithAudit(site.Id, root.Id, decimal.NewFromInt(amount), "policy penalty", key)
		require.NoError(t, err)
	}
	// $30 fits inside the $35 of mature margin, so no unlock date moves.
	debit("mature-first", 30)
	unlocks(early, late)
	// The next $20 takes the last $5 of mature margin, then $15 from the
	// earliest unlocking spread rather than the newest.
	debit("then-earliest", 20)
	early.AmountUSD = decimal.NewFromInt(35)
	unlocks(early, late)
}
