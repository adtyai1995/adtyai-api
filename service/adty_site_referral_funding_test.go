package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSiteReferralFundingSettingsNoLongerExposeCoverageCap(t *testing.T) {
	var input AdtySiteMarketingUpdate
	require.NoError(t, json.Unmarshal([]byte(`{"pending_coverage_cap":"5"}`), &input))
	assert.Nil(t, input.PendingCoverageCap)

	cap := decimal.RequireFromString("5")
	response, err := json.Marshal(model.AdtySiteMarketingPolicy{PendingCoverageCap: &cap})
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(response), "pending_coverage_cap"))
}

func TestAdtyPG18SiteReferralEnableRequiresAvailableFunding(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.Less(t, version, 190000, "PostgreSQL 18.x required")
	t.Logf("server_version_num=%d", version)

	for i, tc := range []struct {
		name                 string
		earnings, frozen     int64
		margin, cycleUsed    int64
		negative             int64
		authorized, held     bool
		legacyCap, wantAllow bool
	}{
		{name: "empty with legacy cap", legacyCap: true},
		{name: "unauthorized margin", margin: 100, legacyCap: true},
		{name: "exhausted authorized margin", margin: 100, cycleUsed: 90, authorized: true, legacyCap: true},
		{name: "earnings occupied by freezes and debt", earnings: 20, frozen: 10, negative: 10, legacyCap: true},
		{name: "settlement held", earnings: 20, held: true, legacyCap: true},
		{name: "unfrozen earnings no cap", earnings: 20, wantAllow: true},
		{name: "authorized current cycle no cap", margin: 100, cycleUsed: 89, authorized: true, wantAllow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner, site := createR37SiteWithOwner(t, db, fmt.Sprintf("funding_%d", i))
			require.NoError(t, db.Model(&model.AdtySiteWallet{}).
				Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
				Updates(map[string]any{"balance": tc.earnings, "frozen_usd": tc.frozen}).Error)
			require.NoError(t, db.Model(&model.AdtySiteWallet{}).
				Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
				Updates(map[string]any{"balance": tc.margin, "cycle_tier_usd": 100, "cycle_used_usd": tc.cycleUsed}).Error)
			if tc.authorized {
				require.NoError(t, AuthorizeAdtySiteCommissionMargin(site.Id, true))
			}
			if tc.negative > 0 {
				require.NoError(t, db.Create(&model.AdtyCommissionOffset{
					Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: fmt.Sprintf("site:%d", site.Id),
					PendingNegativeUSD: decimal.NewFromInt(tc.negative),
				}).Error)
			}
			if tc.held {
				require.NoError(t, db.Model(&site).Update("settle_hold_reason", model.AdtyHoldOperatingShortfall).Error)
			}
			input := AdtySiteMarketingUpdate{Rate: strPtr("0.15")}
			if tc.legacyCap {
				input.PendingCoverageCap = strPtr("500")
			}
			require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, input))
			err := SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{Enabled: boolPtr(true)})
			persisted, found, readErr := model.GetAdtySiteReferralRate(db, site.Id)
			require.NoError(t, readErr)
			require.True(t, found)
			if tc.wantAllow {
				require.NoError(t, err)
				require.True(t, persisted.Enabled)
			} else {
				require.Error(t, err)
				require.False(t, persisted.Enabled)
			}
			require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{ObservationDays: strPtr("5")}))
			require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{Enabled: boolPtr(false)}))
		})
	}
}

func TestAdtyPG18SiteReferralEnablePersistsFundingCutover(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	owner, site := createR37SiteWithOwner(t, db, "funding_cutover")
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(10)).Error)
	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
		Rate: strPtr("0.15"), Enabled: boolPtr(true),
	}))

	var cutover int64
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).
		Select("invite_funding_started_at_us").Scan(&cutover).Error)
	require.Positive(t, cutover)
	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{Enabled: boolPtr(false)}))
	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{Enabled: boolPtr(true)}))
	var reopenedCutover int64
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).
		Select("invite_funding_started_at_us").Scan(&reopenedCutover).Error)
	require.Equal(t, cutover, reopenedCutover, "disabling and re-enabling must not move the funding cutover")
}

func TestAdtyPG18SiteInviteFundingCutoverSerializesNewRequests(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}))
	owner, site := createR37SiteWithOwner(t, db, "funding_cutover_race")
	inviter := createR37SiteCustomer(t, db, site.Id, "funding_cutover_inviter")
	invitee := createR37SiteCustomer(t, db, site.Id, "funding_cutover_invitee")
	require.NoError(t, db.Model(&invitee).Update("quota", common.FixedQuotaPerUnit).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(10)).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: site.Id, Rate: decimal.RequireFromString("0.15"), Enabled: true,
	}))

	cutover := db.Begin()
	require.NoError(t, cutover.Error)
	var locked model.AdtySite
	require.NoError(t, cutover.Raw("SELECT id FROM adty_sites WHERE id = ? FOR UPDATE", site.Id).Scan(&locked).Error)

	type reservation struct {
		row *model.BillingOperation
		err error
	}
	result := make(chan reservation, 1)
	go func() {
		row, err := model.ReserveBillingOperationChecked(model.BillingOperation{
			OperationKey: "request:funding-cutover-race", UserId: invitee.Id, SiteId: site.Id,
			SiteInviteQuotaCeiling: common.FixedQuotaPerUnit,
		}, 0, true)
		result <- reservation{row: row, err: err}
	}()

	passedBeforeCommit := false
	var preCommit reservation
	select {
	case preCommit = <-result:
		passedBeforeCommit = true
	case <-time.After(300 * time.Millisecond):
	}
	cutoverAt := time.Now().UnixMicro()
	require.NoError(t, cutover.Model(&model.AdtySite{}).Where("id = ?", site.Id).
		Update("invite_funding_started_at_us", cutoverAt).Error)
	require.NoError(t, cutover.Commit().Error)
	require.False(t, passedBeforeCommit, "reservation must wait for the cutover transaction before reading funding state")

	var reserved reservation
	if passedBeforeCommit {
		reserved = preCommit
	} else {
		select {
		case reserved = <-result:
		case <-time.After(5 * time.Second):
			t.Fatal("reservation did not resume after the cutover committed")
		}
	}
	require.NoError(t, reserved.err)
	require.NotNil(t, reserved.row.SiteInviteFunding.Data)
	require.Empty(t, reserved.row.SiteInviteFunding.Data.Reason)
	require.Equal(t, model.SiteInviteFundingV1, reserved.row.SiteInviteFunding.Data.Version)
	require.Equal(t, cutoverAt, func() int64 {
		var current model.AdtySite
		require.NoError(t, db.Select("invite_funding_started_at_us").First(&current, site.Id).Error)
		return current.InviteFundingStartedAtUS
	}())
	_ = owner
}

