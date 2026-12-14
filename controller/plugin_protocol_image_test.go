package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageProtocolDisconnectCancelsDefaultDownload(t *testing.T) {
	previous := system_setting.GetFetchSetting()
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"fetch_setting.enable_ssrf_protection": "false"}))
	previousWorker := system_setting.WorkerUrl
	system_setting.WorkerUrl = ""
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"fetch_setting.enable_ssrf_protection": strconv.FormatBool(previous.EnableSSRFProtection),
		}))
		system_setting.WorkerUrl = previousWorker
	})
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-release:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("synthetic image bytes"))
		}
	}))
	clientCtx, cancelClient := context.WithCancel(context.Background())
	done := make(chan struct{})
	launched := false
	t.Cleanup(func() {
		cancelClient()
		close(release)
		server.Close()
		if launched {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("image protocol worker did not stop after releasing the fixture")
			}
		}
	})
	const source = `export const meta={apiVersion:1,key:"cancel-image",name:"Cancel image",version:"1.0.0",author:{name:"Test"},models:["image"],fetchMode:"per_task",protocols:["openai_image"]};
export const protocols={openai_image:{decodeRequest(){return {kind:"submit",model:"image",requestBody:{}};},render(ctx,task){return task.data;}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/submit",body:{}};}
export function parseSubmitResponse(){return {taskId:"upstream-image",taskData:{}};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/query"};}
export function parseTaskResult(){return {status:"SUCCESS"};}`
	plugin, err := jsplugin.NewRegistry().Register(source, jsplugin.Options{Key: "cancel-image"})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(clientCtx)
	c.Set(jsplugin.ContextKeyProtocolRequest, jsplugin.ProtocolRequestContext{
		Protocol: "openai_image", RouteRequestContext: jsplugin.RouteRequestContext{
			Body: map[string]any{"kind": "json", "value": map[string]any{"response_format": "b64_json"}},
		},
	})
	task := &model.Task{TaskID: "durable-image", Platform: constant.TaskPlatform(plugin.Meta.Key), Status: model.TaskStatusSuccess}
	task.SetData(map[string]any{"data": []any{map[string]any{"url": server.URL + "/image.png"}}})
	deps := defaultPluginProtocolBridgeDeps()
	deps.submit = func(_ *gin.Context, info *relaycommon.RelayInfo) (*taskSubmissionOutcome, *dto.TaskError) {
		return &taskSubmissionOutcome{Task: task, RelayInfo: info}, nil
	}
	launched = true
	go func() {
		defer close(done)
		serveTaskPluginImageProtocol(c, jsplugin.PinnedEndpoint{Plugin: plugin, Protocol: "openai_image"}, deps)
	}()
	deadline, cancelDeadline := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDeadline()
	select {
	case <-started:
	case <-done:
		t.Fatalf("image download was not attempted: %s", recorder.Body.String())
	case <-deadline.Done():
		t.Fatal("image download did not reach the local fixture")
	}
	cancelClient()
	select {
	case <-canceled:
	case <-deadline.Done():
		t.Fatal("canceling the image client did not cancel the active download")
	}
	select {
	case <-done:
	case <-deadline.Done():
		t.Fatal("the image bridge did not return after download cancellation")
	}
	assert.Empty(t, recorder.Body.String())
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task.Status)
	assert.Equal(t, "durable-image", task.TaskID)
}
