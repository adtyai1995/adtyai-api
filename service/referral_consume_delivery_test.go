package service

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Both programs use the same paid consumption events but different accounts,
// rate units and precision. Exercise their real hourly entry points.
type referralConsumeFixture struct {
	db   *gorm.DB
	site int
}

func newReferralConsumeFixture(t *testing.T, site int) referralConsumeFixture {
	t.Helper()
	return seedReferralConsumeFixture(t, openModeFR6TestDB(t), site)
}

func seedReferralConsumeFixture(t *testing.T, db *gorm.DB, site int) referralConsumeFixture {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperation{}))
	if db.Dialector.Name() == "postgres" {
		// This fixture adds existing tables after the base schema's controlled
		// index pass. Install their indexes before a later startup validation.
		require.NoError(t, model.MaintainManagedIndexes(context.Background()))
	}
	for _, id := range []int{11, 12} {
		require.NoError(t, db.Create(&model.User{Id: id, SiteId: site, Username: fmt.Sprintf("ref%d", id), Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	}
	r := referralConsumeFixture{db: db, site: site}
	if site == 0 {
		prev := adty_setting.GetReferralSetting()
		rate, err := common.Marshal(prev.DefaultRate)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": fmt.Sprint(prev.Enabled), "adty_referral_setting.default_rate": string(rate), "adty_referral_setting.freeze_days": fmt.Sprint(prev.FreezeDays)}))
		})
		require.NoError(t, db.Create(&model.ReferralAffiliate{Id: 3, UserId: 11, Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: true}).Error)
		require.NoError(t, db.Create(&model.AdtyAccount{Domain: model.AdtyAccountDomainMainReferral, OwnerId: 3, UserId: 11, Kind: model.AdtyAccountKindCommission, Currency: "USD"}).Error)
	} else {
		zero := int64(0)
		require.NoError(t, db.Create(&model.AdtySite{Id: site, OwnerUserId: 13, Subdomain: "consumer", Status: model.AdtySiteStatusActive, MarketingPolicy: model.AdtySiteMarketingPolicy{ObservationDays: &zero}}).Error)
		for _, kind := range []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin} {
			require.NoError(t, db.Create(&model.AdtySiteWallet{Domain: model.AdtyAccountDomainSiteOwner, SiteId: site, Kind: kind, Balance: decimal.NewFromInt(1000)}).Error)
		}
	}
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site, AffiliateId: 3, InviterUserId: 11, InviteeUserId: 12}).Error)
	r.rate(t, 10)
	return r
}

func (r referralConsumeFixture) rate(t *testing.T, percent int64) {
	t.Helper()
	if r.site == 0 {
		require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "true", "adty_referral_setting.default_rate": fmt.Sprint(percent), "adty_referral_setting.freeze_days": "0"}))
	} else {
		require.NoError(t, model.SaveAdtySiteReferralRateTx(r.db, model.AdtySiteReferralRate{SiteId: r.site, Enabled: true, Rate: decimal.New(percent, -2)}))
	}
}

func (r referralConsumeFixture) event(t *testing.T, op string, usd int64, at int64) {
	t.Helper()
	dir := "spend"
	if usd < 0 {
		dir = "refund"
	}
	require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: op, Direction: dir, UserId: 12, SiteId: r.site, AmountUSD: decimal.NewFromInt(usd), Quota: usd * 500000, CreatedAt: at}).Error)
}

func (r referralConsumeFixture) settle(t *testing.T, end int64) {
	t.Helper()
	slot := time.Unix(end-1, 0).UTC().Format("2006-01-02T15")
	var err error
	if r.site == 0 {
		_, err = settleMainReferralConsumeHourTx(slot, end, end)
	} else {
		_, err = settleSiteInviteConsumeHourTx(slot, end, end, r.site)
	}
	require.NoError(t, err)
}

func (r referralConsumeFixture) assertCommissions(t *testing.T, usd int64) {
	t.Helper()
	var gross decimal.Decimal
	require.NoError(t, r.db.Model(&model.ReferralCommission{}).Where("invitee_user_id = ?", 12).Select("COALESCE(SUM(commission_amount), 0)").Scan(&gross).Error)
	require.True(t, gross.Equal(decimal.NewFromInt(usd)), "paid commission %s, want %d", gross, usd)
}

