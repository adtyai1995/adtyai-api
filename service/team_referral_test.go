package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamReferralConsumptionCutoff(t *testing.T) {
	for _, site := range []int{0, 22} {
		for _, participant := range []int{11, 12} {
			t.Run(fmt.Sprintf("site%d/user%d", site, participant), func(t *testing.T) {
				r := newReferralConsumeFixture(t, site)
				require.NoError(t, r.db.AutoMigrate(&model.AdtyTeam{}, &model.AdtyTeamMember{}))
				cutoff := time.Now().Unix()
				if participant == 11 {
					require.NoError(t, r.db.Create(&model.AdtyTeam{LeaderUserId: participant, Status: model.AdtyTeamStatusClosed}).Error)
				} else {
					require.NoError(t, r.db.Create(&model.AdtyTeamMember{UserId: participant, Role: model.AdtyTeamRoleMember, Status: model.AdtyTeamMemberLeft}).Error)
				}
				r.event(t, "before", 100, cutoff-3)
				r.event(t, "after", 200, cutoff+3)
				var estimate decimal.Decimal
				var err error
				if site == 0 {
					estimate, err = GetAdtyMainReferralPendingHourUSD(3)
				} else {
					estimate, err = GetAdtySiteInvitePendingHourUSD(site, 11)
				}
				require.NoError(t, err)
				require.Equal(t, "10", estimate.String())
				r.settle(t, cutoff+3600)
				var rows []model.ReferralCommission
				require.NoError(t, r.db.Find(&rows).Error)
				require.Len(t, rows, 1)
				require.Equal(t, "10", rows[0].CommissionAmount.String())
				r.event(t, "return-old", -10, cutoff+4)
				require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "return-old").Update("metadata", `{"sources":{"before":5000000}}`).Error)
				r.settle(t, cutoff+7200)
				var debt decimal.Decimal
				require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
				require.Equal(t, "1", debt.String())
			})
		}
	}
}

func TestPG18TeamReferralLegacyRefundAcrossCutoff(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
			require.NoError(t, model.MigrateAdtyTablesOn(r.db))
			now := time.Now().Unix()
			setReferralTestClock(t, r.db, now)
			r.event(t, "before-team", 100, now)
			r.settle(t, now+1)
			_, err := createAdtyTeamTx(r.db, 11, site, "joined", decimal.NewFromInt(1))
			require.NoError(t, err)
			// Both refunds follow team entry within the same second. Only the
			// second could be returning principal spent after team entry.
			r.event(t, "early-unlinked-refund", -10, now)
			r.event(t, "after-team", 100, now)
			r.settle(t, now+1)
			debt := func() string {
				t.Helper()
				var total decimal.Decimal
				require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&total).Error)
				return total.String()
			}
			require.Equal(t, "1", debt())
			r.event(t, "unlinked-refund", -40, now)
			var amount decimal.Decimal
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			estimate, err := ReferralProfileEstimate(amount, err)
			require.NoError(t, err)
			assert.True(t, estimate.PendingHourNeedsReview)
			assert.Empty(t, estimate.PendingHourUSD)
			for i := 0; i < 2; i++ {
				if site == 0 {
					_, err = settleMainReferralConsumeHourTx("legacy-refund", now+1, now+1)
				} else {
					_, err = settleSiteInviteConsumeHourTx("legacy-refund", now+1, now+1, site)
				}
				assert.ErrorIs(t, err, errReferralRefundNeedsReview)
			}
			var refund model.AdtyOperatingPrincipalEvent
			require.NoError(t, r.db.Where("operation_key = ?", "unlinked-refund").First(&refund).Error)
			assert.False(t, refund.Settled)
			assert.Equal(t, "1", debt())
			// Reconciling the refund against excluded principal clears it without
			// consuming the pre-team commission.
			require.NoError(t, r.db.Model(&refund).Update("metadata", `{"sources":{"after-team":20000000}}`).Error)
			r.settle(t, now+1)
			require.NoError(t, r.db.First(&refund, refund.Id).Error)
			require.True(t, refund.Settled)
			require.Equal(t, "1", debt())
			r.assertCommissions(t, 10)

			r.event(t, "return-remaining-history", -90, now)
			require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "return-remaining-history").Update("metadata", `{"sources":{"before-team":45000000}}`).Error)
			r.settle(t, now+1)
			require.Equal(t, "10", debt())
			r.event(t, "unlinked-after-full-recovery", -10, now)
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			require.True(t, amount.IsZero())
			r.settle(t, now+1)
			require.Equal(t, "10", debt())
		})
	}
}

