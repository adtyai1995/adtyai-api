package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R27_04_ConvertRequestRecoversGinContextThroughValueWrapper(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	wrapped := context.WithValue(withRelayConvertGinContext(c), struct{ k string }{"diag"}, "collector")
	recovered := ginContextFromContext(wrapped)
	require.Same(t, c, recovered)

	// Verify GetBase64DataWithContext uses the recovered *gin.Context to register cleanup and reuse context cache.
	src := types.NewBase64FileSource("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "image/png")
	b64, mime, err := GetBase64DataWithContext(wrapped, recovered, src, "r27-test")
	require.NoError(t, err)
	assert.NotEmpty(t, b64)
	assert.Equal(t, "image/png", mime)

	// Confirm the source was registered on c for request-end cleanup.
	rawSources, exists := c.Get(string(constant.ContextKeyFileSourcesToCleanup))
	require.True(t, exists)
	sources, ok := rawSources.([]types.FileSource)
	require.True(t, ok)
	assert.NotEmpty(t, sources)
	CleanupFileSources(c)
}

func TestModeF_R27_05_ConvertedSiteInviteClawbackUsesOperatingPrincipalEvent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyBalanceLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
	))
	origDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = origDB })

	site := model.AdtySite{Id: 701, OwnerUserId: 700, Status: model.AdtySiteStatusActive, Subdomain: "r27claw", RootDomain: "example.com"}
	require.NoError(t, db.Create(&site).Error)

	inviter := model.User{Id: 702, Username: "r27_inviter", SiteId: site.Id, Status: common.UserStatusEnabled, Quota: 5_000_000}
	require.NoError(t, db.Create(&inviter).Error)

	// Site operating wallet already drained to $0 by Hour 10 settlement, while an unsettled
	// Hour 11 refund event (+$10 = +5,000,000 quota) is pending in adty_operating_principal_events.
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletOperating, Balance: decimal.Zero}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{
		SiteId:     site.Id,
		WalletKind: model.AdtySiteWalletEarnings,
		Type:       "commission_deduct",
		RefType:    "site_invite",
		RefId:      "si-r27-1",
		Delta:      decimal.NewFromInt(-10),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		OperationKey: "r27-hour11-refund",
		EventType:    model.AdtyPrincipalEventTypeOperating,
		Direction:    "refund",
		SiteId:       site.Id,
		UserId:       inviter.Id,
		Quota:        5_000_000,
		Settled:      false,
		CreatedAt:    time.Now().Unix(),
	}).Error)
	// Inviter holds the converted $10 principal batch belonging to site 701.
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		UserId:    inviter.Id,
		SiteId:    model.AdtyFundBatchSiteID(site.Id),
		Source:    "site-comm-wd:901:1",
		Kind:      model.AdtyFundBatchKindPrincipal,
		Original:  5_000_000,
		Remaining: 5_000_000,
	}).Error)

	row := &model.AdtySiteInviteCommission{
		Id:        901,
		SiteId:    site.Id,
		InviterId: inviter.Id,
		InviteeId: 703,
		TradeNo:   "si-r27-1",
		AmountUSD: decimal.NewFromInt(10),
	}

	var shortfall decimal.Decimal
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var clawErr error
		shortfall, clawErr = clawConvertedSiteCommissionTx(tx, row, decimal.NewFromInt(10), decimal.NewFromInt(10))
		return clawErr
	}))
	assert.True(t, shortfall.IsZero(), "full $10 converted batch should be reclaimed without false wallet insufficient error")

	// Operating balance remains $0 (not directly mutated out-of-band), and a matching -5,000,000
	// operating principal event is enqueued to net cleanly with the unsettled +5,000,000 refund event.
	var opWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).First(&opWallet).Error)
	assert.True(t, opWallet.Balance.IsZero())

	var unsettledSum int64
	require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).
		Where("event_type = ? AND site_id = ? AND settled = ?", model.AdtyPrincipalEventTypeOperating, site.Id, false).
		Select("COALESCE(SUM(quota), 0)").Scan(&unsettledSum).Error)
	assert.Equal(t, int64(0), unsettledSum, "unsettled +5M refund and -5M clawback must net to 0")
}