func TestAdtyPG18PreCutoverAdmissionsShareTheSiteRowLock(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}))
	_, site := createR37SiteWithOwner(t, db, "funding_precutover_concurrency")
	user := createR37SiteCustomer(t, db, site.Id, "funding_precutover_user")
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("quota", common.FixedQuotaPerUnit).Error)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	holder := db.WithContext(ctx).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	var holderUser model.User
	require.NoError(t, holder.Raw("SELECT * FROM users WHERE id = ? FOR UPDATE", user.Id).Scan(&holderUser).Error)

	type reservation struct {
		row *model.BillingOperation
		err error
	}
	results := make(chan reservation, 2)
	for i := range 2 {
		go func(i int) {
			row, err := model.ReserveBillingOperationChecked(model.BillingOperation{
				OperationKey: fmt.Sprintf("request:funding-legacy-concurrent-%d", i), UserId: user.Id, SiteId: site.Id,
			}, 0, true)
			results <- reservation{row: row, err: err}
		}(i)
	}

	var observationErr error
	waiting := assert.Eventually(t, func() bool {
		var count int64
		observationErr = db.WithContext(ctx).Raw(`
			SELECT count(*)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND wait_event_type = 'Lock'
			  AND cardinality(pg_blocking_pids(pid)) > 0
			  AND query LIKE '%users%FOR UPDATE%'
		`).Scan(&count).Error
		return observationErr == nil && count >= 2
	}, 5*time.Second, 10*time.Millisecond, "both legacy admissions must reach the payer lock concurrently")
	require.NoError(t, observationErr)
	require.True(t, waiting, "pre-cutover requests on one site must not serialize at the site row")
	require.NoError(t, holder.Commit().Error)
	for range 2 {
		select {
		case result := <-results:
			require.NoError(t, result.err)
			require.NotNil(t, result.row.SiteInviteFunding.Data)
			require.Equal(t, model.SiteInviteFundingLegacy, result.row.SiteInviteFunding.Data.Version)
			require.Equal(t, "pre_cutover", result.row.SiteInviteFunding.Data.Reason)
		case <-ctx.Done():
			t.Fatal("legacy reservations did not finish after releasing the payer row")
		}
	}
}

func TestAdtyPG18SiteInviteInsufficientFundingDoesNotDeadlockConcurrentAdmissions(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}))
	_, site := createR37SiteWithOwner(t, db, "funding_insufficient_concurrency")
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.Zero).Error)
	inviter := createR37SiteCustomer(t, db, site.Id, "funding_insufficient_inviter")
	invitee := createR37SiteCustomer(t, db, site.Id, "funding_insufficient_invitee")
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", invitee.Id).Update("quota", common.FixedQuotaPerUnit).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id,
	}).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: site.Id, Rate: decimal.RequireFromString("0.15"), Enabled: true,
	}))
	require.NoError(t, db.Model(&site).Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	holder := db.WithContext(ctx).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	var holderPID int
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Scan(&holderPID).Error)
	var locked model.AdtySiteWallet
	require.NoError(t, holder.Raw("SELECT * FROM adty_accounts WHERE domain = ? AND site_id = ? AND kind = ? FOR UPDATE",
		model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletEarnings).Scan(&locked).Error)

	type reservation struct {
		row *model.BillingOperation
		err error
	}
	results := make(chan reservation, 2)
	for i := range 2 {
		go func(i int, invitee model.User) {
			row, err := model.ReserveBillingOperationChecked(model.BillingOperation{
				OperationKey: fmt.Sprintf("request:funding-insufficient-%d", i), UserId: invitee.Id, SiteId: site.Id,
				SiteInviteQuotaCeiling: common.FixedQuotaPerUnit,
			}, 0, true)
			results <- reservation{row: row, err: err}
		}(i, invitee)
	}

	var observationErr error
	waiting := assert.Eventually(t, func() bool {
		var waiting int64
		observationErr = db.WithContext(ctx).Raw(`
			SELECT count(*)
			FROM pg_stat_activity
			WHERE pid <> pg_backend_pid()
			  AND datname = current_database()
			  AND wait_event_type = 'Lock'
			  AND cardinality(pg_blocking_pids(pid)) > 0
		`).Scan(&waiting).Error
		return observationErr == nil && waiting >= 2
	}, 5*time.Second, 10*time.Millisecond, "one reservation must wait on the held wallet while the other waits on the same payer")
	t.Logf("two reservation lock waits observed=%t holder pid=%d", waiting, holderPID)
	require.NoError(t, observationErr)
	require.True(t, waiting, "both competing reservations must hold the site snapshot before the wallet lock is released")
	require.NoError(t, holder.Commit().Error)

	for range 2 {
		select {
		case result := <-results:
			require.NoError(t, result.err)
			require.NotNil(t, result.row)
			require.NotNil(t, result.row.SiteInviteFunding.Data)
			require.Equal(t, "insufficient_funding", result.row.SiteInviteFunding.Data.Reason)
		case <-ctx.Done():
			t.Fatal("concurrent reservations did not finish after releasing the wallet")
		}
	}
	var paused bool
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).
		Select("invite_funding_paused").Scan(&paused).Error)
	require.True(t, paused, "insufficient guaranteed funding must pause future admissions")
}

func TestAdtyPG18CommittedSiteInviteBlocksInviterDeletionUntilPosted(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.UserAccessToken{}, &model.TwoFA{}, &model.UserSession{}, &model.AuthFlow{}))
	_, site := createR37SiteWithOwner(t, db, "funding_inviter_delete")
	inviter := createR37SiteCustomer(t, db, site.Id, "funding_committed_inviter")
	invitee := createR37SiteCustomer(t, db, site.Id, "funding_committed_invitee")
	operation := model.BillingOperation{
		OperationKey: "request:unposted-invite-commitment", UserId: invitee.Id, SiteId: site.Id,
		State: model.BillingSettled, Kind: "request",
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{Data: &model.SiteInviteFundingSnapshot{
			Version: model.SiteInviteFundingV1, InviterID: inviter.Id,
			Rate: decimal.RequireFromString("0.15"), EarningsUSD: decimal.RequireFromString("0.15"),
		}},
	}
	require.NoError(t, db.Create(&operation).Error)

	_, err := model.DeleteUserById(inviter.Id)
	require.ErrorIs(t, err, model.ErrUserDeleteInFlightBilling, "soft deletion must check commitments in its write transaction")
	_, err = model.HardDeleteUserById(inviter.Id)
	require.ErrorIs(t, err, model.ErrUserDeleteInFlightBilling, "hard deletion must check commitments in its write transaction")
	require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", operation.OperationKey).
		Update("site_invite_funding", model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{Data: &model.SiteInviteFundingSnapshot{
			Version: model.SiteInviteFundingV1, InviterID: inviter.Id, Posted: true,
		}}).Error)
	require.NoError(t, model.CheckUserDeletePreconditions(inviter.Id))
	_, err = model.HardDeleteUserById(inviter.Id)
	require.NoError(t, err, "a posted promise must stop blocking user deletion")
	var deleted model.User
	require.ErrorIs(t, db.Unscoped().First(&deleted, inviter.Id).Error, gorm.ErrRecordNotFound)
}

