package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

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

	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	pgDB, err := gorm.Open(postgres.Open(dsn+sep+"search_path="+schema), &gorm.Config{})
	require.NoError(t, err)
	sqlPG, err := pgDB.DB()
	require.NoError(t, err)
	sqlPG.SetMaxOpenConns(16)
	sqlPG.SetMaxIdleConns(8)
	t.Cleanup(func() { _ = sqlPG.Close() })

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
