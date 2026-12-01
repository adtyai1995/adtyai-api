package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetAdtyDataRetention(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	view, err := service.ListDataRetentionSettings()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func PutAdtyDataRetention(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	var body struct {
		Policies []service.DataRetentionPolicyInput `json:"policies"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminDataRetentionOperation()) == nil {
		return
	}
	eventID, err := service.SaveDataRetentionPolicies(c, c.GetInt("id"), c.GetString("username"), body.Policies)
	if err != nil {
		if errors.Is(err, service.ErrDataRetentionReadOnlyCategory) {
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
			return
		}
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	markAuditLogged(c)
	view, err := service.ListDataRetentionSettings()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func GetAdtyDataRetentionRuns(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	runs, err := service.ListDataRetentionRuns(limit)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if runs == nil {
		runs = []service.DataRetentionRunView{}
	}
	common.ApiSuccess(c, gin.H{"runs": runs})
}
