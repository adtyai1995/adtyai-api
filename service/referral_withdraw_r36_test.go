package service

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupR36TestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	tables := []any{
		&model.Option{},
		&model.User{},
		&model.Log{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
	}
	tables = append(tables, model.ReferralTables()...)
	if err := db.AutoMigrate(tables...); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldCrypto := common.CryptoSecret
	oldOptionMap := common.OptionMap
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	common.CryptoSecret = "test-referral-secret"
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.CryptoSecret = oldCrypto
		common.RedisEnabled = oldRedis
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
	})
	return db
}

func strPtr(s string) *string          { return &s }
func strSlicePtr(s []string) *[]string { return &s }

func TestReferralCookieLifetimeDoesNotOverflow(t *testing.T) {
	setupR36TestDB(t)
	oldTTL := adty_setting.GetReferralSetting().CookieTTLDays
	t.Cleanup(func() {
		require.NoError(t, model.UpdateOption("adty_referral_setting.cookie_ttl_days", strconv.Itoa(oldTTL)))
	})
	issued := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	cookie, err := BuildReferralCookie("PROMO123", issued)
	require.NoError(t, err)
	for _, tc := range []struct {
		name  string
		ttl   int
		now   time.Time
		valid bool
	}{
		{"at expiry remains valid", 1, issued.Add(24 * time.Hour), true},
		{"after expiry is rejected", 1, issued.Add(24*time.Hour + time.Nanosecond), false},
		{"large positive lifetime remains valid", 106752, issued.Add(time.Minute), true},
		{"future issue time is rejected", 106752, issued.Add(-6 * time.Minute), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, model.UpdateOption("adty_referral_setting.cookie_ttl_days", strconv.Itoa(tc.ttl)))
			code, parseErr := ParseReferralCookie(cookie, tc.now)
			if !tc.valid {
				require.ErrorIs(t, parseErr, ErrReferralCodeInvalid)
				return
			}
			require.NoError(t, parseErr)
			require.Equal(t, "PROMO123", code)
		})
	}
}