func TestPG18TeamReferralRefundSettlement(t *testing.T) {
	for _, site := range []int{0, 22} {
		for _, mode := range []string{"unposted", "held after known return", "known and disputed", "fully returned", "fully returned same batch", "partly returned", "exhausted rates"} {
			t.Run(fmt.Sprintf("site%d/%s", site, mode), func(t *testing.T) {
				r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
				require.NoError(t, model.MigrateAdtyTablesOn(r.db))
				now := time.Now().Unix()
				setReferralTestClock(t, r.db, now)
				refund := func(key, original string, usd int64) {
					t.Helper()
					r.event(t, key, -usd, now)
					data, err := common.Marshal(referralRefundSources{Sources: map[string]int64{original: usd * common.FixedQuotaPerUnit}})
					require.NoError(t, err)
					require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", key).Update("metadata", string(data)).Error)
				}
				r.event(t, "eligible", 100, now)
				if mode != "unposted" && mode != "held after known return" {
					r.settle(t, now+1)
				}
				if mode == "exhausted rates" {
					r.rate(t, 20)
					r.event(t, "higher-rate", 100, now)
					r.settle(t, now+1)
				}
				_, err := createAdtyTeamTx(r.db, 11, site, "joined", decimal.NewFromInt(1))
				require.NoError(t, err)
				r.event(t, "excluded", 100, now)
				wantCredit, wantDebt := int64(10), int64(0)
				needsReview := false
				switch mode {
				case "unposted":
					wantCredit, needsReview = 0, true
				case "held after known return":
					refund("known", "eligible", 40)
					wantCredit, needsReview = 0, true
				case "known and disputed":
					refund("known", "eligible", 40)
					wantDebt, needsReview = 4, true
				case "fully returned", "fully returned same batch":
					refund("known", "excluded", 100)
					if mode == "fully returned" {
						r.settle(t, now+1)
					}
					wantDebt = 2
				case "partly returned":
					refund("known", "excluded", 80)
					needsReview = true
				case "exhausted rates":
					refund("known", "eligible", 100)
					refund("other", "higher-rate", 100)
					r.settle(t, now+1)
					wantCredit, wantDebt = 30, 30
				}
				r.event(t, "unlinked", -20, now)
				for attempt := 0; attempt < 2; attempt++ {
					var amount decimal.Decimal
					if site == 0 {
						amount, err = GetAdtyMainReferralPendingHourUSD(3)
					} else {
						amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
					}
					profile, err := ReferralProfileEstimate(amount, err)
					require.NoError(t, err)
					assert.Equal(t, needsReview, profile.PendingHourNeedsReview)
					if site == 0 {
						_, err = settleMainReferralConsumeHourTx("reconcile", now+1, now+1)
					} else {
						_, err = settleSiteInviteConsumeHourTx("reconcile", now+1, now+1, site)
					}
					if needsReview {
						assert.ErrorIs(t, err, errReferralRefundNeedsReview)
					} else {
						require.NoError(t, err)
					}
					r.assertCommissions(t, wantCredit)
					var debt decimal.Decimal
					require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
					assert.Equal(t, decimal.NewFromInt(wantDebt).String(), debt.String())
					var pending []string
					require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("direction = 'refund' AND settled = ?", false).Pluck("operation_key", &pending).Error)
					if needsReview {
						assert.Equal(t, []string{"unlinked"}, pending)
					} else {
						assert.Empty(t, pending)
					}
				}
				if mode == "known and disputed" && site == 0 {
					require.NoError(t, r.db.AutoMigrate(&model.Log{}))
					require.NoError(t, r.db.Model(&model.ReferralAffiliate{}).Where("user_id = 11").Update("withdrawal_enabled", true).Error)
					input := ReferralWithdrawalCreateInput{UserId: 11, Amount: decimal.NewFromInt(10), AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "full"}
					_, err := Referral.CreateWithdrawal(input)
					require.Error(t, err)
					input.Amount, input.IdempotencyKey = decimal.NewFromInt(6), "remaining"
					_, err = Referral.CreateWithdrawal(input)
					require.NoError(t, err)
				}
				if mode == "held after known return" {
					require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = 'unlinked'").
						Update("metadata", `{"sources":{"excluded":10000000}}`).Error)
					var estimate decimal.Decimal
					if site == 0 {
						estimate, err = GetAdtyMainReferralPendingHourUSD(3)
					} else {
						estimate, err = GetAdtySiteInvitePendingHourUSD(site, 11)
					}
					require.NoError(t, err)
					require.Equal(t, "6", estimate.String())
					r.settle(t, now+1)
					r.settle(t, now+1)
					r.assertCommissions(t, 6)
				}
			})
		}
	}
}