func TestAdtyPG18ConcurrentAdmissionKeepsInviterDeletionAtomic(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}))
	_, site := createR37SiteWithOwner(t, db, "funding_delete_race")
	inviter := createR37SiteCustomer(t, db, site.Id, "funding_delete_race_inviter")
	invitee := createR37SiteCustomer(t, db, site.Id, "funding_delete_race_invitee")
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", invitee.Id).Update("quota", common.FixedQuotaPerUnit).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id,
	}).Error)
	rate := decimal.RequireFromString("0.15")
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: site.Id, Rate: rate, Enabled: true,
	}))
	require.NoError(t, db.Model(&site).Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	holder := db.WithContext(ctx).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	var holderPID int
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Scan(&holderPID).Error)
	var lockedInvitee model.User
	require.NoError(t, holder.Raw("SELECT * FROM users WHERE id = ? FOR UPDATE", invitee.Id).Scan(&lockedInvitee).Error)

	type reservation struct {
		row *model.BillingOperation
		err error
	}
	reserveResult := make(chan reservation, 1)
	go func() {
		row, err := model.ReserveBillingOperationChecked(model.BillingOperation{
			OperationKey: "request:funding-delete-race", UserId: invitee.Id, SiteId: site.Id,
			SiteInviteQuotaCeiling: common.FixedQuotaPerUnit,
		}, 0, true)
		reserveResult <- reservation{row: row, err: err}
	}()

	var observationErr error
	reservationBlocked := assert.Eventually(t, func() bool {
		var blocked int64
		observationErr = db.WithContext(ctx).Raw(`
			SELECT count(*) FROM pg_stat_activity
			WHERE ? = ANY(pg_blocking_pids(pid))
			  AND query LIKE '%users%FOR UPDATE%'
		`, holderPID).Scan(&blocked).Error
		return observationErr == nil && blocked > 0
	}, 5*time.Second, 10*time.Millisecond, "admission must hold the site lock before waiting on the payer row")
	require.NoError(t, observationErr)
	require.True(t, reservationBlocked)

	deleteResult := make(chan error, 1)
	go func() {
		_, err := model.HardDeleteUserById(inviter.Id)
		deleteResult <- err
	}()
	deleteBlockedOnSite := assert.Eventually(t, func() bool {
		var blocked int64
		observationErr = db.WithContext(ctx).Raw(`
			SELECT count(*) FROM pg_stat_activity
			WHERE pid <> pg_backend_pid()
			  AND wait_event_type = 'Lock'
			  AND query LIKE '%adty_sites%FOR UPDATE%'
		`).Scan(&blocked).Error
		return observationErr == nil && blocked > 0
	}, 5*time.Second, 10*time.Millisecond, "deletion must wait for the admission's site-first lock")
	require.NoError(t, observationErr)
	require.True(t, deleteBlockedOnSite)
	require.NoError(t, holder.Commit().Error)

	var reserved reservation
	select {
	case reserved = <-reserveResult:
	case <-ctx.Done():
		t.Fatal("reservation did not finish after releasing the owner row")
	}
	require.NoError(t, reserved.err)
	require.NotNil(t, reserved.row.SiteInviteFunding.Data)
	require.Empty(t, reserved.row.SiteInviteFunding.Data.Reason)
	require.Equal(t, inviter.Id, reserved.row.SiteInviteFunding.Data.InviterID)
	select {
	case err := <-deleteResult:
		require.ErrorIs(t, err, model.ErrUserDeleteInFlightBilling)
	case <-ctx.Done():
		t.Fatal("deletion did not recheck the committed invitation promise")
	}
	var stillExists model.User
	require.NoError(t, db.First(&stillExists, inviter.Id).Error)
}

func TestAdtyPG18LegacyCoverageHonorsOnlyRowCapSnapshot(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	_, site := createR37SiteWithOwner(t, db, "legacy_cap_snapshot")
	inviter := createR37SiteCustomer(t, db, site.Id, "legacy_cap_inviter")
	invitee := createR37SiteCustomer(t, db, site.Id, "legacy_cap_invitee")
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).
		Update("pending_coverage_cap", decimal.RequireFromString("0.1")).Error)

	uncappedPrior := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: "legacy-cap-prior",
		AmountUSD: decimal.RequireFromString("0.1"), Status: model.AdtySiteCommissionPendingCoverage,
	})
	uncapped := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: "legacy-cap-nil",
		AmountUSD: decimal.RequireFromString("0.1"), Status: model.AdtySiteCommissionPendingCoverage,
	})
	finiteCap := decimal.RequireFromString("0.1")
	finite := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: "legacy-cap-finite",
		AmountUSD: decimal.RequireFromString("0.1"), PendingCoverageCap: &finiteCap, Status: model.AdtySiteCommissionPendingCoverage,
	})
	for _, row := range []*model.ReferralCommission{&uncappedPrior, &uncapped, &finite} {
		require.NoError(t, db.Create(row).Error)
	}

	var didCover bool
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		didCover, err = coverAdtySiteInviteCommissionTx(tx, int64(uncapped.Id), time.Now(), false)
		return err
	}))
	var afterNil model.ReferralCommission
	require.NoError(t, db.First(&afterNil, uncapped.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, afterNil.Status, "a nil row snapshot means uncapped FIFO even if the site has a current cap")
	assert.Equal(t, "0.1", afterNil.CoveredUSD.String())
	assert.Nil(t, afterNil.PendingCoverageCap, "coverage must not backfill a missing historical cap")

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		didCover, err = coverAdtySiteInviteCommissionTx(tx, int64(finite.Id), time.Now(), false)
		return err
	}))
	assert.False(t, didCover, "a positive row snapshot remains enforced")
	var afterFinite model.ReferralCommission
	require.NoError(t, db.First(&afterFinite, finite.Id).Error)
	assert.True(t, afterFinite.PendingCoverageCap.Equal(decimal.RequireFromString("0.1")))
}

func TestAdtyPG18SiteInviteFundingAdmissionIsAtomicAndIdempotent(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}))
	owner, site := createR37SiteWithOwner(t, db, "funded_admission")
	inviter := createR37SiteCustomer(t, db, site.Id, "funded_inviter")
	invitee := createR37SiteCustomer(t, db, site.Id, "funded_invitee")
	require.NoError(t, db.Model(&invitee).Update("quota", 2*common.FixedQuotaPerUnit).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.RequireFromString("0.2")).Error)
	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
		Rate: strPtr("0.2"), Enabled: boolPtr(true),
	}))
	require.NoError(t, db.Model(&site).Update("invite_funding_started_at_us", common.GetTimestamp()*1_000_000).Error)

	type reservation struct {
		row *model.BillingOperation
		err error
	}
	results := make([]reservation, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range results {
		wg.Go(func() {
			<-start
			spec := model.BillingOperation{
				OperationKey: fmt.Sprintf("request:funded-%d", i), UserId: invitee.Id, SiteId: site.Id,
				SiteInviteQuotaCeiling: common.FixedQuotaPerUnit,
			}
			results[i].row, results[i].err = model.ReserveBillingOperationChecked(spec, 0, true)
		})
	}
	close(start)
	wg.Wait()
	var winner, loser *model.BillingOperation
	for _, result := range results {
		require.NoError(t, result.err)
		require.NotNil(t, result.row.SiteInviteFunding.Data)
		if result.row.SiteInviteFunding.Data.Reason == "" {
			require.Nil(t, winner)
			winner = result.row
		} else {
			require.Equal(t, "insufficient_funding", result.row.SiteInviteFunding.Data.Reason)
			require.Nil(t, loser)
			loser = result.row
		}
	}
	require.NotNil(t, winner)
	require.NotNil(t, loser)
	replay, err := model.ReserveBillingOperationChecked(model.BillingOperation{
		OperationKey: winner.OperationKey, UserId: invitee.Id, SiteId: site.Id,
		SiteInviteQuotaCeiling: common.FixedQuotaPerUnit,
	}, 0, true)
	require.NoError(t, err)
	originalSnapshot, err := common.Marshal(winner.SiteInviteFunding.Data)
	require.NoError(t, err)
	replayedSnapshot, err := common.Marshal(replay.SiteInviteFunding.Data)
	require.NoError(t, err)
	require.JSONEq(t, string(originalSnapshot), string(replayedSnapshot))
	funding, err := loadAdtySiteReferralFunding(db, site.Id, false)
	require.NoError(t, err)
	require.True(t, funding.AvailableFundingUSD.IsZero())
	var holds []model.AdtySiteWalletLedger
	require.NoError(t, db.Where("site_id = ? AND type = ?", site.Id, "commission_freeze").Find(&holds).Error)
	require.Len(t, holds, 1)
	require.True(t, holds[0].HoldDelta.Equal(decimal.RequireFromString("0.2")))

	require.NoError(t, db.AutoMigrate(&model.Task{}))
	require.NoError(t, model.QueueBillingSettlement(winner.OperationKey, 0, true))
	refunded, applied, err := model.ApplyBillingSettlement(winner.OperationKey)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, model.BillingRefunded, refunded.State)
	funding, err = loadAdtySiteReferralFunding(db, site.Id, false)
	require.NoError(t, err)
	require.Equal(t, "0.2", funding.AvailableFundingUSD.String())
	_, applied, err = model.ApplyBillingSettlement(winner.OperationKey)
	require.NoError(t, err)
	require.False(t, applied)
	require.NoError(t, db.Where("site_id = ? AND type = ?", site.Id, "commission_release").Find(&holds).Error)
	require.Len(t, holds, 1)
	require.Equal(t, "-0.2", holds[0].HoldDelta.String())
}

