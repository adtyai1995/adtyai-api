package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/stretchr/testify/require"
)

func TestAdtyComplaintQuotaAndImageCapacity(t *testing.T) {
	t.Cleanup(authz.AdtyClearAdminBaseline())
	authz.AdtyRegisterResources()
	db := setupTicketRoutingDB(t, &model.AdtySite{}, &model.AuthzPolicy{})
	site := model.AdtySite{Subdomain: "report-site", OwnerUserId: 99, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	user := model.User{Username: "customer", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	now := time.Now().Unix()
	var reports []model.AdtyTicket
	for range 20 {
		for _, created := range []int64{now - 2*86400, now} {
			reports = append(reports, model.AdtyTicket{SiteId: site.Id, UserId: user.Id, Kind: model.AdtyTicketKindSiteReport, ContactId: site.OwnerUserId, Status: model.AdtySiteReportDismissed, CreatedAt: created})
		}
	}
	require.NoError(t, db.Create(&reports).Error)
	input := AdtyTicketInput{Audience: "personal", Type: "complaint", Title: "Site complaint", Body: "Please check my order", Idempotency: "case"}
	created, err := CreateAdtyTicket(user.Id, input)
	require.NoError(t, err)
	replayed, err := CreateAdtyTicket(user.Id, input)
	require.NoError(t, err)
	require.Equal(t, created.Id, replayed.Id)
	require.Equal(t, created.InitialMessageId, replayed.InitialMessageId)
	require.NotZero(t, replayed.InitialMessageId)
	images := []model.AdtyTicketImage{
		{ObjectId: "visible", TicketId: created.Id, Visibility: model.AdtyTicketVisibilityPublic, Size: 100},
		{ObjectId: "hidden", TicketId: created.Id, Visibility: model.AdtyTicketVisibilityNote, Size: 300},
		{ObjectId: "deleted", TicketId: created.Id, Visibility: model.AdtyTicketVisibilityNote, Size: 200, DeletePending: true},
	}
	require.NoError(t, db.Create(&images).Error)
	detail, err := GetAdtyTicket(user.Id, created.Id, "personal")
	require.NoError(t, err)
	require.Len(t, detail.Images, 1)
	require.Equal(t, "visible", detail.Images[0].ObjectId)
	policy := adtyTicketPolicy()
	require.Equal(t, policy.MaxCount-2, detail.ImageCapacity.RemainingCount)
	require.Equal(t, policy.MaxTotal-400, detail.ImageCapacity.RemainingBytes)

	// Keep both real customer limits in force, independently of report status.
	var cases []model.AdtyTicket
	for range 19 {
		cases = append(cases, model.AdtyTicket{SiteId: site.Id, UserId: user.Id, Kind: model.AdtyTicketKindSupport, Status: model.AdtyTicketNew, CreatedAt: now})
	}
	require.NoError(t, db.Create(&cases).Error)
	input.Idempotency = "new"
	_, err = CreateAdtyTicket(user.Id, input)
	require.ErrorContains(t, err, "Too many open tickets")
	require.NoError(t, db.Model(&cases[0]).Update("status", model.AdtyTicketClosed).Error)
	_, err = CreateAdtyTicket(user.Id, input)
	require.ErrorContains(t, err, "last 24 hours")
}
