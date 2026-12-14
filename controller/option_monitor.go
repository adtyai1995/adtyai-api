package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
)

func respondMonitorOptions(c *gin.Context, snapshot model.MonitorOptions) {
	type source struct {
		console_setting.OfficialSource
		RequiresRegion bool `json:"requiresRegion"`
		PresetMatch    bool `json:"presetMatch"`
	}
	sources := make([]source, 0, len(snapshot.Sources))
	for _, src := range snapshot.Sources {
		sources = append(sources, source{src, src.RequiresRegion(), src.MatchesPreset()})
	}
	common.ApiSuccess(c, gin.H{"version": snapshot.Version, "values": snapshot.Values, "groups": snapshot.Groups, "sources": sources})
}

func GetMonitorOptions(c *gin.Context) {
	snapshot, err := model.ReadMonitorOptions(model.DB)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}
	respondMonitorOptions(c, snapshot)
}

func UpdateMonitorOptions(c *gin.Context) {
	var req struct {
		ExpectedVersion string            `json:"expected_version"`
		Values          map[string]string `json:"values"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || len(req.Values) == 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	var event model.AuditLog
	snapshot, err := model.UpdateMonitorOptions(req.ExpectedVersion, req.Values, func(before, after model.MonitorOptions) model.AuditLog {
		oldValues, newValues := map[string]any{}, map[string]any{}
		for key := range req.Values {
			oldValues[key] = formatOptionAuditValue(key, before.Values[key])
			newValues[key] = formatOptionAuditValue(key, after.Values[key])
		}
		event = prepareManageAuditChange(c, c.GetInt("id"), "option.update", map[string]any{"key": "console_setting.monitor", "version": after.Version}, oldValues, newValues, "", "")
		return event
	})
	if err != nil {
		var validation *common.Message
		switch {
		case errors.Is(err, model.ErrMonitorConflict):
			common.ApiErrorStatus(c, http.StatusConflict, err)
		case errors.As(err, &validation):
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
		default:
			common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		}
		return
	}
	InvalidateUptimeStatusCache()
	deliverCommittedAudits(c, []model.AuditLog{event})
	respondMonitorOptions(c, snapshot)
}
