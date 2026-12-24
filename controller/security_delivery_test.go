package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestAccountDeletionFallbackConsumesItsTwoFAFactorOnce(t *testing.T) {
	for _, backend := range []string{"offline", "postgres18"} {
		for _, scenario := range []string{"twofa_proof", "twofa_proof_wrong_password", "twofa_proof_missing_password", "password_proof_missing_twofa", "password_proof_with_twofa"} {
			t.Run(backend+"/"+scenario, func(t *testing.T) {
				db := setupTopUpAdminTestDB(t, backend == "postgres18")
				t.Setenv("CRYPTO_SECRET", strings.Repeat("d", 32))
				require.NoError(t, db.AutoMigrate(&model.Option{}, &model.UserAccessToken{}, &model.Token{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtySiteStaff{}))
				auth := seedEpayAdminRootAuth(t, db)
				auth.user.Role = common.RoleCommonUser
				require.NoError(t, db.Model(&model.User{}).Where("id = ?", auth.user.Id).Update("role", auth.user.Role).Error)
				const secret = "JBSWY3DPEHPK3PXP"
				sealed, err := model.SealTwoFASecret(auth.user.Id, secret)
				require.NoError(t, err)
				require.NoError(t, db.Create(&model.TwoFA{UserId: auth.user.Id, Secret: sealed, IsEnabled: true}).Error)
				code, err := totp.GenerateCode(secret, time.Now())
				require.NoError(t, err)
				input := service.VerificationInput{Scope: service.VerificationScopeAccountDelete, Method: service.VerificationMethodTwoFA, Code: code}
				if strings.HasPrefix(scenario, "password_proof") {
					input.Method, input.Password = service.VerificationMethodPassword, "EpayRootPass123!"
				}
				previousEncryption := common.PasswordLoginEncryptionEnabled
				common.PasswordLoginEncryptionEnabled = false
				t.Cleanup(func() { common.PasswordLoginEncryptionEnabled = previousEncryption })
				proof, err := service.VerifySecurityInput(auth.identity, input)
				require.NoError(t, err)
				request := accountDeletionRequestBody{Password: "EpayRootPass123!", TwoFACode: code}
				if scenario == "twofa_proof_wrong_password" {
					request.Password = "incorrect-password"
				}
				if scenario == "twofa_proof_missing_password" {
					request.Password = ""
				}
				if scenario == "password_proof_missing_twofa" {
					request.TwoFACode = ""
				}
				body, err := common.Marshal(request)
				require.NoError(t, err)
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest("DELETE", "/api/user/self", bytes.NewReader(body))
				auth.apply(c, proof.ProofToken)
				DeleteSelf(c)
				var response struct {
					Success bool `json:"success"`
				}
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
				wantDeleted := scenario == "twofa_proof" || scenario == "password_proof_with_twofa"
				assert.Equal(t, wantDeleted, response.Success, rec.Body.String())
				var account model.User
				require.NoError(t, db.Unscoped().First(&account, auth.user.Id).Error)
				assert.Equal(t, wantDeleted, account.DeletedAt.Valid)
				if scenario == "password_proof_missing_twofa" || scenario == "twofa_proof_missing_password" {
					var flow model.AuthFlow
					require.NoError(t, db.Where("purpose = ? AND user_id = ?", model.AuthFlowPurposeSecurityProof, auth.user.Id).Order("id DESC").First(&flow).Error)
					assert.Nil(t, flow.ConsumedAt, "a missing confirmation must not spend the proof")
				}
				if !wantDeleted && input.Method == service.VerificationMethodTwoFA {
					twoFA, err := model.GetTwoFAByUserId(auth.user.Id)
					require.NoError(t, err)
					assert.Error(t, service.VerifyTwoFactorCode(twoFA, code), "the already used step stays protected from replay")
				}
			})
		}
	}
}

func TestVerifiedLoginProfileFailureReleasesUndeliveredSessionAndBackupCode(t *testing.T) {
	for _, backend := range []string{"offline", "postgres18"} {
		t.Run(backend, func(t *testing.T) { verifyLoginProfileFailure(t, backend == "postgres18") })
	}
}

func verifyLoginProfileFailure(t *testing.T, pg18 bool) {
	t.Helper()
	db, _ := setupSubsiteBasicAuthTestDB(t)
	if pg18 {
		db = setupTopUpAdminTestDB(t, true)
	}
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.AuthFlow{}, &model.TwoFA{}, &model.UserAccessToken{}))
	user := model.User{Username: "undelivered-login", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&user).Error)
	secret, err := model.SealTwoFASecret(user.Id, "JBSWY3DPEHPK3PXP")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, Secret: secret, IsEnabled: true}).Error)
	const recoveryCode = "ABCD-1234"
	require.NoError(t, model.ReplaceBackupCodesWithAuthVersion(user.Id, []string{recoveryCode}))
	require.NoError(t, db.First(&user, user.Id).Error)
	challenge, err := service.StartLoginVerificationOnSite(&user, "password", 0)
	require.NoError(t, err)
	bundle, err := service.VerifyLoginCodeOnSite(challenge.FlowToken, recoveryCode, "127.0.0.1", "delivery-test", 0)
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	unused, err := model.GetUnusedBackupCodeCount(user.Id)
	require.NoError(t, err)
	require.Zero(t, unused)
	// Fail only the controller's profile read, after the real code consumption
	// and session transaction have committed. Cleanup DB operations remain real.
	failedReads := 0
	const callback = "test:failed_login_profile"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if strings.Contains(strings.Join(tx.Statement.Selects, " "), "has_password") {
			failedReads++
			tx.AddError(errors.New("profile read unavailable"))
		}
	}))
	t.Cleanup(func() { db.Callback().Query().Remove(callback) })
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest("POST", "/api/login/verify", nil)
	completeVerifiedLoginResponse(c, bundle, service.VerificationMethodTwoFA)
	require.Equal(t, 1, failedReads)
	assert.NotContains(t, response.Body.String(), bundle.AccessToken)
	assert.Empty(t, response.Header().Values("Set-Cookie"))
	var session model.UserSession
	require.NoError(t, db.First(&session, "sid = ?", identity.SessionID).Error)
	assert.Equal(t, model.UserSessionStatusRevoked, session.Status)
	unused, err = model.GetUnusedBackupCodeCount(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, unused, "the undelivered login must not consume the recovery code")
	require.NoError(t, db.Callback().Query().Remove(callback))
	challenge, err = service.StartLoginVerificationOnSite(&user, "password", 0)
	require.NoError(t, err)
	_, err = service.VerifyLoginCodeOnSite(challenge.FlowToken, recoveryCode, "127.0.0.1", "delivery-retry", 0)
	require.NoError(t, err, "the restored code must actually work for a fresh login")
}