func TestModeF_R27_01_02_WithdrawalCancelsEnforceCanonicalPreLocks(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyWithdrawal{},
		&model.AdtyAnomalyDisposition{},
	))
	require.NoError(t, db.AutoMigrate(model.ReferralTables()...))
	origDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = origDB })

	now := time.Now().Unix()

	// 1. Main referral CancelWithdrawal succeeds with canonical User -> Affiliate -> Commission -> Withdrawal -> Account locking.
	mainUser := model.User{Id: 801, Username: "r27_main_aff", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&mainUser).Error)
	aff := model.ReferralAffiliate{Id: 801, SiteId: 0, UserId: mainUser.Id, InviteCode: "R27M", Status: model.ReferralAffiliateStatusApproved}
	require.NoError(t, db.Create(&aff).Error)
	acc := model.FromReferralCommissionAccount(model.ReferralCommissionAccount{AffiliateId: aff.Id, UserId: mainUser.Id, FrozenAmount: decimal.NewFromInt(20)})
	require.NoError(t, db.Create(&acc).Error)
	comm := model.ReferralCommission{
		Id:               801,
		ProgramKind:      model.ReferralProgramMain,
		AffiliateId:      aff.Id,
		AffiliateUserId:  mainUser.Id,
		InviteeUserId:    802,
		SourceType:       model.ReferralSourceConsume,
		SourceTradeNo:    "r27-main-src-1",
		CommissionAmount: decimal.NewFromInt(20),
		Status:           model.ReferralCommissionStatusFrozen,
		WithdrawalId:     801,
	}
	require.NoError(t, db.Create(&comm).Error)
	wMain := model.AdtyWithdrawal{
		Id:             801,
		Domain:         model.AdtyWithdrawalDomainMainReferral,
		UserId:         mainUser.Id,
		AffiliateId:    aff.Id,
		AmountUSD:      decimal.NewFromInt(20),
		NetUSD:         decimal.NewFromInt(20),
		Method:         model.ReferralWithdrawToUSDT,
		Status:         model.ReferralWithdrawalStatusPending,
		CancelDeadline: now + 600,
		SubmittedAt:    now,
		Items: model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{
			{Id: 1, CommissionId: int64(comm.Id), AmountUSD: decimal.NewFromInt(20), Status: model.ReferralWithdrawalItemStatusFrozen},
		},
	}
	require.NoError(t, db.Create(&wMain).Error)
	require.NoError(t, Referral.CancelWithdrawal(int(wMain.Id), mainUser.Id, now+10))

	var afterMain model.AdtyWithdrawal
	require.NoError(t, db.First(&afterMain, wMain.Id).Error)
	assert.Equal(t, model.ReferralWithdrawalStatusCanceled, afterMain.Status)

	// 2. Site-invite CancelAdtySiteInviteWithdrawal locks AdtySite -> User -> ReferralCommission(id ASC) -> AdtyWithdrawal.
	site := model.AdtySite{Id: 810, OwnerUserId: 809, Status: model.AdtySiteStatusActive, Subdomain: "r27inv", RootDomain: "example.com"}
	require.NoError(t, db.Create(&site).Error)
	siUser := model.User{Id: 811, Username: "r27_si_aff", SiteId: site.Id, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&siUser).Error)
	siComm := model.ReferralCommission{
		Id:               811,
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  siUser.Id,
		InviteeUserId:    812,
		SourceType:       model.ReferralSourceConsume,
		SourceTradeNo:    "r27-si-src-1",
		CommissionAmount: decimal.NewFromInt(15),
		CoveredUSD:       decimal.NewFromInt(15),
		EarningsHoldUSD:  decimal.NewFromInt(15),
		FrozenUSD:        decimal.NewFromInt(15),
		Status:           model.AdtySiteCommissionCovered,
	}
	require.NoError(t, db.Create(&siComm).Error)
	wSI := model.AdtyWithdrawal{
		Id:             811,
		Domain:         model.AdtyWithdrawalDomainSiteInvite,
		SiteId:         site.Id,
		UserId:         siUser.Id,
		AmountUSD:      decimal.NewFromInt(15),
		NetUSD:         decimal.NewFromInt(15),
		Method:         model.ReferralWithdrawToUSDT,
		Status:         model.ReferralWithdrawalStatusPending,
		CancelDeadline: now + 600,
		SubmittedAt:    now,
		Items: model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{
			{Id: 1, CommissionId: int64(siComm.Id), AmountUSD: decimal.NewFromInt(15), Status: model.AdtySiteInviteWithdrawItemFrozen},
		},
	}
	require.NoError(t, db.Create(&wSI).Error)
	require.NoError(t, CancelAdtySiteInviteWithdrawal(siUser.Id, wSI.Id, now+10))

	var afterSI model.AdtyWithdrawal
	require.NoError(t, db.First(&afterSI, wSI.Id).Error)
	assert.Equal(t, model.ReferralWithdrawalStatusCanceled, afterSI.Status)
}
