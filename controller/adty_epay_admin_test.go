package controller

import (
	"bytes"
	"context"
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
	"github.com/QuantumNous/new-api/constant"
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
	assert.Equal(t, int64(2), updated.ConfigVersion)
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

func TestPG18EpayAdminMutationSharesAuditIntentTransaction(t *testing.T) {
	for _, operation := range []string{"create", "update", "delete", "replace", "replace_new", "replace_disable", "status", "revoke"} {
		for _, failIntent := range []bool{true, false} {
			t.Run(operation+"/fail_intent_"+strconv.FormatBool(failIntent), func(t *testing.T) {
				t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
				db := setupTopUpAdminTestDB(t, true)
				require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AdtyPaymentSceneConfig{}))
				auth := seedEpayAdminRootAuth(t, db)
				channel := &model.AdtyEpayChannel{
					Name: "audit original", GatewayURL: "https://audit.example.com", MerchantId: "1001",
					MerchantKey: "audit-original-secret", SignType: model.AdtyEpaySignTypeMD5,
					Status: model.AdtyEpayStatusEnabled, OrderMode: model.AdtyEpayOrderModeAPI,
					Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", Enabled: true}},
				}
				if operation == "revoke" {
					channel.SignType, channel.MerchantKey = model.AdtyEpaySignTypeRSA, ""
					channel.MerchantPrivateKey, channel.PlatformPublicKey = generateTestRSAKeyPairPEM(t)
				}
				require.NoError(t, model.SaveAdtyEpayChannelWithOptions(channel, model.AdtyEpayChannelSaveOptions{}))
				target := &model.AdtyEpayChannel{
					Name: "audit replacement", GatewayURL: "https://target.example.com", MerchantId: "1002",
					MerchantKey: "audit-target-secret", SignType: model.AdtyEpaySignTypeMD5,
					Status: model.AdtyEpayStatusDisabled, OrderMode: model.AdtyEpayOrderModeAPI,
					Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", Enabled: true}},
				}
				require.NoError(t, model.SaveAdtyEpayChannelWithOptions(target, model.AdtyEpayChannelSaveOptions{}))
				before, err := model.GetAdtyEpayChannel(channel.Id)
				require.NoError(t, err)
				targetBefore, err := model.GetAdtyEpayChannel(target.Id)
				require.NoError(t, err)
				scenePayload, err := common.Marshal([]model.AdtyPaymentScene{{
					Key: "wallet_topup", Name: "Wallet", Business: model.AdtyBusinessWalletTopup, Enabled: true,
					Providers: []string{model.PaymentProviderAdtyEpay}, SiteScope: "all", ChannelIDs: []int{channel.Id},
				}})
				require.NoError(t, err)
				require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{ID: 1, Version: 1, Payload: string(scenePayload)}))
				order := model.PaymentOrder{TradeNo: "audit-pending", UserId: auth.user.Id, Provider: model.PaymentProviderAdtyEpay,
					ChannelId: channel.Id, ChannelName: channel.Name, Status: common.TopUpStatusPending}
				require.NoError(t, db.Create(&order).Error)
				require.NoError(t, db.First(&order, order.Id).Error)

				channelBody := `{"name":"audit saved","gateway_url":"https://saved.example.com","merchant_id":"2001","merchant_key":"audit-new-secret","sign_type":"MD5","order_mode":"api","probe_mode":"off","methods":[{"method":"alipay","enabled":true}]}`
				id := channel.Id
				method, path, body := http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(id), ""
				var handler gin.HandlerFunc
				action := operation
				op := service.AdtyEpayChannelWriteOperation(id, action)
				switch operation {
				case "create":
					id, path, body, handler = 0, "/api/adty/admin/epay/channels", channelBody, CreateAdtyEpayChannel
					op = service.AdtyEpayChannelWriteOperation(0, "create")
				case "update":
					method, body, handler = http.MethodPut, channelBody, UpdateAdtyEpayChannel
				case "delete":
					method, handler = http.MethodDelete, DeleteAdtyEpayChannel
				case "replace", "replace_new", "replace_disable":
					action, path, handler = "replace", path+"/replace", ReplaceAdtyEpayChannel
					op = service.AdtyEpayChannelWriteOperation(id, "replace")
					body = `{"target_channel_id":` + strconv.Itoa(target.Id) + `,"delete_old":true,"enable_target":true}`
					if operation == "replace_new" {
						body = `{"new_channel":` + channelBody + `,"delete_old":true,"enable_target":true}`
					} else if operation == "replace_disable" {
						body = `{"target_channel_id":` + strconv.Itoa(target.Id) + `,"delete_old":false,"enable_target":false}`
					}
				case "status":
					path, body, handler = path+"/status", `{"status":"maintenance"}`, SetAdtyEpayChannelStatus
					op = service.AdtyEpayChannelStatusOperation(id, model.AdtyEpayStatusMaintenance)
				case "revoke":
					path, handler = path+"/revoke", RevokeAdtyEpayChannel
				}
				proof := auth.issueProof(t, op)
				if operation == "update" && !failIntent {
					// Commit a competing edit after the controller's unlocked read.
					// The audit must describe the later row acquired by the model lock.
					changed := false
					const raceCallback = "test:epay_edit_before_lock"
					require.NoError(t, db.Callback().Query().After("gorm:after_query").Register(raceCallback, func(tx *gorm.DB) {
						if changed || tx.Statement.Table != "adty_epay_channels" || tx.Statement.Clauses["FOR"].Name != "" {
							return
						}
						changed = true
						require.NoError(t, db.Model(&model.AdtyEpayChannel{}).Where("id = ?", channel.Id).Updates(map[string]any{
							"name": "audit concurrent edit", "status": "maintenance", "status_reason": "manual",
							"config_version": 7, "merchant_key": "audit-new-secret",
						}).Error)
					}))
					t.Cleanup(func() { db.Callback().Query().Remove(raceCallback) })
				}
				const callback = "test:epay_audit_failure"
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if (failIntent && tx.Statement.Table == "audit_intents") || (!failIntent && tx.Statement.Table == "audit_logs") {
						tx.AddError(errors.New("injected audit storage failure"))
					}
				}))
				t.Cleanup(func() { db.Callback().Create().Remove(callback) })
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
				if id > 0 {
					c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(id)}}
				}
				auth.apply(c, proof)
				handler(c)
				var response struct {
					Success bool `json:"success"`
					Data    struct {
						ID int `json:"id"`
					} `json:"data"`
				}
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
				var intents []model.AuditIntent
				require.NoError(t, db.Find(&intents).Error)
				var channels []model.AdtyEpayChannel
				require.NoError(t, db.Order("id").Find(&channels).Error)
				cfg, err := model.GetAdtyPaymentSceneConfig(db, false)
				require.NoError(t, err)
				var savedOrder model.PaymentOrder
				require.NoError(t, db.First(&savedOrder, order.Id).Error)
				assert.Equal(t, order, savedOrder, "channel management preserves frozen order facts")
				if failIntent {
					assert.False(t, response.Success, "audit failure must reject the mutation: %s", rec.Body.String())
					assert.Empty(t, intents)
					assert.Equal(t, []model.AdtyEpayChannel{*before, *targetBefore}, channels, "channel writes must roll back")
					assert.Equal(t, int64(1), cfg.Version)
					assert.JSONEq(t, string(scenePayload), cfg.Payload, "scene migration must roll back")
					var orphanCount int64
					require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Count(&orphanCount).Error)
					assert.Zero(t, orphanCount, "orphan evidence must share the rollback")
					assert.False(t, common.GetContextKeyBool(c, constant.ContextKeyAuditLogged))
					return
				}
				require.True(t, response.Success, rec.Body.String())
				require.Len(t, intents, 1, "one durable event per management operation")
				assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyAuditLogged), "durable evidence suppresses fallback events even during a log outage")
				assert.Zero(t, intents[0].DeliveredAt)
				assert.Positive(t, intents[0].Attempts)
				assert.Equal(t, "log_store_write_failed", intents[0].LastErrorCategory)
				var event model.AuditLog
				require.NoError(t, common.UnmarshalJsonStr(intents[0].Payload, &event))
				assert.Equal(t, "adty.epay_channel."+action, event.Action)
				assert.Equal(t, "adty.epay_channel", event.ObjectType)
				if id == 0 {
					id = response.Data.ID
				}
				assert.Equal(t, strconv.Itoa(id), event.ObjectId)
				assert.Equal(t, auth.user.Id, event.UserId)
				assert.Equal(t, intents[0].EventID, event.EventId)
				for _, secret := range []string{"audit-original-secret", "audit-target-secret", "audit-new-secret", "merchant_key", "merchant_private_key", "platform_public_key", "BEGIN PRIVATE KEY", "BEGIN PUBLIC KEY"} {
					assert.NotContains(t, intents[0].Payload, secret)
				}
				var prior, after map[string]any
				if action != "create" {
					require.NoError(t, common.UnmarshalJsonStr(event.BeforeValue, &prior))
					if action == "update" {
						assert.Equal(t, "audit concurrent edit", prior["name"])
						assert.Equal(t, "maintenance", prior["status"])
						assert.Equal(t, float64(7), prior["config_version"])
					} else {
						assert.Equal(t, "audit original", prior["name"])
						assert.Equal(t, "enabled", prior["status"])
					}
				}
				if action != "delete" {
					require.NoError(t, common.UnmarshalJsonStr(event.AfterValue, &after))
				}
				switch action {
				case "create", "update":
					assert.Equal(t, "audit saved", after["name"])
					assert.Equal(t, float64(id), after["id"])
					saved, err := model.GetAdtyEpayChannel(id)
					require.NoError(t, err)
					assert.Equal(t, "audit saved", saved.Name)
					assert.Equal(t, after["status"], saved.Status)
					if action == "update" {
						assert.Equal(t, "maintenance", after["status"])
						assert.Equal(t, float64(8), after["config_version"])
						var keyChanged bool
						encoded, err := common.Marshal(event.Other.Op.Params["key_changed"])
						require.NoError(t, err)
						require.NoError(t, common.Unmarshal(encoded, &keyChanged))
						assert.False(t, keyChanged, "credential comparison uses the locked row")
					}
				case "delete":
					assert.Empty(t, event.AfterValue)
					require.Len(t, channels, 1)
					assert.Equal(t, target.Id, channels[0].Id)
					var scenes []model.AdtyPaymentScene
					require.NoError(t, common.UnmarshalJsonStr(cfg.Payload, &scenes))
					require.Len(t, scenes, 1)
					assert.False(t, scenes[0].Enabled)
				case "replace":
					assert.Equal(t, operation != "replace_disable", after["deleted_old"])
					assert.Equal(t, float64(1), after["updated_scenes"])
					assert.Equal(t, int64(2), cfg.Version)
					replacement := after["target"].(map[string]any)
					replacementID := int(replacement["id"].(float64))
					saved, err := model.GetAdtyEpayChannel(replacementID)
					require.NoError(t, err)
					wantStatus := "enabled"
					if operation == "replace_disable" {
						wantStatus = "disabled"
						old, err := model.GetAdtyEpayChannel(channel.Id)
						require.NoError(t, err)
						assert.Equal(t, "disabled", old.Status)
						assert.Equal(t, "manual", old.StatusReason)
						oldAfter := after["old_channel"].(map[string]any)
						assert.Equal(t, "disabled", oldAfter["status"])
						assert.Equal(t, "manual", oldAfter["status_reason"])
					} else {
						_, err = model.GetAdtyEpayChannel(channel.Id)
						assert.ErrorIs(t, err, model.ErrAdtyEpayChannelNotFound)
					}
					assert.Equal(t, wantStatus, saved.Status)
					assert.Empty(t, saved.StatusReason)
					assert.Equal(t, wantStatus, replacement["status"])
					assert.Equal(t, "", replacement["status_reason"])
					var scenes []model.AdtyPaymentScene
					require.NoError(t, common.UnmarshalJsonStr(cfg.Payload, &scenes))
					require.Len(t, scenes, 1)
					assert.Equal(t, []int{replacementID}, scenes[0].ChannelIDs)
				case "status":
					assert.Equal(t, "maintenance", after["status"])
					assert.Equal(t, "manual", after["status_reason"])
					assert.Equal(t, "maintenance", channels[0].Status)
				case "revoke":
					assert.Equal(t, "revoked", after["status"])
					assert.Equal(t, false, after["credential_present"])
					assert.Equal(t, "RSA", prior["sign_type"])
					assert.Equal(t, "revoked", channels[0].Status)
					assert.Empty(t, channels[0].MerchantPrivateKey)
					assert.Empty(t, channels[0].PlatformPublicKey)
				}
				require.NoError(t, db.Callback().Create().Remove(callback))
				require.NoError(t, model.DeliverAuditIntent(context.Background(), event.EventId))
				require.NoError(t, model.DeliverAuditIntent(context.Background(), event.EventId))
				var logs []model.AuditLog
				require.NoError(t, db.Find(&logs).Error)
				require.Len(t, logs, 1, "retry must deliver the same event once")
				assert.Equal(t, event.EventId, logs[0].EventId)
				assert.Equal(t, event.BeforeValue, logs[0].BeforeValue)
				assert.Equal(t, event.AfterValue, logs[0].AfterValue)
			})
		}
	}
}

