package plugins

import (
	"context"
	"encoding/binary"
	"fmt"
	"sort"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var expectedBuiltinPluginKeys = []string{
	"alibaba",
	"doubao",
	"hailuo",
	"jimeng",
	"kling",
	"vertex-ai",
	"vidu",
	"xai",
}

func TestNativeTaskStatusUsesHostFailureOverStaleUpstreamSnapshot(t *testing.T) {
	for _, key := range []string{"alibaba", "doubao"} {
		t.Run(key, func(t *testing.T) {
			plugin := loadPluginForTest(t, key)
			for _, oldStatus := range []string{"queued", "running", "succeeded"} {
				t.Run(oldStatus, func(t *testing.T) {
					data := map[string]any{"id": "upstream-private", "status": oldStatus, "request_id": "original-request", "output": map[string]any{"task_id": "upstream-private", "task_status": "RUNNING", "video_url": "https://cdn.example/old.mp4"}}
					value, err := plugin.Engine.CallPath(t.Context(), "native", []string{"taskStatus"}, map[string]any{}, map[string]any{
						"task_id": "public-task", "status": "FAILURE", "fail_reason": "Task timed out after 72 hours", "data": data,
					})
					require.NoError(t, err)
					result, ok := value.(map[string]any)
					require.True(t, ok)
					if key == "alibaba" {
						output, ok := result["output"].(map[string]any)
						require.True(t, ok)
						assert.Equal(t, "FAILED", output["task_status"])
						assert.Equal(t, "public-task", output["task_id"])
						assert.Equal(t, "Task timed out after 72 hours", output["message"])
						assert.NotContains(t, output, "video_url")
					} else {
						assert.Equal(t, "failed", result["status"])
						assert.Equal(t, "public-task", result["id"])
						failure, ok := result["error"].(map[string]any)
						require.True(t, ok)
						assert.Equal(t, "Task timed out after 72 hours", failure["message"])
					}
					assert.Equal(t, oldStatus, data["status"], "presenter must not mutate persisted source snapshot")
				})
			}
			for _, status := range []string{"IN_PROGRESS", "SUCCESS"} {
				data := map[string]any{"status": "running", "content": map[string]any{"video_url": "https://cdn.example/current.mp4"}, "output": map[string]any{"task_status": "RUNNING", "video_url": "https://cdn.example/current.mp4"}}
				value, err := plugin.Engine.CallPath(t.Context(), "native", []string{"taskStatus"}, map[string]any{}, map[string]any{"task_id": "public-task", "status": status, "data": data})
				require.NoError(t, err)
				result, ok := value.(map[string]any)
				require.True(t, ok)
				if key == "alibaba" {
					output := result["output"].(map[string]any)
					want := "RUNNING"
					if status == "SUCCESS" {
						want = "SUCCEEDED"
					}
					assert.Equal(t, want, output["task_status"])
					assert.Equal(t, "https://cdn.example/current.mp4", output["video_url"])
				} else {
					want := "running"
					if status == "SUCCESS" {
						want = "succeeded"
					}
					assert.Equal(t, want, result["status"])
					assert.Equal(t, data["content"], result["content"])
				}
			}
		})
	}
}

func loadPluginForTest(t *testing.T, key string) *jsplugin.LoadedPlugin {
	t.Helper()
	src, err := Source(key)
	require.NoError(t, err)
	loaded, err := jsplugin.NewRegistry().RegisterFactory(src, jsplugin.Options{Key: key})
	require.NoError(t, err)
	return loaded
}

func TestAlibabaImageUsageRejectsPayloadCountMismatch(t *testing.T) {
	plugin := loadPluginForTest(t, "alibaba")
	for _, tc := range []struct {
		name     string
		field    string
		reported int
		images   int
		want     int
		wantErr  bool
	}{
		{"reported more than delivered", "image_count", 2, 1, 0, true},
		{"reported less than delivered", "image_count", 1, 2, 0, true},
		{"positive count without an image", "image_count", 1, 0, 0, true},
		{"alternate reported count disagrees", "output_image_count", 2, 1, 0, true},
		{"matching count is retained", "image_count", 2, 2, 2, false},
		{"missing count uses delivered images", "", 0, 2, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			images := make([]any, 0, tc.images)
			for i := range tc.images {
				images = append(images, map[string]any{"url": fmt.Sprintf("https://images.example/%d.png", i)})
			}
			usage := map[string]any{}
			if tc.field != "" {
				usage[tc.field] = tc.reported
			}
			value, err := plugin.Engine.Call(context.Background(), "extractUsageOnComplete",
				map[string]any{"model": "qwen-image"}, map[string]any{"status": "SUCCESS"},
				map[string]any{"output": map[string]any{"results": images}, "usage": usage})
			if tc.wantErr {
				require.ErrorContains(t, err, "invalid upstream image count")
				return
			}
			require.NoError(t, err)
			facts, ok := value.(map[string]any)
			require.True(t, ok)
			assert.EqualValues(t, tc.want, facts["image_count"])
		})
	}
}

