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
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound3P1_11_RealtimeLenTieredTurnRecordedBeforeAccessDenial(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id: 9601, Username: "r3_rt_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 50_000_000,
	}).Error)
	require.NoError(t, db.Create(&model.Token{
		Id: 9601, UserId: 9601, Key: "r3rtkey1234567890", Status: common.TokenStatusEnabled, UnlimitedQuota: true, RemainQuota: 50_000_000,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 9601, Type: constant.ChannelTypeOpenAI, Name: "r3-rt-ch", Status: common.ChannelStatusEnabled,
	}).Error)

	const lenExpr = `len <= 200000 ? tier("std", p * 4 + c * 20) : tier("long", p * 8 + c * 40)`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	groupRatio := hosttypes.GroupRatioInfo{GroupRatio: 1}
	groupRatio.SetBilledGroupRatio(decimal.NewFromInt(1))
	info := &relaycommon.RelayInfo{
		UserId:          9601,
		TokenId:         9601,
		TokenKey:        "sk-r3rtkey1234567890",
		TokenUnlimited:  true,
		RequestId:       "req-r3-rt-11",
		OriginModelName: "gpt-realtime-r3",
		UsingGroup:      "default",
		StartTime:       time.Now(),
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 9601, ChannelType: constant.ChannelTypeOpenAI},
		PriceData:       hosttypes.PriceData{GroupRatioInfo: groupRatio},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:       billing_setting.BillingModeTieredExpr,
			ModelName:         "gpt-realtime-r3",
			ExprString:        lenExpr,
			ExprHash:          billingexpr.ExprHashString(lenExpr),
			GroupRatio:        1,
			GroupRatioDecimal: "1",
			QuotaPerUnit:      float64(common.FixedQuotaPerUnit),
			ExprVersion:       1,
		},
	}
	require.Nil(t, PreConsumeBilling(c, 0, info))

	turn1 := &dto.RealtimeUsage{InputTokens: 80_000, OutputTokens: 1_000, TotalTokens: 81_000}
	require.NoError(t, PreWssConsumeQuota(c, info, turn1))

	// Disable the token mid-session before turn 2 completes.
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 9601).Update("status", common.TokenStatusDisabled).Error)

	turn2 := &dto.RealtimeUsage{InputTokens: 80_000, OutputTokens: 1_000, TotalTokens: 81_000}
	err := PreWssConsumeQuota(c, info, turn2)
	require.Error(t, err, "disabled token must still terminate session")

	sumUsage := &dto.RealtimeUsage{InputTokens: 160_000, OutputTokens: 2_000, TotalTokens: 162_000}
	require.NoError(t, PostWssConsumeQuota(c, info, "gpt-realtime-r3", sumUsage, nil))

	var logRow model.Log
	require.NoError(t, db.Where("user_id = ?", 9601).Order("id desc").First(&logRow).Error)
	// Both turn 1 and turn 2 (170,000 quota each = 340,000 total) must be billed.
	assert.Equal(t, 340_000, logRow.Quota)
}

func TestRound3P1_13_EpayConfigVersionStartsAtOneAndBlocksLegacyZeroMismatch(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.AdtyEpayChannel{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
	)
	ch := &model.AdtyEpayChannel{
		Name: "R3-Epay-New", GatewayURL: "https://epay.example.com", MerchantId: "m1",
		MerchantKey: "sec1", SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))
	assert.Equal(t, int64(1), ch.ConfigVersion, "new Epay channel must start at ConfigVersion=1")

	// Legacy order with ChannelConfigVersion=0 against ConfigVersion=1 channel must fail closed.
	legacyOrder := &model.PaymentOrder{
		TradeNo: "EPY_R3_LEGACY_0", Provider: model.PaymentProviderAdtyEpay, ChannelId: ch.Id,
		ProviderMerchantId: "m1", CheckoutGateway: "https://epay.example.com", ChannelConfigVersion: 0,
		ExpireAt: time.Now().Unix() - 120,
	}
	reqRemote, err := adtyOrderRequiresRemoteUnpaidConfirmAt(db, legacyOrder, time.Now().Unix())
	require.NoError(t, err)
	assert.False(t, reqRemote, "version mismatch 0 != 1 must not query mismatched credentials")

	_, qErr := (adtyEpayProvider{}).Query(context.Background(), legacyOrder)
	require.ErrorIs(t, qErr, ErrAdtyEpayChannelConfigChanged)
}

func TestRound3P1_15_And_P2_07_NotificationsAndAnomalyDisposition(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyNotificationPublication{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyOutboxDelivery{},
		&model.AdtyTelegramBinding{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.PaymentOrder{},
	)
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "0")
	oldSender := AdtyTelegramSender
	AdtyTelegramSender = nil
	t.Cleanup(func() { AdtyTelegramSender = oldSender })

	require.NoError(t, db.Create(&model.User{Id: 9650, Username: "r3_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9651, Username: "r3_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 96, OwnerUserId: 9651, Subdomain: "r3s96", Status: model.AdtySiteStatusActive}).Error)

	disp := &model.AdtyAnomalyDisposition{SiteId: 96, Kind: "margin_anomaly", Ref: "96", Status: "open"}
	require.NoError(t, db.Create(disp).Error)
	eventID, err := ReviewAdtyAnomalyDispositionWithAudit(disp.Id, 9650, "reviewing", "checking", "203.0.113.9")
	require.NoError(t, err)
	require.NotEmpty(t, eventID)

	var pub model.AdtyNotificationPublication
	require.NoError(t, db.Where("business = ?", "fund_anomaly").First(&pub).Error)
	assert.Equal(t, 96, pub.TargetSiteId, "open site owner must receive anomaly notice on subsite ID")
	assert.Empty(t, pub.TelegramChannel, "Telegram disabled must not set TelegramChannel marker")

	var intent model.AuditIntent
	require.NoError(t, db.Where("event_id = ?", eventID).First(&intent).Error)
	assert.Contains(t, intent.Payload, "203.0.113.9", "R3-P2-12: client IP must be propagated to official audit")
}

func TestRound3P2_09_ACMEEmailValidation(t *testing.T) {
	// R3-P2-09: Reject single-label and reserved domains in edge_acme_email.
	for _, bad := range []string{"admin@localhost", "ops@foo.localhost", "ops@foo.invalid", "ops@foo.example"} {
		s := adty_setting.ResellerSetting{EdgeACMEEmail: bad}
		err := adty_setting.ValidateResellerPatch(&s, false, map[string]string{"edge_acme_email": bad})
		assert.Error(t, err, "expected invalid edge_acme_email: %s", bad)
	}
	okSetting := adty_setting.ResellerSetting{EdgeACMEEmail: "ops@adtyai.com"}
	assert.NoError(t, adty_setting.ValidateResellerPatch(&okSetting, false, map[string]string{"edge_acme_email": "ops@adtyai.com"}))
}