func TestAdtyPG18FundedSiteInvitePostsOriginalPromise(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	const key = "request:funded-delivery"
	unit := common.FixedQuotaPerUnit
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("quota", 4*unit).Error)
	order := model.PaymentOrder{TradeNo: "funded-original", UserId: 12, SiteId: r.site, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{UserId: 12, SiteId: &r.site, Kind: "principal", Source: order.TradeNo, Original: 4 * unit, Remaining: 4 * unit}).Error)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)
	request, err := model.ReserveBillingOperationChecked(model.BillingOperation{
		OperationKey: key, UserId: 12, SiteId: r.site, SiteInviteQuotaCeiling: 2 * unit,
	}, int(unit/2), true)
	require.NoError(t, err)
	require.Empty(t, request.SiteInviteFunding.Data.Reason)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: r.site, Rate: decimal.RequireFromString("0.25"), Enabled: false,
	}))
	require.NoError(t, model.QueueBillingSettlement(key, int(unit), false))
	final, applied, err := model.ApplyBillingSettlement(key)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, "0.1", final.SiteInviteFunding.Data.EarningsUSD.String())
	now := time.Now().Add(time.Hour).Unix()
	r.settle(t, now)
	r.settle(t, now)
	var rows []model.ReferralCommission
	require.NoError(t, db.Where("site_id = ? AND program_kind = ?", r.site, model.ReferralProgramSiteInvite).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, 11, rows[0].AffiliateUserId)
	require.Equal(t, "0.1", rows[0].CommissionAmount.String())
	require.Equal(t, "0.1", rows[0].EarningsHoldUSD.String())
	require.Equal(t, model.AdtySiteCommissionAvailable, rows[0].Status)
	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).First(&wallet).Error)
	require.Equal(t, "0.1", wallet.FrozenUSD.String())
}

func TestAdtyPG18FundedRiskHeldCommissionReleasesOriginalWallets(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	root := model.User{Username: "funded_risk_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	for _, action := range []string{"owner", "closed", "refund"} {
		t.Run(action, func(t *testing.T) {
			owner, site := createR37SiteWithOwner(t, db, "risk_"+action)
			inviter := createR37SiteCustomer(t, db, site.Id, "risk_inviter_"+action)
			invitee := createR37SiteCustomer(t, db, site.Id, "risk_invitee_"+action)
			earnings, margin := decimal.NewFromInt(3), decimal.NewFromInt(7)
			total := earnings.Add(margin)
			row := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
				SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: "funded-risk-" + action,
				Status: model.AdtySiteCommissionRiskHeld, AmountUSD: total, CoveredUSD: total,
				EarningsHoldUSD: earnings, MarginHoldUSD: margin,
			})
			require.NoError(t, db.Create(&row).Error)
			for _, wallet := range []struct {
				kind   string
				amount decimal.Decimal
			}{{model.AdtySiteWalletEarnings, earnings}, {model.AdtySiteWalletMargin, margin}} {
				require.NoError(t, db.Model(&model.AdtySiteWallet{}).
					Where("site_id = ? AND kind = ?", site.Id, wallet.kind).
					Updates(map[string]any{"balance": 100, "frozen_usd": wallet.amount}).Error)
			}
			want := decimal.Zero
			switch action {
			case "owner":
				require.NoError(t, VoidSiteInviteRiskHeldCommission(site.Id, owner.Id, int64(row.Id), "reviewed", "", ""))
			case "closed":
				require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
				require.NoError(t, VoidClosedSiteInviteCommissionForActor(int64(row.Id), root.Id, root.Role, false, "reviewed", "", ""))
			case "refund":
				want = decimal.NewFromInt(5)
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					_, _, err := clawBackUnreleasedSiteInviteCommissionsTx(tx, &site,
						[]model.ReferralCommission{row}, want, time.Now().Unix(), "funded-risk-refund")
					return err
				}))
			}
			require.NoError(t, db.First(&row, row.Id).Error)
			require.True(t, row.CoveredUSD.Equal(want), "covered=%s, want %s", row.CoveredUSD, want)
			require.True(t, row.EarningsHoldUSD.Add(row.MarginHoldUSD).Equal(want))
			for kind, amount := range map[string]decimal.Decimal{
				model.AdtySiteWalletEarnings: row.EarningsHoldUSD,
				model.AdtySiteWalletMargin:   row.MarginHoldUSD,
			} {
				var wallet model.AdtySiteWallet
				require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, kind).First(&wallet).Error)
				require.True(t, wallet.FrozenUSD.Equal(amount), "%s frozen=%s, want %s", kind, wallet.FrozenUSD, amount)
				require.Equal(t, "100", wallet.Balance.String())
			}
		})
	}
}

