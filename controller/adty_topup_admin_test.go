package controller

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupTopUpAdminTestDB(t *testing.T, usePG18 ...bool) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	if len(usePG18) > 0 && usePG18[0] {
		pgDSN := os.Getenv("ADTY_TEST_PG18_DSN")
		if pgDSN == "" {
			t.Skip("ADTY_TEST_PG18_DSN not configured")
		}
		admin, err := gorm.Open(postgres.Open(pgDSN), &gorm.Config{})
		require.NoError(t, err)
		adminSQL, err := admin.DB()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
		var version int
		require.NoError(t, admin.Raw("SHOW server_version_num").Scan(&version).Error)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		t.Logf("PostgreSQL server_version_num=%d", version)
		schema := fmt.Sprintf("topup_admin_%d", time.Now().UnixNano())
		require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
		parsed, err := url.Parse(pgDSN)
		require.NoError(t, err)
		query := parsed.Query()
		query.Set("search_path", schema)
		parsed.RawQuery = query.Encode()
		sqliteDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqliteDB.Close())
		db, err = gorm.Open(postgres.Open(parsed.String()), &gorm.Config{})
		require.NoError(t, err)
		oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
		model.InitColumnNames()
		t.Cleanup(func() {
			common.SetDatabaseTypes(oldMain, oldLog)
			model.InitColumnNames()
			model.ResetAdtyTableExistsCache()
		})
		model.ResetAdtyTableExistsCache()
	}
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
		&model.AdtyBalanceLedger{},
		&model.Log{},
		&model.AdtyEpayChannel{},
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