func TestPG18LoginRecoveryCodeRechecksLockBeforeConsumption(t *testing.T) {
	db := setupTopUpAdminTestDB(t, true)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(8)
	require.NoError(t, db.AutoMigrate(&model.UserAccessToken{}))
	t.Setenv("CRYPTO_SECRET", strings.Repeat("r", 32))
	user := model.User{Username: "recovery-lock-race", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&user).Error)
	const seed = "JBSWY3DPEHPK3PXP"
	sealed, err := model.SealTwoFASecret(user.Id, seed)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, Secret: sealed, IsEnabled: true}).Error)
	const recoveryCode = "ABCD-1234"
	require.NoError(t, model.ReplaceBackupCodesWithAuthVersion(user.Id, []string{recoveryCode}))
	require.NoError(t, db.First(&user, user.Id).Error)
	challenge, err := service.StartLoginVerificationOnSite(&user, "password", 0)
	require.NoError(t, err)
	flow, err := model.GetAuthFlow(challenge.FlowToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id})
	require.NoError(t, err)
	var sessionCount int64
	require.NoError(t, db.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Count(&sessionCount).Error)
	require.Zero(t, sessionCount)

	// Select a genuinely wrong six-digit TOTP for both windows this bounded
	// interleaving can reach; malformed input would not exercise TOTP matching.
	var wrongCode string
	now := time.Now()
	for candidate := 0; ; candidate++ {
		code := fmt.Sprintf("%06d", candidate)
		_, matchesNow := common.MatchTOTPStep(seed, code, now)
		_, matchesNext := common.MatchTOTPStep(seed, code, now.Add(30*time.Second))
		if !matchesNow && !matchesNext {
			wrongCode = code
			break
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	db = db.WithContext(ctx)
	model.DB = db
	reachedConsumption := make(chan struct{})
	releaseConsumption := make(chan struct{})
	var releaseOnce sync.Once
	const callback = "test:recovery_consumption_waits_for_lockout"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		locking, locked := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		selected := strings.Join(tx.Statement.Selects, " ")
		if tx.Statement.Table != "two_fas" || !locked || locking.Strength != "UPDATE" ||
			!strings.Contains(selected, "backup_codes") || !strings.Contains(selected, "user_id") {
			return
		}
		// Only final consumption has this locking read. The earlier real hash
		// match uses a non-locking query; failed-TOTP registration selects no codes.
		close(reachedConsumption)
		select {
		case <-releaseConsumption:
		case <-ctx.Done():
			tx.AddError(ctx.Err())
		}
	}))
	callbackRegistered := true
	type loginResult struct {
		bundle *service.AuthBundle
		err    error
	}
	result := make(chan loginResult, 1)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		bundle, loginErr := service.VerifyLoginCodeOnSite(challenge.FlowToken, recoveryCode, "127.0.0.1", "recovery-lock-race", 0)
		result <- loginResult{bundle: bundle, err: loginErr}
	}()
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseConsumption) })
		cancel()
		select {
		case <-workerDone:
		case <-time.After(5 * time.Second):
			t.Error("recovery login did not finish after releasing its barrier")
		}
		if callbackRegistered {
			assert.NoError(t, db.Callback().Query().Remove(callback))
		}
	})
	select {
	case <-reachedConsumption:
	case <-ctx.Done():
		t.Fatal("recovery login never reached its final consumption query: ", ctx.Err())
	}

	// The recovery request has passed the real initial match. Commit five
	// real wrong-TOTP attempts against that same flow before allowing its claim.
	for attempt := 1; attempt <= 5; attempt++ {
		bundle, loginErr := service.VerifyLoginCodeOnSite(challenge.FlowToken, wrongCode, "127.0.0.1", "wrong-totp-lockout", 0)
		require.Nil(t, bundle)
		if attempt < 5 {
			require.ErrorIs(t, loginErr, service.ErrVerificationFailed)
		} else {
			require.ErrorIs(t, loginErr, model.ErrTwoFALocked)
		}
	}
	factor, err := model.GetTwoFAByUserId(user.Id)
	require.NoError(t, err)
	require.NotNil(t, factor)
	require.Equal(t, 5, factor.FailedAttempts)
	require.NotNil(t, factor.LockedUntil)
	require.True(t, factor.LockedUntil.After(time.Now()), "the fifth wrong attempt must commit its lock before recovery consumption")
	lockedUntil := *factor.LockedUntil
	releaseOnce.Do(func() { close(releaseConsumption) })
	var outcome loginResult
	select {
	case outcome = <-result:
	case <-ctx.Done():
		t.Fatal("recovery login did not finish after lockout committed: ", ctx.Err())
	}
	require.NoError(t, db.Callback().Query().Remove(callback))
	callbackRegistered = false
	assert.ErrorIs(t, outcome.err, model.ErrTwoFALocked)
	assert.True(t, outcome.bundle == nil, "a recovery request must not issue credentials after the factor became locked")
	unused, err := model.GetUnusedBackupCodeCount(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, unused, "lockout must leave the recovery code unused")
	require.NoError(t, db.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Count(&sessionCount).Error)
	assert.Zero(t, sessionCount, "failed recovery consumption must roll back session creation")
	var persistedFlow model.AuthFlow
	require.NoError(t, db.First(&persistedFlow, flow.Id).Error)
	assert.Nil(t, persistedFlow.ConsumedAt, "failed recovery consumption must roll back the flow claim")
	assert.Equal(t, flow.Payload, persistedFlow.Payload)
	factor, err = model.GetTwoFAByUserId(user.Id)
	require.NoError(t, err)
	require.NotNil(t, factor)
	assert.Equal(t, 5, factor.FailedAttempts)
	require.NotNil(t, factor.LockedUntil, "recovery consumption must not clear the committed lock")
	assert.True(t, factor.LockedUntil.Equal(lockedUntil))
	if t.Failed() {
		return
	}

	// Expiry permits this original flow and still-unused recovery code to work;
	// a new flow must then reject replay of the same code without issuing a session.
	expired := time.Now().Add(-time.Second)
	require.NoError(t, db.Model(&model.TwoFA{}).Where("user_id = ?", user.Id).Update("locked_until", expired).Error)
	bundle, err := service.VerifyLoginCodeOnSite(challenge.FlowToken, recoveryCode, "127.0.0.1", "recovery-after-lock-expiry", 0)
	require.NoError(t, err)
	require.NotNil(t, bundle)
	unused, err = model.GetUnusedBackupCodeCount(user.Id)
	require.NoError(t, err)
	assert.Zero(t, unused)
	replayChallenge, err := service.StartLoginVerificationOnSite(&user, "password", 0)
	require.NoError(t, err)
	bundle, err = service.VerifyLoginCodeOnSite(replayChallenge.FlowToken, recoveryCode, "127.0.0.1", "recovery-replay", 0)
	assert.ErrorIs(t, err, service.ErrVerificationFailed)
	assert.Nil(t, bundle)
	require.NoError(t, db.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Count(&sessionCount).Error)
	assert.Equal(t, int64(1), sessionCount, "only the post-expiry recovery login may create a session")
	_, err = model.GetAuthFlow(replayChallenge.FlowToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id})
	assert.NoError(t, err, "replayed recovery code must not consume a new login flow")
}

