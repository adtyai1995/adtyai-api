package openai

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenaiTTSHandlerInvalidDurationFallsBackToSizeEstimate(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origGetDuration := getAudioDuration
	t.Cleanup(func() {
		getAudioDuration = origGetDuration
	})

	payload := bytes.Repeat([]byte{0x41}, 5400) // 5.4 KB -> ceil(5.4) = 6 fallback tokens

	for _, tc := range []struct {
		name           string
		duration       float64
		durationErr    error
		wantCompletion int
	}{
		{name: "zero duration falls back", duration: 0, wantCompletion: 6},
		{name: "negative duration falls back", duration: -2.5, wantCompletion: 6},
		{name: "NaN duration falls back", duration: math.NaN(), wantCompletion: 6},
		{name: "+Inf duration falls back", duration: math.Inf(1), wantCompletion: 6},
		{name: "-Inf duration falls back", duration: math.Inf(-1), wantCompletion: 6},
		{name: "parse error falls back", duration: 0, durationErr: errors.New("corrupt header"), wantCompletion: 6},
		{name: "positive duration computes tokens from seconds", duration: 12.1, wantCompletion: 217}, // ceil(12.1)/60*1000 = 13/60*1000 = 216.666 -> 217
	} {
		t.Run(tc.name, func(t *testing.T) {
			getAudioDuration = func(context.Context, io.ReadSeeker, string) (float64, error) {
				return tc.duration, tc.durationErr
			}

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)

			info := &relaycommon.RelayInfo{
				Request: &dto.AudioRequest{
					Model:          "gpt-4o-mini-tts",
					ResponseFormat: "mp3",
				},
			}
			info.SetEstimatePromptTokens(15)

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"audio/mpeg"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
			}

			usage, apiErr := OpenaiTTSHandler(c, resp, info)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 15, usage.PromptTokens)
			assert.Equal(t, tc.wantCompletion, usage.CompletionTokens)
			assert.Equal(t, tc.wantCompletion, usage.CompletionTokenDetails.AudioTokens)
			assert.Equal(t, 15+tc.wantCompletion, usage.TotalTokens)
		})
	}
}
