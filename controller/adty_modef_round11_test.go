package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R11_04_ImageTaskFailureUsesPublicFailReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const source = `export const meta={apiVersion:1,key:"redact-image",name:"Redact image",version:"1.0.0",author:{name:"Test"},models:["image"],fetchMode:"per_task",protocols:["openai_image"]};
export const protocols={openai_image:{decodeRequest(){return {kind:"submit",model:"image",requestBody:{}};},render(ctx,task){return task.data;}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/submit",body:{}};}
export function parseSubmitResponse(){return {taskId:"upstream-image",taskData:{}};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/query"};}
export function parseTaskResult(){return {status:"FAILURE"};}`
	plugin, err := jsplugin.NewRegistry().Register(source, jsplugin.Options{Key: "redact-image"})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Set(jsplugin.ContextKeyProtocolRequest, jsplugin.ProtocolRequestContext{
		Protocol: "openai_image",
		RouteRequestContext: jsplugin.RouteRequestContext{
			Body: map[string]any{"kind": "json", "value": map[string]any{"prompt": "cat"}},
		},
	})

	const vendorKey = "ak_non_sk_vendor_secret_987654321"
	const privateHost = "private-upstream-img.internal:8443"
	task := &model.Task{
		TaskID:     "failed-img-r11",
		Platform:   constant.TaskPlatform(plugin.Meta.Key),
		Status:     model.TaskStatusFailure,
		FailReason: "upstream https://" + privateHost + "/v1/draw rejected invalid access key: " + vendorKey,
		PrivateData: model.TaskPrivateData{
			Key:               vendorKey,
			UpstreamAddresses: []string{"https://" + privateHost},
		},
	}
	deps := defaultPluginProtocolBridgeDeps()
	deps.submit = func(_ *gin.Context, info *relaycommon.RelayInfo) (*taskSubmissionOutcome, *dto.TaskError) {
		return &taskSubmissionOutcome{Task: task, RelayInfo: info}, nil
	}

	serveTaskPluginImageProtocol(c, jsplugin.PinnedEndpoint{Plugin: plugin, Protocol: "openai_image"}, deps)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	body := rec.Body.String()
	assert.NotContains(t, body, vendorKey, "non-sk vendor channel key must be redacted from image task error")
	assert.NotContains(t, body, privateHost, "persisted upstream host must be redacted from image task error")
}
