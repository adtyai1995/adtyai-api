package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pquerna/otp/totp"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestAuthPG18ProofWaitingForUserKeepsFlowAvailableToDeletion(t *testing.T) {
	for _, kind := range []string{"security_proof", "email_binding"} {
		t.Run(kind, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.AuthFlow{}, &model.TwoFA{}))
			var version int
			require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
			require.GreaterOrEqual(t, version, 180000)
			require.Less(t, version, 190000)
			t.Logf("PostgreSQL server_version_num=%d", version)
			oldSecret, oldPasswordLogin := common.SessionSecret, common.PasswordLoginEnabled
			common.SessionSecret, common.PasswordLoginEnabled = "fix4-synthetic-proof-signing", true
			t.Cleanup(func() { common.SessionSecret, common.PasswordLoginEnabled = oldSecret, oldPasswordLogin })
			user := model.User{Username: "proof_lock_user", Password: "synthetic-hash", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
			require.NoError(t, db.Create(&user).Error)
			identity := AuthIdentity{UserID: user.Id, SessionID: "fix4-proof-lock-session", UserAuthVersion: 1, SessionVersion: 1}
			require.NoError(t, db.Create(&model.UserSession{SID: identity.SessionID, UserID: user.Id, Version: 1, UserAuthVersion: 1, Status: model.UserSessionStatusActive, RefreshHash: "synthetic-refresh-hash", LoginMethod: "password", ExpiresAt: time.Now().Add(time.Hour).Unix()}).Error)
			var flow model.AuthFlow
			var consume func() error
			var replayErr error
			if kind == "security_proof" {
				operation := VerificationOperation{Scope: VerificationScopeAccountDelete}
				binding, err := BindVerificationOperation(operation)
				require.NoError(t, err)
				proof, _, err := IssueSecurityProof(identity, VerificationMethodPassword, binding)
				require.NoError(t, err)
				require.NoError(t, db.Where("user_id = ? AND purpose = ?", user.Id, model.AuthFlowPurposeSecurityProof).First(&flow).Error)
				consume = func() error {
					_, err := ConsumeOperationProof(proof, identity, operation)
					return err
				}
				replayErr = ErrProofConsumed
			} else {
				codeHash, err := common.Password2Hash("123456")
				require.NoError(t, err)
				token, created, err := model.CreateEmailBinding(identity, model.EmailBindingState{
					Authorization: &model.AuthFlowAuthorization{AuthSessionIdentity: identity, ProofID: 1, Scope: "account.binding.bind", ContextHash: "synthetic-binding-context"},
					Email:         "proof-lock@example.com", NewCodeHash: codeHash,
				})
				require.NoError(t, err)
				flow = *created
				consume = func() error {
					_, err := model.CompleteEmailBinding(identity, token, "proof-lock@example.com", "123456", "")
					return err
				}
				replayErr = model.ErrAuthFlowConsumed
			}

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			holder := db.WithContext(ctx).Begin()
			require.NoError(t, holder.Error)
			defer holder.Rollback()
			var holderPID int
			require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Scan(&holderPID).Error)
			var locked model.User
			require.NoError(t, model.AdtyLockForUpdate(holder).First(&locked, user.Id).Error)
			result := make(chan error, 1)
			go func() {
				result <- consume()
			}()
			var observationErr error
			waiting := assert.Eventually(t, func() bool {
				var blocked bool
				observationErr = db.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", holderPID).Scan(&blocked).Error
				return observationErr == nil && blocked
			}, 5*time.Second, 10*time.Millisecond, "the real proof transaction must reach the held account row")
			if waiting {
				// NOWAIT is deliberate: exercise the conflicting deletion resource
				// without creating an actual deadlock or depending on deadlock_timeout.
				var flowID int64
				lockErr := holder.Raw("SELECT id FROM auth_flows WHERE id = ? FOR UPDATE NOWAIT", flow.Id).Scan(&flowID).Error
				assert.NoError(t, lockErr, "proof consumption must wait for User before locking AuthFlow; account deletion owns User first")
			}
			assert.NoError(t, observationErr)
			require.NoError(t, holder.Rollback().Error)
			select {
			case consumeErr := <-result:
				require.NoError(t, consumeErr)
			case <-ctx.Done():
				t.Fatal("proof consumption did not finish after the account lock was released")
			}
			assert.ErrorIs(t, consume(), replayErr, "consistent lock ordering must keep proof replay protection")
		})
	}
}

func isPGDeadlockErr(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "deadlock detected")
}

func TestAdtyPG18UserDeleteRejectsLateSiteBeforeRelocking(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	_, site := createR37SiteWithOwner(t, db, "late_delete")
	user := model.User{Username: "late_delete_customer", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	rollback := errors.New("rollback deletion test")
	err := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, preLockAdtyUserDeleteHook(tx, user.Id))
		// Another committed operation introduces an old-site lot after the
		// deletion pre-scan, before deletion acquires the customer row.
		require.NoError(t, db.Create(&model.AdtyFundBatch{
			UserId: user.Id, SiteId: &site.Id, Kind: model.AdtyFundBatchKindPrincipal,
			Source: "late-delete-credit", Original: 500000, Remaining: 500000,
		}).Error)
		var locked model.User
		require.NoError(t, model.AdtyLockForUpdate(tx).First(&locked, user.Id).Error)
		var missing *model.AdtyUserDeleteRetrySiteError
		err := forfeitUserAssetsServiceTx(tx, user.Id)
		if assert.ErrorAs(t, err, &missing, "a late site must trigger rollback before locking Site after User") {
			assert.Equal(t, []int{site.Id}, missing.SiteIDs)
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	var batch model.AdtyFundBatch
	require.NoError(t, db.Where("source = ?", "late-delete-credit").First(&batch).Error)
	require.EqualValues(t, 500000, batch.Remaining, "the failed attempt must not forfeit the late lot")
}

func TestAdtyPG18UserDeleteRetryPrelocksAdditionalSites(t *testing.T) {
	for _, hard := range []bool{false, true} {
		t.Run(fmt.Sprintf("hard=%t", hard), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			_, site := createR37SiteWithOwner(t, db, "retry_delete")
			user := model.User{Username: "retry_delete_customer", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			var lockedSiteIDs []int
			const callback = "test:capture_delete_site_locks"
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(query *gorm.DB) {
				rows, ok := query.Statement.Dest.(*[]model.AdtySite)
				if _, locking := query.Statement.Clauses["FOR"]; !ok || !locking {
					return
				}
				for _, row := range *rows {
					lockedSiteIDs = append(lockedSiteIDs, row.Id)
				}
			}))
			t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
			oldHook := model.AdtyPreLockUserDeleteHook
			t.Cleanup(func() { model.AdtyPreLockUserDeleteHook = oldHook })
			attempts := 0
			stop := errors.New("stop after retry prelock")
			model.AdtyPreLockUserDeleteHook = func(tx *gorm.DB, userID int) error {
				attempts++
				if attempts == 1 {
					return &model.AdtyUserDeleteRetrySiteError{SiteIDs: []int{site.Id}}
				}
				if err := preLockAdtyUserDeleteHook(tx, userID); err != nil {
					return err
				}
				return stop
			}
			var err error
			if hard {
				_, err = model.HardDeleteUserById(user.Id)
			} else {
				_, err = model.DeleteUserById(user.Id)
			}
			require.ErrorIs(t, err, stop)
			require.Equal(t, 2, attempts)
			require.Contains(t, lockedSiteIDs, site.Id, "retry must lock the newly discovered site before User")
		})
	}
}

