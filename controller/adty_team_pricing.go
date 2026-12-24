package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// adtyTeamPricingBody is the patch form for team pricing. The scalar value is
// the fallback for all groups; a group value of "0" removes that override and
// makes the group inherit the fallback again.
type adtyTeamPricingBody struct {
	DefaultPayRatio string            `json:"default_pay_ratio"`
	GroupPayRatios  map[string]string `json:"group_pay_ratios"`
	ExpectedVersion int64             `json:"expected_version"`
}

func parseAdtyTeamPricingBody(body adtyTeamPricingBody, actorID int, teamID int64) (service.AdtyTeamPricingInput, error) {
	input := service.AdtyTeamPricingInput{
		TeamID:          teamID,
		ActorID:         actorID,
		ExpectedVersion: body.ExpectedVersion,
		GroupPayRatios:  make(map[string]decimal.Decimal, len(body.GroupPayRatios)),
	}
	if raw := strings.TrimSpace(body.DefaultPayRatio); raw != "" {
		value, err := common.ParseBoundedDecimalString(raw, 4, 4)
		if err != nil {
			return input, common.NewMessage("Invalid parameters")
		}
		input.DefaultPayRatio = &value
	}
	for group, raw := range body.GroupPayRatios {
		if strings.TrimSpace(raw) == "0" {
			input.GroupPayRatios[group] = decimal.Zero
			continue
		}
		value, err := common.ParseBoundedDecimalString(raw, 4, 4)
		if err != nil {
			return input, common.NewMessage("Invalid parameters")
		}
		input.GroupPayRatios[group] = value
	}
	return input, nil
}

func decodeAdtyTeamPricingBody(c *gin.Context, actorID int, teamID int64) (service.AdtyTeamPricingInput, bool) {
	var body adtyTeamPricingBody
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return service.AdtyTeamPricingInput{}, false
	}
	input, err := parseAdtyTeamPricingBody(body, actorID, teamID)
	if err != nil {
		common.ApiError(c, err)
		return service.AdtyTeamPricingInput{}, false
	}
	return input, true
}

// PutAdtyOwnerSiteTeamPricing patches the default and group-specific pricing
// for a team belonging to the current site owner.
func PutAdtyOwnerSiteTeamPricing(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	input, ok := decodeAdtyTeamPricingBody(c, c.GetInt("id"), id)
	if !ok {
		return
	}
	input.SiteID = site.Id
	if err := input.ValidateRequest(); err != nil {
		writePricingError(c, err)
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionTeamDiscount, int(id)) {
		return
	}
	// The service re-checks the owner and team/site relationship inside the
	// transaction, so a stale route target cannot retarget another site.
	result, err := service.SaveAdtyTeamPricing(input)
	if err != nil {
		writePricingError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, result.AuditEventID)
	common.ApiSuccess(c, result)
}

// PutAdtyAdminTeamPricing lets Root update any active main-site or subsite
// team. The service decides which ratio bounds apply from team.SiteId.
func PutAdtyAdminTeamPricing(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	input, ok := decodeAdtyTeamPricingBody(c, c.GetInt("id"), id)
	if !ok {
		return
	}
	if err := input.ValidateRequest(); err != nil {
		writePricingError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("team_agreement_price", id)) == nil {
		return
	}
	result, err := service.SaveAdtyTeamPricing(input)
	if err != nil {
		writePricingError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, result.AuditEventID)
	common.ApiSuccess(c, result)
}
