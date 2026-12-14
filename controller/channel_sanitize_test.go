package controller

import (
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPG18ChannelWritesRejectInvalidParamOverrideAtomically(t *testing.T) {
	db := setupTopUpAdminTestDB(t, true)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	valid := `{"n":2,"operations":[{"mode":"delete","path":"secret"}]}`
	invalid := `{"model":"changed","operations":[{"mode":"delete","path":"secret"},{"path":"secret"}]}`
	tag := "override-write"
	origin := model.Channel{Name: "original", Type: constant.ChannelTypeOpenAI, Key: "synthetic", Group: "default", Models: "gpt-4o", ParamOverride: &valid, Tag: &tag, ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0)}
	require.NoError(t, origin.Insert())
	for _, tc := range []struct {
		name  string
		write func(*model.Channel) error
	}{
		{"save", func(ch *model.Channel) error { return ch.Save() }},
		{"insert", func(ch *model.Channel) error { ch.Id = 0; return ch.Insert() }},
		{"batch insert", func(ch *model.Channel) error {
			first := origin
			first.Id, ch.Id = 0, 0
			return model.BatchInsertChannels([]model.Channel{first, *ch})
		}},
		{"update", func(ch *model.Channel) error { return ch.Update() }},
		{"tag edit", func(ch *model.Channel) error {
			return model.EditChannelByTag(tag, nil, nil, nil, nil, ch.ParamOverride, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := origin
			ch.Name, ch.ParamOverride = "changed", &invalid
			require.Error(t, tc.write(&ch))
			var stored model.Channel
			require.NoError(t, db.First(&stored, origin.Id).Error)
			assert.Equal(t, "original", stored.Name)
			require.NotNil(t, stored.ParamOverride)
			assert.Equal(t, valid, *stored.ParamOverride)
			var count int64
			require.NoError(t, db.Model(&model.Channel{}).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
	for _, isAdd := range []bool{true, false} {
		ch := origin
		ch.ParamOverride = &invalid
		assert.Error(t, validateChannel(&ch, isAdd), "create/update/copy must share validation")
	}
	legacy := `{"n":3,"literal.key":false}`
	origin.ParamOverride = &legacy
	require.NoError(t, origin.Update())
	var stored model.Channel
	require.NoError(t, db.First(&stored, origin.Id).Error)
	require.NotNil(t, stored.ParamOverride)
	assert.Equal(t, legacy, *stored.ParamOverride)
}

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

func TestVideoProxyEmbeddedMediaRanges(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, source := range []string{"data_url", "json"} {
		for _, tc := range []struct {
			name, method, byteRange, ifRange, body, contentRange, length string
			status                                                       int
		}{
			{name: "middle", method: http.MethodGet, byteRange: "bytes=2-5", body: "2345", contentRange: "bytes 2-5/10", length: "4", status: http.StatusPartialContent},
			{name: "suffix", method: http.MethodGet, byteRange: "bytes=-3", body: "789", contentRange: "bytes 7-9/10", length: "3", status: http.StatusPartialContent},
			{name: "open_end", method: http.MethodGet, byteRange: "bytes=8-", body: "89", contentRange: "bytes 8-9/10", length: "2", status: http.StatusPartialContent},
			{name: "out_of_bounds", method: http.MethodGet, byteRange: "bytes=10-", contentRange: "bytes */10", status: http.StatusRequestedRangeNotSatisfiable},
			{name: "head", method: http.MethodHead, length: "10", status: http.StatusOK},
			{name: "unmatched_if_range", method: http.MethodGet, byteRange: "bytes=2-5", ifRange: `"old"`, body: "0123456789", length: "10", status: http.StatusOK},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(tc.method, "/v1/videos/t1/content", nil)
				c.Request.Header.Set("Range", tc.byteRange)
				c.Request.Header.Set("If-Range", tc.ifRange)
				// Newlines and omitted padding must not alter decoded byte offsets.
				encoded := "MDEy\r\nMzQ1Njc4OQ"
				if source == "data_url" {
					require.NoError(t, writeVideoDataURL(c, "data:video/mp4;base64,"+encoded))
				} else {
					raw, err := common.Marshal(map[string]string{"video": encoded})
					require.NoError(t, err)
					require.NoError(t, writeJSONExtractedTaskMedia(c, strings.NewReader(string(raw)), "video", "video/mp4"))
				}
				assert.Equal(t, tc.status, w.Code)
				assert.Equal(t, tc.contentRange, w.Header().Get("Content-Range"))
				if tc.status != http.StatusRequestedRangeNotSatisfiable {
					assert.Equal(t, tc.body, w.Body.String())
					assert.Equal(t, tc.length, w.Header().Get("Content-Length"))
					assert.Equal(t, "video/mp4", w.Header().Get("Content-Type"))
					assert.Equal(t, "bytes", w.Header().Get("Accept-Ranges"))
				}
			})
		}
		t.Run(source+"/multiple_ranges", func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/t1/content", nil)
			c.Request.Header.Set("Range", "bytes=1-2,7-8")
			if source == "data_url" {
				require.NoError(t, writeVideoDataURL(c, "data:video/mp4;base64,MDEyMzQ1Njc4OQ=="))
			} else {
				require.NoError(t, writeJSONExtractedTaskMedia(c, strings.NewReader(`{"video":"MDEyMzQ1Njc4OQ=="}`), "video", "video/mp4"))
			}
			require.Equal(t, http.StatusPartialContent, w.Code)
			contentType, params, err := mime.ParseMediaType(w.Header().Get("Content-Type"))
			require.NoError(t, err)
			require.Equal(t, "multipart/byteranges", contentType)
			reader := multipart.NewReader(w.Body, params["boundary"])
			for _, want := range []struct{ body, contentRange string }{{"12", "bytes 1-2/10"}, {"78", "bytes 7-8/10"}} {
				part, err := reader.NextPart()
				require.NoError(t, err)
				body, err := io.ReadAll(part)
				require.NoError(t, err)
				assert.Equal(t, want.body, string(body))
				assert.Equal(t, want.contentRange, part.Header.Get("Content-Range"))
			}
			_, err = reader.NextPart()
			assert.ErrorIs(t, err, io.EOF)
		})
	}
}
