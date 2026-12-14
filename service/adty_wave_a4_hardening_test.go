package service

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubNonVerifiedRoundTripper struct{}

func (stubNonVerifiedRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("unexpected roundtrip")
}

// TestP0_EpayDefaultSSRFClientHTTPSAllowedAndInsecureRejected verifies P0-01:
// the default SSRF-protected verified HTTP client is recognized and allowed on
// HTTPS Epay order creation & query, while unverified or insecure transports
// still fail closed with ErrAdtyUnverifiedPaymentTLS.
func TestP0_EpayDefaultSSRFClientHTTPSAllowedAndInsecureRejected(t *testing.T) {
	t.Run("default_ssrf_client_transport_accepted_under_ssrf_protection", func(t *testing.T) {
		withAdtyFetchSetting(t, true, false, []string{"80", "443"})
		client := adtyEpayHTTPClient()
		require.NotNil(t, client)
		ssrfRT, ok := client.Transport.(*ssrfProtectedRoundTripper)
		require.True(t, ok, "default epay client should use *ssrfProtectedRoundTripper")
		assert.True(t, ssrfRT.forceVerifiedTLS)
		assert.False(t, ssrfRT.insecureSkipVerify)

		rt, cleanup, err := prepareAdtyVerifiedPaymentTransport(client.Transport)
		require.NoError(t, err)
		defer cleanup()
		assert.Same(t, ssrfRT, rt)
	})

	t.Run("insecure_and_unverified_transports_rejected", func(t *testing.T) {
		_, _, err := prepareAdtyVerifiedPaymentTransport(&ssrfProtectedRoundTripper{
			forceVerifiedTLS:   false,
			insecureSkipVerify: false,
		})
		assert.ErrorIs(t, err, ErrAdtyUnverifiedPaymentTLS)

		_, _, err = prepareAdtyVerifiedPaymentTransport(&ssrfProtectedRoundTripper{
			forceVerifiedTLS:   true,
			insecureSkipVerify: true,
		})
		assert.ErrorIs(t, err, ErrAdtyUnverifiedPaymentTLS)

		_, _, err = prepareAdtyVerifiedPaymentTransport(stubNonVerifiedRoundTripper{})
		assert.ErrorIs(t, err, ErrAdtyUnverifiedPaymentTLS)
	})

	t.Run("https_create_and_query_through_ssrf_verified_roundtripper", func(t *testing.T) {
		var mapiHits, queryHits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/mapi.php":
				mapiHits.Add(1)
				_, _ = w.Write([]byte(`{"code":1,"trade_no":"GW-P0-001","qrcode":"https://pay.example.com/qr/p0"}`))
			case "/api.php":
				queryHits.Add(1)
				_, _ = w.Write([]byte(`{"code":1,"status":1,"money":"10.00","type":"alipay","trade_no":"GW-P0-001","out_trade_no":"ORD-P0-001","pid":"1001"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		parsed, err := url.Parse(srv.URL)
		require.NoError(t, err)
		withAdtyFetchSetting(t, true, true, []string{parsed.Port()})

		// Build a real *ssrfProtectedRoundTripper with forceVerifiedTLS=true (identical to
		// adtyEpayHTTPClient()), trusting only the local test TLS server CA so full TLS
		// certificate verification runs end-to-end without skipping TLS checks.
		baseClient := newVerifiedNoRedirectProtectedFetchHTTPClient(10 * time.Second)
		ssrfRT, ok := baseClient.Transport.(*ssrfProtectedRoundTripper)
		require.True(t, ok)
		ssrfRT.proxy = func(*http.Request) (*url.URL, error) { return nil, nil }

		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		tr := ssrfRT.newTransport(nil)
		tr.TLSClientConfig = newAdtyVerifiedTLSConfig()
		tr.TLSClientConfig.RootCAs = pool
		ssrfRT.transports["direct"] = tr

		oldClientFn := adtyEpayHTTPClient
		adtyEpayHTTPClient = func() *http.Client { return baseClient }
		t.Cleanup(func() {
			adtyEpayHTTPClient = oldClientFn
			ssrfRT.CloseIdleConnections()
		})

		ch := &model.AdtyEpayChannel{
			GatewayURL:  srv.URL,
			MerchantId:  "1001",
			MerchantKey: "secret-key-p0",
			SignType:    model.AdtyEpaySignTypeMD5,
			OrderMode:   model.AdtyEpayOrderModeAPI,
			Status:      model.AdtyEpayStatusEnabled,
		}
		method := &model.AdtyEpayChannelMethod{
			Method:   "alipay",
			TypeCode: "alipay",
		}
		created, err := CreateAdtyEpayOrder(context.Background(), ch, method, AdtyEpayCreateRequest{
			TradeNo:   "ORD-P0-001",
			Name:      "TopUp",
			ClientIP:  "203.0.113.10",
			Device:    "pc",
			MoneyCNY:  decimal.RequireFromString("10.00"),
			NotifyURL: "https://merchant.example.com/notify",
			ReturnURL: "https://merchant.example.com/return",
		})
		require.NoError(t, err)
		require.NotNil(t, created)
		assert.Equal(t, "qrcode", created.Mode)
		assert.Equal(t, "GW-P0-001", created.GatewayTradeNo)
		assert.Equal(t, int32(1), mapiHits.Load())

		queried, err := QueryAdtyEpayOrder(context.Background(), ch, "ORD-P0-001")
		require.NoError(t, err)
		require.NotNil(t, queried)
		assert.True(t, queried.Paid)
		assert.Equal(t, "GW-P0-001", queried.GatewayTradeNo)
		assert.Equal(t, int32(1), queryHits.Load())
	})
}

// TestS04_P1_02_HourlyMainReferralBatchHashPreventsSwallowing verifies that
// rerunning settleMainReferralConsumeHourTx for the same hourSlot after a
// late-committed consumption event creates a distinct commission batch instead
// of silently swallowing the new event via duplicate source_trade_no.
func TestS04_P1_02_HourlyMainReferralBatchHashPreventsSwallowing(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.User{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.AdtyAccount{},
		&model.ReferralCommission{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	)

	prevSetting := *adty_setting.GetReferralSetting()
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		adty_setting.ReferralKeyPrefix + "enabled":      "true",
		adty_setting.ReferralKeyPrefix + "default_rate": "10",
	}))
	t.Cleanup(func() {
		en := "false"
		if prevSetting.Enabled {
			en = "true"
		}
		rateStr := "null"
		if prevSetting.DefaultRate != nil {
			rateStr = prevSetting.DefaultRate.String()
		}
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			adty_setting.ReferralKeyPrefix + "enabled":      en,
			adty_setting.ReferralKeyPrefix + "default_rate": rateStr,
		})
	})

	inviter := model.User{Id: 101, Username: "inviter_u", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, SiteId: 0}
	invitee := model.User{Id: 102, Username: "invitee_u", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, SiteId: 0}
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, db.Create(&invitee).Error)

	aff := model.ReferralAffiliate{
		UserId:     inviter.Id,
		InviteCode: "REF101",
		Status:     model.ReferralAffiliateStatusApproved,
	}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, model.CreateReferralCommissionAccountTx(db, &model.ReferralCommissionAccount{
		AffiliateId: aff.Id,
		UserId:      inviter.Id,
	}))
	require.NoError(t, db.Create(&model.ReferralBinding{
		InviteeUserId: invitee.Id,
		InviterUserId: inviter.Id,
		AffiliateId:   aff.Id,
	}).Error)

	now := time.Now().Unix()
	hourSlot := "2026-11-28T10"
	windowEnd := now + 60

	// First run: event #1 settles inside hourSlot.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType:    model.AdtyPrincipalEventTypeConsume,
		OperationKey: "op-slot-evt-1",
		Direction:    "debit",
		SiteId:       0,
		UserId:       invitee.Id,
		AmountUSD:    decimal.RequireFromString("10.00"),
		Settled:      false,
		CreatedAt:    now - 10,
	}).Error)

	n1, err := settleMainReferralConsumeHourTx(hourSlot, windowEnd, now)
	require.NoError(t, err)
	assert.Equal(t, 1, n1)

	// Late-committed event #2 lands inside the same hourSlot window.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType:    model.AdtyPrincipalEventTypeConsume,
		OperationKey: "op-slot-evt-2",
		Direction:    "debit",
		SiteId:       0,
		UserId:       invitee.Id,
		AmountUSD:    decimal.RequireFromString("20.00"),
		Settled:      false,
		CreatedAt:    now - 5,
	}).Error)

	n2, err := settleMainReferralConsumeHourTx(hourSlot, windowEnd, now)
	require.NoError(t, err)
	assert.Equal(t, 1, n2)

	var comms []model.ReferralCommission
	require.NoError(t, db.Order("id ASC").Find(&comms).Error)
	require.Len(t, comms, 2, "second batch in same hourSlot must not be swallowed")
	assert.NotEqual(t, comms[0].SourceTradeNo, comms[1].SourceTradeNo)
	assert.True(t, comms[0].CommissionAmount.Equal(decimal.NewFromInt(1)))
	assert.True(t, comms[1].CommissionAmount.Equal(decimal.NewFromInt(2)))
}

// TestS04_P2_01_AccessTokenOwnerRouteScopeTable verifies longest-prefix matching
// for site-owner PAT routes.
func TestS04_P2_01_AccessTokenOwnerRouteScopeTable(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   string
	}{
		{"GET", "/api/adty/site/owner/orders", "site_owner_order:read"},
		{"POST", "/api/adty/site/owner/orders/refund", "site_owner_order:write"},
		{"GET", "/api/adty/site/owner/customers", "site_owner_customer:read"},
		{"POST", "/api/adty/site/owner/logs", "site_owner_log:read"},
		{"PUT", "/api/adty/site/owner/settings", "site_owner_setting:write"},
		{"GET", "/api/user/adty/owner/wallet", "site_owner_order:read"},
		{"POST", "/api/adty/owner/finance/withdraw", "site_owner_order:write"},
		{"GET", "/api/adty/site/orders", "site_owner_order:read"},
		{"GET", "/api/adty/site/staff/list", ""},
		{"GET", "/api/adty/site", ""},
		{"GET", "/api/user/self", ""},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, AccessTokenOwnerRouteScope(tc.method, tc.path), "%s %s", tc.method, tc.path)
	}
}

// TestS04_P2_02_VerificationScopeAdminUserCreatePermissions verifies that
// VerificationScopeAdminUserCreate requires authz.AdtyUserCreate when ADTY
// admin RBAC is enabled.
func TestS04_P2_02_VerificationScopeAdminUserCreatePermissions(t *testing.T) {
	perm, ok := adminUserVerificationPermissions[VerificationScopeAdminUserCreate]
	require.True(t, ok)
	assert.Equal(t, authz.AdtyUserCreate, perm)

	db := setupAdtyServiceTestDB(t, &model.User{}, &model.AuthzPolicy{}, &model.TwoFA{})
	require.NoError(t, db.Exec("CREATE TABLE IF NOT EXISTS passkey_credentials (id INTEGER PRIMARY KEY, user_id INTEGER, deleted_at DATETIME)").Error)
	require.NoError(t, db.Create(&model.User{
		Id:          201,
		Username:    "limited_admin",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}).Error)

	prevEnabled := AdtyAdminPermissionsEnabled()
	SetAdtyAdminPermissionsEnabled(true)
	t.Cleanup(func() { SetAdtyAdminPermissionsEnabled(prevEnabled) })

	_, err := GetVerificationRequirementsForSite(AuthIdentity{
		UserID:          201,
		UserAuthVersion: 1,
		SessionID:       "sess-admin-201",
	}, VerificationScopeAdminUserCreate, 0)
	assert.ErrorIs(t, err, ErrVerificationForbidden)
}

// TestS05_P1_02_VoucherIssueNilAuditEventNoPanic verifies that issuing single
// and batch vouchers does not panic when audit tables are absent and
// appendAdtyOfficialAuditTx returns nil.
func TestS05_P1_02_VoucherIssueNilAuditEventNoPanic(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtyVoucher{},
	)
	require.NoError(t, db.Create(&model.User{
		Id:       1,
		Username: "root_issuer",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, model.SaveAdtyVoucherLiabilityTx(db, &model.AdtyVoucherLiability{
		Scope:    "main",
		LimitUSD: decimal.NewFromInt(1000),
	}))

	single, err := IssueAdtyVoucher(AdtyVoucherIssueInput{
		IssuerId:  1,
		Purpose:   model.AdtyVoucherPurposeMainUser,
		AmountUSD: decimal.NewFromInt(5),
		Reason:    "single nil audit safety check",
		IntentKey: "intent-single-nil-audit",
	})
	require.NoError(t, err)
	require.NotNil(t, single)
	assert.NotEmpty(t, single.Code)
	assert.Empty(t, single.AuditEventID)

	batch, err := IssueAdtyVoucherBatch(AdtyVoucherIssueInput{
		IssuerId:  1,
		Purpose:   model.AdtyVoucherPurposeMainUser,
		AmountUSD: decimal.NewFromInt(2),
		Count:     3,
		Reason:    "batch nil audit safety check",
		IntentKey: "intent-batch-nil-audit",
	})
	require.NoError(t, err)
	require.NotNil(t, batch)
	assert.Len(t, batch.Items, 3)
	assert.Empty(t, batch.AuditEventID)
}

// TestS05_P1_05_TelegramNilSenderSkipAndChunkCursorResume verifies S05-P1-05
// (nil sender short-circuit preserves attempts/status) and S05-P2-06 (multi-
// chunk partial failure resumes from chunk_sent cursor without duplicating chunk 1).
func TestS05_P1_05_TelegramNilSenderSkipAndChunkCursorResume(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyTelegramBinding{},
		&model.AdtyOutboxDelivery{},
	)

	oldSender := AdtyTelegramSender
	oldGetMe := AdtyTelegramGetMe
	t.Cleanup(func() {
		AdtyTelegramSender = oldSender
		AdtyTelegramGetMe = oldGetMe
	})

	AdtyTelegramGetMe = func(string) (int64, string, error) {
		return 987654321, "wave_a4_bot", nil
	}
	botToken := "12345678:ABCDEFGHIJKLMNOPQRSTUVWXYZ1234"
	savedBot, err := SaveAdtyTelegramBot(model.AdtyTelegramPurposeUser, botToken, true)
	require.NoError(t, err)
	require.NotNil(t, savedBot)

	botRow, botFound, err := model.GetAdtyTelegramBot(db, model.AdtyTelegramPurposeUser)
	require.NoError(t, err)
	require.True(t, botFound)

	user := model.User{Id: 301, Username: "tg_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0}
	require.NoError(t, db.Create(&user).Error)
	binding := model.AdtyTelegramBinding{
		UserId:         user.Id,
		Purpose:        model.AdtyTelegramPurposeUser,
		SiteId:         0,
		Status:         model.AdtyTelegramBindActive,
		BotIdentity:    botRow.IdentityHash,
		TelegramUserId: 555001,
	}
	require.NoError(t, db.Create(&binding).Error)

	chunk1 := strings.Repeat("A", 2500)
	chunk2 := strings.Repeat("B", 2500)
	longBody := chunk1 + "\n\n" + chunk2
	delivery := model.FromAdtyTelegramDelivery(model.AdtyTelegramDelivery{
		EventKey:  "tg-chunk-test-1",
		UserId:    user.Id,
		Purpose:   model.AdtyTelegramPurposeUser,
		BindingId: binding.Id,
		SiteId:    0,
		Body:      longBody,
		Status:    model.AdtyTelegramDeliveryWait,
	})
	require.NoError(t, db.Create(&delivery).Error)

	// 1. Nil sender must short-circuit without consuming attempts or marking dead.
	AdtyTelegramSender = nil
	processed, err := RetryAdtyTelegramWithContext(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 0, processed)

	var afterNilRaw model.AdtyOutboxDelivery
	require.NoError(t, db.First(&afterNilRaw, delivery.Id).Error)
	afterNil := afterNilRaw.ToAdtyTelegramDelivery()
	assert.Equal(t, model.AdtyTelegramDeliveryWait, afterNil.Status)
	assert.Equal(t, 0, afterNil.Attempts)

	// 2. First attempt sends chunk 1 successfully and fails on chunk 2.
	var sentBodies []string
	failSecond := true
	AdtyTelegramSender = func(_, _, body string) error {
		sentBodies = append(sentBodies, body)
		if failSecond && len(sentBodies) == 2 {
			return errors.New("transient network timeout")
		}
		return nil
	}

	processed, err = RetryAdtyTelegramWithContext(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	require.Len(t, sentBodies, 2)

	var afterFailRaw model.AdtyOutboxDelivery
	require.NoError(t, db.First(&afterFailRaw, delivery.Id).Error)
	afterFail := afterFailRaw.ToAdtyTelegramDelivery()
	assert.Equal(t, model.AdtyTelegramDeliveryFail, afterFail.Status)
	assert.Equal(t, 1, afterFail.Attempts)
	assert.True(t, strings.HasPrefix(afterFail.LastError, "chunk_sent:1;"), "got %q", afterFail.LastError)

	// 3. Second attempt resumes from chunk 2 and never duplicates chunk 1.
	failSecond = false
	sentBodies = nil
	require.NoError(t, db.Model(&model.AdtyOutboxDelivery{}).Where("id = ?", delivery.Id).Update("next_retry_at", 0).Error)

	processed, err = RetryAdtyTelegramWithContext(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	require.Len(t, sentBodies, 1, "only the unsent second chunk should be transmitted")
	assert.Contains(t, sentBodies[0], "BBBB")
	assert.NotContains(t, sentBodies[0], "AAAA")

	var afterResumeRaw model.AdtyOutboxDelivery
	require.NoError(t, db.First(&afterResumeRaw, delivery.Id).Error)
	afterResume := afterResumeRaw.ToAdtyTelegramDelivery()
	assert.Equal(t, model.AdtyTelegramDeliverySent, afterResume.Status)
	assert.Empty(t, afterResume.LastError)
}

// TestS05_P1_06_TranslationRetryCapAndPrivateNotificationNoSkipSpam verifies
// RetryLimit <= 5 validation and private Telegram fanout skipping unbound users
// without inserting skip junk rows.
func TestS05_P1_06_TranslationRetryCapAndPrivateNotificationNoSkipSpam(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTelegramBinding{},
		&model.AdtyOutboxDelivery{},
		&model.AdtyNotificationPublication{},
	)

	_, err := SaveAdtyTranslationConfig(AdtyTranslationInput{
		Mode:        model.AdtyTranslationModeOwn,
		Protocol:    "openai",
		BaseURL:     "https://api.example.com/v1",
		ModelName:   "gpt-4o-mini",
		Token:       "sk-test-translator-key",
		MaxChars:    2000,
		Concurrency: 2,
		DailyQuota:  100,
		RetryLimit:  3,
		Enabled:     true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "0 and 2")

	oldGetMe := AdtyTelegramGetMe
	AdtyTelegramGetMe = func(string) (int64, string, error) { return 444555666, "notif_bot", nil }
	t.Cleanup(func() { AdtyTelegramGetMe = oldGetMe })

	_, err = SaveAdtyTelegramBot(model.AdtyTelegramPurposeUser, "44455566:ABCDEFGHIJKLMNOPQRSTUVWXYZ5678", true)
	require.NoError(t, err)
	botRow, botFound, err := model.GetAdtyTelegramBot(db, model.AdtyTelegramPurposeUser)
	require.NoError(t, err)
	require.True(t, botFound)

	for _, uid := range []int{401, 402, 403} {
		require.NoError(t, db.Create(&model.User{
			Id:       uid,
			Username: "team_u_" + string(rune('a'+uid-401)),
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			SiteId:   0,
		}).Error)
	}
	team := model.AdtyTeam{Id: 10, Name: "TG Team", SiteId: 0, LeaderUserId: 401, Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)
	for _, uid := range []int{401, 402, 403} {
		require.NoError(t, db.Create(&model.AdtyTeamMember{
			TeamId: team.Id,
			UserId: uid,
			Role:   model.AdtyTeamRoleMember,
			Status: model.AdtyTeamMemberActive,
		}).Error)
	}
	// Only user 401 holds an active Telegram binding; 402 & 403 are unbound.
	require.NoError(t, db.Create(&model.AdtyTelegramBinding{
		UserId:         401,
		Purpose:        model.AdtyTelegramPurposeUser,
		SiteId:         0,
		Status:         model.AdtyTelegramBindActive,
		BotIdentity:    botRow.IdentityHash,
		TelegramUserId: 900401,
	}).Error)

	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "1")
	pub := model.AdtyNotificationPublication{
		Id:             77,
		Audience:       "team",
		TargetSiteId:   0,
		TargetSiteName: "team:10",
		Title:          "Team update",
		Content:        "Maintenance completed successfully.",
	}
	require.NoError(t, queueAdtyPrivatePublicationTelegramTx(db, &pub))
	// Second invocation must stay idempotent.
	require.NoError(t, queueAdtyPrivatePublicationTelegramTx(db, &pub))

	var deliveries []model.AdtyOutboxDelivery
	require.NoError(t, db.Where("channel = ?", model.AdtyOutboxChannelTelegram).Order("id ASC").Find(&deliveries).Error)
	require.Len(t, deliveries, 1, "unbound users must not produce skip rows")
	assert.Equal(t, 401, deliveries[0].UserId)
	assert.Equal(t, model.AdtyTelegramDeliveryWait, deliveries[0].Status)
}

// TestS05_P2_02_PartnerLateBindCycleRejected verifies that 7-day late partner
// binding rejects cyclic referral graphs (A -> B -> A).
func TestS05_P2_02_PartnerLateBindCycleRejected(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.AdtySite{})
	now := time.Now().Unix()

	siteA := model.AdtySite{
		Id:        11,
		Subdomain: "site-a",
		Status:    model.AdtySiteStatusActive,
		CreatedAt: now - 60,
	}
	siteB := model.AdtySite{
		Id:             12,
		Subdomain:      "site-b",
		Status:         model.AdtySiteStatusActive,
		ReferrerSiteId: siteA.Id,
		CreatedAt:      now - 30,
	}
	require.NoError(t, db.Create(&siteA).Error)
	require.NoError(t, db.Create(&siteB).Error)

	_, _, err := ManageAdtySitePartnerReferralWithAudit(siteA.Id, 1, AdtySitePartnerManageInput{
		BindReferrerSiteId: siteB.Id,
		Reason:             "attempt cycle",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cycle")
}

// TestS05_P2_08_TicketBadgesSingleSQLAndImageViewThrottle verifies single-SQL
// ticket badge aggregation, 5-minute image_view audit throttling, and filtering
// image_view out of handler ticket timelines.
func TestS05_P2_08_TicketBadgesSingleSQLAndImageViewThrottle(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.AdtyTicketImage{},
	)

	root := model.User{Id: 1, Username: "root_support", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Id: 501, Username: "ticket_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)

	seedTickets := []model.AdtyTicket{
		{Id: 1, UserId: customer.Id, Status: model.AdtyTicketNew, Priority: model.AdtyTicketPriorityUrgent, Title: "t1"},
		{Id: 2, UserId: customer.Id, Status: model.AdtyTicketLegacyOpen, AssigneeId: 0, Priority: model.AdtyTicketPriorityNormal, Title: "t2"},
		{Id: 3, UserId: customer.Id, Status: model.AdtyTicketPendingAssignment, Priority: model.AdtyTicketPriorityNormal, Title: "t3"},
		{Id: 4, UserId: customer.Id, Status: model.AdtyTicketInProgress, AssigneeId: 1, Priority: model.AdtyTicketPriorityUrgent, Title: "t4"},
		{Id: 5, UserId: customer.Id, Status: model.AdtyTicketLegacyOpen, AssigneeId: 1, Priority: model.AdtyTicketPriorityNormal, Title: "t5"},
		{Id: 6, UserId: customer.Id, Status: model.AdtyTicketWaitingUser, Priority: model.AdtyTicketPriorityNormal, Title: "t6"},
		{Id: 7, UserId: customer.Id, Status: model.AdtyTicketWaitingInternal, Priority: model.AdtyTicketPriorityNormal, Title: "t7"},
		{Id: 8, UserId: customer.Id, Status: model.AdtyTicketResolved, Priority: model.AdtyTicketPriorityUrgent, Title: "t8"},
		{Id: 9, UserId: customer.Id, Status: model.AdtyTicketClosed, Priority: model.AdtyTicketPriorityUrgent, Title: "t9"},
	}
	for _, tk := range seedTickets {
		require.NoError(t, db.Create(&tk).Error)
	}

	badges, err := countAdtyTicketBadges(db.Model(&model.AdtyTicket{}))
	require.NoError(t, err)
	assert.Equal(t, int64(2), badges.New)
	assert.Equal(t, int64(1), badges.PendingAssignment)
	assert.Equal(t, int64(3), badges.Pending)
	assert.Equal(t, int64(2), badges.InProgress)
	assert.Equal(t, int64(1), badges.WaitingUser)
	assert.Equal(t, int64(1), badges.WaitingInternal)
	assert.Equal(t, int64(2), badges.Urgent)
	assert.Equal(t, int64(1), badges.Resolved)
	assert.Equal(t, int64(1), badges.Closed)

	tmpDir := t.TempDir()
	oldImgDir := adtyTicketImageDir
	adtyTicketImageDir = func() string { return tmpDir }
	t.Cleanup(func() { adtyTicketImageDir = oldImgDir })

	imgPath := filepath.Join(tmpDir, "obj1.png")
	require.NoError(t, os.WriteFile(imgPath, []byte("fake-png-bytes"), 0o640))

	imgRow := model.AdtyTicketImage{
		Id:           1001,
		ObjectId:     "obj1",
		TicketId:     1,
		UploaderId:   customer.Id,
		UploaderRole: "customer",
		Visibility:   model.AdtyTicketVisibilityPublic,
		Mime:         "image/png",
		Storage:      "obj1.png",
	}
	require.NoError(t, db.Create(&imgRow).Error)
	require.NoError(t, model.CreateAdtyTicketEventTx(db, &model.AdtyTicketEvent{TicketId: 1, ActorId: customer.Id, Action: "create"}))

	// Two consecutive reads inside 5 minutes must write only 1 image_view event.
	p1, mime1, err := OpenAdtyTicketImage(root.Id, 1, imgRow.Id, "platform")
	require.NoError(t, err)
	assert.Equal(t, imgPath, p1)
	assert.Equal(t, "image/png", mime1)

	p2, _, err := OpenAdtyTicketImage(root.Id, 1, imgRow.Id, "platform")
	require.NoError(t, err)
	assert.Equal(t, imgPath, p2)

	var viewEvents int64
	require.NoError(t, db.Model(&model.AdtyTicketMessage{}).Where("ticket_id = ? AND message_type = ? AND action = ?", 1, model.AdtyTicketMsgTypeSystemEvent, "image_view").Count(&viewEvents).Error)
	assert.Equal(t, int64(1), viewEvents)

	// Handler timeline must filter out image_view events while keeping create.
	detail, err := GetAdtyTicket(root.Id, 1, "platform")
	require.NoError(t, err)
	require.Len(t, detail.Events, 1)
	assert.Equal(t, "create", detail.Events[0].Action)
}

// TestS05_P2_09_LikeWildcardEscapedInTeamSearch verifies that '%' and '_' in
// team search queries are escaped as literals instead of SQL wildcards.
func TestS05_P2_09_LikeWildcardEscapedInTeamSearch(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTeamKey{},
		&model.Token{},
	)
	require.NoError(t, db.Create(&model.User{Id: 601, Username: "leader_a", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 602, Username: "leader_b", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtyTeam{Id: 1, Name: "alpha_100%_team", LeaderUserId: 601, Status: model.AdtyTeamStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtyTeam{Id: 2, Name: "beta normal", LeaderUserId: 602, Status: model.AdtyTeamStatusActive}).Error)

	rows, total, err := ListAdtyTeamsForAdmin(AdtyTeamListFilter{Query: "%"}, 0, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, "alpha_100%_team", rows[0].Name)

	rows2, total2, err := ListAdtyTeamsForAdmin(AdtyTeamListFilter{Query: "_100%"}, 0, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total2)
	require.Len(t, rows2, 1)
	assert.Equal(t, "alpha_100%_team", rows2[0].Name)
}

// TestS04_P1_05_SchedulerGracefulShutdownAndInitRuntimeEnv verifies graceful
// waiting before resetting adtyBgCtx and explicit runtime env wiring.
func TestS04_P1_05_SchedulerGracefulShutdownAndInitRuntimeEnv(t *testing.T) {
	started := make(chan struct{})
	var exited atomic.Bool
	RunAdtyTickerTask("test-graceful-stop", time.Hour, func(ctx context.Context) {
		// Unused because initial tick waits 1h; use GoAdtySafe bound to adtyBackgroundContext below.
	})
	bgCtx := adtyBackgroundContext()
	GoAdtySafe("test-graceful-wait", func() {
		close(started)
		<-bgCtx.Done()
		time.Sleep(20 * time.Millisecond)
		exited.Store(true)
	})
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, StopAdtyBackgroundTasksWithContext(ctx))
	assert.True(t, exited.Load(), "StopAdtyBackgroundTasksWithContext must wait for tracked goroutines before returning")
	assert.NoError(t, adtyBackgroundContext().Err(), "fresh background context should be active after shutdown")

	oldSender := AdtyTelegramSender
	oldGetMe := AdtyTelegramGetMe
	t.Cleanup(func() {
		AdtyTelegramSender = oldSender
		AdtyTelegramGetMe = oldGetMe
	})
	AdtyTelegramSender = nil
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "1")
	InitAdtyRuntimeEnv()
	assert.NotNil(t, AdtyTelegramSender)
}

// TestS04_P3_03_OptionBNotify verifies removal of Bark/Gotify/Webhook in NotifyUser.
func TestS04_P3_03_OptionBNotify(t *testing.T) {
	oldLimit := constant.NotifyLimitCount
	constant.NotifyLimitCount = 100
	t.Cleanup(func() { constant.NotifyLimitCount = oldLimit })

	for _, retired := range []string{"bark", "gotify", "webhook"} {
		err := NotifyUser(999, "user@example.com", dto.UserSetting{NotifyType: retired}, dto.Notify{
			Type:    dto.NotifyTypeQuotaExceed,
			Title:   "test",
			Content: "test",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported notify type")
	}
}

func TestAdtyTranslationContractBeijingDayAndNoRetryOnUsageWriteFailure(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.Option{},
		&model.AdtyTranslationHead{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	// 1. AutoTranslateTickets defaults to false and persists round-trip.
	saved, err := SaveAdtyTranslationConfig(AdtyTranslationInput{
		Mode:        model.AdtyTranslationModeSet,
		ModelName:   "gpt-4o-mini",
		BackupModel: "gpt-4o",
		MaxChars:    2000,
		Concurrency: 2,
		RetryLimit:  2,
		DailyQuota:  100,
		Enabled:     true,
	})
	require.NoError(t, err)
	assert.False(t, saved.AutoTranslateTickets)

	msg := model.AdtyTicketMessage{
		Id:         101,
		Visibility: model.AdtyTicketVisibilityPublic,
		AuthorRole: "support",
		Body:       "您好，已为您处理完成。",
	}
	// Disabled auto_translate_tickets must NOT reserve a ticket translation head.
	require.NoError(t, reserveTicketTranslationTx(db, msg, 0))
	var headCount int64
	require.NoError(t, db.Model(&model.AdtyTranslationHead{}).Count(&headCount).Error)
	assert.Zero(t, headCount)

	// Enabling auto_translate_tickets persists and allows ticket auto-translation reservation.
	saved, err = SaveAdtyTranslationConfig(AdtyTranslationInput{
		Mode:                 model.AdtyTranslationModeSet,
		ModelName:            "gpt-4o-mini",
		BackupModel:          "gpt-4o",
		MaxChars:             2000,
		Concurrency:          2,
		RetryLimit:           2,
		DailyQuota:           100,
		AutoTranslateTickets: true,
		Enabled:              true,
	})
	require.NoError(t, err)
	assert.True(t, saved.AutoTranslateTickets)
	loaded, err := GetAdtyTranslationConfig()
	require.NoError(t, err)
	assert.True(t, loaded.AutoTranslateTickets)

	require.NoError(t, reserveTicketTranslationTx(db, msg, 0))
	require.NoError(t, db.Model(&model.AdtyTranslationHead{}).Count(&headCount).Error)
	assert.Equal(t, int64(1), headCount)

	// 2. Beijing time (Asia/Shanghai, UTC+8) bucketing: 2026-06-01 16:30 UTC is 2026-06-02 00:30 CST.
	lateUTC := time.Date(2026, 6, 1, 16, 30, 0, 0, time.UTC)
	dayLabel, startUnix, endUnix := model.AdtyTranslationDayBounds(lateUTC)
	assert.Equal(t, "2026-06-02", dayLabel)
	assert.Equal(t, "2026-06-02", model.AdtyTranslationDay(lateUTC))
	assert.Equal(t, time.Date(2026, 6, 1, 16, 0, 0, 0, time.UTC).Unix(), startUnix)
	assert.Equal(t, time.Date(2026, 6, 2, 16, 0, 0, 0, time.UTC).Unix(), endUnix)

	// 3. When upstream returns valid English but local usage write fails, NEVER retry or switch to backup model.
	origProvider := adtyTranslateProviderCall
	origFinish := adtyFinishTranslationUsage
	t.Cleanup(func() {
		adtyTranslateProviderCall = origProvider
		adtyFinishTranslationUsage = origFinish
	})

	var calledModels []string
	adtyTranslateProviderCall = func(modelName, text string, allowDisabled bool) (string, error) {
		calledModels = append(calledModels, modelName)
		return "Hello, your request has been completed.", nil
	}
	adtyFinishTranslationUsage = func(day string, failed bool, latency int64, callCost decimal.Decimal) error {
		return errors.New("simulated redis usage write error")
	}

	cfg, err := loadAdtyTranslationConfig()
	require.NoError(t, err)
	english, usedModel, err := translateWithBackupForSite(cfg, "您好，已为您处理完成。", 0)
	require.NoError(t, err)
	assert.Equal(t, "Hello, your request has been completed.", english)
	assert.Equal(t, "gpt-4o-mini", usedModel)
	assert.Equal(t, []string{"gpt-4o-mini"}, calledModels, "local usage write error must never trigger upstream retry or backup model")
}

func TestAdtySiteStaffPresetsAndManagerRoleRejected(t *testing.T) {
	supportPerms, err := adtyStaffGrants("support", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"customers.read", AdtyStaffTicketManage}, supportPerms)

	opsPerms, err := adtyStaffGrants("operations", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"customers.read", "customers.usage", AdtyStaffTicketManage}, opsPerms)

	financePerms, err := adtyStaffGrants("finance", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"customers.balance", "customers.read", "customers.topups", "customers.usage"}, financePerms)

	_, err = adtyStaffGrants("manager", nil)
	require.ErrorIs(t, err, ErrAdtyStaffInput, "deprecated manager role must be rejected on creation/update")

	financeTickets := []string{"customers.read", "customers.balance", "customers.topups", "customers.usage", AdtyStaffTicketManage}
	_, err = adtyStaffGrants("finance", &financeTickets)
	require.ErrorIs(t, err, ErrAdtyStaffInput, "finance cannot take ticket management")

	supportBalance := []string{"customers.read", "customers.balance"}
	_, err = adtyStaffGrants("support", &supportBalance)
	require.ErrorIs(t, err, ErrAdtyStaffInput, "support cannot take balance visibility")

	financeDisable := []string{"customers.read", "customers.disable"}
	got, err := adtyStaffGrants("finance", &financeDisable)
	require.NoError(t, err)
	assert.Equal(t, []string{"customers.disable", "customers.read"}, got)
}

func TestResetAdtySiteCustomerPasswordBlocks2FAAndTeamLeader(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.UserAccessToken{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtySiteAudit{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	owner := model.User{Id: 7101, Username: "pw_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	site := model.AdtySite{Id: 71, OwnerUserId: owner.Id, Subdomain: "pwsite", RootDomain: "example.com", Status: model.AdtySiteStatusActive}
	plainCust := model.User{Id: 7102, Username: "pw_plain", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	twoFACust := model.User{Id: 7103, Username: "pw_2fa", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	leaderCust := model.User{Id: 7104, Username: "pw_leader", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	for _, u := range []*model.User{&owner, &plainCust, &twoFACust, &leaderCust} {
		require.NoError(t, db.Create(u).Error)
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: twoFACust.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
	require.NoError(t, db.Create(&model.AdtyTeam{Id: 710, Name: "LeaderTeam", LeaderUserId: leaderCust.Id, SiteId: site.Id, Status: model.AdtyTeamStatusActive}).Error)

	// 1. 2FA-enabled customer must be blocked.
	_, _, err := ResetAdtySiteCustomerPassword(site.Id, owner.Id, twoFACust.Id, "NewPass!2026a", false, 0)
	require.ErrorIs(t, err, ErrAdtySiteCustomerTwoFAProtected)

	// 2. Active team leader must be blocked.
	_, _, err = ResetAdtySiteCustomerPassword(site.Id, owner.Id, leaderCust.Id, "NewPass!2026a", false, 0)
	require.ErrorIs(t, err, ErrAdtySiteCustomerTeamLeaderProtected)

	// 3. Regular customer without 2FA still succeeds and increments auth version.
	username, generated, err := ResetAdtySiteCustomerPassword(site.Id, owner.Id, plainCust.Id, "", true, 16)
	require.NoError(t, err)
	assert.Equal(t, plainCust.Username, username)
	assert.Len(t, generated, 16)
	var updated model.User
	require.NoError(t, db.First(&updated, plainCust.Id).Error)
	assert.Equal(t, int64(2), updated.AuthVersion)
}

func TestAdtyNotificationShowOnPublicPreventsAnonymousLeak(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupAdtyServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtyNotificationPublication{},
		&model.AdtyTranslationHead{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	root := model.User{Id: 7201, Username: "pub_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)

	// 1. Default ShowOnPublic=false on main_users must NOT leak anonymously.
	hiddenRow, _, err := SaveAdtyNotificationPublicationWithAudit(root.Id, nil, 0, AdtyNotificationInput{
		Title:           "Internal main users update",
		Content:         "Logged-in main users only.",
		Kind:            "platform",
		TargetAudiences: []string{"main_users"},
	}, false)
	require.NoError(t, err)
	assert.False(t, hiddenRow.ShowOnPublic)

	// 2. Non-public audience (all_site_owners) forces ShowOnPublic=false even if caller sends true.
	ownerOnlyRow, _, err := SaveAdtyNotificationPublicationWithAudit(root.Id, nil, 0, AdtyNotificationInput{
		Title:           "Site owner billing notice",
		Content:         "Confidential reseller update.",
		Kind:            "platform",
		TargetAudiences: []string{"all_site_owners"},
		ShowOnPublic:    true,
	}, false)
	require.NoError(t, err)
	assert.False(t, ownerOnlyRow.ShowOnPublic)

	// 3. Explicit ShowOnPublic=true on main_users IS returned publicly.
	publicRow, _, err := SaveAdtyNotificationPublicationWithAudit(root.Id, nil, 0, AdtyNotificationInput{
		Title:           "Public maintenance window",
		Content:         "Visible to anonymous visitors.",
		Kind:            "platform",
		TargetAudiences: []string{"main_users"},
		ShowOnPublic:    true,
	}, false)
	require.NoError(t, err)
	assert.True(t, publicRow.ShowOnPublic)

	rows, err := model.ListAdtyNotificationsForSite(0, 20)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, publicRow.Id, rows[0].Id)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
	anns := AdtyPublicAnnouncementsForRequest(c)
	require.Len(t, anns, 1)
	assert.Equal(t, publicRow.Id, anns[0].Id)
}

func TestAdtySidebarBadgesRiskHeldStateDrivenAndFlightKey(t *testing.T) {
	db := setupAdtyServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyUserInboxState{},
		&model.AdtyNotificationPublication{},
		&model.AdtyTicket{},
		&model.AdtyWithdrawal{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyPartnerLead{},
		&model.ReferralCommission{},
		&model.PaymentOrphanEvent{},
	)

	root := model.User{Id: 7301, Username: "badge_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	cust := model.User{Id: 7302, Username: "badge_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&cust).Error)

	past := time.Now().Add(-2 * time.Hour).Unix()
	siteWDKey := "badge-site-wd-1"
	refWDKey := "badge-ref-wd-1"
	require.NoError(t, db.Create(&model.ReferralCommission{
		AffiliateUserId: cust.Id,
		InviteeUserId:   cust.Id,
		ProgramKind:     model.ReferralProgramMain,
		Status:          model.ReferralCommissionStatusRiskHeld,
		SourceType:      "topup",
		SourceTradeNo:   "badge-risk-1",
		UpdatedAt:       past,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		AffiliateUserId: cust.Id,
		InviteeUserId:   cust.Id,
		ProgramKind:     model.ReferralProgramMain,
		Status:          model.ReferralCommissionStatusFrozen,
		SourceType:      "topup",
		SourceTradeNo:   "badge-frozen-ignored",
		UpdatedAt:       past,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyWithdrawal{
		Domain:         model.AdtyWithdrawalDomainSiteOwner,
		UserId:         cust.Id,
		Status:         model.AdtyWithdrawalStatusPending,
		IdempotencyKey: &siteWDKey,
		CreatedAt:      past,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyWithdrawal{
		Domain:         model.AdtyWithdrawalDomainMainReferral,
		UserId:         cust.Id,
		Status:         model.ReferralWithdrawalStatusPending,
		IdempotencyKey: &refWDKey,
		CreatedAt:      past,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:      "balance_drift",
		Ref:       "badge-anom-1",
		Status:    "open",
		CreatedAt: past,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyPartnerLead{
		ContactName:    "Partner Lead",
		ContactChannel: "email",
		ContactValue:   "lead@example.com",
		Status:         model.AdtyPartnerLeadStatusPending,
		CreatedAt:      past,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrphanEvent{
		Provider:    "epay",
		EventID:     "evt-orphan-badge-1",
		EventType:   "payment.succeeded",
		ReferenceID: "orphan-badge-1",
		Status:      model.PaymentOrphanStatusPendingReview,
		CreateTime:  past,
	}).Error)

	// Even after marking all high-priority badges as "seen" in the future, state-driven queues MUST stay non-zero.
	require.NoError(t, model.MarkAdtyBadgeSeen(root.Id, []string{
		AdtyBadgeSiteWithdrawalsPending,
		AdtyBadgeFundAnomaliesOpen,
		AdtyBadgePendingPartnerLeads,
		AdtyBadgeReferralWithdrawalsPending,
		AdtyBadgeReferralCommissionsFrozen,
		AdtyBadgePaymentOrphansPendingReview,
	}, time.Now().Add(time.Hour).Unix()))

	counts, err := CollectAdtySidebarBadges(root.Id, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1), counts[AdtyBadgeReferralCommissionsFrozen], "must count only risk_held commissions, not legacy frozen")
	assert.Equal(t, int64(1), counts[AdtyBadgeSiteWithdrawalsPending])
	assert.Equal(t, int64(1), counts[AdtyBadgeFundAnomaliesOpen])
	assert.Equal(t, int64(1), counts[AdtyBadgePendingPartnerLeads])
	assert.Equal(t, int64(1), counts[AdtyBadgeReferralWithdrawalsPending])
	assert.Equal(t, int64(1), counts[AdtyBadgePaymentOrphansPendingReview])

	// Singleflight key must isolate concurrent calls across role and auth_version changes.
	k1 := adtySidebarBadgeFlightKey(7301, common.RoleAdminUser, 1, nil, nil)
	k2 := adtySidebarBadgeFlightKey(7301, common.RoleRootUser, 1, nil, nil)
	k3 := adtySidebarBadgeFlightKey(7301, common.RoleRootUser, 2, nil, nil)
	assert.NotEqual(t, k1, k2)
	assert.NotEqual(t, k2, k3)
}

func TestAdtyDataRetentionStatutoryReadOnlyGuard(t *testing.T) {
	setupAdtyServiceTestDB(t,
		&model.Option{},
		&model.AdtyDataRetentionPolicy{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	settings, err := ListDataRetentionSettings()
	require.NoError(t, err)
	views, ok := settings["categories"].([]DataRetentionCategoryView)
	require.True(t, ok)

	byCat := map[string]DataRetentionCategoryView{}
	for _, v := range views {
		byCat[v.Category] = v
	}
	for _, roCat := range []string{
		model.DataRetentionCategoryOrdersPayments,
		model.DataRetentionCategoryFinancialLedgers,
		model.DataRetentionCategoryNotificationHistory,
		model.DataRetentionCategoryTaskArtifacts,
	} {
		v, exists := byCat[roCat]
		require.True(t, exists, "category %s should exist", roCat)
		assert.False(t, v.AutoCleanable, "%s must not be auto-cleanable", roCat)
		assert.Equal(t, []string{model.DataRetentionActionExclude}, v.AllowedActions)
		if roCat == model.DataRetentionCategoryTaskArtifacts {
			assert.Equal(t, "platform_default_retained", v.DefaultBehavior)
			assert.NotContains(t, v.Notes, "Statutory")
		} else {
			assert.Equal(t, "permanent_retention", v.DefaultBehavior)
		}

		days := 180
		_, err := SaveDataRetentionPolicies(nil, 1, "root", []DataRetentionPolicyInput{
			{Category: roCat, RetentionDays: &days, Action: model.DataRetentionActionDelete},
		})
		require.ErrorIs(t, err, ErrDataRetentionReadOnlyCategory, "setting retention days on %s must fail", roCat)

		_, err = SaveDataRetentionPolicies(nil, 1, "root", []DataRetentionPolicyInput{
			{Category: roCat, Clear: true},
		})
		require.ErrorIs(t, err, ErrDataRetentionReadOnlyCategory, "clearing %s must fail", roCat)
	}
}
