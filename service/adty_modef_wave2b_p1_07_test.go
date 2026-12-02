package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
)

func TestModeF_P1_07_OwnerCustomerViewStripsPartnerOverlapRiskFlag(t *testing.T) {
	u := model.User{Id: 101, Username: "alice", Email: "alice@example.com"}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "self_use visible", raw: model.AdtySiteRiskSelfUse, want: model.AdtySiteRiskSelfUse},
		{name: "migration visible", raw: model.AdtySiteRiskMigration, want: model.AdtySiteRiskMigration},
		{name: "partner_overlap stripped", raw: model.AdtySiteRiskPartnerOverlap, want: ""},
		{name: "unknown internal flag stripped", raw: "internal_probe", want: ""},
		{name: "empty preserved", raw: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := adtyOwnerCustomerViewWithPreload(
				map[string]string{},
				u,
				model.AdtySiteCustomer{SiteId: 10, UserId: u.Id, RiskFlag: tc.raw},
				nil,
				nil,
			)
			assert.Equal(t, tc.want, view.RiskFlag)
		})
	}
}