func TestAdtyPG18AnomalyScanKeepsConcurrentWalletCreditConsistent(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.AdtySiteEarningEvent{}, &model.AdtyManualRefund{}))
	_, site := createR37SiteWithOwner(t, db, "consistent_anomaly_scan")
	// This shared fixture seeds earnings for spending tests, without ledgers.
	// Start this reconciliation case from a genuinely balanced empty wallet.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		UpdateColumn("balance", 0).Error)
	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&wallet).Error)
	credit := func(key string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.AdtySiteWallet{}).Where("id = ?", wallet.Id).
				UpdateColumn("balance", gorm.Expr("balance + ?", 10)).Error; err != nil {
				return err
			}
			return tx.Create(&model.AdtySiteWalletLedger{
				SiteId: site.Id, WalletId: wallet.Id, WalletKind: model.AdtySiteWalletMargin,
				Delta: decimal.NewFromInt(10), Type: "margin_root_credit", IdempotencyKey: key,
			}).Error
		})
	}
	require.NoError(t, credit("anomaly-snapshot-initial-credit"))
	initialKinds, err := CollectAdtyFundAnomalies(site.Id)
	require.NoError(t, err)
	require.Empty(t, initialKinds, "the fixture must reconcile before the concurrent credit")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	walletRead := make(chan struct{})
	resume := make(chan struct{})
	var paused atomic.Bool
	const callback = "test:pause_anomaly_after_wallet_read"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(query *gorm.DB) {
		if _, ok := query.Statement.Dest.(*[]model.AdtySiteWallet); !ok || !paused.CompareAndSwap(false, true) {
			return
		}
		close(walletRead)
		select {
		case <-resume:
		case <-ctx.Done():
			query.AddError(ctx.Err())
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
	type result struct {
		kinds []string
		err   error
	}
	done := make(chan result, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		kinds, err := CollectAdtyFundAnomalies(site.Id)
		done <- result{kinds, err}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("anomaly scan did not stop")
		}
	})
	select {
	case <-walletRead:
	case early := <-done:
		require.NoError(t, early.err)
		t.Fatal("anomaly scan returned before reading wallets")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// A legitimate credit atomically moves both the balance and its ledger
	// after the scan's first read, before it compares the corresponding sum.
	require.NoError(t, credit("anomaly-snapshot-concurrent-credit"))
	close(resume)
	var scanned result
	select {
	case scanned = <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.NoError(t, scanned.err)
	assert.Empty(t, scanned.kinds)
	var count int64
	require.NoError(t, db.Model(&model.AdtyAnomalyDisposition{}).Where("site_id = ?", site.Id).Count(&count).Error)
	assert.Zero(t, count, "a consistent concurrent credit must not leave a blocking anomaly")
}

func TestAdtyPG18SiteInviteWithdrawalWaitsForAffiliateFreeze(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	for _, path := range []string{"cash", "balance", "convert"} {
		t.Run(path, func(t *testing.T) {
			owner, site := createR37SiteWithOwner(t, db, "freeze_"+path)
			require.NoError(t, db.Model(&owner).Update("role", common.RoleAdminUser).Error)
			inviter := createR37SiteCustomer(t, db, site.Id, "freeze_inviter_"+path)
			invitee := createR37SiteCustomer(t, db, site.Id, "freeze_invitee_"+path)
			require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
				MinUSD: strPtr("10"), FeeUSD: strPtr("0"), WithdrawMethods: strSlicePtr([]string{"usdt"}),
				WithdrawUSDTNetworks: strSlicePtr([]string{"TRC20"}),
			}))
			require.NoError(t, db.Model(&model.AdtySiteWallet{}).
				Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
				Updates(map[string]any{"balance": 100, "frozen_usd": 100}).Error)
			comm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
				SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: "freeze-" + path,
				AmountUSD: decimal.NewFromInt(100), CoveredUSD: decimal.NewFromInt(100),
				EarningsHoldUSD: decimal.NewFromInt(100), Status: model.AdtySiteCommissionAvailable, AvailableAt: 1,
			})
			require.NoError(t, db.Create(&comm).Error)
			aff := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{
				SiteId: site.Id, UserId: inviter.Id, Status: model.AdtySiteAffiliateStatusApproved,
				SettlementEnabled: true, WithdrawalEnabled: true,
			})
			require.NoError(t, db.Create(&aff).Error)
			quote, err := QuoteAdtySiteInviteWithdrawal(inviter.Id, site.Id, decimal.NewFromInt(20), "usdt", "TRC20")
			require.NoError(t, err)

			// Pause at the database boundary used by the owner's freeze operation:
			// the site and affiliate are locked, and the new flag is not committed yet.
			freeze := db.Begin()
			require.NoError(t, freeze.Error)
			t.Cleanup(func() { _ = freeze.Rollback().Error })
			var lockedSite model.AdtySite
			require.NoError(t, model.AdtyLockForUpdate(freeze).First(&lockedSite, site.Id).Error)
			require.NoError(t, freeze.Model(&aff).Update("withdrawal_enabled", false).Error)
			var freezePID int
			require.NoError(t, freeze.Raw("SELECT pg_backend_pid()").Scan(&freezePID).Error)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			model.DB = db.WithContext(ctx)
			t.Cleanup(func() { model.DB = db })
			done := make(chan error, 1)
			go func() {
				if path == "convert" {
					done <- ConvertAdtySiteInviteCommission(inviter.Id, int64(comm.Id), decimal.NewFromInt(20), "freeze-convert")
					return
				}
				input := AdtySiteInviteWithdrawalInput{
					UserID: inviter.Id, SiteID: site.Id, Amount: decimal.NewFromInt(20),
					Method: "balance", IdempotencyKey: "freeze-" + path,
				}
				if path == "cash" {
					input.Method, input.Network = "usdt", "TRC20"
					input.AccountNo = "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE"
					input.ExpectedQuoteID, input.RequireQuote = quote.QuoteID, true
				}
				_, err := CreateAdtySiteInviteWithdrawal(input)
				done <- err
			}()
			finished := false
			var result, observationErr error
			require.Eventually(t, func() bool {
				select {
				case result = <-done:
					finished = true
					return true
				default:
				}
				var blocked int64
				observationErr = db.Raw("SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", freezePID).Scan(&blocked).Error
				return observationErr != nil || blocked > 0
			}, 5*time.Second, 10*time.Millisecond, "withdrawal must wait for the in-flight owner change")
			require.NoError(t, observationErr)
			require.NoError(t, freeze.Commit().Error)
			if !finished {
				select {
				case result = <-done:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			require.ErrorContains(t, result, "Withdrawals are paused")
			var withdrawals int64
			require.NoError(t, db.Model(&model.AdtyWithdrawal{}).Where("user_id = ?", inviter.Id).Count(&withdrawals).Error)
			assert.Zero(t, withdrawals)
			var user model.User
			require.NoError(t, db.First(&user, inviter.Id).Error)
			assert.Equal(t, inviter.Quota, user.Quota)
			require.NoError(t, db.First(&comm, comm.Id).Error)
			assert.True(t, comm.ConvertedUSD.IsZero())
		})
	}
}

func TestAdtyPG18HourlyReviewRestrictionDoesNotStopOtherSites(t *testing.T) {
	for _, unknownFailure := range []bool{false, true} {
		t.Run(fmt.Sprintf("unknown_failure_%t", unknownFailure), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.AdtySiteEarningEvent{}))
			now := time.Date(2026, 12, 3, 14, 5, 0, 0, adtyFixedBusinessLocation())
			_, restricted := createR37SiteWithOwner(t, db, "hourly_restricted")
			_, healthy := createR37SiteWithOwner(t, db, "hourly_healthy")
			_, broken := createR37SiteWithOwner(t, db, "hourly_broken")
			for _, site := range []model.AdtySite{restricted, healthy, broken} {
				require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).Update("balance", 10).Error)
			}
			pendingEvent := model.AdtyOperatingPrincipalEvent{
				SiteId: restricted.Id, EventType: model.AdtyPrincipalEventTypeOperating, Direction: "spend",
				OperationKey: "restricted-spend", Quota: -500_000, AmountUSD: decimal.NewFromInt(-1), CreatedAt: now.Add(-50 * time.Minute).Unix(),
			}
			require.NoError(t, db.Create(&pendingEvent).Error)
			require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{Kind: "balance_ledger_gap", Ref: "site-review", Status: "reviewing", SiteId: restricted.Id}).Error)
			mainUser := model.User{Username: "hourly_main_affiliate", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&mainUser).Error)
			mainAff := model.ReferralAffiliate{UserId: mainUser.Id, Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: true, WithdrawalEnabled: true}
			require.NoError(t, db.Create(&mainAff).Error)
			require.NoError(t, model.CreateReferralCommissionAccountTx(db, &model.ReferralCommissionAccount{
				AffiliateId: mainAff.Id, UserId: mainUser.Id, PendingAmount: decimal.NewFromInt(3), SettlementCurrency: "USD",
			}))
			mainCommission := model.ReferralCommission{
				ProgramKind: model.ReferralProgramMain, AffiliateId: mainAff.Id, AffiliateUserId: mainUser.Id,
				InviteeUserId: mainUser.Id, SourceType: model.ReferralSourceConsume, SourceTradeNo: "hourly-main",
				Status: model.ReferralCommissionStatusPending, CommissionAmount: decimal.NewFromInt(3), SettleAt: now.Add(-time.Hour).Unix(),
			}
			require.NoError(t, db.Create(&mainCommission).Error)
			var siteCommissions []model.ReferralCommission
			for _, site := range []model.AdtySite{restricted, healthy} {
				inviter := createR37SiteCustomer(t, db, site.Id, fmt.Sprintf("hourly_inviter_%d", site.Id))
				invitee := createR37SiteCustomer(t, db, site.Id, fmt.Sprintf("hourly_invitee_%d", site.Id))
				aff := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{
					SiteId: site.Id, UserId: inviter.Id, Status: model.AdtySiteAffiliateStatusApproved, SettlementEnabled: true, WithdrawalEnabled: true,
				})
				require.NoError(t, db.Create(&aff).Error)
				require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
					Updates(map[string]any{"balance": 2, "frozen_usd": 2}).Error)
				row := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
					SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: fmt.Sprintf("hourly-site-%d", site.Id),
					AmountUSD: decimal.NewFromInt(2), CoveredUSD: decimal.NewFromInt(2), EarningsHoldUSD: decimal.NewFromInt(2),
					Status: model.AdtySiteCommissionCovered, AvailableAt: now.Add(-time.Hour).Unix(),
				})
				require.NoError(t, db.Create(&row).Error)
				siteCommissions = append(siteCommissions, row)
			}
			if unknownFailure {
				event := pendingEvent
				event.Id, event.SiteId, event.OperationKey = 0, broken.Id, "broken-spend"
				require.NoError(t, db.Create(&event).Error)
				require.NoError(t, db.Exec(fmt.Sprintf(`CREATE FUNCTION reject_hourly_wallet() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN IF NEW.site_id = %d AND NEW.kind = 'operating' THEN RAISE EXCEPTION 'test wallet storage failure'; END IF; RETURN NEW; END $$`, broken.Id)).Error)
				require.NoError(t, db.Exec(`CREATE TRIGGER reject_hourly_wallet BEFORE UPDATE ON adty_accounts FOR EACH ROW EXECUTE FUNCTION reject_hourly_wallet()`).Error)
			}
			for range 2 {
				_, err := RunAdtyHourlySettlement(now)
				require.Error(t, err, "restricted work stays visible to the scheduler")
				account, err := model.FindReferralCommissionAccount(db, mainAff.Id)
				require.NoError(t, err)
				expectedMain := "3"
				expectedSite := model.AdtySiteCommissionAvailable
				if unknownFailure {
					expectedMain, expectedSite = "0", model.AdtySiteCommissionCovered
				}
				assert.Equal(t, expectedMain, account.AvailableAmount.String())
				for i := range siteCommissions {
					require.NoError(t, db.First(&siteCommissions[i], siteCommissions[i].Id).Error)
					status := expectedSite
					if siteCommissions[i].SiteId == restricted.Id {
						status = model.AdtySiteCommissionCovered
					}
					assert.Equal(t, status, siteCommissions[i].Status)
				}
				require.NoError(t, db.First(&pendingEvent, pendingEvent.Id).Error)
				assert.False(t, pendingEvent.Settled)
			}
		})
	}
}