func TestReferralConsumeWaitsForTaskDelivery(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			start := time.Now().Truncate(time.Hour).Unix()
			for _, id := range []int64{1, 2} {
				require.NoError(t, r.db.Create(&model.Task{ID: id, UserId: 12, Status: model.TaskStatusInProgress}).Error)
			}
			for _, op := range []model.BillingOperation{
				{OperationKey: "initial", Kind: "request", ReferenceId: 1},
				{OperationKey: "adjust", Kind: "task", ReferenceId: 1},
				{OperationKey: "mj-initial", Kind: "mj_charge", ReferenceId: 2},
				{OperationKey: "mj-refund", Kind: "mj_refund", ReferenceId: 2},
				{OperationKey: "mj:legacy-unlinked", Kind: "request"},
			} {
				op.UserId, op.State = 12, model.BillingSettled
				require.NoError(t, r.db.Create(&op).Error)
			}
			r.event(t, "sync", 20, start-10)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/tasks", nil)
			c.Set(string(constant.ContextKeyUserId), 12)
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
			require.NoError(t, err)
			orphan := (&BillingSession{operationKey: "unlinked", relayInfo: info}).durableSpec()
			orphan.Kind, orphan.State = "request", model.BillingSettled
			require.NoError(t, r.db.Create(&orphan).Error)
			r.event(t, orphan.OperationKey, 100, start-10)
			r.event(t, "mj:legacy-unlinked", 50, start-10)
			r.event(t, "initial", 100, start-10)
			r.event(t, "mj-initial", 50, start-10)
			r.settle(t, start)
			r.assertCommissions(t, 2)
			require.NoError(t, r.db.Model(&model.Task{}).Where("id = 1").Updates(map[string]any{"status": model.TaskStatusSuccess, "billing_pending": true}).Error)
			r.settle(t, start+3600)
			r.assertCommissions(t, 2)
			require.NoError(t, r.db.Model(&model.Task{}).Where("id = 1").Updates(map[string]any{"billing_initial_pending": true, "billing_pending": false}).Error)
			r.settle(t, start+3600)
			r.assertCommissions(t, 2)
			r.event(t, "adjust", -40, start+10)
			require.NoError(t, r.db.Model(&model.Task{}).Where("id = 1").Updates(map[string]any{"billing_initial_pending": false, "updated_at": start + 11}).Error)
			require.NoError(t, r.db.Model(&model.Task{}).Where("id = 2").Updates(map[string]any{"status": model.TaskStatusFailure, "updated_at": start + 11}).Error)
			r.settle(t, start) // historical replay before the final adjustment
			r.assertCommissions(t, 2)
			r.settle(t, start+3600)
			r.assertCommissions(t, 8)
			r.event(t, "mj-refund", -50, start+3610)
			r.settle(t, start+7200)
			r.settle(t, start+7200)
			r.assertCommissions(t, 8)
			var offsets int64
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Where("total_negative_usd > 0").Count(&offsets).Error)
			require.Zero(t, offsets)
		})
	}
}

func TestPG18ZeroCommissionRefundEstimateEnforcesExternalBudget(t *testing.T) {
	r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), 0)
	now := time.Now().Unix()
	spend := model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "zero-commission-original", Direction: "spend",
		UserId: 12, SiteId: 0, AmountUSD: decimal.NewFromInt(100), Quota: 50_000_000, Settled: true,
		CreatedAt: now - 10, Metadata: `{"gross":"0","quota":50000000,"external_reversed":20000000}`,
	}
	require.NoError(t, r.db.Create(&spend).Error)
	firstRefund := model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "zero-commission-refund-first", Direction: "refund",
		UserId: 12, SiteId: 0, AmountUSD: decimal.NewFromInt(-35), Quota: -17_500_000, CreatedAt: now,
		Metadata: `{"sources":{"zero-commission-original":17500000}}`,
	}
	require.NoError(t, r.db.Create(&firstRefund).Error)
	var firstMetadata []struct {
		OperationKey string
		Metadata     string
	}
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Select("operation_key, metadata").
		Where("operation_key IN ?", []string{spend.OperationKey, firstRefund.OperationKey}).Order("operation_key").Scan(&firstMetadata).Error)

	amount, err := GetAdtyMainReferralPendingHourUSD(3)
	require.NoError(t, err)
	require.True(t, amount.IsZero(), "a refund against a zero-commission spend has no commission amount")
	var afterFirstMetadata []struct {
		OperationKey string
		Metadata     string
	}
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Select("operation_key, metadata").
		Where("operation_key IN ?", []string{spend.OperationKey, firstRefund.OperationKey}).Order("operation_key").Scan(&afterFirstMetadata).Error)
	require.Equal(t, firstMetadata, afterFirstMetadata, "estimating must not update the stored source budget")

	secondRefund := model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "zero-commission-refund-second", Direction: "refund",
		UserId: 12, SiteId: 0, AmountUSD: decimal.NewFromInt(-30), Quota: -15_000_000, CreatedAt: now + 1,
		Metadata: `{"sources":{"zero-commission-original":15000000}}`,
	}
	require.NoError(t, r.db.Create(&secondRefund).Error)
	var beforeRepeatedEstimate []struct {
		OperationKey string
		Metadata     string
	}
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Select("operation_key, metadata").
		Where("operation_key IN ?", []string{spend.OperationKey, firstRefund.OperationKey, secondRefund.OperationKey}).
		Order("operation_key").Scan(&beforeRepeatedEstimate).Error)
	for range 2 {
		_, err = GetAdtyMainReferralPendingHourUSD(3)
		require.ErrorContains(t, err, "refund exceeds commission basis")
	}
	var afterRepeatedEstimate []struct {
		OperationKey string
		Metadata     string
	}
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Select("operation_key, metadata").
		Where("operation_key IN ?", []string{spend.OperationKey, firstRefund.OperationKey, secondRefund.OperationKey}).
		Order("operation_key").Scan(&afterRepeatedEstimate).Error)
	require.Equal(t, beforeRepeatedEstimate, afterRepeatedEstimate, "repeated previews must leave SQL metadata unchanged")
}
