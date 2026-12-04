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

func TestSiteMarginSpreadMigrationPG18(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	margin := model.AdtySiteWallet{SiteId: 42, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(17)}
	require.NoError(t, db.Create(&margin).Error)
	ledger := model.AdtySiteWalletLedger{SiteId: margin.SiteId, WalletId: margin.Id, WalletKind: margin.Kind,
		Type: "earning_to_margin", Delta: margin.Balance, IdempotencyKey: "old-transfer:margin"}
	require.NoError(t, db.Create(&ledger).Error)
	require.NoError(t, db.Migrator().DropColumn(&margin, "SpreadMaturities"))
	require.NoError(t, db.Migrator().DropColumn(&ledger, "SpreadMaturities"))
	for range 2 {
		require.NoError(t, db.AutoMigrate(&model.AdtySiteWallet{}, &model.AdtySiteWalletLedger{}))
	}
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