func TestAdtyPG18DisabledTeamLeaderStopsNewConsumptionOnly(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
	oldReserve, oldSettle := model.AdtyTeamReserveHook, model.AdtyTeamSettleHook
	model.AdtyTeamReserveHook, model.AdtyTeamSettleHook = reserveAdtyTeamQuotaHook, settleAdtyTeamQuotaHook
	t.Cleanup(func() { model.AdtyTeamReserveHook, model.AdtyTeamSettleHook = oldReserve, oldSettle })
	member := model.User{Id: 10, Username: "member", Status: common.UserStatusEnabled, Quota: 1000}
	leader := model.User{Id: 20, Username: "leader", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&member).Error)
	require.NoError(t, db.Create(&leader).Error)
	team := model.AdtyTeam{Name: "leader-pause", LeaderUserId: leader.Id, Status: model.AdtyTeamStatusActive, SharedQuota: 1000, Discount: decimal.NewFromInt(1)}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamMember{TeamId: team.Id, UserId: member.Id, Status: model.AdtyTeamMemberActive, Role: model.AdtyTeamRoleMember}).Error)
	token := model.Token{UserId: member.Id, Key: "leader-pause-test", Status: common.TokenStatusEnabled, TeamId: team.Id, TeamKeyStatus: model.AdtyTeamMemberActive, UnlimitedQuota: true, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	spec := func(key string) model.BillingOperation {
		return model.BillingOperation{OperationKey: key, UserId: member.Id, TokenId: token.Id, TokenUnlimited: true}
	}
	_, err := model.ReserveBillingOperationChecked(spec("request:accepted-zero"), 0, true)
	require.NoError(t, err)
	_, err = model.ReserveBillingOperation(spec("request:accepted-paid"), 100)
	require.NoError(t, err)
	_, err = model.ReserveBillingOperation(spec("request:accepted-refund"), 100)
	require.NoError(t, err)
	require.NoError(t, db.Model(&leader).Update("status", common.UserStatusDisabled).Error)
	for _, amount := range []int{0, 100} {
		key := fmt.Sprintf("request:denied-%d", amount)
		_, err := model.ReserveBillingOperationChecked(spec(key), amount, true)
		require.Error(t, err)
		var count int64
		require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", key).Count(&count).Error)
		assert.Zero(t, count, "a denied request must leave no financial reservation")
	}
	info := &relaycommon.RelayInfo{UserId: member.Id, TokenId: token.Id, BillingPayerKind: model.BillingPayerTeam, BillingPayerTeamID: team.Id}
	require.Error(t, RevalidateRealtimeTurnAccess(nil, info), "existing realtime sessions must refuse a new turn")
	_, err = model.ReserveBillingOperation(spec("request:accepted-zero"), 100)
	require.NoError(t, err, "zero-quota requests accepted before disablement may finish reserving")
	for _, item := range []struct {
		key    string
		target int
		refund bool
	}{
		{"request:accepted-zero", 150, false}, {"request:accepted-paid", 50, false}, {"request:accepted-refund", 0, true},
	} {
		require.NoError(t, model.QueueBillingSettlement(item.key, item.target, item.refund))
		_, _, err := model.ApplyBillingSettlement(item.key)
		require.NoError(t, err)
	}
	require.NoError(t, db.First(&team, team.Id).Error)
	assert.Equal(t, int64(800), team.SharedQuota)
	require.NoError(t, db.First(&member, member.Id).Error)
	assert.Equal(t, 1000, member.Quota, "all changes stay on the original team")
	require.NoError(t, db.Model(&leader).Update("status", common.UserStatusEnabled).Error)
	_, err = model.ReserveBillingOperation(spec("request:after-reenable"), 50)
	require.NoError(t, err)
	require.NoError(t, RevalidateRealtimeTurnAccess(nil, info))
}

func TestAdtyPG18ClosedCommissionKeepsOriginalFreeze(t *testing.T) {
	for _, mode := range []string{"covered", "risk", "partial_void"} {
		t.Run(mode, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			root := model.User{Username: "closed-freeze-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&root).Error)
			owner, site := createR37SiteWithOwner(t, db, "closed-freeze")
			require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
			inviter := createR37SiteCustomer(t, db, site.Id, "closed-inviter")
			invitee := createR37SiteCustomer(t, db, site.Id, "closed-invitee")
			aff := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{SiteId: site.Id, UserId: inviter.Id, Status: model.AdtySiteAffiliateStatusApproved, SettlementEnabled: true})
			require.NoError(t, db.Create(&aff).Error)
			now := time.Now().Unix()
			row := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: "closed-freeze-" + mode, AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10), EarningsHoldUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionCovered, ObservationDays: 7, CoveredAt: now - 86400, AvailableAt: now + 6*86400, CreatedAt: now - 2*86400})
			if mode == "risk" {
				row.Status = model.AdtySiteCommissionRiskHeld
				row.CoveredUSD = decimal.Zero
				row.EarningsHoldUSD = decimal.Zero
				row.CoveredAt, row.AvailableAt = 0, 0
			}
			if mode == "partial_void" {
				row.Status = model.AdtySiteCommissionPendingCoverage
				row.CommissionAmount = decimal.NewFromInt(20)
			}
			require.NoError(t, db.Create(&row).Error)
			require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id=? AND kind=?", site.Id, model.AdtySiteWalletEarnings).Updates(map[string]any{"balance": 100, "frozen_usd": row.EarningsHoldUSD}).Error)
			var err error
			if mode == "partial_void" {
				err = VoidClosedSiteInviteCommissionForActor(int64(row.Id), root.Id, common.RoleRootUser, false, "void uncovered only", "", "")
			} else {
				err = ReleaseClosedSiteInviteCommissionForActor(int64(row.Id), root.Id, common.RoleRootUser, false, "verified risk", "", "")
			}
			require.NoError(t, err)
			require.NoError(t, db.First(&row, row.Id).Error)
			assert.Equal(t, int64(7), row.ObservationDays)
			assert.Equal(t, model.AdtySiteCommissionCovered, row.Status)
			assert.Greater(t, row.AvailableAt, now+5*86400)
			assert.Greater(t, row.AvailableAt, row.CoveredAt)
			_ = owner
		})
	}
}

