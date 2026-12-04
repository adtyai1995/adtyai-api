package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
)

func TestSiteInviteNetworkFeeLifecycle(t *testing.T) {
	t.Run("offline", func(t *testing.T) { checkSiteInviteNetworkFeeLifecycle(t, setupR37TestDB(t)) })
	t.Run("postgres18", func(t *testing.T) { checkSiteInviteNetworkFeeLifecycle(t, openIsolatedServicePG18DB(t)) })
}

func checkSiteInviteNetworkFeeLifecycle(t *testing.T, db *gorm.DB) {
	owner, site := createR37SiteWithOwner(t, db, "net_fees")
	user := createR37SiteCustomer(t, db, site.Id, "net_user")
	minimum := decimal.NewFromInt(10)
	oldFee := decimal.RequireFromString("1.23456789")
	require.NoError(t, db.Model(&site).Updates(map[string]any{
		"invite_withdraw_min": minimum, "invite_withdraw_fee": oldFee,
		"invite_withdraw_methods": `["usdt"]`, "invite_withdraw_usdt_networks": `["TRC20"]`}).Error)
	require.NoError(t, model.MigrateAdtyTablesOn(db))
	rules, err := LoadAdtyCustomerSiteInviteWithdrawRules(user.Id)
	require.NoError(t, err)
	require.Equal(t, common.USDTNetworkFees{"TRC20": "1.23456789"}, rules.USDTNetworkFees)
	networks := []string{"TRC20", "BEP20", "POLYGON", "XLAYER"}
	fees := common.USDTNetworkFees{"TRC20": "2", "BEP20": "", "POLYGON": "0"}
	save := func(f common.USDTNetworkFees) error {
		view, err := LoadAdtyOwnerSiteReferral(site.Id, owner.Id)
		require.NoError(t, err)
		return SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{ExpectedRevision: view.WithdrawRevision, WithdrawUSDTNetworks: &networks, USDTNetworkFees: &f})
	}
	require.NoError(t, save(fees))
	// An older open settings form can still save other fields without replacing the chain prices.
	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{MinUSD: strPtr("10"), FeeUSD: strPtr(oldFee.String())}))
	require.ErrorContains(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{FeeUSD: strPtr("1")}), "Refresh")

	require.Error(t, save(common.USDTNetworkFees{"TRC20": "-0.5"}))
	quote := func(network string) SiteInviteWithdrawalQuote {
		q, err := QuoteAdtySiteInviteWithdrawal(user.Id, site.Id, minimum, "usdt", network)
		require.NoError(t, err)
		return q
	}
	paid, free := quote("TRC20"), quote("BEP20")
	require.Equal(t, "8.000000", paid.PayoutAmount)
	require.Equal(t, "10.000000", free.PayoutAmount)
	for _, net := range []string{"POLYGON", "XLAYER"} {
		q := quote(net)
		require.True(t, q.FeeUSD.IsZero())
		require.NotEqual(t, free.QuoteID, q.QuoteID)
	}
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).Updates(map[string]any{"balance": 100, "frozen_usd": 100}).Error)
	comm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, TradeNo: "net-commission", InviterId: user.Id, InviteeId: owner.Id,
		FaceUSD: decimal.NewFromInt(1000), Rate: decimal.RequireFromString("0.1"),
		AmountUSD: decimal.NewFromInt(100), CoveredUSD: decimal.NewFromInt(100),
		EarningsHoldUSD: decimal.NewFromInt(100), Status: model.AdtySiteCommissionAvailable, AvailableAt: 1,
	})
	require.NoError(t, db.Create(&comm).Error)
	input := AdtySiteInviteWithdrawalInput{
		UserID: user.Id, SiteID: site.Id, Method: "usdt", Network: "TRC20", AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE",
		Amount: minimum, RequireQuote: true, ExpectedQuoteID: free.QuoteID, IdempotencyKey: "first",
	}
	_, err = CreateAdtySiteInviteWithdrawal(input)
	var changed *SiteInviteQuoteChanged
	require.ErrorAs(t, err, &changed)
	input.ExpectedQuoteID = paid.QuoteID
	order, err := CreateAdtySiteInviteWithdrawal(input)
	require.NoError(t, err)
	require.Equal(t, "8.000000", order.PayoutAmount)
	require.NoError(t, save(common.USDTNetworkFees{}))
	require.NoError(t, model.MigrateAdtyTablesOn(db))
	require.True(t, quote("TRC20").FeeUSD.IsZero())
	replay, err := CreateAdtySiteInviteWithdrawal(input)
	require.NoError(t, err)
	require.Equal(t, order.Id, replay.Id)
	require.Equal(t, "2", replay.FeeUSD.String())
	input.IdempotencyKey = "second"
	_, err = CreateAdtySiteInviteWithdrawal(input)
	require.ErrorAs(t, err, &changed)
	require.True(t, changed.Quote.FeeUSD.IsZero())
	require.NoError(t, save(common.USDTNetworkFees{"TRC20": "10"}))
	_, err = QuoteAdtySiteInviteWithdrawal(user.Id, site.Id, minimum, "usdt", "TRC20")
	require.Error(t, err)
	input.ExpectedQuoteID = paid.QuoteID
	_, err = CreateAdtySiteInviteWithdrawal(input)
	require.ErrorAs(t, err, &changed)
	require.Empty(t, changed.Quote.QuoteID)
	require.Equal(t, "10", changed.Quote.FeeUSD.String())
	require.Equal(t, "0.000000", changed.Quote.PayoutAmount)
	receipt, err := LookupSiteInviteWithdrawal(user.Id, site.Id, input.IdempotencyKey)
	require.NoError(t, err)
	require.Zero(t, receipt)
}