func TestPG18TeamReferralExclusionAndHistoricalWithdrawal(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			r := seedReferralConsumeFixture(t, db, site)
			testTeamReferralHistory(t, db, r)
		})
	}
}

func TestPG18TeamReferralCutoffAtTaskDelivery(t *testing.T) {
	for _, site := range []int{0, 22} {
		for _, participant := range []int{11, 12} {
			t.Run(fmt.Sprintf("site%d/user%d", site, participant), func(t *testing.T) {
				r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
				require.NoError(t, r.db.AutoMigrate(&model.AdtyTeamMember{}))
				cutoff := time.Now().Add(-time.Hour).Unix()
				require.NoError(t, r.db.Create(&model.AdtyTeamMember{UserId: participant, TeamId: 1, Status: model.AdtyTeamMemberActive, ReferralCutoffAt: cutoff}).Error)
				estimate := func(want string) {
					t.Helper()
					var amount decimal.Decimal
					var err error
					if site == 0 {
						amount, err = GetAdtyMainReferralPendingHourUSD(3)
					} else {
						amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
					}
					require.NoError(t, err)
					require.Equal(t, want, amount.String())
				}
				for _, task := range []model.Task{
					{ID: 1, UserId: 12, Status: model.TaskStatusSuccess, UpdatedAt: cutoff - 10},
					{ID: 2, UserId: 12, Status: model.TaskStatusSuccess, BillingPending: true, UpdatedAt: cutoff - 5},
				} {
					require.NoError(t, r.db.Create(&task).Error)
					key := fmt.Sprintf("task%d", task.ID)
					require.NoError(t, r.db.Create(&model.BillingOperation{OperationKey: key, Kind: "request", ReferenceId: task.ID, UserId: 12, State: model.BillingSettled}).Error)
					r.event(t, key, 100, cutoff-30)
				}
				r.event(t, "sync-before", 20, cutoff-15)
				r.event(t, "sync-after", 30, cutoff+1)
				require.NoError(t, model.EnsureTaskReferralFinalizationClock(r.db))
				// A pre-upgrade completed task can be edited after team entry.
				require.NoError(t, r.db.Model(&model.Task{}).Where("id = 1").Updates(map[string]any{"progress": "100%", "updated_at": cutoff + 5}).Error)
				estimate("12")
				require.NoError(t, r.db.Model(&model.Task{}).Where("id = 2").Updates(map[string]any{"billing_pending": false, "updated_at": cutoff}).Error)
				estimate("12")
				r.settle(t, cutoff+3600)
				r.assertCommissions(t, 12)
				r.event(t, "sync-before-late", 50, cutoff-2)
				r.event(t, "return-both", -40, cutoff+3610)
				require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "return-both").Update("metadata", `{"sources":{"task1":5000000,"task2":15000000}}`).Error)
				estimate("4")
				r.settle(t, cutoff+7200)
				r.settle(t, cutoff+7200)
				var debt decimal.Decimal
				require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
				require.Equal(t, "1", debt.String())
				// An old deployment posted a synchronous-looking charge before
				// learning the linked task failed. Its refund still reverses it.
				require.NoError(t, r.db.Create(&model.Task{ID: 3, UserId: 12, Status: model.TaskStatusFailure, UpdatedAt: cutoff + 7201}).Error)
				for _, op := range []model.BillingOperation{
					{OperationKey: "sync-before", Kind: "request"},
					{OperationKey: "legacy-failed-refund", Kind: "task"},
				} {
					op.UserId, op.ReferenceId, op.State = 12, 3, model.BillingSettled
					require.NoError(t, r.db.Create(&op).Error)
				}
				r.event(t, "before-for-estimate", 50, cutoff-1)
				r.event(t, "legacy-failed-refund", -10, cutoff+7202)
				require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "legacy-failed-refund").Update("metadata", `{"sources":{"sync-before":5000000}}`).Error)
				estimate("4")
				r.settle(t, cutoff+10800)
				require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
				require.Equal(t, "2", debt.String())
			})
		}
	}
}