func TestAdtyPG18SiteOpenWaitsForTierTermsUpdate(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	previous := *adty_setting.GetResellerSetting()
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{"enabled": "true", "root_domains": `["adtyai-fz.top"]`}))
	t.Cleanup(func() { *adty_setting.GetResellerSetting() = previous })
	actor := model.User{Username: "tier-open-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&actor).Error)
	oldCost, newCost := decimal.RequireFromString("0.9"), decimal.RequireFromString("0.7")
	tier := model.AdtySiteTier{Code: "open-tier", Name: "Open tier", Enabled: true, CostFactor: &oldCost}
	require.NoError(t, db.Create(&tier).Error)
	update := db.Begin()
	require.NoError(t, update.Error)
	t.Cleanup(func() { _ = update.Rollback().Error })
	require.NoError(t, update.Model(&tier).Update("cost_factor", newCost).Error)
	var updatePID int
	require.NoError(t, update.Raw("SELECT pg_backend_pid()").Scan(&updatePID).Error)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	model.DB = db.WithContext(ctx)
	t.Cleanup(func() { model.DB = db })
	type outcome struct {
		site *model.AdtySite
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		site, _, _, err := OpenAdtySiteWithAudit(0, "tiernew", model.AdtySiteOpenedByAdmin, AdtySitePreset{OperatorId: actor.Id, TierCode: tier.Code, TierMode: AdtySiteTierModeManual, NewOwner: &AdtyNewOwnerInput{Username: "tier-new-owner", Password: "StrongPassword123!"}})
		done <- outcome{site, err}
	}()
	var result outcome
	finished := false
	var observationErr error
	require.Eventually(t, func() bool {
		select {
		case result = <-done:
			finished = true
			return true
		default:
		}
		var blocked int64
		observationErr = db.Raw("SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", updatePID).Scan(&blocked).Error
		return observationErr != nil || blocked > 0
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, observationErr)
	assert.False(t, finished, "site opening must wait for committed tier terms")
	require.NoError(t, update.Commit().Error)
	if !finished {
		select {
		case result = <-done:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	require.NoError(t, result.err)
	require.NotNil(t, result.site.TierCostFactor)
	assert.True(t, result.site.TierCostFactor.Equal(newCost), "new sites must use the committed supply factor")
}

func TestAdtyPG18WithdrawalEquivalentTransactionCannotPayTwice(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	root := model.User{Username: "receipt-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	user := model.User{Username: "receipt-aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&user).Error)
	aff := model.ReferralAffiliate{UserId: user.Id, Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: true, WithdrawalEnabled: true}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, model.CreateReferralCommissionAccountTx(db, &model.ReferralCommissionAccount{AffiliateId: aff.Id, UserId: user.Id, FrozenAmount: decimal.NewFromInt(10), SettlementCurrency: "USD"}))
	legacyTx := "0X" + strings.Repeat("Ab", 32)
	legacyKey := fmt.Sprintf("%x", sha256.Sum256([]byte("usdt|BEP20|"+legacyTx)))
	prior := model.AdtyWithdrawal{Domain: model.AdtyWithdrawalDomainSiteOwner, UserId: 999, Method: "usdt", Network: "BEP20", TxID: legacyTx, ReceiptKey: &legacyKey, Status: model.AdtySiteWithdrawPaid}
	require.NoError(t, db.Create(&prior).Error)
	row := model.AdtyWithdrawal{Domain: model.AdtyWithdrawalDomainMainReferral, UserId: user.Id, AffiliateId: aff.Id, AmountUSD: decimal.NewFromInt(10), NetUSD: decimal.NewFromInt(10), Method: "usdt", Network: "BEP20", Status: model.ReferralWithdrawalStatusApproved}
	require.NoError(t, db.Create(&row).Error)
	svc := &ReferralService{}
	for _, txID := range []string{strings.Repeat("ab", 32), "0x" + strings.Repeat("AB", 32)} {
		err := svc.MarkWithdrawalPaidForActor(int(row.Id), root.Id, common.RoleRootUser, false, txID, "", "verified transfer", "", "")
		require.ErrorContains(t, err, "already used")
		require.NoError(t, db.First(&row, row.Id).Error)
		assert.Equal(t, model.ReferralWithdrawalStatusApproved, row.Status)
	}
	assert.NotEqual(t, adtyWithdrawalReceiptKey("alipay", "", "ABC"), adtyWithdrawalReceiptKey("alipay", "", "abc"))
}

func openIsolatedServicePG18DB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("ADTY_TEST_PG_DSN not set")
	}
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")

	baseDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlBase, err := baseDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlBase.Close() })

	var versionNum int
	require.NoError(t, baseDB.Raw("SHOW server_version_num").Scan(&versionNum).Error)
	require.GreaterOrEqual(t, versionNum, 180000, "PostgreSQL 18+ required")

	schema := fmt.Sprintf("adty_test_svc_conc_%d", time.Now().UnixNano())
	require.NoError(t, baseDB.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = baseDB.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error
	})

	// The test runner accepts both PostgreSQL URLs and keyword DSNs. A URL
	// suffix on a keyword DSN can leave all tests using the public schema.
	schemaDSN := dsn + " search_path=" + schema
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		query := u.Query()
		query.Set("search_path", schema)
		u.RawQuery = query.Encode()
		schemaDSN = u.String()
	}
	pgDB, err := gorm.Open(postgres.Open(schemaDSN), &gorm.Config{})
	require.NoError(t, err)
	sqlPG, err := pgDB.DB()
	require.NoError(t, err)
	sqlPG.SetMaxOpenConns(16)
	sqlPG.SetMaxIdleConns(8)
	t.Cleanup(func() { _ = sqlPG.Close() })
	var currentSchema string
	require.NoError(t, pgDB.Raw("SELECT current_schema()").Scan(&currentSchema).Error)
	require.Equal(t, schema, currentSchema, "refusing to migrate outside the isolated schema")

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMapRWMutex.Unlock()
	model.DB = pgDB
	model.LOG_DB = pgDB
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		InvalidateAdtySiteCache()
	})

	require.NoError(t, pgDB.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.Token{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.SystemTask{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyBalanceLedger{},
		&model.AdtyNotificationPublication{},
		&model.AdtyOutboxDelivery{},
		&model.AdtyVoucher{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTeamInvite{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyTicketImage{},
		&model.AdtyTelegramBinding{},
	))
	require.NoError(t, pgDB.AutoMigrate(model.AdtySiteTables()...))
	require.NoError(t, pgDB.AutoMigrate(model.ReferralTables()...))
	// This fixture creates tables directly rather than through normal startup.
	// Install managed indexes explicitly before exercising repeated migrations.
	t.Setenv("SQL_DSN", pgDB.Dialector.(*postgres.Dialector).DSN)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.MaintainManagedIndexes(context.Background()))
	return pgDB
}

func TestAdtyPG18SettlementAcrossTierChanges(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.AdtySiteEarningEvent{}))
	owner := model.User{Username: "tier_owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{Subdomain: "tier-settle", OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	now := time.Date(2026, 12, 3, 14, 0, 0, 0, adtyFixedBusinessLocation())
	day := adtySettleCutoffDay(now)
	high, low := decimal.RequireFromString("0.7"), decimal.RequireFromString("0.9")
	require.NoError(t, db.Create(&[]model.AdtySiteTier{
		{Code: "high", CostFactor: &high, Enabled: true}, {Code: "low", CostFactor: &low, Enabled: true},
	}).Error)
	// Earlier history activates the incremental reconciliation window.
	for i, fact := range []struct {
		day, tier, billed string
		quota             int
	}{
		{"2026-12-02", "high", "1.4", 700000}, {day, "high", "1.4", 700000},
		{day, "low", "1.8", 900000}, {day, "high", "1.4", 700000},
	} {
		updated, err := SetAdtySiteTier(site.Id, fact.tier, AdtySiteTierModeManual, now.Unix()-60+int64(i))
		require.NoError(t, err)
		factor, ok := AdtySiteCostFactor(updated)
		require.True(t, ok)
		key := fmt.Sprintf("request:tier-change-%d", i)
		price, err := model.EncodeRequestPriceSnapshot(&model.RequestPriceSnapshot{
			GroupRatio: "1", SiteCostFactor: factor.String(), BilledGroupRatio: fact.billed, SiteMarkupRatio: "1",
			ModelBasePrice: "1", FinalPrice: fact.billed, Currency: "USD", BillingUnit: model.BillingUnitPerCall,
			RuleVersion: model.RequestPriceSnapshotVersion, AcceptedAt: now.Unix() - 60,
		})
		require.NoError(t, err)
		require.NoError(t, db.Create(&model.BillingOperation{
			OperationKey: key, Kind: "request", SiteId: site.Id, UserId: 101, PriceSnapshot: price,
		}).Error)
		require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
			OperationKey: key, SiteId: site.Id, SiteOwnerUserId: owner.Id, UserId: 101,
			Day: fact.day, Quota: fact.quota, Markup: 2, CostFactor: factor.InexactFloat64(), CreatedAt: now.Unix() - 60,
		}).Error)
	}
	_, err := settleAdtySiteHourStep1(site.Id, "2026-12-03T13", now.Unix(), now.Unix())
	require.NoError(t, err)
	// Simulate an existing hold and retry through the normal recovery entry point.
	require.NoError(t, db.Model(&site).Update("settle_hold_reason", "previous mismatch").Error)
	resumed, err := ResumeAdtySiteSettlement(site.Id, owner.Id, now)
	require.NoError(t, err)
	require.Empty(t, resumed.SettleHoldReason)
	_, err = settleAdtySite(site.Id, day, now.Unix())
	require.NoError(t, err)
	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&wallet).Error)
	assert.Equal(t, "3", wallet.Balance.String())
	rows, err := adtySiteEarningRows([]int{site.Id}, day, day)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "2.3", rows[0].Earning.String())

	require.NoError(t, db.Model(&rows[0]).Update("earning", decimal.RequireFromString("2.29")).Error)
	_, err = settleAdtySite(site.Id, day, now.Unix())
	require.NoError(t, err)
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Contains(t, site.SettleHoldReason, "2.99000000")
	assert.Contains(t, site.SettleHoldReason, "3.00000000")
	retried, err := ResumeAdtySiteSettlement(site.Id, owner.Id, now)
	require.NoError(t, err)
	assert.Equal(t, site.SettleHoldReason, retried.SettleHoldReason)
}

