package common

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hostcommon "github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacyTaskMultipartMetadataRemainsJSONRepresentable(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  any
	}{
		{"NaN", "NaN"}, {"Inf", "Inf"}, {"-Inf", "-Inf"}, {"Infinity", "Infinity"},
		{"1.25", float64(1.25)}, {"7", 7}, {"vendor-default", "vendor-default"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			require.NoError(t, writer.WriteField("prompt", "ocean"))
			require.NoError(t, writer.WriteField("vendor_option", tc.input))
			require.NoError(t, writer.Close())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", &body)
			c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			info := &RelayInfo{TaskRelayInfo: &TaskRelayInfo{}}
			require.Nil(t, ValidateBasicTaskRequest(c, info, "text_to_video"))
			request, err := GetTaskRequest(c)
			require.NoError(t, err)
			assert.Equal(t, tc.want, request.Metadata["vendor_option"])
			_, err = hostcommon.Marshal(request.Metadata)
			assert.NoError(t, err, "accepted metadata must survive the host JSON boundary")
		})
	}
}

func TestValidateTaskDurationBoundsJSONAndMultipart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeJSONCtx := func(body string) (*gin.Context, *RelayInfo) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		return c, &RelayInfo{TaskRelayInfo: &TaskRelayInfo{}}
	}

	makeMultipartCtx := func(fields map[string]string) (*gin.Context, *RelayInfo) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for k, v := range fields {
			require.NoError(t, writer.WriteField(k, v))
		}
		require.NoError(t, writer.Close())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		return c, &RelayInfo{TaskRelayInfo: &TaskRelayInfo{}}
	}

	for _, tc := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "json omitted duration and seconds allowed", body: `{"prompt":"ocean"}`},
		{name: "json valid seconds allowed", body: `{"prompt":"ocean","seconds":"10"}`},
		{name: "json valid duration allowed", body: `{"prompt":"ocean","duration":8}`},
		{name: "json non-numeric seconds rejected", body: `{"prompt":"ocean","seconds":"abc"}`, wantErr: true},
		{name: "json overflow seconds rejected", body: `{"prompt":"ocean","seconds":"999999999999999999999"}`, wantErr: true},
		{name: "json zero seconds rejected", body: `{"prompt":"ocean","seconds":"0"}`, wantErr: true},
		{name: "json negative seconds rejected", body: `{"prompt":"ocean","seconds":"-5"}`, wantErr: true},
		{name: "json zero duration rejected", body: `{"prompt":"ocean","duration":0}`, wantErr: true},
		{name: "json zero string duration rejected", body: `{"prompt":"ocean","duration":"0"}`, wantErr: true},
		{name: "json non-numeric string duration rejected", body: `{"prompt":"ocean","duration":"abc"}`, wantErr: true},
		{name: "json negative duration rejected", body: `{"prompt":"ocean","duration":-3}`, wantErr: true},
		{name: "json oversized duration rejected", body: `{"prompt":"ocean","duration":99999}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := makeJSONCtx(tc.body)
			taskErr := ValidateBasicTaskRequest(c, info, "text_to_video")
			if tc.wantErr {
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			} else {
				require.Nil(t, taskErr)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		fields  map[string]string
		wantErr bool
	}{
		{name: "multipart zero seconds rejected", fields: map[string]string{"prompt": "p", "seconds": "0"}, wantErr: true},
		{name: "multipart zero duration rejected", fields: map[string]string{"prompt": "p", "duration": "0"}, wantErr: true},
		{name: "multipart non-numeric seconds rejected", fields: map[string]string{"prompt": "p", "seconds": "xyz"}, wantErr: true},
		{name: "multipart positive seconds allowed", fields: map[string]string{"prompt": "p", "seconds": "5"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := makeMultipartCtx(tc.fields)
			taskErr := ValidateBasicTaskRequest(c, info, "text_to_video")
			if tc.wantErr {
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			} else {
				require.Nil(t, taskErr)
			}
		})
	}
}

func TestSanitizeURLForLogMasksKeyQueryParams(t *testing.T) {
	raw := "https://api.example.com/v1/models?model=gpt-4&key=k1&api_key=k2&access_key=k3&AppKey=k4&custom_key_id=k5&token=t1"
	sanitized := SanitizeURLForLog(raw)
	assert.Contains(t, sanitized, "model=gpt-4")
	for _, leaked := range []string{"k1", "k2", "k3", "k4", "k5", "t1"} {
		assert.NotContains(t, sanitized, leaked, "secret %s must be masked", leaked)
	}
	assert.Contains(t, sanitized, "access_key=%2A%2A%2Amasked%2A%2A%2A")
	assert.Contains(t, sanitized, "AppKey=%2A%2A%2Amasked%2A%2A%2A")
	assert.Contains(t, sanitized, "custom_key_id=%2A%2A%2Amasked%2A%2A%2A")
}
