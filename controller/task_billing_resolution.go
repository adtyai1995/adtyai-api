package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func taskBillingRoot(c *gin.Context) bool {
	if c.GetInt("role") == common.RoleRootUser {
		return true
	}
	common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
	return false
}

func GetTaskBillingReviews(c *gin.Context) {
	if !taskBillingRoot(c) {
		return
	}
	page := common.GetPageQuery(c)
	items, err := service.ListTaskBillingReviews(page.GetPageSize(), page.GetStartIdx())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": items})
}

func GetTaskBillingReviewDetail(c *gin.Context) {
	if !taskBillingRoot(c) {
		return
	}
	id, err := strconv.ParseInt(c.DefaultQuery("task_id", "0"), 10, 64)
	target := model.TaskBillingTarget{TaskID: id, OperationKey: c.Query("operation_key")}
	if err != nil || (id > 0) == (target.OperationKey != "") || id < 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	view, err := service.GetTaskBillingReview(target)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func ResolveTaskBillingReview(c *gin.Context) {
	if !taskBillingRoot(c) {
		return
	}
	var request model.TaskBillingResolutionRequest
	if common.DecodeJson(c.Request.Body, &request) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.TaskBillingResolveOperation(request)) == nil {
		return
	}
	result, replayed, err := service.ResolveTaskBillingReviewForActor(request, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), c.ClientIP())
	if err != nil {
		if errors.Is(err, model.ErrBillingOperationConflict) {
			common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("The request conflicts with the current state"))
			return
		}
		writeAdtyFinanceError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, result.AuditEventID, replayed)
	common.ApiSuccess(c, result)
}