func TestAdtyPG18ConcurrencySiteCloseVsWalletAndWithdraw(t *testing.T) {
	db := openIsolatedServicePG18DB(t)

	root := model.User{Username: "pg18_conc_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "pg18_conc_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)

	// Seed site withdrawal rules so CreateAdtySiteWithdrawal exercises options -> sites -> wallets lock order.
	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{
		MinUSD:   "10",
		Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1"},
	}, root.Id)
	require.NoError(t, err)

	cf := decimal.RequireFromString("0.5")
	tier := model.AdtySiteTier{
		Code:       "pg18_tier",
		Name:       "PG18 Tier",
		CostFactor: &cf,
		DepositUSD: decimal.RequireFromString("100"),
		Enabled:    true,
	}
	require.NoError(t, db.Create(&tier).Error)

	site := model.AdtySite{
		OwnerUserId:                owner.Id,
		Subdomain:                  "pg18-conc-site",
		Status:                     model.AdtySiteStatusClosing,
		CloseExecuteAt:             time.Now().Unix() - 1,
		TierCode:                   tier.Code,
		CostFactor:                 &cf,
		AllowedGroups:              `["default"]`,
		MarketingPolicyInitialized: true,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.RequireFromString("100")}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.RequireFromString("100"), RequiredBalance: decimal.RequireFromString("100"), CycleTierUSD: decimal.RequireFromString("100")}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletOperating, Balance: decimal.Zero}).Error)

	const workers = 8
	start := make(chan struct{})
	errCh := make(chan error, workers+2)
	var wg sync.WaitGroup

	// Concurrent earning-to-margin transfers.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			err := TransferAdtyEarningToMargin(site.Id, owner.Id, decimal.RequireFromString("10"), fmt.Sprintf("e2m-%d", idx))
			if isPGDeadlockErr(err) {
				errCh <- fmt.Errorf("earning-to-margin worker %d hit PG deadlock 40P01: %w", idx, err)
			}
		}(i)
	}

	// Concurrent site withdrawals.
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
				SiteID:      site.Id,
				OwnerID:     owner.Id,
				AmountUSD:   decimal.RequireFromString("15"),
				Method:      "usdt",
				Network:     "TRC20",
				AccountNo:   "TNPeeaaFB7K9cmo4uQpcU32zGK8G1NYqeL",
				ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(14)), IdempotencyKey: fmt.Sprintf("sw-%d", idx),
			})
			if isPGDeadlockErr(err) {
				errCh <- fmt.Errorf("site-withdraw worker %d hit PG deadlock 40P01: %w", idx, err)
			}
		}(i)
	}

	// Concurrent site close racing all wallet mutations.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		err := ExecuteAdtySiteClose(site.Id, time.Now().Unix())
		if isPGDeadlockErr(err) {
			errCh <- fmt.Errorf("site-close hit PG deadlock 40P01: %w", err)
		} else if err != nil {
			errCh <- fmt.Errorf("site-close failed unexpectedly: %w", err)
		}
	}()

	close(start)
	wg.Wait()
	close(errCh)

	for e := range errCh {
		require.NoError(t, e)
	}

	var finalSite model.AdtySite
	require.NoError(t, db.First(&finalSite, site.Id).Error)
	assert.Equal(t, model.AdtySiteStatusClosed, finalSite.Status)

	var earnW, marginW model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnW).Error)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&marginW).Error)
	assert.False(t, earnW.Balance.IsNegative(), "earnings balance must never go negative")
	assert.False(t, earnW.FrozenUSD.IsNegative(), "earnings frozen must never go negative")
	assert.True(t, earnW.Balance.GreaterThanOrEqual(earnW.FrozenUSD), "earnings available must never go negative")
	assert.False(t, marginW.Balance.IsNegative(), "margin balance must never go negative")
	// Conservation: total balance across earnings + margin remains 200 (withdrawals only freeze earnings, transfers move earnings->margin).
	assert.True(t, earnW.Balance.Add(marginW.Balance).Equal(decimal.RequireFromString("200")),
		"expected earnings(%s)+margin(%s)=200", earnW.Balance.String(), marginW.Balance.String())
}

func TestAdtyPG18ConcurrencyReferralWithdrawVsOptionUpdates(t *testing.T) {
	db := openIsolatedServicePG18DB(t)

	root := model.User{Username: "pg18_ref_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	affUser := model.User{Username: "pg18_ref_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&affUser).Error)

	require.NoError(t, db.Create(&model.Option{Key: adty_setting.ReferralKeyWithdrawCNYRate, Value: "7.20"}).Error)
	require.NoError(t, db.Create(&model.Option{Key: adty_setting.ReferralKeyWithdrawCNYRateUpdatedAt, Value: fmt.Sprintf("%d", time.Now().Unix())}).Error)
	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{
		MinUSD:   "10",
		Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1"},
	}, root.Id)
	require.NoError(t, err)

	aff := model.ReferralAffiliate{
		UserId:            affUser.Id,
		InviteCode:        "PG18CONCREF",
		Status:            "active",
		WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(&aff).Error)
	acct := model.AdtyAccount{
		Domain:    model.AdtyAccountDomainMainReferral,
		OwnerId:   int64(aff.Id),
		Kind:      model.AdtyAccountKindCommission,
		UserId:    affUser.Id,
		Currency:  "USD",
		Balance:   decimal.RequireFromString("100.000000"),
		FrozenUSD: decimal.Zero,
	}
	require.NoError(t, db.Create(&acct).Error)

	svc := &ReferralService{}
	start := make(chan struct{})
	errCh := make(chan error, 12)
	var wg sync.WaitGroup

	// 6 concurrent Alipay withdrawals racing 4 concurrent options updates.
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := svc.CreateWithdrawal(ReferralWithdrawalCreateInput{
				UserId:         affUser.Id,
				Amount:         decimal.RequireFromString("25.00"),
				AccountType:    model.ReferralWithdrawToAlipay,
				AccountNo:      "alice@example.com",
				AccountName:    "Alice",
				IdempotencyKey: fmt.Sprintf("pg18-rw-%d", idx),
			})
			if isPGDeadlockErr(err) {
				errCh <- fmt.Errorf("referral-withdraw worker %d hit PG deadlock 40P01: %w", idx, err)
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			err := model.UpdateOption(adty_setting.ReferralKeyWithdrawCNYRate, fmt.Sprintf("7.2%d", idx))
			if isPGDeadlockErr(err) {
				errCh <- fmt.Errorf("option-update worker %d hit PG deadlock 40P01: %w", idx, err)
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(errCh)

	for e := range errCh {
		require.NoError(t, e)
	}

	var afterAcct model.AdtyAccount
	require.NoError(t, db.First(&afterAcct, acct.Id).Error)
	assert.False(t, afterAcct.Balance.IsNegative())
	assert.False(t, afterAcct.FrozenUSD.IsNegative())
	assert.True(t, afterAcct.Balance.Add(afterAcct.FrozenUSD).Equal(decimal.RequireFromString("100.000000")),
		"expected balance(%s)+frozen(%s)=100", afterAcct.Balance.String(), afterAcct.FrozenUSD.String())
}

func TestAdtyPG18ConcurrencySiteInviteSettleVsConvert(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyPrincipalConsumeEvent{}))
	now := time.Now().Unix()

	owner := model.User{Username: "pg18_si_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Username: "pg18_si_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	invitee := model.User{Username: "pg18_si_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, db.Create(&invitee).Error)

	capUSD := decimal.NewFromInt(1000)
	site := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "pg18si",
		Status:      model.AdtySiteStatusActive,
		MarketingPolicy: model.AdtySiteMarketingPolicy{
			PendingCoverageCap: &capUSD,
		},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id IN ?", []int{inviter.Id, invitee.Id}).Update("site_id", site.Id).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: site.Id, Rate: decimal.RequireFromString("0.10"), Enabled: true,
	}))
	require.NoError(t, EnsureAdtySiteWallets(site.Id))
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletEarnings, decimal.NewFromInt(500), AdtySiteWalletChange{
		Type: "seed", RefType: "test", RefID: "seed-si", IdempotencyKey: "pg18-si-seed-earn",
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id,
		BoundAt: now - 3600,
	}).Error)

	// Pre-seed covered site_invite commissions (holding earnings frozen_usd) for ConvertAdtySiteInviteCommission to race against!
	preCommIDs := make([]int64, 0, 6)
	for i := 0; i < 6; i++ {
		require.NoError(t, db.Model(&model.AdtySiteWallet{}).
			Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletEarnings).
			Update("frozen_usd", gorm.Expr("frozen_usd + ?", decimal.NewFromInt(5))).Error)
		row := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
			SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id,
			TradeNo: fmt.Sprintf("PRE_SI_%d", i), AmountUSD: decimal.NewFromInt(5),
			Status: model.AdtySiteCommissionCovered, EarningsHoldUSD: decimal.NewFromInt(5),
			CreatedAt: now - 100,
		})
		require.NoError(t, db.Create(&row).Error)
		preCommIDs = append(preCommIDs, int64(row.Id))
	}
	// Seed unsettled principal consume events for settleSiteInviteConsumeHourTx.
	for i := 0; i < 8; i++ {
		require.NoError(t, db.Create(&model.AdtyPrincipalConsumeEvent{
			OperationKey: fmt.Sprintf("pg18:si:op:%d", i),
			Direction:    "consume",
			UserId:       invitee.Id, SiteId: site.Id,
			Quota: 5_000_000, AmountUSD: decimal.NewFromInt(10),
			CreatedAt: now - 120 + int64(i), Settled: false,
		}).Error)
	}

	start := make(chan struct{})
	errCh := make(chan error, 12)
	var wg sync.WaitGroup

	// 4 concurrent hourly site_invite settlements racing 4 concurrent balance conversions!
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := settleSiteInviteConsumeHourTx(fmt.Sprintf("2026-11-28T%02d", 10+idx), now, now, site.Id)
			if isPGDeadlockErr(err) {
				errCh <- fmt.Errorf("site-invite settle worker %d hit PG deadlock 40P01: %w", idx, err)
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			err := ConvertAdtySiteInviteCommission(inviter.Id, preCommIDs[idx], decimal.NewFromInt(5), fmt.Sprintf("pg18-conv-%d", idx))
			if isPGDeadlockErr(err) {
				errCh <- fmt.Errorf("site-invite convert worker %d hit PG deadlock 40P01: %w", idx, err)
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(errCh)

	for e := range errCh {
		require.NoError(t, e)
	}
}

func TestPG18PricingDataAndVersionShareSnapshot(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySitePrice{}))
	var pgVersion int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&pgVersion).Error)
	t.Logf("PostgreSQL server_version_num=%d", pgVersion)
	site := model.AdtySite{Subdomain: "pricing-snapshot", Status: model.AdtySiteStatusActive, PriceVersion: 1}
	require.NoError(t, db.Create(&site).Error)
	price := model.AdtySitePrice{SiteId: site.Id, Markup: decimal.NewFromInt(2), Version: 1}
	require.NoError(t, db.Create(&price).Error)
	var committed atomic.Bool
	callback := "fix4:price_read_concurrent_commit"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Error != nil || tx.Statement.Schema == nil || tx.Statement.Schema.Table != "adty_site_prices" {
			return
		}
		if _, ok := tx.Statement.Dest.(*[]model.AdtySitePrice); !ok || !committed.CompareAndSwap(false, true) {
			return
		}
		// This is a second real PG connection committing after the reader
		// materialized prices and before it queries the version token.
		err := db.Transaction(func(writer *gorm.DB) error {
			if err := writer.Exec("SET LOCAL statement_timeout = '5s'").Error; err != nil {
				return err
			}
			var locked model.AdtySite
			if err := model.AdtyLockForUpdate(writer).First(&locked, site.Id).Error; err != nil {
				return err
			}
			if err := writer.Model(&model.AdtySitePrice{}).Where("id = ?", price.Id).Updates(map[string]any{"markup": decimal.RequireFromString("1.5"), "version": int64(2)}).Error; err != nil {
				return err
			}
			return model.UpsertAdtySitePriceScopeVersionTx(writer, site.Id, 0, 2, false)
		})
		if err != nil {
			tx.AddError(err)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
	prices, version, err := LoadAdtySitePricing(site.Id, 0)
	require.NoError(t, err)
	require.True(t, committed.Load())
	require.Len(t, prices, 1)
	assert.True(t, prices[0].Markup.Equal(decimal.NewFromInt(2)))
	assert.Equal(t, int64(1), version, "an old price must never receive the concurrent writer's new optimistic-lock token")
	assert.Equal(t, prices[0].Version, version)
}