func TestAdtyPG18FundedSiteInviteRefundKeepsOtherCommission(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	unit := common.FixedQuotaPerUnit
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("quota", 4*unit).Error)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).
		Updates(map[string]any{"invite_funding_started_at_us": time.Now().UnixMicro(), "observation_days": 7}).Error)
	order := model.PaymentOrder{TradeNo: "funded-refund", UserId: 12, SiteId: r.site, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{UserId: 12, SiteId: &r.site, Kind: "principal", Source: order.TradeNo, Original: 4 * unit, Remaining: 4 * unit}).Error)
	now := time.Now().Add(time.Hour).Unix()
	keys := []string{"request:funded-refund-a", "request:funded-refund-b"}
	for i, key := range keys {
		op, err := model.ReserveBillingOperationChecked(model.BillingOperation{
			OperationKey: key, UserId: 12, SiteId: r.site, SiteInviteQuotaCeiling: unit,
		}, int(unit), true)
		require.NoError(t, err)
		require.NotNil(t, op.SiteInviteFunding.Data)
		require.Empty(t, op.SiteInviteFunding.Data.Reason)
		require.NoError(t, model.QueueBillingSettlement(key, int(unit), false))
		_, _, err = model.ApplyBillingSettlement(key)
		require.NoError(t, err)
		r.settle(t, now+int64(i)*3600)
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.ReverseSettledAdtyFundAllocationsTx(tx, 12, keys[0], "funded-linked-refund", unit/2)
	}))
	r.settle(t, now+7200)
	r.settle(t, now+7200)
	for i, amounts := range [][2]string{{"0.05", "0.05"}, {"0", "0.1"}} {
		var row model.ReferralCommission
		require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND source_trade_no = ?",
			model.ReferralProgramSiteInvite, r.site, compactSiteInviteHoldIdemBase("invite", keys[i])).Take(&row).Error)
		require.Equal(t, amounts[0], row.ClawedUSD.String(), "commission %d", i)
		require.Equal(t, amounts[1], row.EarningsHoldUSD.String(), "commission %d", i)
	}
	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Take(&wallet).Error)
	require.Equal(t, "0.15", wallet.FrozenUSD.String())
}

func fundedTaskInviteInfo(c *gin.Context, siteID int, requestID string) (*relaycommon.RelayInfo, *model.RequestPriceSnapshot) {
	price := &model.RequestPriceSnapshot{SiteId: siteID, BillingGroup: "paid", GroupRatio: "1", BilledGroupRatio: "1", SiteCostFactor: "1", SiteMarkupRatio: "1", Currency: "USD", BillingUnit: model.BillingUnitTieredExpr, AcceptedAt: time.Now().Unix(), RuleVersion: "funded-task"}
	c.Set(AdtyPriceSnapshotContextKey, price)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Plugin: &jsplugin.LoadedPlugin{Meta: jsplugin.Meta{
		Key: "video", UsageSchema: map[string]jsplugin.UsageFieldSchema{
			"seconds":     {Type: "number", Unit: "second"},
			"image_count": {Type: "number", Unit: "count"},
			"tokens":      {Type: "number", Unit: "token"},
		},
	}}})
	expression := `tier("task", min(u("seconds"), 8) * 0.5)`
	info := &relaycommon.RelayInfo{UserId: 12, RequestId: requestID, RelayFormat: types.RelayFormatTask, TaskRelayInfo: &relaycommon.TaskRelayInfo{},
		TokenGroup: "paid", UsingGroup: "paid",
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode: "tiered_expr", TaskUsageBilling: true, PluginKey: "video", ExprString: expression,
			ExprHash: billingexpr.ExprHashString(expression), GroupRatioDecimal: "1", GroupRatio: 1,
			UsageFacts: map[string]any{"seconds": float64(2)},
		}}
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.PriceData.GroupRatioInfo.SetBilledGroupRatio(decimal.NewFromInt(1))
	return info, price
}

