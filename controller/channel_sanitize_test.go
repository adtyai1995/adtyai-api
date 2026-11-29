package controller

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSanitizeAndRestoreAdvancedCustomAndParamOverrideSecrets(t *testing.T) {
	origSettings := `{
		"advanced_custom": {
			"advanced_routes": [
				{
					"incoming_path": "/v1/chat/completions",
					"upstream_path": "/chat",
					"auth": {"type": "header", "name": "X-Custom-Auth", "value": "LiteralSecretToken123"}
				},
				{
					"incoming_path": "/v1/embeddings",
					"upstream_path": "/embed",
					"auth": {"type": "header", "name": "Authorization", "value": "Bearer {api_key}"}
				},
				{
					"incoming_path": "/v1/models",
					"upstream_path": "/models",
					"auth": {"type": "query", "name": "key", "value": "query-secret-xyz"}
				}
			]
		}
	}`
	origParamOverride := `{
		"operations": [
			{"mode": "set_header", "path": "Authorization", "value": "Bearer param-secret-456"},
			{"mode": "set_header", "path": "X-Api-Key", "value": "{api_key}"},
			{"mode": "set_header", "path": "X-Trace-Source", "value": "gateway"}
		]
	}`

	origin := &model.Channel{
		Id:            99,
		OtherSettings: origSettings,
		ParamOverride: &origParamOverride,
	}

	copiedParam := origParamOverride
	view := &model.Channel{
		Id:            99,
		OtherSettings: origSettings,
		ParamOverride: &copiedParam,
	}
	sanitizeChannelForRead(view)

	assert.NotContains(t, view.OtherSettings, "LiteralSecretToken123")
	assert.NotContains(t, view.OtherSettings, "query-secret-xyz")
	assert.Contains(t, view.OtherSettings, "Bearer {api_key}")
	assert.Contains(t, view.OtherSettings, channelSecretPlaceholder)

	require.NotNil(t, view.ParamOverride)
	assert.NotContains(t, *view.ParamOverride, "param-secret-456")
	assert.Contains(t, *view.ParamOverride, "{api_key}")
	assert.Contains(t, *view.ParamOverride, "gateway")

	// Round-trip update echoing redacted placeholders must restore original secrets.
	editedSettings := view.OtherSettings
	editedParam := *view.ParamOverride
	patch := &PatchChannel{
		Channel: model.Channel{
			Id:            99,
			OtherSettings: editedSettings,
			ParamOverride: &editedParam,
		},
	}
	restoreRedactedChannelSecrets(patch, origin, map[string]any{
		"settings":       editedSettings,
		"param_override": editedParam,
	})

	assert.Contains(t, patch.OtherSettings, "LiteralSecretToken123")
	assert.Contains(t, patch.OtherSettings, "query-secret-xyz")
	assert.Contains(t, patch.OtherSettings, "Bearer {api_key}")
	require.NotNil(t, patch.ParamOverride)
	var restoredPO map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*patch.ParamOverride, &restoredPO))
	ops := restoredPO["operations"].([]any)
	assert.Equal(t, "Bearer param-secret-456", ops[0].(map[string]any)["value"])
	assert.Equal(t, "{api_key}", ops[1].(map[string]any)["value"])
	assert.Equal(t, "gateway", ops[2].(map[string]any)["value"])
}

type orderRecordingReadCloser struct {
	io.Reader
	events *[]string
}

func (r *orderRecordingReadCloser) Close() error {
	*r.events = append(*r.events, "body_close")
	return nil
}

func TestTaskMediaCancelBodyClosesBodyBeforeTransport(t *testing.T) {
	var events []string
	body := &taskMediaCancelBody{
		ReadCloser: &orderRecordingReadCloser{Reader: strings.NewReader("abc"), events: &events},
		cancel: func() {
			events = append(events, "cancel")
		},
		closeTransport: func() {
			events = append(events, "close_transport")
		},
	}
	require.NoError(t, body.Close())
	assert.Equal(t, []string{"body_close", "cancel", "close_transport"}, events)
}

func TestVideoProxyBase64StreamingExtraction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payloadBytes := []byte("hello-video-stream-payload-123456")
	stdB64 := base64.StdEncoding.EncodeToString(payloadBytes)
	rawB64 := base64.RawStdEncoding.EncodeToString(payloadBytes)

	t.Run("extracts standard and unpadded base64 from JSON via streaming decoder", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			json string
			path string
			mime string
		}{
			{"std_base64", `{"data":{"videos":[{"b64":"` + stdB64 + `"}]}}`, "data.videos[0].b64", "video/mp4"},
			{"raw_base64", `{"result":{"content":"` + rawB64 + `"}}`, "result.content", "video/mp4"},
			{"escaped_data_url", `{"video":"data:video\/mp4;base64,` + rawB64 + `"}`, "video", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/t1/content", nil)
				require.NoError(t, writeJSONExtractedTaskMedia(c, strings.NewReader(tc.json), tc.path, tc.mime))
				assert.Equal(t, http.StatusOK, w.Code)
				assert.Equal(t, "video/mp4", w.Header().Get("Content-Type"))
				assert.Equal(t, payloadBytes, w.Body.Bytes())
			})
		}
	})

	t.Run("writes data URL with single encoder selection for both padded and unpadded base64", func(t *testing.T) {
		for _, encoded := range []string{stdB64, rawB64} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/t1/content", nil)
			require.NoError(t, writeVideoDataURL(c, "data:video/mp4;base64,"+encoded))
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, payloadBytes, w.Body.Bytes())
		}
	})
}
