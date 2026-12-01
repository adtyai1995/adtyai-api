package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound2P2_TranslationRejectsUntouchedChineseAndTelegramGateZeroRows(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Option{}, &model.AdtyOutboxDelivery{}, &model.AdtyTelegramBinding{}, &model.AdtyTelegramBot{}, &model.User{})
	// R2-P2-19: Untouched Chinese output must be rejected by adtyTranslationKeepsFactsWithDB.
	assert.False(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知", "系统维护通知"))
	assert.False(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知", "Maintenance 维护"))
	assert.False(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知", "12345"))
	assert.True(t, adtyTranslationKeepsFactsWithDB(db, "系统维护通知 10%", "System maintenance notice 10%"))

	// R2-P2-19: ADTY_TELEGRAM_ALLOW_NETWORK=0 writes ZERO telegram outbox rows.
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "0")
	oldSender := AdtyTelegramSender
	AdtyTelegramSender = nil
	t.Cleanup(func() { AdtyTelegramSender = oldSender })

	require.NoError(t, QueueAdtyTelegramNotice(1, model.AdtyTelegramPurposeUser, "hello", "ev:r2p2:tg:off"))
	var cnt int64
	require.NoError(t, db.Model(&model.AdtyOutboxDelivery{}).Where("channel = ?", model.AdtyOutboxChannelTelegram).Count(&cnt).Error)
	assert.Equal(t, int64(0), cnt, "no telegram outbox rows may be written when ADTY_TELEGRAM_ALLOW_NETWORK=0")
}

func TestRound2P2_EdgeACMEEmailValidation(t *testing.T) {
	cfg := adty_setting.ResellerSetting{EdgeACMEEmail: "ops@example.com"}
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_acme_email": "ops@example.com"}))

	for _, bad := range []string{"not-an-email", "ops@example.com\r\nX-Inject: 1", "Name <ops@example.com>", "a b@example.com"} {
		cfg.EdgeACMEEmail = bad
		assert.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_acme_email": bad}), "expected invalid email rejected: %q", bad)
	}
}

func TestRound2P2_PaymentOrderStatusProjectionAndCloseMailTeamNotice(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.PaymentOrder{}, &model.AdtyTeam{}, &model.AdtySite{}, &model.Option{})
	require.NoError(t, db.Create(&model.AdtyTeam{
		Id: 42, SiteId: 88, LeaderUserId: 901, Name: "AlphaTeam",
		Discount: decimal.RequireFromString("1.2"), Status: model.AdtyTeamStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R2_REFUND_1", UserId: 901, TeamId: 42, Provider: model.PaymentProviderAdtyBEpusdt,
		Business: model.AdtyBusinessTeamTopup, Status: "refunded", PayAmount: decimal.NewFromInt(10), PayCurrency: "USDT",
	}).Error)

	// Filtering or searching "refunded" must NOT leak raw refunded status; "closed" must match it!
	rowsRef, totalRef, err := model.ListUserPaymentOrdersFiltered(901, model.AdtyUserTopUpListFilter{Status: "refunded", Limit: 20})
	require.NoError(t, err)
	assert.Equal(t, int64(0), totalRef)
	assert.Empty(t, rowsRef)

	rowsClosed, totalClosed, err := model.ListUserPaymentOrdersFiltered(901, model.AdtyUserTopUpListFilter{Status: "closed", Limit: 20})
	require.NoError(t, err)
	assert.Equal(t, int64(1), totalClosed)
	assert.Len(t, rowsClosed, 1)

	teamRef, teamRefTotal, err := ListAdtyTeamTopupsPage(901, 42, "refunded", 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(0), teamRefTotal)
	assert.Empty(t, teamRef)

	teamClosed, teamClosedTotal, err := ListAdtyTeamTopupsPage(901, 42, "closed", 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(1), teamClosedTotal)
	assert.Len(t, teamClosed, 1)

	// R2-P2-17: Close migration email includes team leader paragraph when recipient leads an active team on that site.
	site := &model.AdtySite{Id: 88, Subdomain: "teamclose", Status: model.AdtySiteStatusClosing, CloseExecuteAt: time.Now().Unix() + 3600}
	_, body := renderAdtySiteCloseMigrationMail(site, &model.AdtySiteCloseMailRecipient{SiteId: 88, UserId: 901, Username: "leader901"})
	assert.Contains(t, body, "1.0x")
	assert.Contains(t, body, "Team Leader Notice")
}

func TestRound2P2_SiteReferralPolicyReductionPublishesNotification(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteReferralRate{},
		&model.AdtySiteReferralAuditLog{},
		&model.AdtyNotificationPublication{},
		&model.ReferralBinding{},
	)
	capUSD := decimal.NewFromInt(100)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 91, OwnerUserId: 9101, Subdomain: "s91", Status: model.AdtySiteStatusActive,
		MarketingPolicy: model.AdtySiteMarketingPolicy{PendingCoverageCap: &capUSD},
	}).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: 91, Rate: decimal.RequireFromString("0.15"), Enabled: true,
	}))
	lowerRate := "0.10"
	require.NoError(t, SaveAdtyOwnerSiteMarketingWithAudit(91, 9101, AdtySiteMarketingUpdate{Rate: &lowerRate}, "127.0.0.1", "test"))

	var notices []model.AdtyNotificationPublication
	require.NoError(t, db.Where("issuer_site_id = ? AND business = ?", 91, "site_referral_policy_change").Find(&notices).Error)
	assert.Len(t, notices, 1)
	assert.Contains(t, notices[0].Content, "15%")
	assert.Contains(t, notices[0].Content, "10%")
}

func TestRound2P2_OfficialAuditIPPersistedInIntent(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.AuditIntent{}, &model.AuditLog{}, &model.User{})
	require.NoError(t, db.Create(&model.User{Id: 9201, Username: "ip_actor", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	ev, err := appendAdtyOfficialAuditWithIPTx(db, 9201, 0, "legal_consent", "9201", "adty.legal.consent_accepted", "register", "", "203.0.113.42", nil, map[string]any{"ok": true}, model.AuditResultSuccess)
	require.NoError(t, err)
	require.NotNil(t, ev)
	assert.Equal(t, "203.0.113.42", ev.Ip)

	var intent model.AuditIntent
	require.NoError(t, db.Where("event_id = ?", ev.EventId).First(&intent).Error)
	assert.Contains(t, intent.Payload, `"ip":"203.0.113.42"`)
}