func TestAdtyPG18FundedTaskInviteFollowsFinalBilling(t *testing.T) {
	for _, scenario := range []string{"success_higher", "success_lower", "failure", "unknown", "billing_review", "manual_success", "manual_root", "manual_failure", "submit_failure", "unproven_realtime", "insufficient", "no_qualified_principal"} {
		t.Run(scenario, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			r := seedReferralConsumeFixture(t, db, 22)
			require.NoError(t, db.AutoMigrate(&model.Log{}))
			var version int
			require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
			require.GreaterOrEqual(t, version, 180000)
			require.Less(t, version, 190000)
			t.Logf("server_version_num=%d", version)
			unit := common.FixedQuotaPerUnit
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("quota", 4*unit).Error)
			order := model.PaymentOrder{TradeNo: "funded-task-original", UserId: 12, SiteId: r.site, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup}
			if scenario == "no_qualified_principal" {
				order.Provider = model.AdtyVoucherProvider
			}
			require.NoError(t, db.Create(&order).Error)
			require.NoError(t, db.Create(&model.AdtyFundBatch{UserId: 12, SiteId: &r.site, Kind: "principal", Source: order.TradeNo, Original: 4 * unit, Remaining: 4 * unit}).Error)
			require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)
			if scenario == "insufficient" {
				require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Update("balance", decimal.RequireFromString("0.39")).Error)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/tasks", nil)
			info, price := fundedTaskInviteInfo(c, r.site, "funded-task-"+scenario)
			if scenario == "unproven_realtime" {
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
				info.RelayFormat = types.RelayFormatOpenAIRealtime
				info.TaskRelayInfo = nil
				info.TieredBillingSnapshot = nil
			}
			session, apiErr := newDurableBillingSession(c, info, int(unit))
			require.Nil(t, apiErr)
			info.Billing = session
			root, err := model.GetBillingOperation(session.operationKey)
			require.NoError(t, err)
			require.NotNil(t, root.SiteInviteFunding.Data)
			initialFunding, err := common.Marshal(root.SiteInviteFunding.Data)
			require.NoError(t, err)
			replayed, err := model.ReserveBillingOperationChecked(session.durableSpec(), int(unit), false)
			require.NoError(t, err)
			replayedFunding, err := common.Marshal(replayed.SiteInviteFunding.Data)
			require.NoError(t, err)
			require.Equal(t, string(initialFunding), string(replayedFunding), "an accepted task replay must not change its funding snapshot")
			if scenario == "unknown" || scenario == "manual_root" || scenario == "manual_failure" {
				require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{SiteId: r.site, Enabled: false, Rate: decimal.RequireFromString("0.5")}))
				reservedAgain, err := model.ReserveBillingOperationChecked(session.durableSpec(), int(unit), false)
				require.NoError(t, err)
				reservedAgainFunding, err := common.Marshal(reservedAgain.SiteInviteFunding.Data)
				require.NoError(t, err)
				require.Equal(t, string(initialFunding), string(reservedAgainFunding), "an accepted request replay must retain its original promise after current terms change")
				var held model.AdtySiteWallet
				require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Take(&held).Error)
				require.Equal(t, "0.4", held.FrozenUSD.String(), "an accepted request replay must not reserve the guarantee twice")
			}
			if scenario == "unproven_realtime" || scenario == "insufficient" {
				wantReason := "unproven_ceiling"
				if scenario == "insufficient" {
					wantReason = "insufficient_funding"
				}
				require.Equal(t, wantReason, root.SiteInviteFunding.Data.Reason)
			} else {
				require.Empty(t, root.SiteInviteFunding.Data.Reason)
				require.Equal(t, 4*unit, root.SiteInviteFunding.Data.QuotaCeiling)
				require.Equal(t, "0.4", root.SiteInviteFunding.Data.EarningsUSD.String())
			}
			if scenario == "submit_failure" || scenario == "unproven_realtime" {
				session.Refund(c)
			} else {
				taskStatus := model.TaskStatus(model.TaskStatusInProgress)
				taskPrivate := model.TaskPrivateData{BillingContext: &model.TaskBillingContext{SiteId: r.site, PriceSnapshot: price}}
				if scenario == "manual_root" || scenario == "manual_failure" {
					taskStatus = model.TaskStatus("AMBIGUOUS")
					taskPrivate.BillingReviewReason = "task_submit_ambiguous"
				}
				task := &model.Task{UserId: 12, TaskID: "funded-task", Status: taskStatus, Quota: int(unit), PrivateData: taskPrivate}
				AttachTaskBillingReservation(info, task)
				require.NoError(t, task.Insert())
				if scenario != "manual_root" && scenario != "manual_failure" {
					require.NoError(t, session.Settle(int(unit)))
				}
				require.NoError(t, db.First(task, task.ID).Error)
				now := time.Now().Add(time.Hour).Unix()
				r.settle(t, now)
				var count int64
				require.NoError(t, db.Model(&model.ReferralCommission{}).Where("site_id = ?", r.site).Count(&count).Error)
				require.Zero(t, count, "an in-flight task must not post a commission")
				if scenario != "insufficient" {
					var held model.AdtySiteWallet
					require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Take(&held).Error)
					require.Equal(t, "0.4", held.FrozenUSD.String(), "submission must preserve the full original guarantee before final delivery")
				}
				if scenario != "unknown" {
					if scenario == "manual_success" || scenario == "manual_root" || scenario == "manual_failure" {
						require.NoError(t, model.EnsureTaskBillingResolutionGuard(db))
						if scenario == "manual_success" {
							task.Status = model.TaskStatus("AMBIGUOUS")
							task.PrivateData.BillingReviewReason = "task_submit_ambiguous"
							won, err := task.UpdateWithStatus(model.TaskStatusInProgress)
							require.NoError(t, err)
							require.True(t, won)
						}
						rootActor := model.User{Username: "funded-task-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
						require.NoError(t, db.Create(&rootActor).Error)
						view, err := GetTaskBillingReview(model.TaskBillingTarget{TaskID: task.ID})
						require.NoError(t, err)
						decision, finalQuota := "settle", int(2*unit)
						if scenario == "manual_failure" {
							decision, finalQuota = "refund", 0
						}
						request := model.TaskBillingResolutionRequest{
							TaskBillingTarget: model.TaskBillingTarget{TaskID: task.ID}, Decision: decision, FinalQuota: finalQuota,
							Reason: "verified task outcome", Evidence: "provider case B26-1",
							ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "manual-funded-task-1",
						}
						_, replayed, err := ResolveTaskBillingReviewForActor(request, rootActor.Id, common.RoleRootUser, false, "127.0.0.1")
						require.NoError(t, err)
						require.False(t, replayed)
						var resolved model.Task
						require.NoError(t, db.First(&resolved, task.ID).Error)
						wantStatus := model.TaskStatus(model.TaskStatusSuccess)
						wantHold := "0.2"
						if scenario == "manual_failure" {
							wantStatus, wantHold = model.TaskStatusFailure, "0"
						}
						assert.Equal(t, wantStatus, resolved.Status)
						assert.Equal(t, finalQuota, resolved.Quota)
						assert.False(t, resolved.BillingPending)
						assert.False(t, resolved.BillingInitialPending)
						_, replayed, err = ResolveTaskBillingReviewForActor(request, rootActor.Id, common.RoleRootUser, false, "127.0.0.1")
						require.NoError(t, err)
						assert.True(t, replayed)
						var held model.AdtySiteWallet
						require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Take(&held).Error)
						assert.Equal(t, wantHold, held.FrozenUSD.String(), "manual resolution replay must not change the final guarantee")
						if scenario == "manual_root" || scenario == "manual_failure" {
							session.mu.Lock()
							session.stopReservationHeartbeatLocked()
							session.mu.Unlock()
						}
					} else {
						task.Status, task.FinishTime = model.TaskStatusSuccess, time.Now().Unix()
						if scenario == "failure" {
							task.Status = model.TaskStatusFailure
						}
						if scenario == "billing_review" {
							task.PrivateData.BillingReviewReason = "usage unresolved"
						}
						won, err := task.UpdateWithStatus(model.TaskStatusInProgress)
						require.NoError(t, err)
						require.True(t, won)
						if scenario == "failure" {
							require.True(t, RefundTaskQuota(context.Background(), task, "upstream failed"))
						} else {
							seconds := float64(4)
							if scenario == "success_lower" {
								seconds = 1
							}
							charge, _, err := EvaluateTaskCompletionUsage(info.TieredBillingSnapshot, map[string]any{"seconds": seconds})
							require.NoError(t, err)
							require.True(t, recalculateTaskQuotaResult(context.Background(), task, charge.ActualQuotaAfterGroup, common.NewMessage("final task charge")))
						}
					}
					r.settle(t, now)
					r.settle(t, now)
				}
			}
			root, err = model.GetBillingOperation(session.operationKey)
			require.NoError(t, err)
			var wallet model.AdtySiteWallet
			require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Take(&wallet).Error)
			var gross decimal.Decimal
			require.NoError(t, db.Model(&model.ReferralCommission{}).Where("site_id = ?", r.site).Select("COALESCE(SUM(commission_amount), 0)").Scan(&gross).Error)
			switch scenario {
			case "unknown", "billing_review":
				require.True(t, gross.IsZero())
				require.Equal(t, "0.4", wallet.FrozenUSD.String())
			case "success_higher", "manual_success", "manual_root":
				require.Equal(t, "0.2", gross.String())
				require.Equal(t, "0.2", wallet.FrozenUSD.String())
			case "success_lower":
				require.Equal(t, "0.05", gross.String())
				require.Equal(t, "0.05", wallet.FrozenUSD.String())
			default:
				require.True(t, gross.IsZero())
				require.True(t, wallet.FrozenUSD.IsZero())
			}
			if scenario == "success_higher" || scenario == "success_lower" || scenario == "manual_success" || scenario == "manual_root" {
				require.True(t, root.SiteInviteFunding.Data.Posted, "hourly commission posting consumes the original task promise")
			} else if scenario != "billing_review" && scenario != "unknown" {
				require.False(t, root.SiteInviteFunding.Data.Posted)
			}
		})
	}
}