func TestMainSiteReferralWithdrawConfigAndAlipayEndToEnd(t *testing.T) {
	db := setupR36TestDB(t)

	// 1. Save USDT-only without CNY rate -> must succeed; enabling USDT without chains must fail.
	if err := Referral.SaveReferralSettings(map[string]string{
		"adty_referral_setting.min_withdraw_usd":     "10",
		"adty_referral_setting.usdt_withdraw_fee":    "1",
		adty_setting.ReferralKeyWithdrawMethods:      `["usdt"]`,
		adty_setting.ReferralKeyWithdrawUSDTNetworks: `[]`,
	}, "", 1, "127.0.0.1", "test"); err == nil {
		t.Fatalf("expected error when USDT enabled with 0 chains")
	}

	if err := Referral.SaveReferralSettings(map[string]string{
		"adty_referral_setting.min_withdraw_usd":     "10",
		"adty_referral_setting.usdt_withdraw_fee":    "1",
		adty_setting.ReferralKeyWithdrawMethods:      `["usdt"]`,
		adty_setting.ReferralKeyWithdrawUSDTNetworks: `["TRC20","POLYGON"]`,
	}, "", 1, "127.0.0.1", "test"); err != nil {
		t.Fatalf("expected USDT-only save without CNY rate to succeed, got: %v", err)
	}

	// Prepare promoter user + commission account.
	user := model.User{Username: "promoter1", DisplayName: "P1", Status: common.UserStatusEnabled, Quota: 0}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	aff := model.ReferralAffiliate{
		UserId: user.Id, InviteCode: "PROMO123", Status: model.ReferralAffiliateStatusApproved,
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true,
	}
	if err := db.Create(&aff).Error; err != nil {
		t.Fatalf("create affiliate: %v", err)
	}
	acc := model.ReferralCommissionAccount{
		AffiliateId: aff.Id, UserId: user.Id, SettlementCurrency: "USD", AvailableAmount: decimal.NewFromInt(200),
	}
	if err := model.CreateReferralCommissionAccountTx(db, &acc); err != nil {
		t.Fatalf("create account: %v", err)
	}

	// WeChat must always be rejected.
	if _, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToWechat,
		AccountName: "Alice", IdempotencyKey: "wd-wechat",
	}); err == nil {
		t.Fatalf("expected wechat withdrawal to be rejected")
	}

	// Alipay disabled when only USDT enabled.
	if _, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToAlipay,
		AccountName: "Alice", AccountNo: "alice@example.com", ExpectedCNYRate: decimal.RequireFromString("7.2"),
		IdempotencyKey: "wd-alipay-disabled",
	}); err == nil {
		t.Fatalf("expected alipay to be rejected when disabled")
	}

	// Disabled USDT chain BEP20 must be rejected.
	if _, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToUSDT,
		AccountNetwork: "BEP20", AccountNo: "0x1234567890abcdef1234567890abcdef12345678",
		IdempotencyKey: "wd-usdt-bep20-disabled",
	}); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected BEP20 to be rejected as not enabled, got: %v", err)
	}

	// Enabled USDT chain POLYGON must succeed.
	usdtWd, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToUSDT,
		AccountNetwork: "POLYGON", AccountNo: "0x1234567890abcdef1234567890abcdef12345678",
		ExpectedUSDTFee: &common.BoundedDecimal{Decimal: decimal.NewFromInt(1)},
		ExpectedUSDTNet: &common.BoundedDecimal{Decimal: decimal.RequireFromString("19")},
		IdempotencyKey:  "wd-usdt-polygon-ok",
	})
	if err != nil || usdtWd.AccountNetwork != "POLYGON" {
		t.Fatalf("expected POLYGON withdrawal to succeed, got %v, err=%v", usdtWd, err)
	}

	// 2. Switch to Alipay-only without USDT fee or chains.
	if err := Referral.SaveReferralSettings(map[string]string{
		"adty_referral_setting.min_withdraw_usd":     "10",
		"adty_referral_setting.usdt_withdraw_fee":    "null",
		adty_setting.ReferralKeyWithdrawMethods:      `["alipay"]`,
		adty_setting.ReferralKeyWithdrawUSDTNetworks: `[]`,
	}, "7.2", 1, "127.0.0.1", "test"); err != nil {
		t.Fatalf("expected Alipay-only save without USDT fee/chains to succeed, got: %v", err)
	}

	// Alipay without AccountNo must fail.
	if _, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToAlipay,
		AccountName: "Alice", AccountNo: "", ExpectedCNYRate: decimal.RequireFromString("7.2"),
		IdempotencyKey: "wd-alipay-no-account",
	}); err == nil {
		t.Fatalf("expected alipay without account_no to fail")
	}

	// Alipay with real name + account and NO QR code must succeed.
	alipayWd, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToAlipay,
		AccountName: "张三", AccountNo: "13800138000", QRImageURL: "",
		ExpectedCNYRate: decimal.RequireFromString("7.2"), IdempotencyKey: "wd-alipay-no-qr",
	})
	if err != nil {
		t.Fatalf("expected alipay without QR code to succeed, got: %v", err)
	}
	if alipayWd.AccountName != "张三" || alipayWd.AccountNo != "13800138000" || alipayWd.QRImageURL != "" {
		t.Fatalf("unexpected alipay fields: %+v", alipayWd)
	}

	// Idempotent replay with same empty QR & account succeeds.
	replayed, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToAlipay,
		AccountName: "张三", AccountNo: "13800138000", QRImageURL: "",
		ExpectedCNYRate: decimal.RequireFromString("7.2"), IdempotencyKey: "wd-alipay-no-qr",
	})
	if err != nil || replayed.Id != alipayWd.Id {
		t.Fatalf("expected idempotent replay to return #%d, got %v err=%v", alipayWd.Id, replayed, err)
	}

	// Conflicting AccountNo on same idempotency key fails with conflict.
	if _, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToAlipay,
		AccountName: "张三", AccountNo: "13900139000", QRImageURL: "",
		ExpectedCNYRate: decimal.RequireFromString("7.2"), IdempotencyKey: "wd-alipay-no-qr",
	}); err != model.ErrAdtyIdempotencyConflict {
		t.Fatalf("expected idempotency conflict, got: %v", err)
	}

	// Alipay WITH owned QR code succeeds and stores canonical asset URL.
	asset := model.ReferralAsset{
		OwnerUserId: user.Id, Purpose: model.ReferralAssetPurposeWithdrawalQR,
		StoragePath: "withdrawal-qr-1-ok.png", ContentType: "image/png", Size: 128, CreatedBy: "user",
	}
	if err := db.Create(&asset).Error; err != nil {
		t.Fatalf("create asset: %v", err)
	}
	signedQR := SignReferralAssetURL(asset.StoragePath, time.Now())
	alipayQRWd, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(15), AccountType: model.ReferralWithdrawToAlipay,
		AccountName: "张三", AccountNo: "alice@alipay.com", QRImageURL: signedQR,
		ExpectedCNYRate: decimal.RequireFromString("7.2"), IdempotencyKey: "wd-alipay-with-qr",
	})
	if err != nil {
		t.Fatalf("expected alipay with owned QR to succeed, got: %v", err)
	}
	if alipayQRWd.QRImageURL != "/api/referral-assets/"+asset.StoragePath {
		t.Fatalf("expected canonical QR path, got: %q", alipayQRWd.QRImageURL)
	}

	// 3. Disable all external methods -> balance transfer STILL works.
	if err := Referral.SaveReferralSettings(map[string]string{
		adty_setting.ReferralKeyWithdrawMethods:      `[]`,
		adty_setting.ReferralKeyWithdrawUSDTNetworks: `[]`,
	}, "", 1, "127.0.0.1", "test"); err != nil {
		t.Fatalf("expected disabling all external methods to succeed, got: %v", err)
	}
	balWd, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(5), AccountType: model.ReferralWithdrawToBalance,
		IdempotencyKey: "wd-balance-ok",
	})
	if err != nil || balWd.Status != model.ReferralWithdrawalStatusPaid {
		t.Fatalf("expected balance transfer to succeed when external methods disabled, got %v err=%v", balWd, err)
	}

	// 4. Another node still holds the old in-memory settings with Alipay enabled.
	// rules/05 §2.2: submissions use the committed settings, so Alipay stays rejected.
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		adty_setting.ReferralKeyWithdrawMethods:  `["alipay"]`,
		"adty_referral_setting.min_withdraw_usd": "10",
	}))
	_, err = Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToAlipay,
		AccountName: "张三", AccountNo: "13800138000", ExpectedCNYRate: decimal.RequireFromString("7.2"),
		IdempotencyKey: "wd-alipay-stale-node",
	})
	require.ErrorIs(t, err, ErrReferralWithdrawUnavailable)
}