func TestPG18TeamReferralFinalizationClock(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	// Seed historical rows so their last confirmed timestamps predate today.
	for _, task := range []model.Task{
		{ID: 1, Status: model.TaskStatusSuccess, UpdatedAt: 100},
		{ID: 2, Status: model.TaskStatusFailure, UpdatedAt: 100},
	} {
		require.NoError(t, db.Create(&task).Error)
	}
	require.NoError(t, model.EnsureTaskReferralFinalizationClock(db))
	require.NoError(t, model.EnsureTaskReferralFinalizationClock(db))
	stamp := func(id int64) int64 {
		t.Helper()
		var task model.Task
		require.NoError(t, db.First(&task, id).Error)
		return task.ReferralFinalizedAt
	}
	require.NoError(t, db.Exec("UPDATE tasks SET updated_at = 200 WHERE id = 1").Error)
	require.EqualValues(t, 100, stamp(1))
	require.NoError(t, db.Exec("UPDATE tasks SET billing_initial_pending = TRUE WHERE id = 1").Error)
	require.Zero(t, stamp(1))
	// A recovery writer can clear the flag without updating updated_at.
	require.NoError(t, db.Exec("UPDATE tasks SET billing_initial_pending = FALSE WHERE id = 1").Error)
	confirmed := stamp(1)
	require.Greater(t, confirmed, int64(200))
	require.NoError(t, db.Exec("UPDATE tasks SET updated_at = 300 WHERE id = 1").Error)
	require.Equal(t, confirmed, stamp(1))
	require.NoError(t, db.Exec("UPDATE tasks SET status = ? WHERE id = 2", model.TaskStatusSuccess).Error)
	require.Greater(t, stamp(2), int64(100))
}

func TestTeamReferralEstimateUsesOriginalChargeForRefunds(t *testing.T) {
	testTeamReferralEstimate(t, newReferralConsumeFixture)
}

func TestPG18TeamReferralEstimateUsesOriginalChargeForRefunds(t *testing.T) {
	testTeamReferralEstimate(t, func(t *testing.T, site int) referralConsumeFixture {
		return seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
	})
}