func TestAdtyPG18FundedTaskRefundsOnlyTheChildPrincipalSource(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	t.Logf("server_version_num=%d", version)
	const unit int64 = common.FixedQuotaPerUnit
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("quota", 2*unit).Error)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)
	for i, lot := range []struct {
		source   string
		quota    int64
		provider string
	}{
		{"funded-task-principal-a", unit, model.PaymentProviderAdtyEpay},
		{"funded-task-principal-b", unit / 2, model.PaymentProviderAdtyEpay},
		{"funded-task-voucher", unit / 2, model.AdtyVoucherProvider},
	} {
		order := model.PaymentOrder{TradeNo: lot.source, UserId: 12, SiteId: r.site, Provider: lot.provider, Business: model.AdtyBusinessWalletTopup}
		require.NoError(t, db.Create(&order).Error)
		require.NoError(t, db.Create(&model.AdtyFundBatch{UserId: 12, SiteId: &r.site, Kind: "principal", Source: lot.source, Original: lot.quota, Remaining: lot.quota, CreatedAt: time.Now().Unix() + int64(i)}).Error)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tasks", nil)
	info, price := fundedTaskInviteInfo(c, r.site, "funded-task-principal-split")
	session, apiErr := newDurableBillingSession(c, info, int(unit))
	require.Nil(t, apiErr)
	info.Billing = session
	task := &model.Task{UserId: 12, TaskID: "funded-task-principal-split", Status: model.TaskStatusInProgress, Quota: int(unit), PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{SiteId: r.site, PriceSnapshot: price}}}
	AttachTaskBillingReservation(info, task)
	require.NoError(t, task.Insert())
	require.NoError(t, session.Settle(int(unit)))
	require.NoError(t, db.First(task, task.ID).Error)
	task.Status, task.FinishTime = model.TaskStatusSuccess, time.Now().Unix()
	won, err := task.UpdateWithStatus(model.TaskStatusInProgress)
	require.NoError(t, err)
	require.True(t, won)
	charge, _, err := EvaluateTaskCompletionUsage(info.TieredBillingSnapshot, map[string]any{"seconds": float64(4)})
	require.NoError(t, err)
	require.True(t, recalculateTaskQuotaResult(context.Background(), task, charge.ActualQuotaAfterGroup, common.NewMessage("final task charge")))
	now := time.Now().Add(time.Hour).Unix()
	r.settle(t, now)
	r.settle(t, now)
	var gross decimal.Decimal
	require.NoError(t, db.Model(&model.ReferralCommission{}).Where("site_id = ?", r.site).Select("COALESCE(SUM(commission_amount), 0)").Scan(&gross).Error)
	assert.Equal(t, "0.15", gross.String(), "only $1.50 of the $2 task charge is qualified paid principal")
	childKey := fmt.Sprintf("task:%d:adjust:%d", task.ID, 2*unit)
	var child model.BillingOperation
	require.NoError(t, db.Where("operation_key = ?", childKey).Take(&child).Error)
	require.Equal(t, model.BillingSettled, child.State)
	var spends []model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("event_type = ? AND direction = ? AND site_id = ? AND operation_key IN ?", model.AdtyPrincipalEventTypeConsume, "spend", r.site, []string{session.operationKey, childKey}).Order("id").Find(&spends).Error)
	require.Len(t, spends, 2)
	for _, spend := range spends {
		var basis referralSpendBasis
		require.NoError(t, common.UnmarshalJsonStr(spend.Metadata, &basis))
		wantQuota, wantGross := unit, "0.1"
		if spend.OperationKey == childKey {
			wantQuota, wantGross = unit/2, "0.05"
		}
		assert.Equal(t, wantQuota, spend.Quota)
		assert.Equal(t, wantQuota, basis.Quota)
		assert.Equal(t, wantGross, basis.Gross.String())
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.ReverseSettledAdtyFundAllocationsTx(tx, 12, childKey, "funded-task-principal-split-refund", unit)
	}))
	r.settle(t, now+3600)
	r.settle(t, now+3600)
	var commission model.ReferralCommission
	require.NoError(t, db.Where("site_id = ? AND source_trade_no = ?", r.site, compactSiteInviteHoldIdemBase("invite", session.operationKey)).Take(&commission).Error)
	assert.Equal(t, "0.05", commission.ClawedUSD.String(), "only the child's $0.50 qualified source should be clawed back")
	assert.Equal(t, "0.1", commission.EarningsHoldUSD.String(), "the root source's hold must remain")
	var refund model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("event_type = ? AND operation_key = ?", model.AdtyPrincipalEventTypeConsume, "funded-task-principal-split-refund").Take(&refund).Error)
	assert.Equal(t, -unit/2, refund.Quota, "the voucher portion must not reverse referral principal")
	var origins referralRefundSources
	require.NoError(t, common.UnmarshalJsonStr(refund.Metadata, &origins))
	assert.Equal(t, map[string]int64{childKey: unit / 2}, origins.Sources)
	var lots []model.AdtyFundBatch
	require.NoError(t, db.Where("user_id = ?", 12).Order("id").Find(&lots).Error)
	require.Len(t, lots, 3)
	assert.Equal(t, int64(0), lots[0].Remaining, "the root source must stay consumed")
	assert.Equal(t, unit/2, lots[1].Remaining)
	assert.Equal(t, unit/2, lots[2].Remaining)
	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Take(&wallet).Error)
	require.Equal(t, "0.1", wallet.FrozenUSD.String())
}

func TestSiteInviteProvenUsageCeilings(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		format           types.RelayFormat
		want             int64
	}{
		{"fixed per request", `tier("request", fixed(0.01))`, types.RelayFormatEmbedding, 5000},
		{"bounded text", `tier("text", min(p, 2000) * 2 + min(c, 500) * 10)`, types.RelayFormatOpenAI, 4500},
		{"guarded tiers", `p <= 2000 && c <= 500 ? tier("short", p * 2 + c * 10) : tier("long", fixed(0.001))`, types.RelayFormatOpenAI, 4500},
		{"context is not the billable prompt", `len <= 2000 ? tier("short", p * 2) : tier("long", fixed(0.001))`, types.RelayFormatOpenAI, 0},
		{"fixed or uncapped tokens", `len <= 30 ? tier("request", fixed(0.01)) : tier("long", p * 10)`, types.RelayFormatOpenAI, 0},
		{"measured branch can change", `len <= 30 ? tier("a", fixed(0.01)) : tier("b", fixed(0.03))`, types.RelayFormatOpenAI, 15000},
		{"uncapped reported usage", `tier("tokens", p + c)`, types.RelayFormatOpenAI, 0},
		{"image output count can grow", `tier("image", fixed(0.01)) * image_count * (param("quality") == "hd" ? 2 : 1)`, types.RelayFormatOpenAIImage, 10000 * dto.MaxImageN},
		{"image tokens not bounded by count", `tier("image", p + img_o)`, types.RelayFormatOpenAIImage, 0},
		{"explicit video cap", `tier("video", min(u("seconds"), 8) * 0.5)`, types.RelayFormatTask, 4 * common.FixedQuotaPerUnit},
		{"uncapped plugin uses validated seconds", `tier("task", u("seconds") * 0.5)`, types.RelayFormatTask, 250000 * relaycommon.MaxTaskDurationSeconds},
		{"vendor token limit", `tier("tokens", u("tokens") * 0.1 / 1000000)`, types.RelayFormatTask, 107374182},
		{"image plugin", `tier("images", u("image_count") * 0.02)`, types.RelayFormatTask, 10000 * dto.MaxImageN},
		{"plugin fact change", `u("mode") == "a" ? tier("a", u("image_count") * 0.02) : tier("b", u("image_count") * 0.03)`, types.RelayFormatTask, 15000 * dto.MaxImageN},
		{"unknown plugin fact", `tier("unknown", u("other") * 0.01)`, types.RelayFormatTask, 0},
		{"nonmonotonic", `tier("middle", u("seconds") * (3600 - u("seconds")))`, types.RelayFormatTask, 0},
		{"saturation is not a proof", `tier("tokens", u("tokens") * 10)`, types.RelayFormatTask, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1", nil)
			info, price := fundedTaskInviteInfo(c, 22, "ceiling")
			price.ToolPrices = map[string]string{dto.BuildInToolWebSearchPreview: "0"}
			info.RelayFormat = tc.format
			snap := info.TieredBillingSnapshot
			if tc.format != types.RelayFormatTask {
				info.TaskRelayInfo = nil
				snap.TaskUsageBilling = false
				info.RelayMode = relayconstant.RelayModeChatCompletions
				info.BillingRequestInput = &billingexpr.RequestInput{Body: []byte(`{"quality":"hd","max_tokens":2}`)}
				info.PriceData.QuotaToPreConsume = 2
			}
			snap.ExprString, snap.ExprHash = tc.expression, billingexpr.ExprHashString(tc.expression)
			require.NoError(t, billingexpr.CompileFromCache(tc.expression))
			got := siteInviteQuotaCeiling(c, info, price)
			require.Equal(t, tc.want, got)
			if tc.want > 0 && tc.format == types.RelayFormatTask {
				result, _, err := EvaluateTaskCompletionUsage(snap, map[string]any{"seconds": float64(relaycommon.MaxTaskDurationSeconds), "image_count": float64(dto.MaxImageN), "mode": "b", "tokens": float64(common.MaxQuota)})
				require.NoError(t, err)
				require.Equal(t, got, int64(result.ActualQuotaAfterGroup))
			}
			if tc.want > 0 && tc.format == types.RelayFormatOpenAIImage {
				one := 1
				snap.EstimatedImageCount = &one
				info.UpdateImageCount(dto.MaxImageN)
				_, actual, result := TryTieredSettle(info, billingexpr.TokenParams{})
				require.NotNil(t, result)
				require.Equal(t, got, int64(actual))
			}
		})
	}
}