func TestMainReferralAlipayReplaysAfterRateRemoval(t *testing.T) {
	for _, backend := range []string{"offline", "postgres18"} {
		t.Run(backend, func(t *testing.T) {
			var db *gorm.DB
			if backend == "postgres18" {
				db = openIsolatedServicePG18DB(t)
				var version int
				require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
				t.Logf("PostgreSQL server_version_num=%d", version)
			} else {
				db = setupR36TestDB(t)
			}
			require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.AuditIntent{}))
			actor := model.User{Username: "rate_actor", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&actor).Error)
			require.NoError(t, Referral.SaveReferralSettings(map[string]string{
				"adty_referral_setting.min_withdraw_usd": "10",
				adty_setting.ReferralKeyWithdrawMethods:  `["alipay"]`,
			}, "7.2", actor.Id, "127.0.0.1", "test"))
			user := model.User{Username: "rate_replay", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			affiliate := model.ReferralAffiliate{UserId: user.Id, InviteCode: "RATE_REPLAY", Status: model.ReferralAffiliateStatusApproved, WithdrawalEnabled: true}
			require.NoError(t, db.Create(&affiliate).Error)
			account := model.ReferralCommissionAccount{AffiliateId: affiliate.Id, UserId: user.Id, SettlementCurrency: "USD", AvailableAmount: decimal.NewFromInt(200)}
			require.NoError(t, model.CreateReferralCommissionAccountTx(db, &account))
			request := ReferralWithdrawalCreateInput{
				UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToAlipay,
				AccountName: "Alice", AccountNo: "alice@example.com", ExpectedCNYRate: decimal.RequireFromString("7.2"), IdempotencyKey: "rate-removal-replay",
			}
			created, err := Referral.CreateWithdrawal(request)
			require.NoError(t, err)
			require.NoError(t, Referral.SaveReferralSettings(map[string]string{adty_setting.ReferralKeyWithdrawMethods: `[]`}, "", actor.Id, "127.0.0.1", "test"))
			require.NoError(t, model.UpdateOption(adty_setting.ReferralKeyWithdrawCNYRate, ""))
			replayed, err := Referral.CreateWithdrawal(request)
			require.NoError(t, err)
			assert.Equal(t, created.Id, replayed.Id)
			assert.Equal(t, "7.2", replayed.CNYRate)
			assert.Equal(t, "144.00", replayed.CNYAmount)
			request.AccountNo = "other@example.com"
			_, err = Referral.CreateWithdrawal(request)
			assert.ErrorIs(t, err, model.ErrAdtyIdempotencyConflict)
			request.IdempotencyKey = "fresh-after-removal"
			_, err = Referral.CreateWithdrawal(request)
			assert.ErrorIs(t, err, ErrReferralRateUnset)
			var count int64
			require.NoError(t, db.Model(&model.AdtyWithdrawal{}).Where("user_id = ?", user.Id).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestMainReferralNetworkFees(t *testing.T) {
	t.Run("offline", func(t *testing.T) { checkMainReferralNetworkFees(t, setupR36TestDB(t)) })
	t.Run("postgres18", func(t *testing.T) { checkMainReferralNetworkFees(t, openIsolatedServicePG18DB(t)) })
}

func checkMainReferralNetworkFees(t *testing.T, db *gorm.DB) {
	t.Helper()
	legacy := map[string]string{
		"adty_referral_setting.min_withdraw_usd":     "1",
		"adty_referral_setting.usdt_withdraw_fee":    "1.23456789",
		adty_setting.ReferralKeyWithdrawMethods:      `["usdt"]`,
		adty_setting.ReferralKeyWithdrawUSDTNetworks: `["TRC20"]`,
	}
	require.NoError(t, model.SaveOptionsTx(db, legacy))
	save := func(k, v string) error {
		if k == adty_setting.ReferralKeyUSDTNetworkFees {
			expected := adty_setting.GetReferralSetting().EffectiveUSDTNetworkFees()
			return Referral.SaveReferralSettingsWithFeeChanges(map[string]string{k: v}, nil, expected, "", 1, "", "")
		}
		return Referral.SaveReferralSettings(map[string]string{k: v}, "", 1, "127.0.0.1", "test")
	}
	legacyFeeKey := adty_setting.ReferralKeyPrefix + "usdt_withdraw_fee"
	minKey := adty_setting.ReferralKeyPrefix + "min_withdraw_usd"
	require.EqualError(t, Referral.SaveReferralSettings(map[string]string{
		legacyFeeKey: "0", minKey: "30",
	}, "", 1, "127.0.0.1", "test"), "Refresh the settings page to edit fees by network.")
	for _, key := range []string{legacyFeeKey, minKey, adty_setting.ReferralKeyUSDTNetworkFees} {
		value, found, err := model.ReadOptionInTx(db, key)
		require.NoError(t, err)
		want, existed := legacy[key]
		require.Equal(t, existed, found)
		require.Equal(t, want, value)
	}
	require.NoError(t, save(adty_setting.ReferralKeyWithdrawUSDTNetworks, `["TRC20","BEP20","XLAYER","POLYGON"]`))
	cfg := adty_setting.GetReferralSetting()
	require.Equal(t, common.USDTNetworkFees{"TRC20": "1.23456789"}, cfg.USDTNetworkFees)
	require.EqualError(t, save(legacyFeeKey, "2"), "Refresh the settings page to edit fees by network.")
	require.NoError(t, Referral.SaveReferralSettings(map[string]string{
		legacyFeeKey: "1.23456789",
		adty_setting.ReferralKeyPrefix + "cookie_ttl_days": "45",
	}, "", 1, "127.0.0.1", "test"))
	require.Equal(t, 45, adty_setting.GetReferralSetting().CookieTTLDays)
	user := model.User{Username: "networkfees", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	aff := model.ReferralAffiliate{UserId: user.Id, InviteCode: "CHAINFEES", Status: model.ReferralAffiliateStatusApproved, WithdrawalEnabled: true}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, model.CreateReferralCommissionAccountTx(db, &model.ReferralCommissionAccount{AffiliateId: aff.Id, UserId: user.Id, SettlementCurrency: "USD", AvailableAmount: decimal.NewFromInt(100)}))
	req := ReferralWithdrawalCreateInput{UserId: user.Id, Amount: decimal.NewFromInt(20), AccountType: model.ReferralWithdrawToUSDT,
		AccountNetwork: "TRC20", AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE", IdempotencyKey: "network-replay"}
	bounded := func(v string) *common.BoundedDecimal {
		return &common.BoundedDecimal{Decimal: decimal.RequireFromString(v)}
	}
	legacyReq := req
	legacyReq.IdempotencyKey = "prior-eight-decimal"
	legacyReq.ExpectedUSDTNet, legacyReq.ExpectedUSDTFee = bounded("18.765432"), bounded("1.23456789")
	historical := model.FromReferralWithdrawal(&model.ReferralWithdrawal{
		AffiliateId: aff.Id, UserId: user.Id, RequestedAmount: req.Amount, Amount: req.Amount,
		AccountType: req.AccountType, AccountNetwork: req.AccountNetwork, AccountNo: req.AccountNo,
		FeeAmount: legacyReq.ExpectedUSDTFee.Decimal, NetAmount: legacyReq.ExpectedUSDTNet.Decimal,
		Status: model.ReferralWithdrawalStatusPaid, IdempotencyKey: &legacyReq.IdempotencyKey,
	})
	require.NoError(t, db.Create(&historical).Error)
	oldOrder, err := Referral.CreateWithdrawal(legacyReq)
	require.NoError(t, err)
	assert.EqualValues(t, historical.Id, oldOrder.Id)
	assert.Equal(t, "1.23456789", oldOrder.FeeAmount.String())
	assert.Equal(t, "18.765432", oldOrder.NetAmount.String())

	var changed *ReferralUSDTFeeChanged
	_, err = Referral.CreateWithdrawal(req)
	assert.Error(t, err)
	assert.False(t, errors.As(err, &changed), "the old fee must not generate a confirmable quote")
	legacyReq.IdempotencyKey = "fresh-eight-decimal"
	_, err = Referral.CreateWithdrawal(legacyReq)
	assert.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&model.AdtyWithdrawal{}).Where("domain = ? AND user_id = ?", model.AdtyWithdrawalDomainMainReferral, user.Id).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	account, err := model.FindReferralCommissionAccount(db, aff.Id)
	require.NoError(t, err)
	assert.Equal(t, "100", account.AvailableAmount.String())
	assert.True(t, account.FrozenAmount.IsZero())

	req.ExpectedUSDTNet, req.ExpectedUSDTFee = legacyReq.ExpectedUSDTNet, legacyReq.ExpectedUSDTFee
	require.Error(t, save(adty_setting.ReferralKeyUSDTNetworkFees, `{"TRC20":"1.23456788","BEP20":"2","XLAYER":"0","POLYGON":"21"}`), "new referral fee schedules use six decimals")
	require.NoError(t, save(adty_setting.ReferralKeyUSDTNetworkFees, `{"TRC20":"1.234568","BEP20":"2.000001","XLAYER":"","POLYGON":"21"}`))
	_, err = Referral.CreateWithdrawal(req)
	require.ErrorAs(t, err, &changed)
	require.Equal(t, "1.234568", changed.Fee)
	require.Equal(t, "18.765432", changed.Net)
	req.ExpectedUSDTFee = bounded(changed.Fee)
	wd, err := Referral.CreateWithdrawal(req)
	require.NoError(t, err)
	receipt, err := LookupMainReferralWithdrawal(user.Id, req.IdempotencyKey)
	require.NoError(t, err)
	require.Equal(t, int64(wd.Id), receipt)
	receipt, err = LookupMainReferralWithdrawal(user.Id+1, req.IdempotencyKey)
	require.NoError(t, err)
	require.Zero(t, receipt)
	require.Equal(t, "1.234568", wd.FeeAmount.String())
	require.Equal(t, "18.765432", wd.NetAmount.String())
	require.NoError(t, save(adty_setting.ReferralKeyWithdrawUSDTNetworks, `["BEP20","XLAYER","POLYGON"]`))
	replay, err := Referral.CreateWithdrawal(req)
	require.NoError(t, err)
	require.Equal(t, wd.Id, replay.Id)
	req.ExpectedUSDTFee = bounded("1.23456789")
	_, err = Referral.CreateWithdrawal(req)
	require.ErrorIs(t, err, model.ErrAdtyIdempotencyConflict)
	req.AccountNo = "0x1234567890abcdef1234567890abcdef12345678"
	for _, test := range []struct{ network, fee, net string }{{"BEP20", "2.000001", "17.999999"}, {"XLAYER", "0", "20"}} {
		req.AccountNetwork, req.IdempotencyKey = test.network, test.network
		req.ExpectedUSDTFee, req.ExpectedUSDTNet = bounded(test.fee), bounded(test.net)
		wd, err = Referral.CreateWithdrawal(req)
		require.NoError(t, err)
		require.Equal(t, test.net, wd.NetAmount.String())
	}
	req.AccountNetwork, req.IdempotencyKey = "POLYGON", "non-positive"
	_, err = Referral.CreateWithdrawal(req)
	require.ErrorAs(t, err, &changed)
	require.Equal(t, "21", changed.Fee)
	require.Equal(t, "0", changed.Net)
	req.ExpectedUSDTFee, req.ExpectedUSDTNet = bounded("21"), bounded("0")
	_, err = Referral.CreateWithdrawal(req)
	require.ErrorContains(t, err, "larger than")
	require.Error(t, save(adty_setting.ReferralKeyUSDTNetworkFees, `{"BEP20":"-1"}`))
	require.Equal(t, "2.000001", adty_setting.GetReferralSetting().USDTNetworkFees.Fee("BEP20").String())
	require.NoError(t, save(adty_setting.ReferralKeyUSDTNetworkFees, `{}`))
	require.NoError(t, save(adty_setting.ReferralKeyWithdrawUSDTNetworks, `["TRC20"]`))
	require.Empty(t, adty_setting.GetReferralSetting().EffectiveUSDTNetworkFees())
	req.AccountNo = "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE"
	req.AccountNetwork, req.IdempotencyKey = "TRC20", "cleared-trc-fee"
	req.ExpectedUSDTFee, req.ExpectedUSDTNet = bounded("0"), bounded("20")
	wd, err = Referral.CreateWithdrawal(req)
	require.NoError(t, err)
	require.True(t, wd.FeeAmount.IsZero())
	require.Equal(t, "20", wd.NetAmount.String())
}

func TestSubsiteReferralWithdrawConfigAndAlipayEndToEnd(t *testing.T) {
	db := setupR36TestDB(t)

	owner := model.User{Username: "owner1", DisplayName: "Owner", Status: common.UserStatusEnabled}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}
	site := model.AdtySite{
		OwnerUserId: owner.Id, Subdomain: "sub1", RootDomain: "example.com", Status: model.AdtySiteStatusActive,
	}
	if err := db.Create(&site).Error; err != nil {
		t.Fatalf("create site: %v", err)
	}
	for _, wallet := range []model.AdtySiteWallet{
		{SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Currency: "USD", Balance: decimal.Zero, FrozenUSD: decimal.NewFromInt(100)},
		{SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Currency: "USD", Balance: decimal.Zero, FrozenUSD: decimal.Zero},
		{SiteId: site.Id, Kind: model.AdtySiteWalletOperating, Currency: "QUOTA", Balance: decimal.Zero, FrozenUSD: decimal.Zero},
	} {
		if err := db.Create(&wallet).Error; err != nil {
			t.Fatalf("create site wallet %s: %v", wallet.Kind, err)
		}
	}
	customer := model.User{Username: "cust1", DisplayName: "Cust", Status: common.UserStatusEnabled, SiteId: site.Id}
	if err := db.Create(&customer).Error; err != nil {
		t.Fatalf("create customer: %v", err)
	}
	comm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, TradeNo: "T100", InviterId: customer.Id, InviteeId: owner.Id,
		FaceUSD: decimal.NewFromInt(1000), Rate: decimal.RequireFromString("0.1"),
		AmountUSD: decimal.NewFromInt(100), CoveredUSD: decimal.NewFromInt(100),
		EarningsHoldUSD: decimal.NewFromInt(100), Status: model.AdtySiteCommissionAvailable,
		AvailableAt: time.Now().Add(-time.Hour).Unix(),
	})
	if err := db.Create(&comm).Error; err != nil {
		t.Fatalf("create commission: %v", err)
	}

	// 1. Legacy compatibility: MinUSD + FeeUSD + CNYRate set without WithdrawMethods => usdt + alipay with all 4 chains.
	if err := SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
		MinUSD: strPtr("10"), FeeUSD: strPtr("1"), CNYRate: strPtr("7.2"),
	}); err != nil {
		t.Fatalf("legacy save failed: %v", err)
	}
	rules, err := LoadAdtyCustomerSiteInviteWithdrawRules(customer.Id)
	if err != nil {
		t.Fatalf("load legacy rules: %v", err)
	}
	if !rules.Configured || !slices.Equal(rules.Methods, []string{"balance", "usdt", "alipay"}) || len(rules.USDTNetworks) != 4 {
		t.Fatalf("unexpected legacy rules: %+v", rules)
	}

	// 2. Decoupled USDT-only: clear CNYRate, restrict chains to ["TRC20"].
	if err := SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
		ExpectedRevision:     1,
		MinUSD:               strPtr("10"),
		FeeUSD:               strPtr("1"),
		CNYRate:              strPtr(""),
		WithdrawMethods:      strSlicePtr([]string{"usdt"}),
		WithdrawUSDTNetworks: strSlicePtr([]string{"TRC20"}),
	}); err != nil {
		t.Fatalf("USDT-only decoupled save failed: %v", err)
	}
	rules, err = LoadAdtyCustomerSiteInviteWithdrawRules(customer.Id)
	if err != nil {
		t.Fatalf("load usdt-only rules: %v", err)
	}
	if !rules.Configured || !slices.Equal(rules.Methods, []string{"balance", "usdt"}) || !slices.Equal(rules.USDTNetworks, []string{"TRC20"}) || rules.CNYRate != "" {
		t.Fatalf("unexpected usdt-only rules: %+v", rules)
	}

	// Quote for alipay must fail; quote for usdt must succeed.
	if _, err := QuoteAdtySiteInviteWithdrawal(customer.Id, site.Id, decimal.NewFromInt(20), "alipay", ""); err == nil {
		t.Fatalf("expected alipay quote to fail when alipay disabled")
	}
	usdtQuote, err := QuoteAdtySiteInviteWithdrawal(customer.Id, site.Id, decimal.NewFromInt(20), "usdt", "TRC20")
	if err != nil {
		t.Fatalf("expected usdt quote to succeed, got: %v", err)
	}

	// Disabled chain BEP20 must be rejected.
	if _, err := CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
		UserID: customer.Id, SiteID: site.Id, Amount: decimal.NewFromInt(20), Method: "usdt",
		Network: "BEP20", AccountNo: "0x1234567890abcdef1234567890abcdef12345678",
		ExpectedQuoteID: usdtQuote.QuoteID, RequireQuote: true, IdempotencyKey: "sub-usdt-bep20",
	}); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected BEP20 to be rejected, got: %v", err)
	}

	// 3. Decoupled Alipay-only: clear FeeUSD and chains.
	if err := SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
		ExpectedRevision:     2,
		MinUSD:               strPtr("10"),
		FeeUSD:               strPtr(""),
		CNYRate:              strPtr("7.1"),
		WithdrawMethods:      strSlicePtr([]string{"alipay"}),
		WithdrawUSDTNetworks: strSlicePtr([]string{}),
	}); err != nil {
		t.Fatalf("Alipay-only decoupled save failed: %v", err)
	}
	rules, err = LoadAdtyCustomerSiteInviteWithdrawRules(customer.Id)
	if err != nil {
		t.Fatalf("load alipay-only rules: %v", err)
	}
	if !rules.Configured || !slices.Equal(rules.Methods, []string{"balance", "alipay"}) || len(rules.USDTNetworks) != 0 || rules.FeeUSD != "" {
		t.Fatalf("unexpected alipay-only rules: %+v", rules)
	}

	alipayQuote, err := QuoteAdtySiteInviteWithdrawal(customer.Id, site.Id, decimal.NewFromInt(20), "alipay", "")
	if err != nil {
		t.Fatalf("expected alipay quote to succeed, got: %v", err)
	}

	// Alipay without account_no must fail.
	if _, err := CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
		UserID: customer.Id, SiteID: site.Id, Amount: decimal.NewFromInt(20), Method: "alipay",
		AccountName: "李四", AccountNo: "", QRImageURL: "",
		ExpectedQuoteID: alipayQuote.QuoteID, RequireQuote: true, IdempotencyKey: "sub-alipay-missing-no",
	}); err == nil {
		t.Fatalf("expected subsite alipay without account_no to fail")
	}

	// Alipay with real name + account and NO QR code must succeed.
	subAlipay, err := CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
		UserID: customer.Id, SiteID: site.Id, Amount: decimal.NewFromInt(20), Method: "alipay",
		AccountName: "李四", AccountNo: "lisi@example.com", QRImageURL: "",
		ExpectedQuoteID: alipayQuote.QuoteID, RequireQuote: true, IdempotencyKey: "sub-alipay-ok",
	})
	if err != nil {
		t.Fatalf("expected subsite alipay without QR to succeed, got: %v", err)
	}
	if subAlipay.AccountName != "李四" || subAlipay.AccountNo != "lisi@example.com" || subAlipay.QRImageURL != "" {
		t.Fatalf("unexpected subsite alipay fields: %+v", subAlipay)
	}

	// Idempotent replay with empty QR succeeds.
	subReplay, err := CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
		UserID: customer.Id, SiteID: site.Id, Amount: decimal.NewFromInt(20), Method: "alipay",
		AccountName: "李四", AccountNo: "lisi@example.com", QRImageURL: "",
		ExpectedQuoteID: alipayQuote.QuoteID, RequireQuote: true, IdempotencyKey: "sub-alipay-ok",
	})
	if err != nil || subReplay.Id != subAlipay.Id {
		t.Fatalf("expected subsite idempotent replay, got %v err=%v", subReplay, err)
	}

	// Conflicting AccountNo fails with idempotency conflict.
	if _, err := CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
		UserID: customer.Id, SiteID: site.Id, Amount: decimal.NewFromInt(20), Method: "alipay",
		AccountName: "李四", AccountNo: "other@example.com", QRImageURL: "",
		ExpectedQuoteID: alipayQuote.QuoteID, RequireQuote: true, IdempotencyKey: "sub-alipay-ok",
	}); err != model.ErrAdtyIdempotencyConflict {
		t.Fatalf("expected subsite idempotency conflict, got: %v", err)
	}

	// 4. Disable all external methods -> rules only returns balance, and balance withdrawal works.
	if err := SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
		ExpectedRevision:     3,
		WithdrawMethods:      strSlicePtr([]string{}),
		WithdrawUSDTNetworks: strSlicePtr([]string{}),
	}); err != nil {
		t.Fatalf("disable all methods failed: %v", err)
	}
	rules, err = LoadAdtyCustomerSiteInviteWithdrawRules(customer.Id)
	if err != nil {
		t.Fatalf("load disabled rules: %v", err)
	}
	if rules.Configured || !slices.Equal(rules.Methods, []string{"balance"}) {
		t.Fatalf("expected balance-only rules, got: %+v", rules)
	}
	ownerView, err := LoadAdtyOwnerSiteReferral(site.Id, owner.Id)
	if err != nil {
		t.Fatalf("load owner view: %v", err)
	}
	if len(ownerView.WithdrawMethods) != 0 || len(ownerView.WithdrawUSDTNetworks) != 0 {
		t.Fatalf("expected empty methods/nets in owner view, got %v / %v", ownerView.WithdrawMethods, ownerView.WithdrawUSDTNetworks)
	}
	subBal, err := CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
		UserID: customer.Id, SiteID: site.Id, Amount: decimal.NewFromInt(5), Method: "balance",
		IdempotencyKey: "sub-balance-ok",
	})
	if err != nil || subBal.Status != model.AdtySiteInviteWithdrawPaid {
		t.Fatalf("expected subsite balance transfer to succeed when external methods disabled, got %v err=%v", subBal, err)
	}
}