func testTeamReferralEstimate(t *testing.T, fixture func(*testing.T, int) referralConsumeFixture) {
	t.Helper()
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := fixture(t, site)
			require.NoError(t, r.db.AutoMigrate(&model.AdtyTeamMember{}))
			at := time.Now().Unix()
			require.NoError(t, r.db.Create(&model.AdtyTeamMember{UserId: 12, TeamId: 1, Role: model.AdtyTeamRoleMember, Status: model.AdtyTeamMemberLeft, ReferralCutoffAt: at}).Error)
			r.event(t, "before-team", 100, at-10)
			r.event(t, "after-team", 100, at)
			refund := func(op string, usd int64, sources string) {
				r.event(t, op, -usd, at+10)
				require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", op).Update("metadata", sources).Error)
			}
			assertEstimate := func(want string) {
				t.Helper()
				var net decimal.Decimal
				var err error
				if site == 0 {
					net, err = GetAdtyMainReferralPendingHourUSD(3)
				} else {
					net, err = GetAdtySiteInvitePendingHourUSD(site, 11)
				}
				require.NoError(t, err)
				require.Equal(t, want, net.String())
			}
			refund("return-after", 100, `{"sources":{"after-team":50000000}}`)
			assertEstimate("10")
			r.event(t, "after-team-second", 30, at+3)
			refund("return-both", 50, `{"sources":{"after-team-second":15000000,"before-team":10000000}}`)
			assertEstimate("8")
			r.settle(t, at+3600)
			r.assertCommissions(t, 8)
		})
	}
}

func TestTeamReferralExclusionAndHistoricalWithdrawal(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			testTeamReferralHistory(t, r.db, r)
		})
	}
}

