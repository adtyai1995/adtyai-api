package helper

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func TestStreamScannerHandler_NonPositiveTimeoutDoesNotPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origTimeout := constant.StreamingTimeout
	t.Cleanup(func() {
		constant.StreamingTimeout = origTimeout
	})

	for _, invalid := range []int{0, -1, -60} {
		constant.StreamingTimeout = invalid
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		info := &relaycommon.RelayInfo{
			DisablePing: true,
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("data: {\"id\":\"1\"}\n\ndata: [DONE]\n\n")),
		}

		var got []string
		StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
			got = append(got, data)
		})

		if len(got) != 1 || got[0] != `{"id":"1"}` {
			t.Fatalf("StreamingTimeout=%d: expected 1 frame, got %#v", invalid, got)
		}
		if info.StreamStatus == nil || info.StreamStatus.EndReason != relaycommon.StreamEndReasonDone {
			t.Fatalf("StreamingTimeout=%d: expected Done end reason, got %#v", invalid, info.StreamStatus)
		}
	}
}

func TestStreamScannerHandler_ConcurrentEarlyStopAndTickerResetNoRace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() {
		constant.StreamingTimeout = origTimeout
	})

	for i := 0; i < 20; i++ {
		pr, pw := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

		info := &relaycommon.RelayInfo{
			DisablePing: true,
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       pr,
		}

		go func() {
			defer pw.Close()
			for j := 0; j < 50; j++ {
				if _, err := io.WriteString(pw, "data: {\"chunk\":1}\n\n"); err != nil {
					return
				}
			}
		}()

		StreamScannerHandler(c, resp, info, func(data string, sr *StreamResult) {
			if i%2 == 0 {
				sr.Stop(nil)
			} else {
				cancel()
			}
		})
		cancel()
	}
}