func TestPATCreationSharesAuditIntentTransaction(t *testing.T) {
	for _, backend := range []string{"offline", "postgres18"} {
		t.Run(backend, func(t *testing.T) { verifyPATCreationAuditIntent(t, backend == "postgres18") })
	}
}

func verifyPATCreationAuditIntent(t *testing.T, pg18 bool) {
	t.Helper()
	for _, failIntent := range []bool{true, false} {
		t.Run(strconv.FormatBool(failIntent), func(t *testing.T) {
			db := setupEpayAdminTestDB(t)
			if pg18 {
				db = setupTopUpAdminTestDB(t, true)
			}
			require.NoError(t, db.AutoMigrate(&model.Option{}, &model.UserAccessToken{}, &model.AdtySite{}, &model.AdtySiteStaff{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}))
			auth := seedEpayAdminRootAuth(t, db)
			scopes := []string{"profile:read"}
			expires := time.Now().Unix() + 7200
			binding, err := common.Marshal(service.AccessTokenGenerateContext{Scopes: scopes, ExpiresAt: expires})
			require.NoError(t, err)
			proof := auth.issueProof(t, service.VerificationOperation{Scope: service.VerificationScopeAccessTokenGenerate, Context: binding})
			if failIntent {
				const callback = "test:fail_pat_audit_intent"
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "audit_intents" {
						tx.AddError(errors.New("audit intent unavailable"))
					}
				}))
				t.Cleanup(func() { db.Callback().Create().Remove(callback) })
			} else {
				// A log-store outage may delay delivery, but the durable intent
				// and token must commit together without depending on LOG_DB.
				model.LOG_DB = nil
			}
			body, err := common.Marshal(accessTokenCreateRequest{Name: "audit boundary", Scopes: scopes, ExpiresAt: expires})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest("POST", "/api/user/access-tokens", bytes.NewReader(body))
			auth.apply(c, proof)
			CreateAccessToken(c)
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					Token string `json:"token"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			var tokens []model.UserAccessToken
			require.NoError(t, db.Find(&tokens).Error)
			var intents []model.AuditIntent
			require.NoError(t, db.Find(&intents).Error)
			if failIntent {
				assert.False(t, result.Success)
				assert.Empty(t, result.Data.Token)
				assert.Empty(t, tokens, "audit intent failure must roll back the actual credential")
				assert.Empty(t, intents)
				return
			}
			require.True(t, result.Success, response.Body.String())
			require.Len(t, tokens, 1)
			require.Len(t, intents, 1)
			assert.Equal(t, model.AccessTokenFingerprint(result.Data.Token), tokens[0].TokenHash)
			assert.Zero(t, intents[0].DeliveredAt)
			var event model.AuditLog
			require.NoError(t, common.UnmarshalJsonStr(intents[0].Payload, &event))
			assert.Equal(t, "access_token.generate", event.Action)
			assert.Equal(t, model.AuditCategorySecurity, event.Category)
			assert.Equal(t, model.AccessTokenRefPrefix(tokens[0].TokenHash), event.ObjectId)
			var tokenID int
			encodedID, err := common.Marshal(event.Other.Op.Params["token_id"])
			require.NoError(t, err)
			require.NoError(t, common.Unmarshal(encodedID, &tokenID))
			assert.Equal(t, tokens[0].Id, tokenID)
			assert.NotContains(t, intents[0].Payload, result.Data.Token)
			assert.NotContains(t, intents[0].Payload, tokens[0].TokenHash)
		})
	}
}