func TestAuthPG18TOTPWaitsForPendingFifthFailureBeforeComparison(t *testing.T) {
	for _, path := range []string{"login", "deletion_factor"} {
		t.Run(path, func(t *testing.T) {
			db, user, _, liveCode, wrongCode := seedPG18TOTPVerification(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			t.Cleanup(cancel)
			db = db.WithContext(ctx)
			model.DB = db
			challenge, err := StartLoginVerificationOnSite(&user, "password", 0)
			require.NoError(t, err)
			flow, err := model.GetAuthFlow(challenge.FlowToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id})
			require.NoError(t, err)
			type attemptResult struct {
				accepted bool
				err      error
			}
			verify := func(code string) attemptResult {
				if path == "login" {
					bundle, verifyErr := VerifyLoginCodeOnSite(challenge.FlowToken, code, "127.0.0.1", "totp-comparison-budget", 0)
					return attemptResult{accepted: bundle != nil, err: verifyErr}
				}
				// Each request owns its snapshot; sharing the object across workers
				// would add a Go data race unrelated to the database budget.
				factor, readErr := model.GetTwoFAByUserId(user.Id)
				if readErr != nil {
					return attemptResult{err: readErr}
				}
				if factor == nil {
					return attemptResult{err: model.ErrTwoFANotEnabled}
				}
				valid, verifyErr := factor.ValidateTOTPAndUpdateUsage(code)
				return attemptResult{accepted: valid, err: verifyErr}
			}
			for range 4 {
				result := verify(wrongCode)
				require.False(t, result.accepted)
				if path == "login" {
					require.ErrorIs(t, result.err, ErrVerificationFailed)
				} else {
					require.NoError(t, result.err)
				}
			}
			var before model.TwoFA
			require.NoError(t, db.Where("user_id = ?", user.Id).First(&before).Error)
			require.Equal(t, 4, before.FailedAttempts)
			require.Nil(t, before.LockedUntil)

			reachedFifthUpdate := make(chan int, 1)
			releaseFifth := make(chan struct{})
			var releaseOnce sync.Once
			var heldFifth atomic.Bool
			var claimQueries atomic.Int32
			const updateCallback = "test:hold_fifth_totp_failure_update"
			const queryCallback = "test:observe_totp_claim_before_fifth_commits"
			var updateRegistered, queryRegistered bool
			var workers sync.WaitGroup
			t.Cleanup(func() {
				releaseOnce.Do(func() { close(releaseFifth) })
				cancel()
				done := make(chan struct{})
				go func() { workers.Wait(); close(done) }()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("TOTP workers did not exit after barrier release and cancellation")
				}
				if updateRegistered {
					assert.NoError(t, db.Callback().Update().Remove(updateCallback))
				}
				if queryRegistered {
					assert.NoError(t, db.Callback().Query().Remove(queryCallback))
				}
			})
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register(updateCallback, func(tx *gorm.DB) {
				updates, ok := tx.Statement.Dest.(map[string]any)
				if tx.Statement.Table != "two_fas" || !ok || updates["failed_attempts"] != 5 || !heldFifth.CompareAndSwap(false, true) {
					return
				}
				// Both implementations have finished the real wrong comparison and
				// hold this row before issuing its fifth-failure UPDATE.
				var holderPID int
				if err := tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT pg_backend_pid()").Scan(&holderPID).Error; err != nil {
					tx.AddError(err)
					return
				}
				reachedFifthUpdate <- holderPID
				select {
				case <-releaseFifth:
				case <-ctx.Done():
					tx.AddError(ctx.Err())
				}
			}))
			updateRegistered = true
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(queryCallback, func(tx *gorm.DB) {
				locking, locked := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
				selected := strings.Join(tx.Statement.Selects, " ")
				if tx.Statement.Table == "two_fas" && locked && locking.Strength == "UPDATE" &&
					strings.Contains(selected, "last_totp_step") && !strings.Contains(selected, "secret") {
					// The final claim is reached only after a successful real match.
					// A serialized admission read includes the seed and is earlier.
					claimQueries.Add(1)
				}
			}))
			queryRegistered = true
			fifthResult := make(chan attemptResult, 1)
			workers.Go(func() { fifthResult <- verify(wrongCode) })
			var holderPID int
			select {
			case holderPID = <-reachedFifthUpdate:
			case <-ctx.Done():
				t.Fatal("the fifth real wrong TOTP did not reach its locked failure UPDATE: ", ctx.Err())
			}
			sixthResult := make(chan attemptResult, 1)
			workers.Go(func() { sixthResult <- verify(liveCode) })
			var observationErr error
			require.Eventually(t, func() bool {
				var blocked bool
				observationErr = db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)) AND query LIKE '%two_fas%' AND query LIKE '%FOR UPDATE%')", holderPID).Scan(&blocked).Error
				return observationErr == nil && blocked
			}, 5*time.Second, 10*time.Millisecond, "the sixth request must reach the row held by the fifth real failed comparison")
			require.NoError(t, observationErr)
			assert.Zero(t, claimQueries.Load(), "the sixth valid TOTP must wait before matching; reaching Claim proves a sixth real comparison already ran")
			releaseOnce.Do(func() { close(releaseFifth) })
			for _, resultChannel := range []<-chan attemptResult{fifthResult, sixthResult} {
				select {
				case result := <-resultChannel:
					assert.False(t, result.accepted)
					assert.ErrorIs(t, result.err, model.ErrTwoFALocked)
				case <-ctx.Done():
					t.Fatal("TOTP request did not finish after releasing the fifth failure: ", ctx.Err())
				}
			}
			var after model.TwoFA
			require.NoError(t, db.Where("user_id = ?", user.Id).First(&after).Error)
			assert.Equal(t, 5, after.FailedAttempts)
			require.NotNil(t, after.LockedUntil)
			assert.True(t, after.LockedUntil.After(time.Now()))
			assert.Equal(t, before.LastTOTPStep, after.LastTOTPStep)
			var persistedFlow model.AuthFlow
			require.NoError(t, db.First(&persistedFlow, flow.Id).Error)
			assert.Nil(t, persistedFlow.ConsumedAt)
			assert.Equal(t, flow.Payload, persistedFlow.Payload)
			var sessions, proofs int64
			require.NoError(t, db.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Count(&sessions).Error)
			require.NoError(t, db.Model(&model.AuthFlow{}).Where("user_id = ? AND purpose = ?", user.Id, model.AuthFlowPurposeSecurityProof).Count(&proofs).Error)
			assert.EqualValues(t, 1, sessions, "only the fixture's browser session may remain")
			assert.Zero(t, proofs)
		})
	}
}