func TestWithdrawPolicyRevision(t *testing.T) {
	t.Run("root", func(t *testing.T) {
		checkOwner := func(t *testing.T, db *gorm.DB) {
			require.NoError(t, db.Create(&model.User{Id: 1, Username: "revision_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
			write := func(input string) error {
				var rules AdtySiteWithdrawRules
				require.NoError(t, common.Unmarshal([]byte(input), &rules))
				_, err := SaveAdtySiteWithdrawRulesWithAudit(rules, 1)
				return err
			}
			require.NoError(t, write(`{"min_usd":"10","networks":["TRC20","BEP20"],"expected_revision":0}`))
			require.NoError(t, write(`{"min_usd":"10","networks":["BEP20"],"expected_revision":1,"usdt_network_fees":{"BEP20":"2"}}`))
			for _, stale := range []string{`{"min_usd":"10","networks":["TRC20","BEP20"],"expected_revision":1}`, `{"min_usd":"10","networks":["TRC20","BEP20"]}`} {
				require.ErrorIs(t, write(stale), ErrAdtyWithdrawPolicyChanged)
			}
			view, err := LoadAdtySiteWithdrawRules()
			require.NoError(t, err)
			require.Equal(t, []string{"BEP20"}, view.Networks)
			require.Equal(t, "2", view.USDTNetworkFees["BEP20"])
		}
		t.Run("offline", func(t *testing.T) {
			checkOwner(t, setupB2ServiceTestDB(t, &model.Option{}, &model.User{}, &model.AuditLog{}, &model.AuditIntent{}))
		})
		t.Run("postgres18", func(t *testing.T) { checkOwner(t, openIsolatedServicePG18DB(t)) })
	})
	t.Run("subsite", func(t *testing.T) {
		checkSite := func(t *testing.T, db *gorm.DB) {
			owner, site := createR37SiteWithOwner(t, db, "revision")
			write := func(input string) error {
				var body AdtySiteMarketingUpdate
				require.NoError(t, common.Unmarshal([]byte(input), &body))
				return SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, body)
			}
			require.NoError(t, write(`{"min_usd":"10","withdraw_methods":["usdt"],"withdraw_usdt_networks":["TRC20","BEP20"],"expected_revision":0}`))
			require.NoError(t, write(`{"withdraw_usdt_networks":["BEP20"],"usdt_network_fees":{"BEP20":"2"},"expected_revision":1}`))
			for _, stale := range []string{`{"withdraw_usdt_networks":["TRC20","BEP20"],"expected_revision":1}`, `{"withdraw_usdt_networks":["TRC20","BEP20"]}`} {
				require.ErrorIs(t, write(stale), ErrAdtyWithdrawPolicyChanged)
			}
			require.NoError(t, write(`{"enabled":false}`))
			view, err := LoadAdtyOwnerSiteReferral(site.Id, owner.Id)
			require.NoError(t, err)
			require.Equal(t, []string{"BEP20"}, view.WithdrawUSDTNetworks)
			require.Equal(t, "2", view.USDTNetworkFees["BEP20"])
		}
		t.Run("offline", func(t *testing.T) { checkSite(t, setupR37TestDB(t)) })
		t.Run("postgres18", func(t *testing.T) { checkSite(t, openIsolatedServicePG18DB(t)) })
	})
}
