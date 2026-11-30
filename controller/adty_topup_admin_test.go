package controller

import (
	"bytes"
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

func setupTopUpAdminTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.TwoFA{},
		&model.PaymentOrder{},
		&model.AdtyManualRefund{},
		&model.AdtyFundBatch{},
		&model.PaymentOrphanEvent{},
		&model.PaymentOrphanReview{},
		&model.AdtyGiftFulfillment{},
		&model.AdtySite{},
		&model.ReferralCommission{},
		&model.AuditIntent{},
		&model.AuditLog{},
	))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldSecret := common.SessionSecret

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-topup-admin"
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

func TestPostAdtyGiftFulfillmentReviewStepUpAndRootEnforcement(t *testing.T) {
	db := setupTopUpAdminTestDB(t)
	now := time.Now().Unix()

	rootPassHash, err := common.HashAccountPassword("RootStepUpPass123!")
	require.NoError(t, err)
	rootUser := model.User{
		Username:    "review_root",
		Password:    rootPassHash,
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	adminUser := model.User{
		Username:    "review_admin",
		Role:        common.RoleAdminUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	buyer := model.User{
		Username:    "review_buyer",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&rootUser).Error)
	require.NoError(t, db.Create(&adminUser).Error)
	require.NoError(t, db.Create(&buyer).Error)

	rootSession := model.UserSession{
		SID:             "sess-gift-review-root",
		UserID:          rootUser.Id,
		Version:         1,
		UserAuthVersion: rootUser.AuthVersion,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     strings.Repeat("a", 64),
		LoginMethod:     "password",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	require.NoError(t, db.Create(&rootSession).Error)

	require.NoError(t, db.Create(&model.PaymentOrder{
		Business:              model.AdtyBusinessWalletTopup,
		TradeNo:               "GF-ORDER-1",
		UserId:                buyer.Id,
		Status:                common.TopUpStatusSuccess,
		Provider:              model.PaymentProviderAdtyEpay,
		Method:                "alipay",
		FaceUSD:               decimal.NewFromInt(20),
		BonusUSD:              decimal.NewFromInt(2),
		CreditQuota:           decimal.NewFromInt(22).Mul(common.QuotaPerUnitDecimal()).IntPart(),
		GiftFulfillmentStatus: model.AdtyGiftFulfillmentPendingReview,
	}).Error)

	fulfillment := model.AdtyGiftFulfillment{
		TradeNo:    "GF-ORDER-1",
		UserId:     buyer.Id,
		BonusUSD:   decimal.NewFromInt(2),
		BonusQuota: decimal.NewFromInt(2).Mul(common.QuotaPerUnitDecimal()).IntPart(),
		Status:     model.AdtyGiftFulfillmentPendingReview,
		Reason:     "flagged for review",
	}
	require.NoError(t, db.Create(&fulfillment).Error)

	newReviewRequest := func(actor model.User, sid string, body string, proofToken string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/api/adty/admin/gift-fulfillments/"+strconv.FormatInt(fulfillment.Id, 10)+"/review", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if proofToken != "" {
			req.Header.Set("X-Security-Proof", proofToken)
		}
		c.Request = req
		c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(fulfillment.Id, 10)}}
		c.Set("id", actor.Id)
		c.Set("role", actor.Role)
		if sid != "" {
			c.Set("session_id", sid)
			c.Set("auth_version", actor.AuthVersion)
			c.Set("session_version", int64(1))
		}
		PostAdtyGiftFulfillmentReview(c)
		return rec
	}

	t.Run("non_root_rejected", func(t *testing.T) {
		rec := newReviewRequest(adminUser, "", `{"action":"reject","note":"nope"}`, "")
		assert.Equal(t, http.StatusForbidden, rec.Code)

		var current model.AdtyGiftFulfillment
		require.NoError(t, db.First(&current, fulfillment.Id).Error)
		assert.Equal(t, model.AdtyGiftFulfillmentPendingReview, current.Status)
	})

	t.Run("root_without_proof_rejected", func(t *testing.T) {
		rec := newReviewRequest(rootUser, rootSession.SID, `{"action":"reject","note":"suspected abuse"}`, "")
		assert.Equal(t, http.StatusForbidden, rec.Code)

		var resp struct {
			Success bool   `json:"success"`
			Code    string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		assert.False(t, resp.Success)
		assert.Equal(t, "SECURITY_PROOF_REQUIRED", resp.Code)

		var current model.AdtyGiftFulfillment
		require.NoError(t, db.First(&current, fulfillment.Id).Error)
		assert.Equal(t, model.AdtyGiftFulfillmentPendingReview, current.Status)
	})

	rootIdentity := service.AuthIdentity{
		UserID:          rootUser.Id,
		SessionID:       rootSession.SID,
		UserAuthVersion: rootUser.AuthVersion,
		SessionVersion:  rootSession.Version,
	}

	t.Run("root_exempt_method_rejected", func(t *testing.T) {
		binding, err := service.BindVerificationOperation(service.AdtyGiftFulfillmentReviewOperation(fulfillment.Id, "reject", "suspected abuse"))
		require.NoError(t, err)
		_, err = service.CompleteSecurityVerification(rootIdentity, binding, "root_exempt")
		assert.ErrorIs(t, err, service.ErrProofMethod)
	})

	t.Run("root_with_mismatched_context_proof_rejected", func(t *testing.T) {
		wrongBinding, err := service.BindVerificationOperation(service.AdtyGiftFulfillmentReviewOperation(fulfillment.Id, "approve", ""))
		require.NoError(t, err)
		proof, err := service.CompleteSecurityVerification(rootIdentity, wrongBinding, service.VerificationMethodPassword)
		require.NoError(t, err)

		rec := newReviewRequest(rootUser, rootSession.SID, `{"action":"reject","note":"suspected abuse"}`, proof.ProofToken)
		assert.Equal(t, http.StatusForbidden, rec.Code)

		var resp struct {
			Success bool   `json:"success"`
			Code    string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		assert.False(t, resp.Success)
		assert.Equal(t, "SECURITY_PROOF_CONTEXT_MISMATCH", resp.Code)

		var current model.AdtyGiftFulfillment
		require.NoError(t, db.First(&current, fulfillment.Id).Error)
		assert.Equal(t, model.AdtyGiftFulfillmentPendingReview, current.Status)
	})

	t.Run("root_with_valid_proof_succeeds_and_proof_is_single_use", func(t *testing.T) {
		binding, err := service.BindVerificationOperation(service.AdtyGiftFulfillmentReviewOperation(fulfillment.Id, "reject", "suspected abuse"))
		require.NoError(t, err)
		proof, err := service.CompleteSecurityVerification(rootIdentity, binding, service.VerificationMethodPassword)
		require.NoError(t, err)

		rec := newReviewRequest(rootUser, rootSession.SID, `{"action":" REJECT ","note":"  suspected abuse  "}`, proof.ProofToken)
		assert.Equal(t, http.StatusOK, rec.Code)

		var resp struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		assert.True(t, resp.Success)

		var current model.AdtyGiftFulfillment
		require.NoError(t, db.First(&current, fulfillment.Id).Error)
		assert.Equal(t, model.AdtyGiftFulfillmentCanceled, current.Status)

		replayRec := newReviewRequest(rootUser, rootSession.SID, `{"action":"reject","note":"suspected abuse"}`, proof.ProofToken)
		assert.Equal(t, http.StatusForbidden, replayRec.Code)
		var replayResp struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(replayRec.Body.Bytes(), &replayResp))
		assert.Equal(t, "SECURITY_PROOF_CONSUMED", replayResp.Code)
	})
}