func TestAuthPG18TOTPProofInsertFailureRestoresUnclaimedStep(t *testing.T) {
	db, user, identity, liveCode, wrongCode := seedPG18TOTPVerification(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	db = db.WithContext(ctx)
	model.DB = db
	// Preserve a real failure as well as the anti-replay watermark when the
	// resulting proof cannot be persisted.
	factor, err := model.GetTwoFAByUserId(user.Id)
	require.NoError(t, err)
	valid, err := factor.ValidateTOTPAndUpdateUsage(wrongCode)
	require.NoError(t, err)
	require.False(t, valid)
	var before model.TwoFA
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&before).Error)
	require.Equal(t, 1, before.FailedAttempts)

	insertErr := errors.New("synthetic security proof insert failure")
	var injected atomic.Bool
	const callback = "test:fail_totp_security_proof_insert"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		flow, ok := tx.Statement.Dest.(*model.AuthFlow)
		if ok && flow.UserId == user.Id && flow.Purpose == model.AuthFlowPurposeSecurityProof {
			injected.Store(true)
			tx.AddError(insertErr)
		}
	}))
	callbackRegistered := true
	t.Cleanup(func() {
		if callbackRegistered {
			assert.NoError(t, db.Callback().Create().Remove(callback))
		}
	})
	input := VerificationInput{Method: VerificationMethodTwoFA, Scope: VerificationScopeAccountDelete, Code: liveCode}
	proof, err := VerifySecurityInput(identity, input)
	assert.Nil(t, proof)
	require.ErrorIs(t, err, insertErr)
	require.True(t, injected.Load(), "the real verification must reach its resulting proof insert")
	var after model.TwoFA
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&after).Error)
	assert.Equal(t, before.LastTOTPStep, after.LastTOTPStep, "an unissued proof must not spend a TOTP time step")
	assert.Equal(t, before.FailedAttempts, after.FailedAttempts, "an unissued proof must not clear the committed failure budget")
	assert.Equal(t, before.LockedUntil, after.LockedUntil)
	assert.Equal(t, before.LastUsedAt, after.LastUsedAt)
	var proofCount int64
	require.NoError(t, db.Model(&model.AuthFlow{}).Where("user_id = ? AND purpose = ?", user.Id, model.AuthFlowPurposeSecurityProof).Count(&proofCount).Error)
	assert.Zero(t, proofCount)
	require.NoError(t, db.Callback().Create().Remove(callback))
	callbackRegistered = false
	proof, err = VerifySecurityInput(identity, input)
	require.NoError(t, err, "the same real TOTP must remain usable after the proof transaction rolled back")
	require.NotNil(t, proof)
	_, err = VerifySecurityInput(identity, input)
	assert.ErrorIs(t, err, ErrVerificationFailed, "a successfully issued proof must still prevent replay")
	require.NoError(t, db.Model(&model.AuthFlow{}).Where("user_id = ? AND purpose = ?", user.Id, model.AuthFlowPurposeSecurityProof).Count(&proofCount).Error)
	assert.EqualValues(t, 1, proofCount)
}

func TestAuthPG18TOTPClaimRejectsMatchedCodeAfterFifthFailure(t *testing.T) {
	for _, path := range []string{"login", "step_up"} {
		t.Run(path, func(t *testing.T) {
			db, user, identity, liveCode, wrongCode := seedPG18TOTPVerification(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			t.Cleanup(cancel)
			db = db.WithContext(ctx)
			model.DB = db
			challenge, err := StartLoginVerificationOnSite(&user, "password", 0)
			require.NoError(t, err)
			flow, err := model.GetAuthFlow(challenge.FlowToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id})
			require.NoError(t, err)
			var before model.TwoFA
			require.NoError(t, db.Where("user_id = ?", user.Id).First(&before).Error)
			type attemptResult struct {
				accepted bool
				err      error
			}
			verify := func(code string) attemptResult {
				if path == "login" {
					bundle, verifyErr := VerifyLoginCodeOnSite(challenge.FlowToken, code, "127.0.0.1", "totp-pending-claim", 0)
					return attemptResult{accepted: bundle != nil, err: verifyErr}
				}
				proof, verifyErr := VerifySecurityInput(identity, VerificationInput{Method: VerificationMethodTwoFA, Scope: VerificationScopeAccountDelete, Code: code})
				return attemptResult{accepted: proof != nil, err: verifyErr}
			}

			reachedClaim := make(chan struct{}, 1)
			releaseClaim := make(chan struct{})
			var releaseOnce sync.Once
			var heldClaim atomic.Bool
			var workers sync.WaitGroup
			const callback = "test:hold_matched_totp_before_final_claim"
			var callbackRegistered bool
			t.Cleanup(func() {
				releaseOnce.Do(func() { close(releaseClaim) })
				cancel()
				done := make(chan struct{})
				go func() { workers.Wait(); close(done) }()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("matched TOTP worker did not exit after barrier release and cancellation")
				}
				if callbackRegistered {
					assert.NoError(t, db.Callback().Query().Remove(callback))
				}
			})
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				locking, locked := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
				selected := strings.Join(tx.Statement.Selects, " ")
				if tx.Statement.Table != "two_fas" || !locked || locking.Strength != "UPDATE" ||
					!strings.Contains(selected, "last_totp_step") || strings.Contains(selected, "secret") ||
					!heldClaim.CompareAndSwap(false, true) {
					return
				}
				// The real code has matched and released its comparison lock. Hold
				// only the final result transaction, before it locks the factor.
				reachedClaim <- struct{}{}
				select {
				case <-releaseClaim:
				case <-ctx.Done():
					tx.AddError(ctx.Err())
				}
			}))
			callbackRegistered = true
			matchedResult := make(chan attemptResult, 1)
			workers.Go(func() { matchedResult <- verify(liveCode) })
			select {
			case <-reachedClaim:
			case <-ctx.Done():
				t.Fatal("the real valid TOTP did not reach its final claim: ", ctx.Err())
			}
			for attempt := range 5 {
				result := verify(wrongCode)
				require.False(t, result.accepted)
				if attempt < 4 {
					require.ErrorIs(t, result.err, ErrVerificationFailed)
				} else {
					require.ErrorIs(t, result.err, model.ErrTwoFALocked)
				}
			}
			var locked model.TwoFA
			require.NoError(t, db.Where("user_id = ?", user.Id).First(&locked).Error)
			require.Equal(t, 5, locked.FailedAttempts, "all five real failures must commit while the old matched request is paused")
			require.NotNil(t, locked.LockedUntil)
			require.True(t, locked.LockedUntil.After(time.Now()))
			require.Equal(t, before.LastTOTPStep, locked.LastTOTPStep)
			releaseOnce.Do(func() { close(releaseClaim) })
			select {
			case result := <-matchedResult:
				assert.False(t, result.accepted)
				assert.ErrorIs(t, result.err, model.ErrTwoFALocked)
			case <-ctx.Done():
				t.Fatal("the matched request did not finish after its claim was released: ", ctx.Err())
			}
			var after model.TwoFA
			require.NoError(t, db.Where("user_id = ?", user.Id).First(&after).Error)
			assert.Equal(t, 5, after.FailedAttempts)
			assert.Equal(t, locked.LockedUntil, after.LockedUntil)
			assert.Equal(t, before.LastTOTPStep, after.LastTOTPStep)
			assert.Equal(t, before.LastUsedAt, after.LastUsedAt)
			var persistedFlow model.AuthFlow
			require.NoError(t, db.First(&persistedFlow, flow.Id).Error)
			assert.Nil(t, persistedFlow.ConsumedAt)
			assert.Equal(t, flow.Payload, persistedFlow.Payload)
			var sessions, proofs int64
			require.NoError(t, db.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Count(&sessions).Error)
			require.NoError(t, db.Model(&model.AuthFlow{}).Where("user_id = ? AND purpose = ?", user.Id, model.AuthFlowPurposeSecurityProof).Count(&proofs).Error)
			assert.EqualValues(t, 1, sessions, "only the fixture's browser session may remain")
			assert.Zero(t, proofs)
		})
	}
}

