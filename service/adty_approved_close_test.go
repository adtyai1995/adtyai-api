package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestApprovedCloseRequiresReasonAndFullNoticeForReschedule(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyOutboxDelivery{}))
	site := model.AdtySite{OwnerUserId: 101, Subdomain: "approved-close", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	_, _, _, err := ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{Immediate: true})
	require.Error(t, err)
	var stored model.AdtySite
	require.NoError(t, db.First(&stored, site.Id).Error)
	require.Equal(t, model.AdtySiteStatusActive, stored.Status, "missing reason must reject before committing closing")
	scheduled, _, _, err := ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{Reason: "planned close"})
	require.NoError(t, err)
	_, _, _, err = ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{ExecuteAt: time.Now().Add(time.Hour).Unix(), ExpectedExecuteAt: scheduled.CloseExecuteAt, Reason: "shortened notice"})
	require.Error(t, err, "an ordinary reschedule must preserve the full notice period")
	require.NoError(t, db.First(&stored, site.Id).Error)
	require.Equal(t, scheduled.CloseExecuteAt, stored.CloseExecuteAt)
}

// Root's emergency close must still work once a site is already in its notice
// period: it is a new action, not a replay of the original scheduling request.
func TestApprovedEmergencyCloseOverridesRunningNotice(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	// The emergency path runs ExecuteAdtySiteClose, which touches the full close fixture set.
	require.NoError(t, db.AutoMigrate(
		&model.UserSession{}, &model.Token{}, &model.AdtySiteDomain{}, &model.AdtySiteCustomer{},
		&model.AdtySiteWallet{}, &model.AdtySiteWalletLedger{}, &model.AdtyAccount{},
		&model.AdtySiteEarningDaily{}, &model.AdtySiteEarningEvent{}, &model.AdtyTeam{}, &model.AdtyTeamMember{},
		&model.AdtyTicket{}, &model.AdtyTicketMessage{}, &model.AdtyNotificationPublication{},
		&model.AdtySitePrice{}, &model.AdtySiteStaff{}, &model.AdtyVoucher{}, &model.ReferralCommission{},
		&model.AdtyOutboxDelivery{}, &model.AuditLog{}, &model.AuditIntent{},
	))
	site := model.AdtySite{OwnerUserId: 102, Subdomain: "emergency-close", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	scheduled, _, _, err := ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{Reason: "planned close"})
	require.NoError(t, err)
	noticeEnd := scheduled.CloseExecuteAt
	require.Greater(t, noticeEnd, time.Now().Unix()+86400)

	// The original request repeated verbatim is still a replay and changes nothing.
	_, _, replayed, err := ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{Reason: "planned close"})
	require.NoError(t, err)
	require.True(t, replayed)
	var stored model.AdtySite
	require.NoError(t, db.First(&stored, site.Id).Error)
	require.Equal(t, noticeEnd, stored.CloseExecuteAt)

	// A new immediate request is not a replay: it brings the deadline to now and records a new revision.
	before := time.Now().Unix()
	_, eventID, replayed, err := ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{Immediate: true, Reason: "abuse found"})
	require.NoError(t, err)
	require.False(t, replayed, "an emergency close during the notice period must not be swallowed as a replay")
	require.NotEmpty(t, eventID, "the emergency change must be audited")
	require.NoError(t, db.First(&stored, site.Id).Error)
	require.LessOrEqual(t, stored.CloseExecuteAt, time.Now().Unix())
	require.GreaterOrEqual(t, stored.CloseExecuteAt, before)
	require.Equal(t, "abuse found", stored.CloseReason)
	var revisions int64
	require.NoError(t, db.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, site.Id).Count(&revisions).Error)
	require.EqualValues(t, 2, revisions)

	// Repeating the emergency request is now a replay and adds nothing.
	_, _, replayed, err = ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{Immediate: true, Reason: "abuse found"})
	require.NoError(t, err)
	require.True(t, replayed)
	require.NoError(t, db.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, site.Id).Count(&revisions).Error)
	require.EqualValues(t, 2, revisions)

	// An emergency request still needs a reason.
	other := model.AdtySite{OwnerUserId: 103, Subdomain: "emergency-noreason", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&other).Error)
	otherScheduled, _, _, err := ScheduleAdtySiteCloseWithAudit(other.Id, 1, AdtySiteClosePlan{Reason: "planned close"})
	require.NoError(t, err)
	_, _, _, err = ScheduleAdtySiteCloseWithAudit(other.Id, 1, AdtySiteClosePlan{Immediate: true})
	require.Error(t, err)
	var otherStored model.AdtySite
	require.NoError(t, db.First(&otherStored, other.Id).Error)
	require.Equal(t, otherScheduled.CloseExecuteAt, otherStored.CloseExecuteAt)
}

func TestApprovedClosingMarginTopupScope(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.User{}, &model.AdtySite{})
	owner := model.User{Username: "closing-margin-owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "closingmargin", Status: model.AdtySiteStatusClosing}
	require.NoError(t, db.Create(&site).Error)
	for _, id := range []int{0, site.Id} {
		resolved, business, err := adtyPaymentScopeIdentity(db, &owner, []AdtyPaymentScope{{Business: model.AdtyBusinessOwnerMarginTopup, SiteID: id}}, false)
		require.NoError(t, err)
		require.Equal(t, site.Id, resolved)
		require.Equal(t, model.AdtyBusinessOwnerMarginTopup, business)
		require.Equal(t, site.Id, ResolveAdtyOwnerTopupSiteID(owner.Id, id))
	}
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
	require.Zero(t, ResolveAdtyOwnerTopupSiteID(owner.Id, site.Id))
	_, _, err := adtyPaymentScopeIdentity(db, &owner, []AdtyPaymentScope{{Business: model.AdtyBusinessOwnerMarginTopup, SiteID: site.Id}}, false)
	require.Error(t, err)
}