func TestPG18EpayChannelTestPersistsMethodResultsWithAudit(t *testing.T) {
	for _, scenario := range []string{"intent_failure", "log_outage", "changed_version", "changed_status", "changed_order_mode", "no_changes"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
			db := setupTopUpAdminTestDB(t, true)
			auth := seedEpayAdminRootAuth(t, db)
			channel := &model.AdtyEpayChannel{
				Name: "tested channel", GatewayURL: "https://tested.example.com", MerchantId: "1001",
				MerchantKey: "tested-channel-secret", Status: model.AdtyEpayStatusDisabled,
				OrderMode: model.AdtyEpayOrderModeAPI, SignType: model.AdtyEpaySignTypeMD5,
				Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", Enabled: true}, {Method: "wxpay", Enabled: true}},
			}
			require.NoError(t, model.SaveAdtyEpayChannelWithOptions(channel, model.AdtyEpayChannelSaveOptions{}))
			before, err := model.GetAdtyEpayChannel(channel.Id)
			require.NoError(t, err)
			const callback = "test:epay_test_audit_failure"
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				if (scenario == "intent_failure" && tx.Statement.Table == "audit_intents") || (scenario == "log_outage" && tx.Statement.Table == "audit_logs") {
					tx.AddError(errors.New("injected channel test audit failure"))
				}
			}))
			t.Cleanup(func() { db.Callback().Create().Remove(callback) })
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/epay/channels/"+strconv.Itoa(channel.Id)+"/test", nil)
			c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(channel.Id)}}
			auth.apply(c, "")
			calls := 0
			// Replace only the external request. Production still routes every
			// response through service.CreateAdtyEpayOrder's trust checks.
			testAdtyEpayChannel(c, func(_ context.Context, _ *model.AdtyEpayChannel, method *model.AdtyEpayChannelMethod, _ service.AdtyEpayCreateRequest) (*service.AdtyEpayCreateResult, error) {
				calls++
				if calls == 1 {
					// This statement would block if a DB transaction held the only
					// connection while waiting for the external gateway.
					if scenario == "changed_version" {
						require.NoError(t, db.Model(&model.AdtyEpayChannel{}).Where("id = ?", channel.Id).Update("config_version", 2).Error)
					} else if scenario == "changed_status" {
						require.NoError(t, db.Model(&model.AdtyEpayChannel{}).Where("id = ?", channel.Id).Update("status", model.AdtyEpayStatusMaintenance).Error)
					} else if scenario == "changed_order_mode" {
						updated, err := model.GetAdtyEpayChannel(channel.Id)
						require.NoError(t, err)
						updated.OrderMode = model.AdtyEpayOrderModeSubmit
						require.NoError(t, model.SaveAdtyEpayChannelWithOptions(updated, model.AdtyEpayChannelSaveOptions{}))
						require.Equal(t, before.ConfigVersion, updated.ConfigVersion, "order mode is not a payment verification identity")
					}
				}
				if scenario == "no_changes" {
					return nil, service.ErrInvalidEpaySignature
				}
				if method.Method == "alipay" {
					return nil, errors.New("payment method not supported")
				}
				return &service.AdtyEpayCreateResult{Mode: "qrcode", QRCode: "https://payment.example.com/qr"}, nil
			})
			require.Equal(t, 2, calls)
			var response struct {
				Success bool                 `json:"success"`
				Data    []adtyEpayTestResult `json:"data"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
			saved, err := model.GetAdtyEpayChannel(channel.Id)
			require.NoError(t, err)
			var intents []model.AuditIntent
			require.NoError(t, db.Find(&intents).Error)
			if scenario == "intent_failure" || scenario == "changed_version" || scenario == "changed_status" || scenario == "changed_order_mode" {
				assert.False(t, response.Success, rec.Body.String())
				assert.Empty(t, response.Data, "uncommitted disables must not be reported as persisted")
				assert.Equal(t, before.Methods, saved.Methods)
				assert.Empty(t, intents)
				if scenario != "intent_failure" {
					assert.Contains(t, rec.Body.String(), "Channel configuration changed, please retry")
				}
				if scenario == "changed_order_mode" {
					assert.Equal(t, model.AdtyEpayOrderModeSubmit, saved.OrderMode)
				}
				return
			}
			require.True(t, response.Success, rec.Body.String())
			require.Len(t, response.Data, 2)
			require.Len(t, intents, 1)
			var event model.AuditLog
			require.NoError(t, common.UnmarshalJsonStr(intents[0].Payload, &event))
			assert.Equal(t, "adty.epay_channel.test", event.Action)
			assert.Equal(t, strconv.Itoa(channel.Id), event.ObjectId)
			assert.NotContains(t, intents[0].Payload, "tested-channel-secret")
			var prior, after struct {
				Methods []model.AdtyEpayChannelMethod `json:"methods"`
			}
			require.NoError(t, common.UnmarshalJsonStr(event.BeforeValue, &prior))
			require.NoError(t, common.UnmarshalJsonStr(event.AfterValue, &after))
			assert.Equal(t, before.Methods, model.AdtyJSONSlice[model.AdtyEpayChannelMethod](prior.Methods))
			assert.Equal(t, saved.Methods, model.AdtyJSONSlice[model.AdtyEpayChannelMethod](after.Methods))
			if scenario == "log_outage" {
				assert.True(t, response.Data[0].Disabled)
				assert.False(t, saved.Methods[0].Enabled)
				assert.Equal(t, "qrcode", saved.Methods[1].ReturnType)
				assert.Zero(t, intents[0].DeliveredAt)
				assert.Equal(t, "log_store_write_failed", intents[0].LastErrorCategory)
				require.NoError(t, db.Callback().Create().Remove(callback))
				require.NoError(t, model.DeliverAuditIntent(context.Background(), event.EventId))
				require.NoError(t, model.DeliverAuditIntent(context.Background(), event.EventId))
			} else {
				assert.False(t, response.Data[0].Disabled)
				assert.Equal(t, before.Methods, saved.Methods)
			}
			var logs []model.AuditLog
			require.NoError(t, db.Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, event.EventId, logs[0].EventId)
		})
	}
}