func TestSiteInviteCeilingSmallHoldAndUnprovenConsumption(t *testing.T) {
	r := newReferralConsumeFixture(t, 22)
	db := r.db
	require.NoError(t, db.AutoMigrate(&model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.PaymentOrder{}, &model.AdtySiteEarningEvent{}, &model.AdtyTeam{}, &model.Token{}, &model.AdtySiteCustomer{}, &model.AdtySitePrice{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("quota", common.FixedQuotaPerUnit).Error)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Update("balance", decimal.RequireFromString("0.01")).Error)
	for _, tc := range []struct{ name, expr, reason, hold string }{
		{"fixed", `tier("request", fixed(0.01))`, "", "0.001"},
		{"metered", `tier("text", p + c)`, "unproven_ceiling", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			info, price := fundedTaskInviteInfo(c, r.site, "small-"+tc.name)
			info.RelayFormat, info.TaskRelayInfo = types.RelayFormatOpenAI, nil
			info.RelayMode = relayconstant.RelayModeChatCompletions
			price.ToolPrices = map[string]string{dto.BuildInToolWebSearchPreview: "10", dto.BuildInToolImageGeneration: "150"}
			snap := info.TieredBillingSnapshot
			snap.TaskUsageBilling, snap.ExprString, snap.ExprHash = false, tc.expr, billingexpr.ExprHashString(tc.expr)
			session, apiErr := newDurableBillingSession(c, info, 5000)
			require.Nil(t, apiErr)
			info.Billing = session
			require.NoError(t, session.ReserveBeforeSubmit(5000))
			op, err := model.GetBillingOperation(session.operationKey)
			require.NoError(t, err)
			decision := op.SiteInviteFunding.Data
			require.NotNil(t, decision)
			require.Equal(t, model.SiteInviteFundingV1, decision.Version)
			require.Equal(t, tc.reason, decision.Reason)
			checkFrozen := func(want string) {
				t.Helper()
				var wallet model.AdtySiteWallet
				require.NoError(t, db.Where("site_id = ? AND kind = ?", r.site, model.AdtySiteWalletEarnings).Take(&wallet).Error)
				require.Equal(t, want, wallet.FrozenUSD.String())
			}
			checkFrozen(tc.hold)
			if tc.reason == "" {
				require.Equal(t, int64(5000), decision.QuotaCeiling)
				require.NotNil(t, CheckSiteInviteResponsesUpgrade(c, info))
				price.BilledGroupRatio = "2"
				require.NotNil(t, SyncBillingGroupSnapshotWithContext(c, info))
				info.PriceData.GroupRatioInfo.SetBilledGroupRatio(decimal.NewFromInt(2))
				snap.GroupRatioDecimal = "2"
				require.Error(t, session.ReserveBeforeSubmit(10000))
				replay, replayErr := newDurableBillingSession(c, info, 10000)
				require.Nil(t, replay)
				require.NotNil(t, replayErr)
				checkFrozen(tc.hold)
				op, err = model.GetBillingOperation(session.operationKey)
				require.NoError(t, err)
				require.Equal(t, 5000, op.ReservedQuota)
				checkFrozen(tc.hold)
				session.Refund(c)
				session.Refund(c)
			} else {
				require.NoError(t, session.Settle(7000))
				require.NoError(t, session.Settle(7000))
				var user model.User
				require.NoError(t, db.First(&user, 12).Error)
				require.Equal(t, int(common.FixedQuotaPerUnit)-7000, user.Quota)
				var site model.AdtySite
				require.NoError(t, db.First(&site, r.site).Error)
				require.False(t, site.InviteFundingPaused)
				legacy, decisions, err := splitSiteInviteFundingTx(db, &site, 12, []deliveredReferralEvent{{AdtyOperatingPrincipalEvent: model.AdtyOperatingPrincipalEvent{OperationKey: session.operationKey, Direction: "spend"}}})
				require.NoError(t, err)
				require.Empty(t, legacy)
				require.Contains(t, decisions, session.operationKey)
				require.False(t, decisions[session.operationKey].eligible)
			}
			checkFrozen("0")
		})
	}
}

func TestSiteInviteCeilingLegacyImageAndToolRetry(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	info, price := fundedTaskInviteInfo(c, 22, "per-call")
	info.TaskRelayInfo, info.TieredBillingSnapshot = nil, nil
	info.RelayFormat, info.RelayMode = types.RelayFormatOpenAIImage, relayconstant.RelayModeImagesGenerations
	price.BillingUnit, price.ModelBasePrice, price.FinalPrice = model.BillingUnitPerCall, "0.01", "0.01"
	price.ToolPrices = map[string]string{"lookup": "0.01", dto.BuildInToolGoogleSearch: "0.02", dto.BuildInToolWebSearch: "0.03"}
	info.PriceData.UsePrice = true
	info.PriceData.SetBilledModelPrice(decimal.RequireFromString("0.01"))
	info.PriceData.AddOtherRatio("quality", 1.5)
	info.PriceData.AddOtherRatio("n", 2)
	want := int64(7500 * dto.MaxImageN)
	require.Equal(t, want, siteInviteQuotaCeiling(c, info, price))
	require.Equal(t, 2.0, info.PriceData.OtherRatios()["n"])
	info.UpdateImageCount(dto.MaxImageN)
	actual := calculateTextQuotaSummary(c, info, &dto.Usage{})
	require.Equal(t, want, int64(actual.Quota))

	info.PriceData.ReplaceOtherRatios(nil)
	info.RelayFormat, info.RelayMode = types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions
	info.SetBillableToolCount("lookup", 2)
	require.Equal(t, int64(55000), siteInviteQuotaCeiling(c, info, price))
	c.Set(ginKeyChannelRetryPlan, newChannelRetryPlan([]*model.Channel{
		{Id: 1, Type: constant.ChannelTypeOpenAI}, {Id: 2, Type: constant.ChannelTypeAnthropic}, {Id: 3, Type: constant.ChannelTypeGemini},
	}))
	require.Equal(t, int64(205000), siteInviteQuotaCeiling(c, info, price), "use the most expensive attempt, not the sum of retries")
	require.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools["lookup"].CallCount)
}
