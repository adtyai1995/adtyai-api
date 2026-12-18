package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R17_04_ImageStreamClientGoneZeroCompletedReturnsErrorOrEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("client disconnects after partial_image and detached drain sees violation error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(ctx)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeImagesGenerations,
			RelayFormat:     types.RelayFormatOpenAIImage,
			IsStream:        true,
			OriginModelName: "gpt-image-1",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-image-1"},
		}
		sseBody := strings.Join([]string{
			`data: {"type":"image_generation.partial_image","b64_json":"aGVsbG8="}`,
			``,
			`data: {"type":"error","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Content violates usage guidelines"}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OpenaiImageStreamHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr, "zero completed images with upstream error on clientGone must return error to refund and charge violation fee")
		assert.Contains(t, apiErr.Error(), "Content violates usage guidelines")
	})

	t.Run("client disconnects after partial_image and detached drain finishes cleanly with 0 completed images", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(ctx)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeImagesGenerations,
			RelayFormat:     types.RelayFormatOpenAIImage,
			IsStream:        true,
			OriginModelName: "gpt-image-1",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-image-1"},
		}
		sseBody := strings.Join([]string{
			`data: {"type":"image_generation.partial_image","b64_json":"aGVsbG8="}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OpenaiImageStreamHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr, "zero completed images when upstream finished cleanly must return EmptyResponse instead of billing requested n")
		assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
	})
}

func TestModeF_R17_03_ImageAndTTSPostOutputViolationRecorded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("OpenaiImageStreamHandler records post-output violation after completed image", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeImagesGenerations,
			RelayFormat:     types.RelayFormatOpenAIImage,
			IsStream:        true,
			OriginModelName: "grok-2-image",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "grok-2-image"},
		}
		sseBody := strings.Join([]string{
			`data: {"type":"image_generation.completed","b64_json":"aGVsbG8="}`,
			``,
			`data: {"type":"error","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Failed check: SAFETY_CHECK_TYPE_CSAM"}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OpenaiImageStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})

	t.Run("OpenaiTTSHandler SSE records post-output violation after audio chunk", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			RelayFormat:     types.RelayFormatOpenAI,
			IsStream:        true,
			OriginModelName: "tts-1",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "tts-1"},
		}
		sseBody := strings.Join([]string{
			`data: {"type":"speech.audio.delta","audio":"AAAA"}`,
			``,
			`data: {"error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Content violates usage guidelines"}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OpenaiTTSHandler(c, resp, info)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})
}
