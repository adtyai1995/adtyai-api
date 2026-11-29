package controller

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupEpayAdminTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.AdtyPaymentSceneConfig{},
		&model.AdtyEpayChannel{},
		&model.AdtyEpayChannelMethod{},
		&model.PaymentOrder{},
		&model.AuditLog{},
		&model.AuditIntent{},
	))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldSecret := common.SessionSecret
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-epay-admin"
	}
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.SessionSecret = oldSecret
		_ = sqlDB.Close()
	})
	return db
}

type epayAdminRootAuth struct {
	user     model.User
	session  model.UserSession
	identity service.AuthIdentity
}

func seedEpayAdminRootAuth(t *testing.T, db *gorm.DB) epayAdminRootAuth {
	t.Helper()
	now := time.Now().Unix()
	passHash, err := common.HashAccountPassword("EpayRootPass123!")
	require.NoError(t, err)
	user := model.User{
		Id:          1,
		Username:    "epay_admin_root",
		Password:    passHash,
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)
	sess := model.UserSession{
		SID:             "sess-epay-admin-root",
		UserID:          user.Id,
		Version:         1,
		UserAuthVersion: user.AuthVersion,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     strings.Repeat("b", 64),
		LoginMethod:     "password",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	require.NoError(t, db.Create(&sess).Error)
	return epayAdminRootAuth{
		user:    user,
		session: sess,
		identity: service.AuthIdentity{
			UserID:          user.Id,
			SessionID:       sess.SID,
			UserAuthVersion: user.AuthVersion,
			SessionVersion:  sess.Version,
		},
	}
}

func (a epayAdminRootAuth) apply(c *gin.Context, proofToken string) {
	c.Set("id", a.user.Id)
	c.Set("role", a.user.Role)
	c.Set("session_id", a.session.SID)
	c.Set("auth_version", a.user.AuthVersion)
	c.Set("session_version", a.session.Version)
	if proofToken != "" {
		c.Request.Header.Set("X-Security-Proof", proofToken)
	}
}

func (a epayAdminRootAuth) issueProof(t *testing.T, op service.VerificationOperation) string {
	t.Helper()
	binding, err := service.BindVerificationOperation(op)
	require.NoError(t, err)
	proof, err := service.CompleteSecurityVerification(a.identity, binding, service.VerificationMethodPassword)
	require.NoError(t, err)
	return proof.ProofToken
}

func TestEpayAdminToChannelRejectsDuplicateEffectiveTypeCode(t *testing.T) {
	baseReq := func(alipayType, wxpayType string) adtyEpayChannelRequest {
		var req adtyEpayChannelRequest
		req.Name = "Ch1"
		req.GatewayURL = "https://pay.example.com"
		req.MerchantId = "1001"
		req.MerchantKey = "secret"
		req.Methods = append(req.Methods,
			struct {
				Method        string                `json:"method"`
				DisplayName   string                `json:"display_name"`
				TypeCode      string                `json:"type_code"`
				MinCNY        common.BoundedDecimal `json:"min_cny"`
				MaxCNY        common.BoundedDecimal `json:"max_cny"`
				DailyLimitCNY common.BoundedDecimal `json:"daily_limit_cny"`
				Enabled       bool                  `json:"enabled"`
				ReturnType    string                `json:"return_type"`
			}{Method: "alipay", TypeCode: alipayType, Enabled: true},
			struct {
				Method        string                `json:"method"`
				DisplayName   string                `json:"display_name"`
				TypeCode      string                `json:"type_code"`
				MinCNY        common.BoundedDecimal `json:"min_cny"`
				MaxCNY        common.BoundedDecimal `json:"max_cny"`
				DailyLimitCNY common.BoundedDecimal `json:"daily_limit_cny"`
				Enabled       bool                  `json:"enabled"`
				ReturnType    string                `json:"return_type"`
			}{Method: "wxpay", TypeCode: wxpayType, Enabled: true},
		)
		return req
	}

	// Implicit empty type_code ("alipay") colliding with wxpay's explicit "alipay".
	dupImplicit := baseReq("", "alipay")
	_, err := dupImplicit.toChannel()
	require.Error(t, err)

	// Explicit duplicate type_code.
	dupExplicit := baseReq("shared_code", "shared_code")
	_, err = dupExplicit.toChannel()
	require.Error(t, err)

	// Distinct effective type codes succeed.
	valid := baseReq("", "wxpay_h5")
	ch, err := valid.toChannel()
	require.NoError(t, err)
	assert.Len(t, ch.Methods, 2)
}

func TestAdtyEpayMethodNotOpenNarrowed(t *testing.T) {
	for _, msg := range []string{
		"不支持该支付方式",
		"支付方式未开启",
		"该商户未开通此通道",
		"支付方式不存在",
		"通道未开启",
		"payment method not supported",
	} {
		assert.True(t, adtyEpayMethodNotOpen(errors.New(msg)), "expected match for %q", msg)
	}
	for _, msg := range []string{
		"支付方式参数错误",
		"该支付方式金额超出单笔限制",
		"支付方式请求超时",
		"签名校验失败",
		"不支持该金额",
		"当前IP不支持访问",
		"商户未开通分账功能",
		"currency not supported",
	} {
		assert.False(t, adtyEpayMethodNotOpen(errors.New(msg)), "should NOT false-positive on %q", msg)
	}
}

func TestSetAdtyEpayChannelStatusBlocksEnableOnDecryptError(t *testing.T) {
	db := setupEpayAdminTestDB(t)
	rootAuth := seedEpayAdminRootAuth(t, db)

	// Insert a channel with an undecryptable sealed merchant_key directly via SQL.
	require.NoError(t, db.Exec(
		`INSERT INTO adty_epay_channels (name, gateway_url, merchant_id, merchant_key, sign_type, order_mode, probe_mode, status, status_reason, priority, weight) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"BrokenCh", "https://pay.example.com", "1001", "adty:secret:v1:corrupted-ciphertext",
		model.AdtyEpaySignTypeMD5, model.AdtyEpayOrderModeAPI, "off", model.AdtyEpayStatusDisabled, model.AdtyEpayReasonManual, 1, 1,
	).Error)

	var id int
	require.NoError(t, db.Raw(`SELECT id FROM adty_epay_channels WHERE name = 'BrokenCh'`).Scan(&id).Error)
	require.Greater(t, id, 0)

	// Enabling must be rejected.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(id)+"/status", bytes.NewBufferString(`{"status":"enabled"}`))
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(id)}}
	rootAuth.apply(c, rootAuth.issueProof(t, service.AdtyEpayChannelStatusOperation(id, model.AdtyEpayStatusEnabled)))
	SetAdtyEpayChannelStatus(c)
	assert.Contains(t, rec.Body.String(), `"success":false`)

	ch, err := model.GetAdtyEpayChannel(id)
	require.NoError(t, err)
	assert.True(t, ch.CredentialDecryptErr)
	assert.Equal(t, model.AdtyEpayStatusDisabled, ch.Status)

	// Putting it into maintenance remains allowed.
	rec2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(rec2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(id)+"/status", bytes.NewBufferString(`{"status":"maintenance"}`))
	c2.Params = gin.Params{{Key: "id", Value: strconv.Itoa(id)}}
	rootAuth.apply(c2, rootAuth.issueProof(t, service.AdtyEpayChannelStatusOperation(id, model.AdtyEpayStatusMaintenance)))
	SetAdtyEpayChannelStatus(c2)
	assert.Contains(t, rec2.Body.String(), `"success":true`)
}

func generateTestRSAKeyPairPEM(t *testing.T) (privPEM, pubPEM string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	privBytes, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pubBytes, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	privPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privBytes}))
	pubPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubBytes}))
	return privPEM, pubPEM
}

func TestEpayAdminEditAllFieldsOnOrderedAndRevokedChannel(t *testing.T) {
	db := setupEpayAdminTestDB(t)
	rootAuth := seedEpayAdminRootAuth(t, db)

	ch := &model.AdtyEpayChannel{
		Name:           "OldGateway",
		GatewayURL:     "https://old.epay.example",
		MerchantId:     "1001",
		MerchantKey:    "old-md5-secret",
		SignType:       model.AdtyEpaySignTypeMD5,
		OrderMode:      model.AdtyEpayOrderModeAPI,
		ProbeMode:      "off",
		Status:         model.AdtyEpayStatusEnabled,
		Priority:       10,
		Weight:         1,
		UnpaidStreak:   3,
		ProbeFailCount: 2,
		Methods: []model.AdtyEpayChannelMethod{
			{Method: "alipay", TypeCode: "alipay", Enabled: true, ReturnType: "qrcode"},
		},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))

	// Existing order with snapshots frozen at creation time (C-P2-06).
	order := &model.PaymentOrder{
		TradeNo:            "EPY_OLD_1",
		UserId:             10,
		Provider:           model.PaymentProviderAdtyEpay,
		Method:             "alipay",
		ChannelId:          ch.Id,
		ChannelName:        ch.Name,
		ProviderMerchantId: ch.MerchantId,
		CheckoutGateway:    ch.GatewayURL,
		PayAmount:          decimal.NewFromInt(50),
		PayCurrency:        "CNY",
	}
	require.NoError(t, db.Create(order).Error)

	// Edit ALL fields on ordered channel (name, gateway, merchant_id, MD5 -> RSA, order_mode, methods).
	privPEM, pubPEM := generateTestRSAKeyPairPEM(t)
	updatePayload, err := common.Marshal(map[string]any{
		"name":                 "NewGatewayRSA",
		"gateway_url":          "https://new.epay.example",
		"merchant_id":          "2002",
		"sign_type":            "RSA",
		"merchant_private_key": privPEM,
		"platform_public_key":  pubPEM,
		"priority":             50,
		"weight":               5,
		"order_mode":           "submit",
		"probe_mode":           "order",
		"unpaid_threshold":     8,
		"methods": []map[string]any{
			{"method": "alipay", "display_name": "Alipay New", "type_code": "ali_v2", "min_cny": "1", "max_cny": "1000", "daily_limit_cny": "5000", "enabled": true},
			{"method": "wxpay", "display_name": "WeChat New", "type_code": "wx_v2", "min_cny": "1", "max_cny": "500", "daily_limit_cny": "2000", "enabled": true},
		},
	})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/epay/channels/"+strconv.Itoa(ch.Id), bytes.NewReader(updatePayload))
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(ch.Id)}}
	rootAuth.apply(c, rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(ch.Id, "update")))
	UpdateAdtyEpayChannel(c)
	require.Contains(t, rec.Body.String(), `"success":true`, rec.Body.String())

	updated, err := model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, "NewGatewayRSA", updated.Name)
	assert.Equal(t, "https://new.epay.example", updated.GatewayURL)
	assert.Equal(t, "2002", updated.MerchantId)
	assert.Equal(t, model.AdtyEpaySignTypeRSA, updated.SignType)
	assert.Empty(t, updated.MerchantKey)
	assert.True(t, updated.HasCredentials())
	assert.Equal(t, model.AdtyEpayOrderModeSubmit, updated.OrderMode)
	assert.Equal(t, int64(1), updated.ConfigVersion)
	assert.Equal(t, 0, updated.UnpaidStreak)
	assert.Equal(t, 0, updated.ProbeFailCount)
	assert.Len(t, updated.Methods, 2)

	// Historical order received pre-edit snapshots and no longer matches the new channel identity.
	var reloadedOrder model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_OLD_1").First(&reloadedOrder).Error)
	assert.Equal(t, "OldGateway", reloadedOrder.ChannelName)
	assert.Equal(t, "1001", reloadedOrder.ProviderMerchantId)
	assert.Equal(t, "https://old.epay.example", reloadedOrder.CheckoutGateway)
	assert.False(t, model.AdtyEpayOrderMatchesChannelMerchantGateway(&reloadedOrder, updated))
	assert.False(t, model.AdtyEpayOrderMatchesChannelIdentity(&reloadedOrder, updated))

	// Revoke credentials, then re-edit with new MD5 credentials -> restores to disabled.
	recRevoke := httptest.NewRecorder()
	cRevoke, _ := gin.CreateTestContext(recRevoke)
	cRevoke.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(ch.Id)+"/revoke", nil)
	cRevoke.Params = gin.Params{{Key: "id", Value: strconv.Itoa(ch.Id)}}
	rootAuth.apply(cRevoke, rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(ch.Id, "revoke")))
	RevokeAdtyEpayChannel(cRevoke)
	require.Contains(t, recRevoke.Body.String(), `"success":true`)

	revokedCh, err := model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusRevoked, revokedCh.Status)

	restorePayload, err := common.Marshal(map[string]any{
		"name":         "RestoredMD5",
		"gateway_url":  "https://restored.epay.example",
		"merchant_id":  "3003",
		"sign_type":    "MD5",
		"merchant_key": "restored-secret",
		"priority":     1,
		"weight":       1,
		"order_mode":   "api",
		"probe_mode":   "off",
		"methods": []map[string]any{
			{"method": "alipay", "type_code": "alipay", "enabled": true},
		},
	})
	require.NoError(t, err)
	recRestore := httptest.NewRecorder()
	cRestore, _ := gin.CreateTestContext(recRestore)
	cRestore.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/epay/channels/"+strconv.Itoa(ch.Id), bytes.NewReader(restorePayload))
	cRestore.Params = gin.Params{{Key: "id", Value: strconv.Itoa(ch.Id)}}
	rootAuth.apply(cRestore, rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(ch.Id, "update")))
	UpdateAdtyEpayChannel(cRestore)
	require.Contains(t, recRestore.Body.String(), `"success":true`, recRestore.Body.String())

	restoredCh, err := model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusDisabled, restoredCh.Status)
	assert.Equal(t, model.AdtyEpaySignTypeMD5, restoredCh.SignType)
	assert.True(t, restoredCh.HasCredentials())
}

func TestEpayAdminDeleteChannelWithOrdersAndSafeSceneCleanup(t *testing.T) {
	db := setupEpayAdminTestDB(t)
	rootAuth := seedEpayAdminRootAuth(t, db)

	chA := &model.AdtyEpayChannel{
		Name:        "Futong",
		GatewayURL:  "https://a.epay.example",
		MerchantId:  "1001",
		MerchantKey: "secret-a",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusDisabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	chB := &model.AdtyEpayChannel{
		Name:        "Backup",
		GatewayURL:  "https://b.epay.example",
		MerchantId:  "1002",
		MerchantKey: "secret-b",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusEnabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(chA, model.AdtyEpayChannelSaveOptions{}))
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(chB, model.AdtyEpayChannelSaveOptions{}))

	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo:            "EPY_DEL_1",
		UserId:             10,
		Provider:           model.PaymentProviderAdtyEpay,
		Method:             "alipay",
		ChannelId:          chA.Id,
		ChannelName:        chA.Name,
		ProviderMerchantId: chA.MerchantId,
		CheckoutGateway:    chA.GatewayURL,
	}).Error)

	scenes := []model.AdtyPaymentScene{
		{
			Key: "multi_channel", Name: "Multi Channel", Business: model.AdtyBusinessWalletTopup, Enabled: true,
			Providers: []string{model.PaymentProviderAdtyEpay}, ChannelIDs: []int{chA.Id, chB.Id}, SiteScope: "all",
		},
		{
			Key: "sole_multi_provider", Name: "Sole Multi Provider", Business: model.AdtyBusinessWalletTopup, Enabled: true,
			Providers: []string{model.PaymentProviderAdtyEpay, model.PaymentProviderAdtyBEpusdt}, ChannelIDs: []int{chA.Id}, SiteScope: "all",
		},
		{
			Key: "sole_epay_only", Name: "Sole Epay Only", Business: model.AdtyBusinessWalletTopup, Enabled: true,
			Providers: []string{model.PaymentProviderAdtyEpay}, ChannelIDs: []int{chA.Id}, SiteScope: "all",
		},
	}
	rawScenes, err := common.Marshal(scenes)
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{ID: 1, Version: 1, Payload: string(rawScenes)}))

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodDelete, "/api/adty/admin/epay/channels/"+strconv.Itoa(chA.Id), nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(chA.Id)}}
	rootAuth.apply(c, rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(chA.Id, "delete")))
	DeleteAdtyEpayChannel(c)
	require.Contains(t, rec.Body.String(), `"success":true`, rec.Body.String())

	var delResp struct {
		Success bool                              `json:"success"`
		Data    model.AdtyEpayChannelDeleteResult `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &delResp))
	assert.Equal(t, 3, delResp.Data.UpdatedScenes)
	assert.Equal(t, 1, delResp.Data.DisabledScenes)

	// Channel A is deleted; historical order preserves channel_name snapshot.
	_, err = model.GetAdtyEpayChannel(chA.Id)
	assert.ErrorIs(t, err, model.ErrAdtyEpayChannelNotFound)

	var order model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_DEL_1").First(&order).Error)
	assert.Equal(t, "Futong", order.ChannelName)

	// Payment scenes updated safely without widening restricted scenes.
	cfg, err := model.GetAdtyPaymentSceneConfig(db, false)
	require.NoError(t, err)
	var updatedScenes []model.AdtyPaymentScene
	require.NoError(t, common.UnmarshalJsonStr(cfg.Payload, &updatedScenes))
	require.Len(t, updatedScenes, 3)

	assert.Equal(t, []int{chB.Id}, updatedScenes[0].ChannelIDs)
	assert.True(t, updatedScenes[0].Enabled)

	assert.Equal(t, []string{model.PaymentProviderAdtyBEpusdt}, updatedScenes[1].Providers)
	assert.Empty(t, updatedScenes[1].ChannelIDs)
	assert.True(t, updatedScenes[1].Enabled)

	assert.False(t, updatedScenes[2].Enabled)
	assert.Empty(t, updatedScenes[2].ChannelIDs)
}

func TestEpayAdminReplaceChannelNewAndExisting(t *testing.T) {
	db := setupEpayAdminTestDB(t)
	rootAuth := seedEpayAdminRootAuth(t, db)

	chOld := &model.AdtyEpayChannel{
		Name:        "OldCh",
		GatewayURL:  "https://old.epay.example",
		MerchantId:  "1001",
		MerchantKey: "secret-old",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusEnabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	chExisting := &model.AdtyEpayChannel{
		Name:        "StandbyCh",
		GatewayURL:  "https://standby.epay.example",
		MerchantId:  "1009",
		MerchantKey: "secret-standby",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusDisabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(chOld, model.AdtyEpayChannelSaveOptions{}))
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(chExisting, model.AdtyEpayChannelSaveOptions{}))

	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo:            "EPY_REP_1",
		UserId:             11,
		Provider:           model.PaymentProviderAdtyEpay,
		Method:             "alipay",
		ChannelId:          chOld.Id,
		ChannelName:        chOld.Name,
		ProviderMerchantId: chOld.MerchantId,
		CheckoutGateway:    chOld.GatewayURL,
	}).Error)

	rawScenes, err := common.Marshal([]model.AdtyPaymentScene{{
		Key: "wallet_topup", Name: "Wallet", Business: model.AdtyBusinessWalletTopup, Enabled: true,
		Providers: []string{model.PaymentProviderAdtyEpay}, ChannelIDs: []int{chOld.Id}, SiteScope: "all",
	}})
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{ID: 1, Version: 1, Payload: string(rawScenes)}))

	// 1. Replace OldCh with a brand-new channel, keeping OldCh disabled.
	body1, err := common.Marshal(map[string]any{
		"enable_target": true,
		"delete_old":    false,
		"new_channel": map[string]any{
			"name":         "FreshCh",
			"gateway_url":  "https://fresh.epay.example",
			"merchant_id":  "2001",
			"sign_type":    "MD5",
			"merchant_key": "secret-fresh",
			"priority":     10,
			"weight":       2,
			"order_mode":   "api",
			"probe_mode":   "off",
			"methods": []map[string]any{
				{"method": "alipay", "type_code": "alipay", "enabled": true},
			},
		},
	})
	require.NoError(t, err)
	rec1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(rec1)
	c1.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(chOld.Id)+"/replace", bytes.NewReader(body1))
	c1.Params = gin.Params{{Key: "id", Value: strconv.Itoa(chOld.Id)}}
	rootAuth.apply(c1, rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(chOld.Id, "replace")))
	ReplaceAdtyEpayChannel(c1)
	require.Contains(t, rec1.Body.String(), `"success":true`, rec1.Body.String())

	var rep1 struct {
		Success bool                               `json:"success"`
		Data    model.AdtyEpayChannelReplaceResult `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec1.Body.Bytes(), &rep1))
	assert.Equal(t, chOld.Id, rep1.Data.OldID)
	assert.Greater(t, rep1.Data.NewID, 0)
	assert.Equal(t, "FreshCh", rep1.Data.NewName)
	assert.Equal(t, 1, rep1.Data.UpdatedScenes)
	assert.False(t, rep1.Data.DeletedOld)

	oldAfter, err := model.GetAdtyEpayChannel(chOld.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusDisabled, oldAfter.Status)

	freshAfter, err := model.GetAdtyEpayChannel(rep1.Data.NewID)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusEnabled, freshAfter.Status)

	// 2. Replace FreshCh with existing StandbyCh and delete FreshCh.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo:            "EPY_REP_2",
		UserId:             12,
		Provider:           model.PaymentProviderAdtyEpay,
		Method:             "alipay",
		ChannelId:          rep1.Data.NewID,
		ChannelName:        "FreshCh",
		ProviderMerchantId: "2001",
		CheckoutGateway:    "https://fresh.epay.example",
	}).Error)

	body2, err := common.Marshal(map[string]any{
		"target_channel_id": chExisting.Id,
		"enable_target":     true,
		"delete_old":        true,
	})
	require.NoError(t, err)
	rec2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(rec2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(rep1.Data.NewID)+"/replace", bytes.NewReader(body2))
	c2.Params = gin.Params{{Key: "id", Value: strconv.Itoa(rep1.Data.NewID)}}
	rootAuth.apply(c2, rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(rep1.Data.NewID, "replace")))
	ReplaceAdtyEpayChannel(c2)
	require.Contains(t, rec2.Body.String(), `"success":true`, rec2.Body.String())

	_, err = model.GetAdtyEpayChannel(rep1.Data.NewID)
	assert.ErrorIs(t, err, model.ErrAdtyEpayChannelNotFound)

	standbyAfter, err := model.GetAdtyEpayChannel(chExisting.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusEnabled, standbyAfter.Status)

	cfg, err := model.GetAdtyPaymentSceneConfig(db, false)
	require.NoError(t, err)
	var scenes []model.AdtyPaymentScene
	require.NoError(t, common.UnmarshalJsonStr(cfg.Payload, &scenes))
	assert.Equal(t, []int{chExisting.Id}, scenes[0].ChannelIDs)

	var order2 model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_REP_2").First(&order2).Error)
	assert.Equal(t, "FreshCh", order2.ChannelName)

	// 3. Reject self-replacement.
	bodySelf, err := common.Marshal(map[string]any{
		"target_channel_id": chExisting.Id,
		"enable_target":     true,
		"delete_old":        false,
	})
	require.NoError(t, err)
	recSelf := httptest.NewRecorder()
	cSelf, _ := gin.CreateTestContext(recSelf)
	cSelf.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(chExisting.Id)+"/replace", bytes.NewReader(bodySelf))
	cSelf.Params = gin.Params{{Key: "id", Value: strconv.Itoa(chExisting.Id)}}
	rootAuth.apply(cSelf, rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(chExisting.Id, "replace")))
	ReplaceAdtyEpayChannel(cSelf)
	assert.Contains(t, recSelf.Body.String(), `"success":false`)
}

func TestSaveAdtyEpayChannelWithOptionsUnifiedKeepSemantics(t *testing.T) {
	setupEpayAdminTestDB(t)
	privPEM, pubPEM := generateTestRSAKeyPairPEM(t)

	rsaCh := &model.AdtyEpayChannel{
		Name: "RSA-Keep", GatewayURL: "https://rsa.epay.example", MerchantId: "1001",
		SignType: model.AdtyEpaySignTypeRSA, MerchantPrivateKey: privPEM, PlatformPublicKey: pubPEM,
		OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusDisabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(rsaCh, model.AdtyEpayChannelSaveOptions{}))

	// C-P2-06: Explicit KeepMerchantPrivateKey=false with blank private key must fail (consistent with MD5).
	noKeep := *rsaCh
	noKeep.MerchantPrivateKey = ""
	noKeep.PlatformPublicKey = ""
	err := model.SaveAdtyEpayChannelWithOptions(&noKeep, model.AdtyEpayChannelSaveOptions{
		KeepMerchantPrivateKey: false,
		KeepPlatformPublicKey:  true,
	})
	require.Error(t, err)

	// Explicit KeepMerchantPrivateKey=true & KeepPlatformPublicKey=true preserves both keys.
	keepBoth := *rsaCh
	keepBoth.Name = "RSA-Keep-Renamed"
	keepBoth.MerchantPrivateKey = ""
	keepBoth.PlatformPublicKey = ""
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(&keepBoth, model.AdtyEpayChannelSaveOptions{
		KeepMerchantPrivateKey: true,
		KeepPlatformPublicKey:  true,
	}))
	reloaded, err := model.GetAdtyEpayChannel(rsaCh.Id)
	require.NoError(t, err)
	assert.Equal(t, "RSA-Keep-Renamed", reloaded.Name)
	assert.Equal(t, privPEM, reloaded.MerchantPrivateKey)
	assert.Equal(t, pubPEM, reloaded.PlatformPublicKey)
}

func TestTestAdtyEpayChannelAllowsSubmitMode(t *testing.T) {
	setupEpayAdminTestDB(t)
	ch := &model.AdtyEpayChannel{
		Name: "SubmitCh", GatewayURL: "https://127.0.0.1:1", MerchantId: "1001", MerchantKey: "secret",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeSubmit,
		ProbeMode: "off", Status: model.AdtyEpayStatusDisabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(ch.Id)+"/test", nil)
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(ch.Id)}}
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	TestAdtyEpayChannel(c)

	// C-P2-04: Submit-mode channel is no longer rejected upfront; it executes probe and returns per-method results.
	require.Contains(t, rec.Body.String(), `"success":true`, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "Only channels that order through the API can be tested")
	var resp struct {
		Success bool                 `json:"success"`
		Data    []adtyEpayTestResult `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Data, 1)
	assert.Equal(t, "alipay", resp.Data[0].Method)
	assert.False(t, resp.Data[0].Disabled, "submit probe failure must never auto-disable payment method")
}