func TestPG18ResolvePaymentOrphanExternalReversal(t *testing.T) {
	const unit int64 = 500_000
	for _, tc := range []struct {
		name                 string
		refunded, cumulative int64
	}{
		{"partial", 0, 30},
		{"previously_refunded_principal", 30, 50},
		{"fully_refunded_history", 100, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTopUpAdminTestDB(t, true)
			require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}, &model.AdtyFundAllocation{}))
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(4)
			auth := seedEpayAdminRootAuth(t, db)
			initial := (100 - tc.refunded) * unit
			buyer := model.User{Id: 100, Username: "reversal_buyer", Status: common.UserStatusEnabled, Quota: int(initial + unit)}
			require.NoError(t, db.Create(&buyer).Error)
			order := model.PaymentOrder{TradeNo: "reversal-payment", UserId: buyer.Id, Provider: model.PaymentProviderAdtyEpay,
				Status: common.TopUpStatusSuccess, Business: model.AdtyBusinessWalletTopup, GatewayTradeId: "gateway-1",
				PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD", FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit,
				RefundQuota: tc.refunded * unit, RefundAmount: decimal.NewFromInt(tc.refunded)}
			if tc.refunded == 100 {
				order.Status = model.TopUpStatusRefunded
			}
			require.NoError(t, db.Create(&order).Error)
			batch := model.AdtyFundBatch{UserId: buyer.Id, SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindPrincipal,
				Source: order.TradeNo, Original: order.CreditQuota, Remaining: initial}
			require.NoError(t, db.Create(&batch).Error)
			orphan := model.PaymentOrphanEvent{Provider: order.Provider, ReferenceID: order.TradeNo, EventID: "reversal:1",
				EventType: "payment_reversal", SessionID: order.GatewayTradeId, Status: model.PaymentOrphanStatusPendingReview}
			require.NoError(t, db.Create(&orphan).Error)
			req := model.PaymentOrphanReviewRequest{Status: model.PaymentOrphanStatusRefunded, TradeNo: order.TradeNo,
				ExternalAmount: strconv.FormatInt(tc.cumulative, 10), ExternalCurrency: "USD", Proof: "provider receipt", Note: "confirmed reversal"}
			issue := func(body model.PaymentOrphanReviewRequest) string {
				return auth.issueProof(t, service.AdtyPaymentOrphanResolveOperation(orphan.ID, body.Status, body.TradeNo,
					body.ExternalAmount, body.ExternalCurrency, body.Proof, body.Note, body.DismissalReason))
			}
			newRequest := func(body model.PaymentOrphanReviewRequest, proof string, role int) (*gin.Context, *httptest.ResponseRecorder) {
				payload, err := common.Marshal(body)
				require.NoError(t, err)
				id := strconv.FormatInt(orphan.ID, 10)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/api/user/admin/finance/payment-orphans/"+id+"/resolve", bytes.NewReader(payload))
				c.Params = gin.Params{{Key: "id", Value: id}}
				auth.apply(c, proof)
				c.Set("role", role)
				return c, w
			}
			resolve := func(body model.PaymentOrphanReviewRequest, proof string, role int) *httptest.ResponseRecorder {
				c, w := newRequest(body, proof, role)
				ResolvePaymentOrphan(c)
				return w
			}
			root := common.RoleRootUser
			if tc.refunded == 0 {
				assert.Equal(t, http.StatusForbidden, resolve(req, "", root).Code)
				assert.Equal(t, http.StatusForbidden, resolve(req, issue(req), common.RoleAdminUser).Code)
				assert.Contains(t, resolve(req, issue(req), root).Body.String(), `"success":false`, "unreviewed evidence")
			}
			var ledger model.AdtyBalanceLedger
			if tc.refunded > 0 {
				ledger = model.AdtyBalanceLedger{UserId: buyer.Id, Type: model.AdtyLedgerTypeRefund, RefType: "topup", RefId: order.TradeNo,
					DeltaQuota: -order.RefundQuota, BalanceBefore: order.CreditQuota, BalanceAfter: initial}
				require.NoError(t, db.Create(&ledger).Error)
			}
			evidence := req
			if tc.refunded < 100 {
				evidence.Status = model.PaymentOrphanStatusPendingReview
			}
			original, err := model.ResolvePaymentOrphanReviewForActor(orphan.ID, auth.user.Id, root, false, evidence)
			require.NoError(t, err)
			if tc.refunded == 100 {
				other := ledger
				other.Id, other.RefId = 0, "other-payment"
				require.NoError(t, db.Create(&other).Error)
				require.NoError(t, db.First(&orphan, orphan.ID).Error)
				orphan.Reviews[0].RefundLedgerID = other.Id
				require.NoError(t, db.Model(&orphan).Update("reviews", orphan.Reviews).Error)
				assert.Contains(t, resolve(req, issue(req), root).Body.String(), `"success":false`)
				orphan.Reviews[0].RefundLedgerID = ledger.Id
				require.NoError(t, db.Model(&orphan).Update("reviews", orphan.Reviews).Error)
			}
			if tc.refunded == 0 {
				changed := req
				changed.ExternalAmount = "31"
				assert.Contains(t, resolve(changed, issue(changed), root).Body.String(), `"success":false`)
				changed = req
				changed.Proof = "different receipt"
				assert.Equal(t, http.StatusForbidden, resolve(changed, issue(req), root).Code)
				assert.Contains(t, resolve(changed, issue(changed), root).Body.String(), `"success":false`)
				require.NoError(t, db.Exec(`ALTER TABLE audit_intents ADD CONSTRAINT fail_resolution CHECK (payload NOT LIKE '%adty.payment_orphan.resolve%')`).Error)
				token := issue(req)
				failed := resolve(req, token, root)
				require.NoError(t, db.Exec("ALTER TABLE audit_intents DROP CONSTRAINT fail_resolution").Error)
				assert.Contains(t, failed.Body.String(), `"success":false`)
				assert.Equal(t, http.StatusForbidden, resolve(req, token, root).Code)
				var unchanged model.PaymentOrphanEvent
				require.NoError(t, db.First(&unchanged, orphan.ID).Error)
				assert.Equal(t, original.ID, unchanged.ReviewID)
				assert.Equal(t, model.PaymentOrphanStatusPendingReview, unchanged.Status)
				require.NoError(t, db.First(&buyer, buyer.Id).Error)
				assert.EqualValues(t, initial+unit, buyer.Quota)
				for _, table := range []any{&model.AdtyFinancialAdjustment{}, &model.AdtyBalanceLedger{}, &model.AuditIntent{}} {
					var count int64
					require.NoError(t, db.Model(table).Count(&count).Error)
					assert.Zero(t, count)
				}
			}

			start := make(chan struct{})
			responses := make(chan *httptest.ResponseRecorder, 2)
			for range 2 {
				c, w := newRequest(req, issue(req), root)
				go func() {
					<-start
					ResolvePaymentOrphan(c)
					responses <- w
				}()
			}
			close(start)
			first, second := <-responses, <-responses
			require.Contains(t, first.Body.String(), `"success":true`)
			require.Contains(t, second.Body.String(), `"success":true`)
			assert.JSONEq(t, first.Body.String(), second.Body.String())
			replay := resolve(req, issue(req), root)
			assert.JSONEq(t, first.Body.String(), replay.Body.String())
			conflict := req
			conflict.Note = "new explanation"
			assert.Equal(t, http.StatusConflict, resolve(conflict, issue(conflict), root).Code)

			var saved model.PaymentOrphanEvent
			require.NoError(t, db.First(&saved, orphan.ID).Error)
			require.Equal(t, model.PaymentOrphanStatusReversalReconciled, saved.Status)
			history := saved.ReviewHistory()
			require.Len(t, history, 2)
			assert.Equal(t, original.ID, history[0].ID)
			assert.Equal(t, original.Status, history[0].Status)
			assert.Equal(t, original.Proof, history[0].Proof)
			assert.Equal(t, ledger.Id, saved.Review.RefundLedgerID)
			assert.Contains(t, first.Body.String(), fmt.Sprintf(`"adjustment_id":%d`, saved.Review.AdjustmentID))
			var adjustments []model.AdtyFinancialAdjustment
			require.NoError(t, db.Find(&adjustments).Error)
			require.Len(t, adjustments, 1)
			adj := adjustments[0]
			assert.Equal(t, adj.Id, saved.Review.AdjustmentID)
			delta := (tc.cumulative - tc.refunded) * unit
			assert.Equal(t, delta, saved.Review.DeductedQuota)
			assert.Equal(t, -delta, adj.DeltaQuota)
			require.NotNil(t, adj.ReversalDetails.Data)
			assert.Equal(t, delta, adj.ReversalDetails.Data.ProcessingPrincipalQuota)
			require.NoError(t, db.First(&buyer, buyer.Id).Error)
			assert.EqualValues(t, initial+unit-delta, buyer.Quota)
			require.NoError(t, db.First(&batch, batch.Id).Error)
			assert.Equal(t, initial-delta, batch.Remaining)
			var count int64
			require.NoError(t, db.Model(&model.AdtyBalanceLedger{}).Where("type = ?", "external_reversal").Count(&count).Error)
			if delta == 0 {
				assert.Zero(t, count)
				assert.Zero(t, adj.LedgerId)
			} else {
				assert.EqualValues(t, 1, count)
			}
			for _, action := range []string{"adty.topup.external_reversal", "adty.payment_orphan.resolve"} {
				require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", action).Count(&count).Error)
				assert.EqualValues(t, 1, count, action)
			}
			if tc.refunded == 0 {
				// Another provider notice reports a new cumulative amount for the same order.
				orphan.ID, orphan.EventID = 0, "reversal:2"
				require.NoError(t, db.Create(&orphan).Error)
				req.ExternalAmount, req.Proof = "50", "second provider receipt"
				req.Status = model.PaymentOrphanStatusPendingReview
				require.Contains(t, resolve(req, issue(req), root).Body.String(), `"success":true`)
				req.Status = model.PaymentOrphanStatusRefunded
				require.Contains(t, resolve(req, issue(req), root).Body.String(), `"success":true`)
				var next model.PaymentOrphanEvent
				require.NoError(t, db.First(&next, orphan.ID).Error)
				require.NotNil(t, next.Review)
				assert.EqualValues(t, 20*unit, next.Review.DeductedQuota)
				require.NoError(t, db.First(&buyer, buyer.Id).Error)
				assert.EqualValues(t, 51*unit, buyer.Quota)
			}
			var originalOrder model.PaymentOrder
			require.NoError(t, db.First(&originalOrder, order.Id).Error)
			assert.Equal(t, order.Status, originalOrder.Status)
			assert.Equal(t, order.RefundQuota, originalOrder.RefundQuota)
			assert.True(t, order.RefundAmount.Equal(originalOrder.RefundAmount))
		})
	}
}

