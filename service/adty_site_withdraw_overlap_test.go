package service

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestPartnerPayoutOverlapIncludesOlderDeepDescendant(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	const lastDescendant = 7
	const unrelatedSites = 201
	var sites []model.AdtySite
	var withdrawals []model.AdtyWithdrawal
	for id := 1; id <= lastDescendant+unrelatedSites; id++ {
		site := model.AdtySite{Id: id, OwnerUserId: id, Subdomain: fmt.Sprintf("overlap-%d", id)}
		if id <= lastDescendant {
			site.ReferrerSiteId = id - 1
		}
		sites = append(sites, site)
		if id >= lastDescendant {
			withdrawals = append(withdrawals, model.AdtyWithdrawal{
				SiteId: id, Domain: model.AdtyWithdrawalDomainSiteOwner,
				Status: "paid", AccountNo: "shared-account",
			})
		}
	}
	require.NoError(t, db.CreateInBatches(sites, 4).Error)
	require.NoError(t, db.CreateInBatches(withdrawals, 10).Error)
	wd := &model.AdtySiteWithdrawal{Id: 1000, SiteId: 1, OwnerUserId: 1, AccountNo: " Shared-Account "}
	require.NoError(t, detectAdtyPartnerPayoutOverlap(wd, 0))
	var alert model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND site_id = ?", "partner_payout_overlap", wd.SiteId).First(&alert).Error)
	var evidence struct {
		SiteIDs []int `json:"matched_site_ids"`
	}
	require.NoError(t, common.Unmarshal([]byte(alert.Evidence), &evidence))
	require.Equal(t, []int{lastDescendant}, evidence.SiteIDs)
}