func TestAuthPG18TOTPFailureBudgetSharedAcrossEntrypointsAndExpiry(t *testing.T) {
	db, user, identity, liveCode, wrongCode := seedPG18TOTPVerification(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	db = db.WithContext(ctx)
	model.DB = db
	challenge, err := StartLoginVerificationOnSite(&user, "password", 0)
	require.NoError(t, err)
	flow, err := model.GetAuthFlow(challenge.FlowToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id})
	require.NoError(t, err)
	verify := func(path, code string) (bool, error) {
		switch path {
		case "login":
			bundle, verifyErr := VerifyLoginCodeOnSite(challenge.FlowToken, code, "127.0.0.1", "totp-shared-budget", 0)
			return bundle != nil, verifyErr
		case "step_up", "step_up_live_totp":
			scope := VerificationScopeAccountDelete
			if path == "step_up_live_totp" {
				scope = VerificationScopeTwoFABackupCodes
			}
			proof, verifyErr := VerifySecurityInput(identity, VerificationInput{Method: VerificationMethodTwoFA, Scope: scope, Code: code})
			return proof != nil, verifyErr
		default:
			factor, readErr := model.GetTwoFAByUserId(user.Id)
			if readErr != nil {
				return false, readErr
			}
			verifyErr := VerifyTwoFactorCode(factor, code)
			return verifyErr == nil, verifyErr
		}
	}
	for attempt, input := range []struct{ path, code string }{
		{"login", wrongCode},
		{"step_up_live_totp", "bad"},
		{"deletion_factor", wrongCode},
		{"login", "12x456"},
		{"step_up", wrongCode},
	} {
		accepted, err := verify(input.path, input.code)
		require.False(t, accepted)
		if attempt < 4 {
			require.ErrorIs(t, err, ErrVerificationFailed)
		} else {
			require.ErrorIs(t, err, model.ErrTwoFALocked)
		}
		var factor model.TwoFA
		require.NoError(t, db.Where("user_id = ?", user.Id).First(&factor).Error)
		require.Equal(t, attempt+1, factor.FailedAttempts, "numeric and malformed failures from every entrypoint share one persisted budget")
		require.Zero(t, factor.LastTOTPStep)
	}
	var locked model.TwoFA
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&locked).Error)
	require.NotNil(t, locked.LockedUntil)
	for _, path := range []string{"login", "step_up", "deletion_factor"} {
		accepted, err := verify(path, liveCode)
		require.False(t, accepted)
		require.ErrorIs(t, err, model.ErrTwoFALocked)
	}
	var stillLocked model.TwoFA
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&stillLocked).Error)
	assert.Equal(t, 5, stillLocked.FailedAttempts)
	assert.Equal(t, locked.LockedUntil, stillLocked.LockedUntil, "locked requests must not renew the lock or spend another attempt")
	assert.Zero(t, stillLocked.LastTOTPStep)

	expired := time.Now().Add(-time.Minute)
	require.NoError(t, db.Model(&model.TwoFA{}).Where("user_id = ?", user.Id).Update("locked_until", expired).Error)
	accepted, err := verify("deletion_factor", wrongCode)
	require.False(t, accepted)
	require.ErrorIs(t, err, ErrVerificationFailed)
	var restarted model.TwoFA
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&restarted).Error)
	assert.Equal(t, 1, restarted.FailedAttempts, "the first real wrong comparison after expiry starts a fresh budget")
	assert.Nil(t, restarted.LockedUntil)
	accepted, err = verify("step_up", liveCode)
	require.NoError(t, err)
	require.True(t, accepted)
	var claimed model.TwoFA
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&claimed).Error)
	assert.Zero(t, claimed.FailedAttempts)
	assert.Nil(t, claimed.LockedUntil)
	assert.Positive(t, claimed.LastTOTPStep)
	assert.NotNil(t, claimed.LastUsedAt)
	accepted, err = verify("login", liveCode)
	assert.False(t, accepted)
	assert.ErrorIs(t, err, ErrVerificationFailed, "a proof's committed TOTP step must not be replayable through login")
	var persistedFlow model.AuthFlow
	require.NoError(t, db.First(&persistedFlow, flow.Id).Error)
	assert.Nil(t, persistedFlow.ConsumedAt)
	var sessions, proofs int64
	require.NoError(t, db.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Count(&sessions).Error)
	require.NoError(t, db.Model(&model.AuthFlow{}).Where("user_id = ? AND purpose = ?", user.Id, model.AuthFlowPurposeSecurityProof).Count(&proofs).Error)
	assert.EqualValues(t, 1, sessions)
	assert.EqualValues(t, 1, proofs)
}

func TestAuthPG18TOTPComparisonLockDoesNotBlockDifferentUser(t *testing.T) {
	db, user, _, liveCode, _ := seedPG18TOTPVerification(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	db = db.WithContext(ctx)
	model.DB = db
	otherUser := model.User{Username: "totp_independent_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&otherUser).Error)
	sealed, err := model.SealTwoFASecret(otherUser.Id, "JBSWY3DPEHPK3PXP")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TwoFA{UserId: otherUser.Id, Secret: sealed, IsEnabled: true}).Error)
	factor, err := model.GetTwoFAByUserId(user.Id)
	require.NoError(t, err)
	otherFactor, err := model.GetTwoFAByUserId(otherUser.Id)
	require.NoError(t, err)
	holder := db.Begin()
	require.NoError(t, holder.Error)
	var releaseOnce sync.Once
	var workers sync.WaitGroup
	release := func() { releaseOnce.Do(func() { assert.NoError(t, holder.Rollback().Error) }) }
	t.Cleanup(func() {
		release()
		cancel()
		done := make(chan struct{})
		go func() { workers.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("TOTP workers did not exit after releasing the held user's factor")
		}
	})
	var holderPID int
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Scan(&holderPID).Error)
	var heldFactor model.TwoFA
	require.NoError(t, model.AdtyLockForUpdate(holder).Where("user_id = ?", user.Id).First(&heldFactor).Error)
	type attemptResult struct {
		accepted bool
		err      error
	}
	blockedResult := make(chan attemptResult, 1)
	workers.Go(func() {
		accepted, err := factor.ValidateTOTPAndUpdateUsage(liveCode)
		blockedResult <- attemptResult{accepted: accepted, err: err}
	})
	var observationErr error
	require.Eventually(t, func() bool {
		var blocked bool
		observationErr = db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)) AND query LIKE '%two_fas%' AND query LIKE '%FOR UPDATE%')", holderPID).Scan(&blocked).Error
		return observationErr == nil && blocked
	}, 5*time.Second, 10*time.Millisecond, "the first user's real verification must wait on its own factor row")
	require.NoError(t, observationErr)
	otherResult := make(chan attemptResult, 1)
	workers.Go(func() {
		accepted, err := otherFactor.ValidateTOTPAndUpdateUsage(liveCode)
		otherResult <- attemptResult{accepted: accepted, err: err}
	})
	select {
	case result := <-otherResult:
		require.NoError(t, result.err)
		require.True(t, result.accepted, "another user must complete a real comparison and claim while the first user's row remains locked")
	case <-ctx.Done():
		t.Fatal("another user's TOTP was blocked by an unrelated factor lock: ", ctx.Err())
	}
	release()
	select {
	case result := <-blockedResult:
		require.NoError(t, result.err)
		require.True(t, result.accepted)
	case <-ctx.Done():
		t.Fatal("the first user's TOTP did not finish after its row was released: ", ctx.Err())
	}
}

func seedPG18TOTPVerification(t *testing.T) (*gorm.DB, model.User, AuthIdentity, string, string) {
	t.Helper()
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.AuthFlow{}, &model.TwoFA{}))
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	oldSecret := common.SessionSecret
	common.SessionSecret = "synthetic-totp-comparison-budget"
	t.Cleanup(func() { common.SessionSecret = oldSecret })
	user := model.User{Username: "totp_comparison_budget", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&user).Error)
	const seed = "JBSWY3DPEHPK3PXP"
	sealed, err := model.SealTwoFASecret(user.Id, seed)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TwoFA{UserId: user.Id, Secret: sealed, IsEnabled: true}).Error)
	identity := AuthIdentity{UserID: user.Id, SessionID: "totp-comparison-browser-session", UserAuthVersion: 1, SessionVersion: 1}
	require.NoError(t, db.Create(&model.UserSession{SID: identity.SessionID, UserID: user.Id, Version: 1, UserAuthVersion: 1, Status: model.UserSessionStatusActive, RefreshHash: "synthetic-refresh", LoginMethod: "password", ExpiresAt: time.Now().Add(time.Hour).Unix()}).Error)
	now := time.Now()
	liveCode, err := totp.GenerateCode(seed, now)
	require.NoError(t, err)
	var wrongCode string
	for candidate := 0; ; candidate++ {
		code := fmt.Sprintf("%06d", candidate)
		_, matchesNow := common.MatchTOTPStep(seed, code, now)
		_, matchesNext := common.MatchTOTPStep(seed, code, now.Add(30*time.Second))
		if !matchesNow && !matchesNext {
			wrongCode = code
			break
		}
	}
	return db, user, identity, liveCode, wrongCode
}