func TestEmbeddedPluginsInventoryAndRemovedPlugins(t *testing.T) {
	snap := jsplugin.DefaultRegistry.Snapshot()
	keys := make([]string, 0, len(snap.Factory))
	for _, m := range snap.Factory {
		keys = append(keys, m.Key)
	}
	sort.Strings(keys)
	assert.Equal(t, expectedBuiltinPluginKeys, keys, "only the 8 retained built-in plugins should be registered")

	for _, removed := range []string{"google", "sora", "sunoapi"} {
		_, err := Source(removed)
		assert.Error(t, err, "retired/unofficial plugin %q must be removed", removed)
		_, ok := jsplugin.DefaultRegistry.Get(removed)
		assert.False(t, ok, "removed plugin %q must not exist in DefaultRegistry", removed)
	}
}

func TestAllEightPluginsPinCtxModelAndSafetyGuards(t *testing.T) {
	cases := []struct {
		key   string
		model string
	}{
		{"alibaba", "wan2.6-t2v"},
		{"doubao", "doubao-seedance-2-0-260128"},
		{"hailuo", "MiniMax-Hailuo-2.3"},
		{"jimeng", "jimeng_vgfm_t2v_l20"},
		{"kling", "kling-v1"},
		{"vertex-ai", "veo-3.0-generate-001"},
		{"vidu", "viduq2-pro"},
		{"xai", "grok-imagine-video"},
	}

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			plugin := loadPluginForTest(t, tc.key)
			ctx := context.Background()

			// S06-P1-09: ctx.model is authoritative even when body.model differs in case or value.
			respVal, err := plugin.Engine.CallPath(ctx, "protocols", []string{"openai_responses", "decodeRequest"}, map[string]any{
				"model": tc.model,
				"body": map[string]any{
					"kind": "json",
					"value": map[string]any{
						"model":       "DIFFERENT-MODEL-CASE",
						"input":       "a serene mountain sunrise",
						"__proto__":   map[string]any{"polluted": true},
						"constructor": map[string]any{"bad": true},
					},
				},
			})
			require.NoError(t, err)
			intent, ok := respVal.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.model, intent["model"])
			reqBody, ok := intent["requestBody"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.model, reqBody["model"])
			assert.NotContains(t, reqBody, "__proto__")
			assert.NotContains(t, reqBody, "constructor")

			// Missing ctx.model must fail even when body.model is provided.
			_, err = plugin.Engine.CallPath(ctx, "protocols", []string{"openai_responses", "decodeRequest"}, map[string]any{
				"model": "",
				"body": map[string]any{
					"kind":  "json",
					"value": map[string]any{"model": tc.model, "input": "hello"},
				},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "model is required")

			// Non-object metadata must be rejected.
			_, err = plugin.Engine.CallPath(ctx, "protocols", []string{"openai_responses", "decodeRequest"}, map[string]any{
				"model": tc.model,
				"body": map[string]any{
					"kind":  "json",
					"value": map[string]any{"input": "hello", "metadata": []any{"bad"}},
				},
			})
			require.Error(t, err)

			// Multipart empty seconds="" must be cleaned without numeric parsing failure.
			vidVal, err := plugin.Engine.CallPath(ctx, "protocols", []string{"openai_video", "decodeRequest"}, map[string]any{
				"model": tc.model,
				"body": map[string]any{
					"kind": "multipart",
					"fields": map[string]any{
						"model":   []any{"WRONG-MODEL"},
						"prompt":  []any{"a flying bird"},
						"seconds": []any{""},
					},
					"files": []any{},
				},
			})
			require.NoError(t, err)
			vidIntent, ok := vidVal.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.model, vidIntent["model"])

			// parseTaskResult must handle null/non-object body without throwing TypeError.
			resVal, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{"model": tc.model}, nil)
			require.NoError(t, err)
			resMap, ok := resVal.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "UNKNOWN", resMap["status"])
		})
	}
}