func testTeamReferralHistory(t *testing.T, db *gorm.DB, r referralConsumeFixture) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyWithdrawal{}, &model.AdtyFundBatch{}, &model.AdtySiteCustomer{}, &model.AdtyBalanceLedger{}, &model.Log{}))
	if r.site == 0 {
		require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = 3").Updates(map[string]any{"invite_code": "OLDCODE", "acquisition_enabled": true, "withdrawal_enabled": true}).Error)
	} else {
		code := "OLDCODE"
		require.NoError(t, db.Create(&model.AdtySiteCustomer{UserId: 11, SiteId: r.site, InviteCode: &code}).Error)
	}
	member := model.AdtyTeamMember{UserId: 11, TeamId: 1, Role: model.AdtyTeamRoleMember, Status: model.AdtyTeamMemberActive, IndependentEmployee: true, ReferralCutoffAt: time.Now().Add(-2 * time.Hour).Unix()}
	require.NoError(t, db.Create(&member).Error)
	excluded, mainHistory, siteHistory, err := TeamReferralHistory(db, 11)
	require.NoError(t, err)
	require.True(t, excluded)
	require.False(t, mainHistory || siteHistory)
	if r.site == 0 {
		_, err = Referral.EnsureAffiliate(11)
		require.ErrorIs(t, err, errTeamReferral)
		_, err = Referral.RecordClick("oldcode", "/", "", "", "")
		require.ErrorIs(t, err, ErrReferralCodeInvalid)
		_, err = Referral.BindInvitee(13, "oldcode", "")
		require.ErrorIs(t, err, ErrReferralCodeInvalid)
		ordinary, err := Referral.EnsureAffiliate(12)
		require.NoError(t, err)
		_, err = Referral.BindInvitee(11, ordinary.InviteCode, "")
		require.ErrorIs(t, err, errTeamReferral)
	} else {
		_, err = GetAdtySiteCustomerReferralProfile(11)
		require.ErrorIs(t, err, errTeamReferral)
		_, err = ValidateAdtySiteInviteCode(r.site, "oldcode")
		require.ErrorIs(t, err, errTeamReferral)
		require.ErrorIs(t, BindSiteInviteFromIP(r.site, 11, 12, ""), errTeamReferral)
		require.ErrorIs(t, BindSiteInviteFromIP(r.site, 12, 11, ""), errTeamReferral)
	}
	r.event(t, "earned-before-team", 100, member.ReferralCutoffAt-30)
	r.event(t, "excluded-after-team", 100, member.ReferralCutoffAt)
	r.settle(t, member.ReferralCutoffAt+3600)
	r.assertCommissions(t, 10)
	_, mainHistory, siteHistory, err = TeamReferralHistory(db, 11)
	require.NoError(t, err)
	require.Equal(t, r.site == 0, mainHistory)
	require.Equal(t, r.site > 0, siteHistory)
	amount := decimal.NewFromInt(5)
	const address = "0x1234567890abcdef1234567890abcdef12345678"
	if r.site == 0 {
		_, err = Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{UserId: 11, Amount: amount, AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "team-history"})
		require.ErrorContains(t, err, "regular customer accounts")
		require.NoError(t, model.SaveOptionsTx(db, map[string]string{
			"adty_referral_setting.min_withdraw_usd":       "1",
			"adty_referral_setting.withdraw_methods":       `["usdt"]`,
			"adty_referral_setting.withdraw_usdt_networks": `["BEP20"]`,
			"adty_referral_setting.usdt_network_fees":      `{}`,
		}))
		_, err = Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{UserId: 11, Amount: amount, AccountType: model.ReferralWithdrawToUSDT, AccountNetwork: "BEP20", AccountNo: address,
			ExpectedUSDTNet: &common.BoundedDecimal{Decimal: amount}, ExpectedUSDTFee: &common.BoundedDecimal{}, IdempotencyKey: "team-history-usdt"})
		require.NoError(t, err)
	} else {
		_, err = CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{UserID: 11, SiteID: r.site, Amount: amount, Method: "balance", IdempotencyKey: "team-history"})
		require.ErrorContains(t, err, "regular customer accounts")
		var commission model.ReferralCommission
		require.NoError(t, db.Where("affiliate_user_id = ? AND site_id = ?", 11, r.site).First(&commission).Error)
		require.ErrorContains(t, ConvertAdtySiteInviteCommission(11, int64(commission.Id), amount, "team-history-single"), "regular customer accounts")
		require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).Updates(map[string]any{
			"invite_withdraw_min": amount, "invite_withdraw_methods": `["usdt"]`, "invite_withdraw_usdt_networks": `["BEP20"]`,
		}).Error)
		q, err := QuoteAdtySiteInviteWithdrawal(11, r.site, amount, "usdt", "BEP20")
		require.NoError(t, err)
		_, err = CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{UserID: 11, SiteID: r.site, Amount: amount, Method: "usdt", Network: "BEP20", AccountNo: address, ExpectedQuoteID: q.QuoteID, IdempotencyKey: "team-history-usdt"})
		require.NoError(t, err)
	}
	var user model.User
	require.NoError(t, db.First(&user, 11).Error)
	require.Zero(t, user.Quota)
}

func TestPG18TeamReferralRollingWriter(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
			old := time.Now().Add(-24 * time.Hour).Unix()
			require.NoError(t, r.db.Exec("INSERT INTO adty_team_members (team_id,user_id,role,status,independent_employee,created_at) VALUES (7,30,'member','left',false,?)", old).Error)
			rolloutStart := time.Now().Unix()
			require.NoError(t, model.MigrateAdtyTablesOn(r.db))
			rollout, err := teamReferralCutoff(r.db, 30)
			require.NoError(t, err)
			require.GreaterOrEqual(t, rollout, rolloutStart*1_000_000)
			// A node still running the previous binary supplies only the original columns.
			joined := time.Now().Add(-time.Minute).Unix()
			setReferralTestClock(t, r.db, joined)
			require.NoError(t, r.db.Exec("INSERT INTO adty_teams (id,site_id,leader_user_id,name,discount,status,created_at) VALUES (1,?,11,'rolling',1,'active',?)", site, joined).Error)
			require.NoError(t, r.db.Exec("INSERT INTO adty_team_members (team_id,user_id,role,status,independent_employee,created_at) VALUES (1,11,'leader','active',false,?)", joined).Error)
			r.event(t, "after-join", 100, joined+1)
			before, err := teamReferralCutoff(r.db, 11)
			require.NoError(t, err)
			require.NoError(t, model.MigrateAdtyTablesOn(r.db))
			after, err := teamReferralCutoff(r.db, 11)
			require.NoError(t, err)
			require.Equal(t, before, after)
			afterRollout, err := teamReferralCutoff(r.db, 30)
			require.NoError(t, err)
			require.Equal(t, rollout, afterRollout)
			r.settle(t, joined+3600)
			r.assertCommissions(t, 0)
		})
	}
}