func TestEpayChannelWriteAndPaymentSceneUpdateRequireRootStepUp(t *testing.T) {
	db := setupEpayAdminTestDB(t)
	rootAuth := seedEpayAdminRootAuth(t, db)

	ch := &model.AdtyEpayChannel{
		Name:        "StepUpCh",
		GatewayURL:  "https://pay.example.com",
		MerchantId:  "1001",
		MerchantKey: "sec-stepup",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusDisabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))
	standby := &model.AdtyEpayChannel{
		Name:        "StepUpStandby",
		GatewayURL:  "https://standby.example.com",
		MerchantId:  "1002",
		MerchantKey: "sec-standby",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusDisabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(standby, model.AdtyEpayChannelSaveOptions{}))

	scenesRaw, err := common.Marshal([]model.AdtyPaymentScene{{
		Key: "wallet_topup", Name: "Wallet", Business: model.AdtyBusinessWalletTopup, Enabled: true,
		Providers: []string{model.PaymentProviderAdtyEpay}, SiteScope: "all",
	}})
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{
		ID: 1, Version: 1, Payload: string(scenesRaw),
	}))

	channelBody := `{"name":"NewCh","gateway_url":"https://new.example.com","merchant_id":"2001","merchant_key":"secret","sign_type":"MD5","order_mode":"api","probe_mode":"off","methods":[{"method":"alipay","type_code":"alipay","enabled":true}]}`
	replaceBody := `{"target_channel_id":` + strconv.Itoa(standby.Id) + `,"enable_target":false,"delete_old":false}`
	statusBody := `{"status":"enabled"}`
	sceneBody := `{"expected_version":1,"scenes":[{"key":"wallet_topup","name":"Wallet Updated","business":"wallet_topup","enabled":true,"providers":["adty_epay"],"site_scope":"all"}]}`

	missingCases := []struct {
		name    string
		method  string
		path    string
		body    string
		idParam int
		handler gin.HandlerFunc
	}{
		{name: "create_channel", method: http.MethodPost, path: "/api/adty/admin/epay/channels", body: channelBody, handler: CreateAdtyEpayChannel},
		{name: "update_channel", method: http.MethodPut, path: "/api/adty/admin/epay/channels/" + strconv.Itoa(ch.Id), body: channelBody, idParam: ch.Id, handler: UpdateAdtyEpayChannel},
		{name: "delete_channel", method: http.MethodDelete, path: "/api/adty/admin/epay/channels/" + strconv.Itoa(ch.Id), idParam: ch.Id, handler: DeleteAdtyEpayChannel},
		{name: "replace_channel", method: http.MethodPost, path: "/api/adty/admin/epay/channels/" + strconv.Itoa(ch.Id) + "/replace", body: replaceBody, idParam: ch.Id, handler: ReplaceAdtyEpayChannel},
		{name: "revoke_channel", method: http.MethodPost, path: "/api/adty/admin/epay/channels/" + strconv.Itoa(ch.Id) + "/revoke", idParam: ch.Id, handler: RevokeAdtyEpayChannel},
		{name: "status_channel", method: http.MethodPost, path: "/api/adty/admin/epay/channels/" + strconv.Itoa(ch.Id) + "/status", body: statusBody, idParam: ch.Id, handler: SetAdtyEpayChannelStatus},
		{name: "put_payment_scenes", method: http.MethodPut, path: "/api/adty/admin/payment-scenes", body: sceneBody, handler: PutAdtyPaymentScenes},
	}

	for _, tc := range missingCases {
		t.Run("missing_proof_"+tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.idParam > 0 {
				c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(tc.idParam)}}
			}
			rootAuth.apply(c, "")
			tc.handler(c)

			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			var resp struct {
				Success bool   `json:"success"`
				Code    string `json:"code"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
			assert.False(t, resp.Success)
			assert.Equal(t, "SECURITY_PROOF_REQUIRED", resp.Code)
		})
	}

	// Verify channel and scene remained completely untouched by unverified calls.
	unchangedCh, err := model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, "StepUpCh", unchangedCh.Name)
	assert.Equal(t, model.AdtyEpayStatusDisabled, unchangedCh.Status)
	cfg, err := model.GetAdtyPaymentSceneConfig(db, false)
	require.NoError(t, err)
	assert.Equal(t, int64(1), cfg.Version)

	// Mismatched scope/context proof must be rejected with 403.
	t.Run("mismatched_action_proof_rejected", func(t *testing.T) {
		wrongProof := rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(ch.Id, "update"))
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(ch.Id)+"/status", strings.NewReader(statusBody))
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(ch.Id)}}
		rootAuth.apply(c, wrongProof)
		SetAdtyEpayChannelStatus(c)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Contains(t, rec.Body.String(), "SECURITY_PROOF_SCOPE_MISMATCH")
	})

	// Valid proofs succeed for CreateAdtyEpayChannel and PutAdtyPaymentScenes, and are single-use.
	t.Run("valid_proof_create_and_scene_update", func(t *testing.T) {
		createProof := rootAuth.issueProof(t, service.AdtyEpayChannelWriteOperation(0, "create"))
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels", strings.NewReader(channelBody))
		rootAuth.apply(c, createProof)
		CreateAdtyEpayChannel(c)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"success":true`)

		// Replay of consumed create proof is rejected.
		recReplay := httptest.NewRecorder()
		cReplay, _ := gin.CreateTestContext(recReplay)
		cReplay.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels", strings.NewReader(channelBody))
		rootAuth.apply(cReplay, createProof)
		CreateAdtyEpayChannel(cReplay)
		assert.Equal(t, http.StatusForbidden, recReplay.Code)
		assert.Contains(t, recReplay.Body.String(), "SECURITY_PROOF_CONSUMED")

		// PutAdtyPaymentScenes succeeds with matching expected_version proof.
		sceneProof := rootAuth.issueProof(t, service.AdtyPaymentSceneUpdateOperation(1))
		recScene := httptest.NewRecorder()
		cScene, _ := gin.CreateTestContext(recScene)
		cScene.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/payment-scenes", strings.NewReader(sceneBody))
		rootAuth.apply(cScene, sceneProof)
		PutAdtyPaymentScenes(cScene)
		assert.Equal(t, http.StatusOK, recScene.Code, recScene.Body.String())
		assert.Contains(t, recScene.Body.String(), `"success":true`)
		updatedCfg, err := model.GetAdtyPaymentSceneConfig(db, false)
		require.NoError(t, err)
		assert.Equal(t, int64(2), updatedCfg.Version)
	})
}