func TestHailuoResolutionTiersAndValidation(t *testing.T) {
	plugin := loadPluginForTest(t, "hailuo")
	ctx := context.Background()

	// S06-P1-10: 1920x1088 has shorter side 1088 >= 1080 and must map to 1080P, never downgrade to 768P.
	usage, err := plugin.Engine.Call(ctx, "extractUsage", map[string]any{
		"upstreamModel": "MiniMax-Hailuo-2.3",
		"requestBody": map[string]any{
			"model":    "MiniMax-Hailuo-2.3",
			"size":     "1920x1088",
			"duration": 6,
		},
	})
	require.NoError(t, err)
	facts, ok := usage.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "1080P", facts["resolution"])

	// 1280x768 -> 768P.
	usage, err = plugin.Engine.Call(ctx, "extractUsage", map[string]any{
		"upstreamModel": "MiniMax-Hailuo-2.3",
		"requestBody": map[string]any{
			"model":    "MiniMax-Hailuo-2.3",
			"size":     "1280x768",
			"duration": 6,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "768P", usage.(map[string]any)["resolution"])

	// Invalid resolution must be rejected rather than silently downgraded.
	_, err = plugin.Engine.Call(ctx, "extractUsage", map[string]any{
		"upstreamModel": "MiniMax-Hailuo-2.3",
		"requestBody": map[string]any{
			"model":    "MiniMax-Hailuo-2.3",
			"size":     "not-a-resolution",
			"duration": 6,
		},
	})
	require.Error(t, err)

	// MiniMax-H3 rejects invalid resolution and maps 2048x1152 -> 2K.
	_, err = plugin.Engine.Call(ctx, "extractUsage", map[string]any{
		"upstreamModel": "MiniMax-H3",
		"requestBody": map[string]any{
			"model":    "MiniMax-H3",
			"prompt":   "a scenic view",
			"size":     "480P",
			"duration": 5,
		},
	})
	require.Error(t, err)

	usage, err = plugin.Engine.Call(ctx, "extractUsage", map[string]any{
		"upstreamModel": "MiniMax-H3",
		"requestBody": map[string]any{
			"model":    "MiniMax-H3",
			"prompt":   "a scenic view",
			"size":     "2048x1152",
			"duration": 5,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "2K", usage.(map[string]any)["resolution"])
}

func TestKlingPathEncodingAndAllDeclaredModelsPricing(t *testing.T) {
	plugin := loadPluginForTest(t, "kling")
	ctx := context.Background()

	// S06-P1-08: kling-4.0 path must encode the model segment to block path traversal.
	reqVal, err := plugin.Engine.Call(ctx, "buildSubmitRequest", map[string]any{
		"baseUrl":       "https://api-singapore.klingai.com",
		"apiKey":        "ak-vendor:sk-secret",
		"upstreamModel": "kling-4.0/../admin",
		"requestBody": map[string]any{
			"endpoint":   "text-to-video",
			"vendorBody": map[string]any{"prompt": "hello"},
		},
	})
	require.NoError(t, err)
	reqMap := reqVal.(map[string]any)
	assert.Equal(t, "https://api-singapore.klingai.com/text-to-video/kling-4.0%2F..%2Fadmin", reqMap["url"])

	// S06-P2-07: all 11 pre-4.0 declared models have explicit pricing and unknown models reserve conservatively.
	expectedUnits := map[string]float64{
		"kling-v1":          1.0,  // std 0.2 * 5s
		"kling-v1-5":        2.0,  // std 0.4 * 5s
		"kling-v1-6":        2.0,  // std 0.4 * 5s
		"kling-v2-master":   10.0, // pro 2.0 * 5s
		"kling-v2-1":        2.0,  // std 0.4 * 5s
		"kling-v2-1-master": 10.0, // pro 2.0 * 5s
		"kling-v2-5-turbo":  2.0,  // std 0.4 * 5s
		"kling-v2-6":        3.5,  // std 0.7 * 5s
		"kling-video-o1":    3.5,  // std 0.7 * 5s
		"kling-v3":          3.5,  // std 0.7 * 5s
		"kling-v3-omni":     5.0,  // std 1.0 * 5s
		"kling-unknown-99":  5.0,  // conservative fallback std 1.0 * 5s
	}
	for model, want := range expectedUnits {
		usage, callErr := plugin.Engine.Call(ctx, "extractUsage", map[string]any{
			"upstreamModel": model,
			"requestBody":   map[string]any{"model": model, "duration": 5},
		})
		require.NoError(t, callErr, "model=%s", model)
		assert.InDelta(t, want, usage.(map[string]any)["units"], 1e-9, "model=%s", model)
	}
}

func TestJimengStatusesGeneratingNotFoundExpired(t *testing.T) {
	plugin := loadPluginForTest(t, "jimeng")
	ctx := context.Background()

	// S06-P1-11: generating -> IN_PROGRESS; not_found/expired -> FAILURE.
	for _, tc := range []struct {
		rawStatus  string
		wantStatus string
	}{
		{"in_queue", "QUEUED"},
		{"generating", "IN_PROGRESS"},
		{"done", "SUCCESS"},
		{"not_found", "FAILURE"},
		{"expired", "FAILURE"},
	} {
		val, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{}, map[string]any{
			"code": 10000,
			"data": map[string]any{"status": tc.rawStatus, "video_url": "https://cdn.example/v.mp4"},
		})
		require.NoError(t, err, tc.rawStatus)
		assert.Equal(t, tc.wantStatus, val.(map[string]any)["status"], tc.rawStatus)
	}
}

func TestViduRejectsMetadataActionAndConsistentModel(t *testing.T) {
	plugin := loadPluginForTest(t, "vidu")
	ctx := context.Background()

	// S06-P1-12: openai_responses and openai_video reject client-supplied metadata.action.
	_, err := plugin.Engine.CallPath(ctx, "protocols", []string{"openai_responses", "decodeRequest"}, map[string]any{
		"model": "viduq2-pro",
		"body": map[string]any{
			"kind": "json",
			"value": map[string]any{
				"input":    "a sunset",
				"metadata": map[string]any{"action": "reference_to_video"},
			},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "metadata.action is not allowed")

	_, err = plugin.Engine.CallPath(ctx, "protocols", []string{"openai_video", "decodeRequest"}, map[string]any{
		"model": "viduq2-pro",
		"body": map[string]any{
			"kind": "json",
			"value": map[string]any{
				"prompt":   "a sunset",
				"metadata": map[string]any{"action": "reference_to_video"},
			},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "metadata.action is not allowed")

	// Consistent resolved model between buildSubmitRequest and extractUsage for 3-image reference_to_video on viduq2-pro.
	reqCtx := map[string]any{
		"baseUrl":       "https://api.vidu.cn",
		"apiKey":        "test-key",
		"upstreamModel": "viduq2-pro",
		"requestBody": map[string]any{
			"model":  "viduq2-pro",
			"prompt": "friends walking",
			"images": []any{"https://cdn.example/1.png", "https://cdn.example/2.png", "https://cdn.example/3.png"},
		},
	}
	submitVal, err := plugin.Engine.Call(ctx, "buildSubmitRequest", reqCtx)
	require.NoError(t, err)
	submitMap := submitVal.(map[string]any)
	assert.Equal(t, "reference_to_video", submitMap["action"])
	assert.Equal(t, "viduq2", submitMap["body"].(map[string]any)["model"])

	usageVal, err := plugin.Engine.Call(ctx, "extractUsage", reqCtx)
	require.NoError(t, err)
	assert.Equal(t, "720p", usageVal.(map[string]any)["resolution"])
}

func TestVertexAIPathInjectionAndCompletionMessageTolerance(t *testing.T) {
	plugin := loadPluginForTest(t, "vertex-ai")
	ctx := context.Background()

	// S06-P1-08: reject injected project/location/model/interactionId.
	_, err := plugin.Engine.Call(ctx, "buildSubmitRequest", map[string]any{
		"baseUrl":       "",
		"authHeader":    "Bearer tok",
		"auth":          map[string]any{"projectId": "../evil-project"},
		"upstreamModel": "veo-3.0-generate-001",
		"requestBody":   map[string]any{"prompt": "hi"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid project")

	_, err = plugin.Engine.Call(ctx, "buildSubmitRequest", map[string]any{
		"baseUrl":              "",
		"authHeader":           "Bearer tok",
		"auth":                 map[string]any{"projectId": "my-proj-1"},
		"channelOtherSettings": map[string]any{"vertex_region": "us.evil.com"},
		"upstreamModel":        "veo-3.0-generate-001",
		"requestBody":          map[string]any{"prompt": "hi"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid Vertex AI location")

	_, err = plugin.Engine.Call(ctx, "buildSubmitRequest", map[string]any{
		"baseUrl":       "",
		"authHeader":    "Bearer tok",
		"auth":          map[string]any{"projectId": "my-proj-1"},
		"upstreamModel": "veo-3.0/../../evil",
		"requestBody":   map[string]any{"prompt": "hi"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid model")

	_, err = plugin.Engine.Call(ctx, "buildQueryRequest", map[string]any{
		"baseUrl":       "https://aiplatform.googleapis.com",
		"authHeader":    "Bearer tok",
		"auth":          map[string]any{"projectId": "my-proj-1"},
		"upstreamModel": "gemini-omni-1.2-flash",
		"taskId":        "id/../../secret",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid interactionId")

	// S06-P2-08: completionMessage tolerates malformed duration without throwing.
	finalVal, err := plugin.Engine.CallPath(ctx, "protocols", []string{"openai_responses", "renderFinal"}, map[string]any{
		"upstreamModel": "veo-3.0-generate-001",
		"requestBody":   map[string]any{"model": "veo-3.0-generate-001", "duration": 999},
	}, map[string]any{"status": "SUCCESS"})
	require.NoError(t, err)
	finalMap := finalVal.(map[string]any)
	outputItems := finalMap["output"].([]any)
	require.Len(t, outputItems, 1)
	contentParts := outputItems[0].(map[string]any)["content"].([]any)
	require.Len(t, contentParts, 1)
	assert.Contains(t, contentParts[0].(map[string]any)["text"], "8 seconds")
}

func numberToFloat64(t *testing.T, v any) float64 {
	t.Helper()
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	default:
		t.Fatalf("expected numeric value, got %T (%v)", v, v)
		return 0
	}
}

func TestDoubaoMultiRefVideoReservation(t *testing.T) {
	plugin := loadPluginForTest(t, "doubao")
	ctx := context.Background()

	// S06-P1-13: tokens scale with the number of reference videos (each reserves maxDuration=15s).
	reserveForRefs := func(n int) float64 {
		content := make([]any, 0, n)
		for i := 0; i < n; i++ {
			content = append(content, map[string]any{
				"type":      "video_url",
				"video_url": map[string]any{"url": "https://cdn.example/ref.mp4"},
			})
		}
		val, err := plugin.Engine.Call(ctx, "extractUsage", map[string]any{
			"upstreamModel": "doubao-seedance-2-0-260128",
			"requestBody": map[string]any{
				"model":    "doubao-seedance-2-0-260128",
				"seconds":  5,
				"metadata": map[string]any{"resolution": "720p", "content": content},
			},
		})
		require.NoError(t, err)
		return numberToFloat64(t, val.(map[string]any)["tokens"])
	}

	t0 := reserveForRefs(0) // 5s
	t1 := reserveForRefs(1) // 5 + 15 = 20s (4x)
	t2 := reserveForRefs(2) // 5 + 30 = 35s (7x)
	t3 := reserveForRefs(3) // 5 + 45 = 50s (10x)

	assert.Greater(t, t0, 0.0)
	assert.InDelta(t, t0*4, t1, 1e-6)
	assert.InDelta(t, t0*7, t2, 1e-6)
	assert.InDelta(t, t0*10, t3, 1e-6)
}

func buildMinimalMP4Moov(width, height uint16) []byte {
	// tkhd v0: 4 (ver/flags) + 72 + 4 (width 16.16) + 4 (height 16.16) = 84 payload + 8 header = 92 bytes
	tkhd := make([]byte, 92)
	binary.BigEndian.PutUint32(tkhd[0:4], uint32(len(tkhd)))
	copy(tkhd[4:8], "tkhd")
	binary.BigEndian.PutUint16(tkhd[8+4+72:8+4+74], width)
	binary.BigEndian.PutUint16(tkhd[8+4+76:8+4+78], height)

	trak := make([]byte, 8+len(tkhd))
	binary.BigEndian.PutUint32(trak[0:4], uint32(len(trak)))
	copy(trak[4:8], "trak")
	copy(trak[8:], tkhd)

	moov := make([]byte, 8+len(trak))
	binary.BigEndian.PutUint32(moov[0:4], uint32(len(moov)))
	copy(moov[4:8], "moov")
	copy(moov[8:], trak)
	return moov
}

func TestXAIUploadURLValidationAndLowercaseContentRange(t *testing.T) {
	mp4Bytes := buildMinimalMP4Moov(1280, 720)
	plugin := loadPluginForTest(t, "xai")
	ctx := jsplugin.WithFetcher(context.Background(), func(_ context.Context, _ jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
		return jsplugin.FetchResponse{
			Status:  206,
			Headers: map[string]string{"content-range": "bytes 0-107/108"},
			Body:    mp4Bytes,
		}, nil
	})

	// S06-P2-09: reject non-https upload_url.
	_, err := plugin.Engine.CallPath(ctx, "protocols", []string{"openai_responses", "decodeRequest"}, map[string]any{
		"model": "grok-imagine-video",
		"body": map[string]any{
			"kind": "json",
			"value": map[string]any{
				"input":    "a rocket launch",
				"metadata": map[string]any{"output": map[string]any{"upload_url": "http://insecure.example/out.mp4"}},
			},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https://")

	// Valid https upload_url is accepted.
	_, err = plugin.Engine.CallPath(ctx, "protocols", []string{"openai_responses", "decodeRequest"}, map[string]any{
		"model": "grok-imagine-video",
		"body": map[string]any{
			"kind": "json",
			"value": map[string]any{
				"input":    "a rocket launch",
				"metadata": map[string]any{"output": map[string]any{"upload_url": "https://upload.example/out.mp4"}},
			},
		},
	})
	require.NoError(t, err)

	// S06-P2-09: lowercase "content-range" header is read properly to probe 720p output resolution.
	resVal, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{
		"action": "video_edit",
		"state":  map[string]any{},
	}, map[string]any{
		"status": "done",
		"video":  map[string]any{"url": "https://vidgen.x.ai/video.mp4", "duration": 6},
	})
	require.NoError(t, err)
	resMap := resVal.(map[string]any)
	assert.Equal(t, "SUCCESS", resMap["status"])
	stateMap, ok := resMap["state"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "720p", stateMap["output_resolution"])
}

func TestPluginsAuditFixesAndProtocolHelpers(t *testing.T) {
	ctx := context.Background()

	t.Run("hailuo input_images has unitLabel", func(t *testing.T) {
		plugin := loadPluginForTest(t, "hailuo")
		found := false
		for _, profile := range plugin.Meta.UsageProfiles {
			if field, ok := profile.Schema["input_images"]; ok {
				found = true
				assert.Equal(t, "image", field.UnitLabel["en"])
				assert.Equal(t, "张", field.UnitLabel["zh"])
			}
		}
		assert.True(t, found, "expected hailuo H3 profile with input_images")
	})

	t.Run("doubao image tier descriptions have no parentheses", func(t *testing.T) {
		plugin := loadPluginForTest(t, "doubao")
		for _, profile := range plugin.Meta.UsageProfiles {
			for _, key := range []string{"images_up_to_1_5k", "images_above_1_5k"} {
				if field, ok := profile.Schema[key]; ok {
					assert.NotContains(t, field.Description["en"], "(")
					assert.NotContains(t, field.Description["zh"], "（")
				}
			}
		}
	})

	t.Run("vidu prefers watermarked_url over url", func(t *testing.T) {
		plugin := loadPluginForTest(t, "vidu")
		body := map[string]any{
			"state": "success",
			"creations": []any{map[string]any{
				"url":             "https://cdn.vidu.cn/clean.mp4",
				"watermarked_url": "https://cdn.vidu.cn/watermarked.mp4",
			}},
		}
		resVal, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{"taskId": "v1"}, body)
		require.NoError(t, err)
		assert.Equal(t, "https://cdn.vidu.cn/watermarked.mp4", resVal.(map[string]any)["url"])

		reqVal, err := plugin.Engine.Call(ctx, "buildContentRequest", map[string]any{
			"artifactKey":   "video",
			"data":          body,
			"clientRequest": map[string]any{"method": "GET", "headers": map[string]any{}},
		})
		require.NoError(t, err)
		assert.Equal(t, "https://cdn.vidu.cn/watermarked.mp4", reqVal.(map[string]any)["url"])
	})

	t.Run("kling 4.0 4k HDR pricing and watermarked artifact", func(t *testing.T) {
		plugin := loadPluginForTest(t, "kling")
		// 4k 10s SDR: 3.5 * 10 = 35
		usage4k, err := plugin.Engine.Call(ctx, "extractUsage", map[string]any{
			"upstreamModel": "kling-4.0",
			"requestBody": map[string]any{
				"model":    "kling-4.0",
				"endpoint": "text-to-video",
				"vendorBody": map[string]any{
					"prompt":   "cityscape",
					"settings": map[string]any{"resolution": "4k", "duration": 10},
				},
			},
		})
		require.NoError(t, err)
		assert.InDelta(t, 35.0, numberToFloat64(t, usage4k.(map[string]any)["units"]), 1e-9)

		// 4k 10s HDR: (3.5 + 0.5) * 10 = 40
		usage4kHDR, err := plugin.Engine.Call(ctx, "extractUsage", map[string]any{
			"upstreamModel": "kling-4.0",
			"requestBody": map[string]any{
				"model":    "kling-4.0",
				"endpoint": "text-to-video",
				"vendorBody": map[string]any{
					"prompt":   "cityscape",
					"settings": map[string]any{"resolution": "4k", "dynamic_range": "hdr", "duration": 10},
				},
			},
		})
		require.NoError(t, err)
		assert.InDelta(t, 40.0, numberToFloat64(t, usage4kHDR.(map[string]any)["units"]), 1e-9)

		// 1080p 10s HDR: (1.5 + 0.3) * 10 = 18
		usage1080HDR, err := plugin.Engine.Call(ctx, "extractUsage", map[string]any{
			"upstreamModel": "kling-4.0",
			"requestBody": map[string]any{
				"model":    "kling-4.0",
				"endpoint": "text-to-video",
				"vendorBody": map[string]any{
					"prompt":   "cityscape",
					"settings": map[string]any{"resolution": "1080p", "dynamic_range": "hdr", "duration": 10},
				},
			},
		})
		require.NoError(t, err)
		assert.InDelta(t, 18.0, numberToFloat64(t, usage1080HDR.(map[string]any)["units"]), 1e-9)

		// Watermark artifact listing and fallback URL
		taskData := map[string]any{
			"code": 0,
			"data": []any{map[string]any{
				"id":     "k4_wm",
				"status": "succeeded",
				"outputs": []any{map[string]any{
					"type":          "video",
					"url":           "https://cdn.klingai.com/clean.mp4",
					"watermark_url": "https://cdn.klingai.com/watermarked.mp4",
					"duration":      "5",
				}},
			}},
		}
		artsVal, err := plugin.Engine.Call(ctx, "listArtifacts", map[string]any{
			"taskId": "k4_wm",
			"status": "SUCCESS",
			"state":  map[string]any{"resolution": "4k"},
			"data":   taskData,
		})
		require.NoError(t, err)
		arts := artsVal.([]any)
		require.Len(t, arts, 2)
		assert.Equal(t, "video", arts[0].(map[string]any)["key"])
		assert.Equal(t, "video_watermark", arts[1].(map[string]any)["key"])

		wmReq, err := plugin.Engine.Call(ctx, "buildContentRequest", map[string]any{
			"taskId":        "k4_wm",
			"artifactKey":   "video_watermark",
			"state":         map[string]any{"resolution": "4k"},
			"data":          taskData,
			"clientRequest": map[string]any{"method": "GET", "headers": map[string]any{}},
		})
		require.NoError(t, err)
		assert.Equal(t, "https://cdn.klingai.com/watermarked.mp4", wmReq.(map[string]any)["url"])
	})
}

func TestHailuoAndJimengTransientPollErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("hailuo v1 transient status_code throws retryable error", func(t *testing.T) {
		plugin := loadPluginForTest(t, "hailuo")
		transientCases := []struct {
			name string
			code any
			msg  string
			want string
		}{
			{"1000 unknown", 1000, "unknown error", "unknown error"},
			{"1001 timeout", 1001, "request timeout", "request timeout"},
			{"1002 rate limit", 1002, "rate limit", "rate limit"},
			{"1013 internal", 1013, "internal server error", "internal server error"},
			{"1024 internal", 1024, "internal error", "internal error"},
			{"1033 system", 1033, "system error", "system error"},
			{"1039 tpm limit", 1039, "tpm limit", "tpm limit"},
			{"1041 conn limit", 1041, "connection limit", "connection limit"},
			{"408 timeout", 408, "request timeout", "request timeout"},
			{"429 throttle", 429, "too many requests", "too many requests"},
			{"500 server error", 500, "internal server error", "internal server error"},
			{"503 unavailable", 503, "service unavailable", "service unavailable"},
			{"string 1002", "1002", "rate limit", "rate limit"},
			{"empty msg fallback", 1002, "", "hailuo transient error: 1002"},
		}
		for _, tc := range transientCases {
			_, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{"model": "MiniMax-Hailuo-2.3"}, map[string]any{
				"base_resp": map[string]any{"status_code": tc.code, "status_msg": tc.msg},
			})
			require.Error(t, err, tc.name)
			assert.Contains(t, err.Error(), tc.want, tc.name)
		}

		permanentCases := []struct {
			code int
			msg  string
		}{
			{1004, "login fail"},
			{1008, "insufficient balance"},
			{1026, "input sensitive"},
			{1027, "output sensitive"},
			{2013, "invalid params"},
		}
		for _, tc := range permanentCases {
			val, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{"model": "MiniMax-Hailuo-2.3"}, map[string]any{
				"base_resp": map[string]any{"status_code": tc.code, "status_msg": tc.msg},
			})
			require.NoError(t, err, tc.msg)
			res := val.(map[string]any)
			assert.Equal(t, "FAILURE", res["status"], tc.msg)
			assert.Equal(t, float64(tc.code), numberToFloat64(t, res["code"]), tc.msg)
			assert.Equal(t, tc.msg, res["reason"], tc.msg)
		}

		// Missing or malformed status_code must not be misclassified as terminal FAILURE.
		for _, body := range []map[string]any{
			{"base_resp": map[string]any{}},
			{"base_resp": map[string]any{"status_code": "bad"}},
		} {
			val, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{"model": "MiniMax-Hailuo-2.3"}, body)
			require.NoError(t, err)
			assert.Equal(t, "UNKNOWN", val.(map[string]any)["status"])
		}

		// Normal status_code 0 continues to parse task status as before.
		val, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{"model": "MiniMax-Hailuo-2.3"}, map[string]any{
			"base_resp": map[string]any{"status_code": 0, "status_msg": "success"},
			"status":    "Processing",
		})
		require.NoError(t, err)
		assert.Equal(t, "IN_PROGRESS", val.(map[string]any)["status"])
	})

	t.Run("jimeng transient code throws retryable error", func(t *testing.T) {
		plugin := loadPluginForTest(t, "jimeng")
		transientCases := []struct {
			name string
			code any
			msg  string
			want string
		}{
			{"50429 rate limit", 50429, "Request Has Reached API Limit", "Request Has Reached API Limit"},
			{"50430 concurrent limit", 50430, "Request Has Reached API Concurrent Limit", "Request Has Reached API Concurrent Limit"},
			{"50500 internal", 50500, "Internal Error", "Internal Error"},
			{"50501 rpc error", 50501, "Internal RPC Error", "Internal RPC Error"},
			{"408 timeout", 408, "Request Timeout", "Request Timeout"},
			{"429 throttle", 429, "Too Many Requests", "Too Many Requests"},
			{"500 server error", 500, "Internal Server Error", "Internal Server Error"},
			{"503 unavailable", 503, "Service Unavailable", "Service Unavailable"},
			{"string 50429", "50429", "rate limited", "rate limited"},
			{"empty msg fallback", 50500, "", "jimeng transient error: 50500"},
		}
		for _, tc := range transientCases {
			_, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{}, map[string]any{
				"code":    tc.code,
				"message": tc.msg,
				"data":    nil,
			})
			require.Error(t, err, tc.name)
			assert.Contains(t, err.Error(), tc.want, tc.name)
		}

		permanentCases := []struct {
			code int
			msg  string
		}{
			{50200, "Invalid parameter"},
			{50213, "Payload too large"},
			{50400, "Unauthorized"},
			{50402, "Task not found"},
			{50411, "Pre Img Risk Not Pass"},
			{50412, "Text Risk Not Pass"},
			{50511, "Post Img Risk Not Pass"},
		}
		for _, tc := range permanentCases {
			val, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{}, map[string]any{
				"code":    tc.code,
				"message": tc.msg,
				"data":    nil,
			})
			require.NoError(t, err, tc.msg)
			res := val.(map[string]any)
			assert.Equal(t, "FAILURE", res["status"], tc.msg)
			assert.Equal(t, float64(tc.code), numberToFloat64(t, res["code"]), tc.msg)
			assert.Equal(t, tc.msg, res["reason"], tc.msg)
		}

		// Missing or malformed code must not be misclassified as terminal FAILURE.
		for _, body := range []map[string]any{
			{},
			{"code": "bad"},
		} {
			val, err := plugin.Engine.Call(ctx, "parseTaskResult", map[string]any{}, body)
			require.NoError(t, err)
			assert.Equal(t, "UNKNOWN", val.(map[string]any)["status"])
		}
	})
}

func TestMediaTaskRequiresRequestedArtifact(t *testing.T) {
	for _, tc := range []struct{ plugin, model, body, status string }{
		{"vidu", "viduq3-pro", `{"state":"success","creations":[{"url":" "}]}`, "FAILURE"},
		{"vidu", "viduq3-pro", `{"state":"success","creations":[{}, {"url":"https://cdn.example/out.mp4"}]}`, "SUCCESS"},
		{"alibaba", "wan2.6-image", `{"output":{"task_status":"SUCCEEDED","choices":[{"message":{"content":[{"text":"no output"},{"image":" "}]}}]}}`, "FAILURE"},
		{"alibaba", "wan2.6-t2v", `{"output":{"task_status":"SUCCEEDED"}}`, "FAILURE"},
		{"doubao", "seedance", `{"status":"succeeded","content":{"last_frame_url":"frame.png","file_url":"asset"}}`, "FAILURE"},
		{"hailuo", "MiniMax-Hailuo-2.3", `{"status":"Success"}`, "FAILURE"},
		{"hailuo", "MiniMax-Hailuo-2.3", `{"status":"Success","file_id":"123"}`, "SUCCESS"},
		{"jimeng", "jimeng_vgfm_t2v_l20", `{"code":10000,"data":{"status":"done","video_url":" "}}`, "FAILURE"},
		{"kling", "kling-v1", `{"data":{"task_status":"succeed","task_result":{"videos":[]}}}`, "FAILURE"},
		{"kling", "kling-4.0", `{"data":[{"id":"job","status":"succeeded","outputs":[{"type":"image","url":"frame.png"}]}]}`, "FAILURE"},
		{"vertex-ai", "veo-3.0-generate-001", `{"name":"operation","done":true,"response":{"videos":[{"mimeType":"video/mp4"}]}}`, "FAILURE"},
		{"vertex-ai", "veo-3.0-generate-001", `{"name":"operation","done":true,"response":{"videos":[{"gcsUri":"gs://bucket/video.mp4"}]}}`, "SUCCESS"},
		{"vertex-ai", "gemini-omni-1.2-flash", `{"status":"completed","steps":[{"type":"model_output","content":[{"type":"video"}]}]}`, "FAILURE"},
	} {
		t.Run(tc.plugin+"/"+tc.model+"/"+tc.status, func(t *testing.T) {
			plugin := loadPluginForTest(t, tc.plugin)
			var body any
			require.NoError(t, common.UnmarshalJsonStr(tc.body, &body))
			var result struct {
				Status string `json:"status"`
			}
			query := map[string]any{"model": tc.model, "upstreamModel": tc.model, "taskId": "job"}
			if tc.model == "kling-4.0" {
				query["state"] = map[string]any{"resolution": "1080p", "dynamic_range": "sdr"}
			}
			require.NoError(t, plugin.Engine.CallInto(t.Context(), &result, "parseTaskResult", query, body))
			assert.Equal(t, tc.status, result.Status)
		})
	}
}

func TestImmediateImageTaskRequiresOutput(t *testing.T) {
	for _, tc := range []struct {
		plugin, model     string
		request, response map[string]any
	}{
		{"doubao", "doubao-seedream-5-5-261028", map[string]any{"prompt": "a bird"}, map[string]any{"data": []any{map[string]any{"url": " "}}}},
		{"alibaba", "wan2.6-image", map[string]any{"prompt": "a bird", "enable_interleave": true, "metadata": map[string]any{"upstream_mode": "sync"}}, map[string]any{"output": map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": []any{map[string]any{"text": "no image"}}}}}}}},
	} {
		t.Run(tc.plugin, func(t *testing.T) {
			plugin := loadPluginForTest(t, tc.plugin)
			var parsed struct {
				Immediate struct {
					Status string `json:"status"`
				} `json:"immediate"`
			}
			ctx := map[string]any{"model": tc.model, "upstreamModel": tc.model, "publicTaskId": "public-image", "action": "text_to_image", "requestBody": tc.request}
			require.NoError(t, plugin.Engine.CallInto(t.Context(), &parsed, "parseSubmitResponse", ctx, map[string]any{"body": tc.response}))
			assert.Equal(t, "FAILURE", parsed.Immediate.Status)
		})
	}
}