func TestMainReferralFirstNetworkFeesAreAtomicPG18(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	const prefix = adty_setting.ReferralKeyPrefix
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{
		prefix + "min_withdraw_usd": "10", prefix + "usdt_withdraw_fee": "1",
		prefix + "withdraw_methods": "[\"usdt\"]", prefix + "withdraw_usdt_networks": "[\"TRC20\"]",
	}))
	user := model.User{Username: "atomicnetworkfees", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	aff := model.ReferralAffiliate{UserId: user.Id, InviteCode: "ATOMICFEES", Status: model.ReferralAffiliateStatusApproved, WithdrawalEnabled: true}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, model.CreateReferralCommissionAccountTx(db, &model.ReferralCommissionAccount{AffiliateId: aff.Id, UserId: user.Id, SettlementCurrency: "USD", AvailableAmount: decimal.NewFromInt(100)}))
	one := &common.BoundedDecimal{Decimal: decimal.NewFromInt(1)}
	req := ReferralWithdrawalCreateInput{UserId: user.Id, Amount: decimal.NewFromInt(2), AccountType: "usdt", AccountNetwork: "TRC20", AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE", IdempotencyKey: "atomic-fees", ExpectedUSDTNet: one, ExpectedUSDTFee: one}
	_, err := Referral.CreateWithdrawal(req)
	require.ErrorContains(t, err, "minimum")
	writerPID := make(chan int, 1)
	resume := make(chan struct{})
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:block_first_fee_insert", func(tx *gorm.DB) {
		opt, ok := tx.Statement.Dest.(*model.Option)
		if !ok || opt.Key != adty_setting.ReferralKeyUSDTNetworkFees {
			return
		}
		var pid int
		if err := tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
			tx.AddError(err)
			return
		}
		writerPID <- pid
		<-resume
	}))
	saved := make(chan error, 1)
	go func() {
		saved <- Referral.SaveReferralSettingsWithFeeChanges(map[string]string{prefix + "min_withdraw_usd": "1", adty_setting.ReferralKeyUSDTNetworkFees: "{\"TRC20\":\"5\"}"}, nil, common.USDTNetworkFees{"TRC20": "1"}, "", 1, "", "")
	}()
	var pid int
	select {
	case pid = <-writerPID:
	case err := <-saved:
		t.Fatalf("settings did not reach first fee insert: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("settings did not reach first fee insert")
	}
	created := make(chan error, 1)
	go func() { _, err := Referral.CreateWithdrawal(req); created <- err }()
	require.Eventually(t, func() bool {
		var blocked bool
		return db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 10*time.Millisecond)
	close(resume)
	require.NoError(t, <-saved)
	var changed *ReferralUSDTFeeChanged
	require.ErrorAs(t, <-created, &changed)
	require.Equal(t, "5", changed.Fee)
	require.Equal(t, "0", changed.Net)
	var count int64
	require.NoError(t, db.Model(&model.AdtyWithdrawal{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestMainReferralUnguardedFeeWritesCannotReplaceAnExistingPrice(t *testing.T) {
	db := setupR36TestDB(t)
	const key = adty_setting.ReferralKeyUSDTNetworkFees
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{key: `{"TRC20":"3"}`}))
	require.ErrorIs(t, Referral.SaveReferralSettingsWithFeeChanges(nil, common.USDTNetworkFees{"TRC20": "2"}, nil, "", 1, "", ""), ErrAdtyWithdrawPolicyChanged)
	require.ErrorIs(t, Referral.SaveReferralSettings(map[string]string{key: `{}`}, "", 1, "", ""), ErrAdtyWithdrawPolicyChanged)
	raw, found, err := model.ReadOptionInTx(db, key)
	require.NoError(t, err)
	require.True(t, found)
	require.JSONEq(t, `{"TRC20":"3"}`, raw)
}

func TestMainReferralConcurrentAdminFeeWritesPG18(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	const key = adty_setting.ReferralKeyUSDTNetworkFees
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{key: `{"TRC20":"1"}`}))

	// Hold another instance's settings transaction open until the stale writer waits on it.
	first := db.Begin()
	require.NoError(t, first.Error)
	defer first.Rollback()
	require.NoError(t, lockReferralSettingsTx(first, false))
	var pid int
	require.NoError(t, first.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	require.NoError(t, model.SaveOptionsTx(first, map[string]string{key: `{"TRC20":"2"}`}))
	second := make(chan error, 1)
	go func() {
		second <- Referral.SaveReferralSettingsWithFeeChanges(nil,
			common.USDTNetworkFees{"TRC20": "3", "BEP20": "4"},
			common.USDTNetworkFees{"TRC20": "1", "BEP20": ""}, "", 1, "", "")
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		return db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, first.Commit().Error)
	require.ErrorIs(t, <-second, ErrAdtyWithdrawPolicyChanged)
	raw, found, err := model.ReadOptionInTx(db, key)
	require.NoError(t, err)
	require.True(t, found)
	require.JSONEq(t, `{"TRC20":"2"}`, raw)
}

func TestMainReferralMergesNetworkFeeChanges(t *testing.T) {
	t.Run("offline", func(t *testing.T) { checkMainReferralFeeConflict(t, setupR36TestDB(t)) })
	t.Run("postgres18", func(t *testing.T) { checkMainReferralFeeConflict(t, openIsolatedServicePG18DB(t)) })
}

func checkMainReferralFeeConflict(t *testing.T, db *gorm.DB) {
	const key = adty_setting.ReferralKeyUSDTNetworkFees
	// The first writer sees the pre-migration flat fee only on the legacy chains.
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{
		adty_setting.ReferralKeyPrefix + "min_withdraw_usd": "10", adty_setting.ReferralKeyPrefix + "usdt_withdraw_fee": "2",
		adty_setting.ReferralKeyWithdrawMethods: `["usdt"]`, adty_setting.ReferralKeyWithdrawUSDTNetworks: `["TRC20"]`,
	}))
	patch := func(network, original, desired string) error {
		return Referral.SaveReferralSettingsWithFeeChanges(nil, common.USDTNetworkFees{network: desired}, common.USDTNetworkFees{network: original}, "", 1, "", "")
	}
	replace := func(desired string, original common.USDTNetworkFees) error {
		return Referral.SaveReferralSettingsWithFeeChanges(map[string]string{key: desired}, nil, original, "", 1, "", "")
	}
	require.NoError(t, patch("TRC20", "2", "3"))
	require.NoError(t, patch("BEP20", "", "5"))
	require.ErrorIs(t, patch("TRC20", "2", "4"), ErrAdtyWithdrawPolicyChanged)
	require.ErrorIs(t, replace(`{"TRC20":"4"}`, common.USDTNetworkFees{"TRC20": "3"}), ErrAdtyWithdrawPolicyChanged)
	// Replaying the committed edit, including from an older form, is harmless.
	require.NoError(t, patch("TRC20", "2", "3"))
	require.NoError(t, replace(`{"BEP20":"5","TRC20":"3"}`, nil))
	raw, found, err := model.ReadOptionInTx(db, key)
	require.NoError(t, err)
	require.True(t, found)
	require.JSONEq(t, "{\"BEP20\":\"5\",\"TRC20\":\"3\"}", raw)
	require.NoError(t, replace(`{}`, common.USDTNetworkFees{"BEP20": "5.00", "TRC20": "3"}))
	// Another instance's cache still contains the previous fees when it reloads the page.
	stale := adty_setting.ReferralSetting{USDTNetworkFees: common.USDTNetworkFees{"TRC20": "3"}}
	require.NoError(t, LoadMainReferralWithdrawalOptions(db, &stale))
	require.Empty(t, stale.EffectiveUSDTNetworkFees())
}