func TestPG18TeamReferralSettlementUsesCommissionRecipient(t *testing.T) {
	r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), 0)
	require.NoError(t, model.MigrateAdtyTablesOn(r.db))
	// Historical main-site bindings can identify the payee by affiliate_id alone.
	require.NoError(t, r.db.Model(&model.ReferralBinding{}).Where("affiliate_id = 3").Update("inviter_user_id", 0).Error)
	_, err := createAdtyTeamTx(r.db, 11, 0, "recipient", decimal.NewFromInt(1))
	require.NoError(t, err)
	now := time.Now().Unix()
	r.event(t, "after-recipient-joined", 100, now)
	estimate, err := GetAdtyMainReferralPendingHourUSD(3)
	require.NoError(t, err)
	require.True(t, estimate.IsZero())
	r.settle(t, now+3600)
	r.assertCommissions(t, 0)
}

func TestPG18TeamReferralSettlementWaitsForTeamCreation(t *testing.T) {
	r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), 0)
	require.NoError(t, model.MigrateAdtyTablesOn(r.db))
	join := r.db.Begin()
	require.NoError(t, join.Error)
	defer join.Rollback()
	_, err := createAdtyTeamTx(join, 11, 0, "joining", decimal.NewFromInt(1))
	require.NoError(t, err)

	now := time.Now().Unix()
	r.event(t, "while-inviter-joins", 100, now)
	done := make(chan error, 1)
	go func() {
		_, settleErr := settleMainReferralConsumeHourTx("concurrent-join", now+3600, now+3600)
		done <- settleErr
	}()
	commitTeamDuringSettlement(t, r.db, join, done)
	r.assertCommissions(t, 0)
}

func TestPG18TeamReferralClosedSiteSettlementWaitsForTeamCreation(t *testing.T) {
	r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), 22)
	require.NoError(t, model.MigrateAdtyTablesOn(r.db))
	require.NoError(t, model.EnsureTaskReferralFinalizationClock(r.db))
	now := time.Now().Unix()
	setReferralTestClock(t, r.db, now)
	require.NoError(t, r.db.Create(&model.Task{ID: 9, UserId: 12, Status: model.TaskStatusInProgress}).Error)
	require.NoError(t, r.db.Create(&model.BillingOperation{OperationKey: "pre-close-task", Kind: "request", ReferenceId: 9, UserId: 12, State: model.BillingSettled}).Error)
	r.event(t, "pre-close-task", 100, now-5)

	require.NoError(t, r.db.Model(&model.AdtySite{}).Where("id = ?", r.site).Updates(map[string]any{"status": model.AdtySiteStatusClosed, "closed_at": now}).Error)
	for _, id := range []int{11, 12} {
		require.NoError(t, r.db.Create(&model.AdtySiteCustomer{SiteId: r.site, UserId: id, ArchivedAt: now}).Error)
		require.NoError(t, r.db.Model(&model.User{}).Where("id = ?", id).Update("site_id", 0).Error)
	}
	join := r.db.Begin()
	require.NoError(t, join.Error)
	defer join.Rollback()
	_, err := createAdtyTeamTx(join, 11, 0, "migrated", decimal.NewFromInt(1))
	require.NoError(t, err)
	require.NoError(t, r.db.Model(&model.Task{}).Where("id = 9").Update("status", model.TaskStatusSuccess).Error)
	done := make(chan error, 1)
	go func() { done <- FlushAdtySiteAfterClose(r.site, nil, now) }()
	commitTeamDuringSettlement(t, r.db, join, done)
	r.assertCommissions(t, 0)
	var event model.AdtyOperatingPrincipalEvent
	require.NoError(t, r.db.Where("operation_key = ?", "pre-close-task").First(&event).Error)
	require.True(t, event.Settled)
}