func TestManualTopUpClosesOnlyMatchingExpiredPayment(t *testing.T) {
	for _, backend := range []string{"offline", "postgres18"} {
		t.Run(backend, func(t *testing.T) {
			db := setupTopUpAdminTestDB(t, backend == "postgres18")
			auth := seedEpayAdminRootAuth(t, db)
			buyer := model.User{Id: 100, Username: "late_payment_buyer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&buyer).Error)
			channel := model.AdtyEpayChannel{Id: 1, MerchantId: "late-merchant", GatewayURL: "https://payment.example", ConfigVersion: 1,
				Methods: model.AdtyJSONSlice[model.AdtyEpayChannelMethod]{{Method: "alipay", TypeCode: "ali_custom"}}}
			require.NoError(t, db.Create(&channel).Error)
			order := model.PaymentOrder{TradeNo: "verified-late-payment", UserId: buyer.Id, Business: model.AdtyBusinessWalletTopup,
				Provider: model.PaymentProviderAdtyEpay, Method: "alipay", Status: common.TopUpStatusExpired,
				FaceUSD: decimal.NewFromInt(10), CreditQuota: 5_000_000, PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY", GatewayTradeId: "verified-gateway-id", ExpireAt: time.Now().Add(-time.Hour).Unix(),
				ChannelId: channel.Id, ChannelConfigVersion: channel.ConfigVersion, ProviderMerchantId: channel.MerchantId, CheckoutGateway: channel.GatewayURL}
			require.NoError(t, db.Create(&order).Error)
			var events []model.PaymentOrphanEvent
			for _, tc := range []struct{ name, payload, reason string }{
				{"matched", `{"money":"70","type":"alipay","trade_no":"verified-gateway-id"}`, model.ErrTopUpStatusInvalid.Error()},
				{"matched_custom_type", `{"money":"70","type":"ali_custom","trade_no":"verified-gateway-id"}`, model.ErrTopUpStatusInvalid.Error()},
				{"different_amount", `{"money":"71","type":"alipay","trade_no":"verified-gateway-id"}`, model.ErrTopUpStatusInvalid.Error()},
				{"different_voucher", `{"money":"70","type":"alipay","trade_no":"other-gateway-id"}`, model.ErrTopUpStatusInvalid.Error()},
				{"different_method", `{"money":"70","type":"wxpay","trade_no":"verified-gateway-id"}`, model.ErrTopUpStatusInvalid.Error()},
				{"amount_conflict", `{"money":"70","type":"alipay","trade_no":"verified-gateway-id"}`, model.ErrPaymentAmountMismatch.Error()},
				{"malformed", `{`, model.ErrTopUpStatusInvalid.Error()},
			} {
				event := model.PaymentOrphanEvent{Provider: order.Provider, ReferenceID: order.TradeNo, EventID: tc.name, EventType: "payment_callback", Status: model.PaymentOrphanStatusPendingReview, Payload: tc.payload, Error: tc.reason}
				require.NoError(t, db.Create(&event).Error)
				events = append(events, event)
			}
			complete := func(proof string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/topups/verified-late-payment/manual", strings.NewReader(`{"proof":"verified-gateway-id","note":"verified paid after expiry"}`))
				c.Params = gin.Params{{Key: "trade_no", Value: order.TradeNo}}
				auth.apply(c, proof)
				ManualCompleteAdtyTopUp(c)
				return w
			}
			assert.Equal(t, http.StatusForbidden, complete("").Code)
			operation := service.AdtyTopUpManualCompleteOperation(order.TradeNo, "verified-gateway-id", "verified paid after expiry")
			injected := errors.New("synthetic orphan update failure")
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("fail_expired_orphan_close", func(tx *gorm.DB) {
				if tx.Statement.Table == "adty_payment_orphan_events" {
					tx.AddError(injected)
				}
			}))
			failed := complete(auth.issueProof(t, operation))
			require.NoError(t, db.Callback().Update().Remove("fail_expired_orphan_close"))
			assert.Contains(t, failed.Body.String(), `"success":false`)
			require.NoError(t, db.First(&buyer, buyer.Id).Error)
			assert.Zero(t, buyer.Quota, "orphan resolution and credit must roll back together")
			require.NoError(t, db.First(&order, order.Id).Error)
			assert.Equal(t, common.TopUpStatusExpired, order.Status)
			completed := complete(auth.issueProof(t, operation))
			require.Contains(t, completed.Body.String(), `"success":true`)
			for i := range events {
				require.NoError(t, db.First(&events[i], events[i].ID).Error)
				if i < 2 {
					assert.Equal(t, model.PaymentOrphanStatusCredited, events[i].Status)
					assert.Equal(t, auth.user.Id, events[i].ResolvedBy)
				} else {
					assert.Equal(t, model.PaymentOrphanStatusPendingReview, events[i].Status, events[i].EventID)
				}
			}
			lateReplay := events[0]
			lateReplay.ID, lateReplay.EventID, lateReplay.Status = 0, "matching-old-event-after-credit", model.PaymentOrphanStatusPendingReview
			require.NoError(t, db.Create(&lateReplay).Error)
			require.Contains(t, complete(auth.issueProof(t, operation)).Body.String(), `"already_done":true`)
			require.NoError(t, db.First(&lateReplay, lateReplay.ID).Error)
			assert.Equal(t, model.PaymentOrphanStatusCredited, lateReplay.Status)
			require.NoError(t, db.First(&buyer, buyer.Id).Error)
			assert.Equal(t, 5_000_000, buyer.Quota, "reconciliation cannot credit the order twice")
		})
	}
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