func commitTeamDuringSettlement(t *testing.T, db, join *gorm.DB, done <-chan error) {
	t.Helper()
	var pid int
	require.NoError(t, join.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	// Commit once settlement is waiting for the real team writer, or already
	// finished. The latter case exposes the old incorrect posting directly.
	finished := false
	var err error
	require.Eventually(t, func() bool {
		select {
		case err = <-done:
			finished = true
			return true
		default:
			var blocked bool
			return db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked).Error == nil && blocked
		}
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, join.Commit().Error)
	if !finished {
		err = <-done
	}
	require.NoError(t, err)
}

// Give each database write a distinct microsecond of the same second, regardless
// of build speed. This function is replaced only in this test's isolated schema.
func setReferralTestClock(t *testing.T, db *gorm.DB, second int64) {
	t.Helper()
	require.NoError(t, db.Exec(fmt.Sprintf("CREATE SEQUENCE test_referral_clock START WITH %d", second*1_000_000+1)).Error)
	require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION adty_referral_clock_us() RETURNS bigint LANGUAGE sql VOLATILE AS
		$$ SELECT nextval('test_referral_clock') $$`).Error)
}

func TestPG18TeamReferralOrdersConsumptionWithinSecond(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
			require.NoError(t, model.MigrateAdtyTablesOn(r.db))
			require.NoError(t, model.EnsureTaskReferralFinalizationClock(r.db))
			require.NoError(t, r.db.Create(&model.User{Id: 14, Username: "root-team", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
			require.NoError(t, r.db.Create(&model.PaymentOrder{TradeNo: "paid", UserId: 12, SiteId: site}).Error)
			second := time.Now().Unix()
			setReferralTestClock(t, r.db, second)
			r.db.NowFunc = func() time.Time { return time.Unix(second, 0) }
			for _, id := range []int64{1, 2} {
				key := fmt.Sprintf("async-%d", id)
				require.NoError(t, r.db.Create(&model.Task{ID: id, UserId: 12, Status: model.TaskStatusInProgress}).Error)
				require.NoError(t, r.db.Create(&model.BillingOperation{OperationKey: key, Kind: "task", UserId: 12, ReferenceId: id, State: model.BillingSettled}).Error)
				r.event(t, key, 100, second)
			}
			charge := func(key string) {
				t.Helper()
				require.NoError(t, adtyRecordPrincipalConsumeEventsTx(r.db, 12, key, []model.AdtyPrincipalBatchDelta{
					{SiteId: site, Source: "paid", Quota: 100 * common.FixedQuotaPerUnit},
				}))
			}
			finish := func(id int64) {
				t.Helper()
				require.NoError(t, r.db.Model(&model.Task{}).Where("id = ?", id).Update("status", model.TaskStatusSuccess).Error)
			}
			charge("sync-before")
			finish(1)
			_, _, _, err := CreateAdtySiteTeamByRootWithAudit(14, site, 11, "team", "1")
			require.NoError(t, err)
			charge("sync-after")
			finish(2)
			var estimate decimal.Decimal
			if site == 0 {
				estimate, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				estimate, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			require.Equal(t, "20", estimate.String())
			r.settle(t, second+3600)
			r.settle(t, second+3600)
			r.assertCommissions(t, 20)
		})
	}
}
