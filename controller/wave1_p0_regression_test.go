package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSanitizeAndRestoreRedactedChannelSecrets(t *testing.T) {
	// B1-P0-11: Proxy credentials and sensitive HeaderOverride values must be redacted
	// on read and transparently preserved when echoed back as [redacted] on update.
	origSetting := `{"proxy":"http://alice:super-secret-pass@proxy.example.com:8080","force_format":true}`
	origHeaders := `{"Authorization":"Bearer sk-live-secret-999","X-Api-Key":"{api_key}","X-Custom-Header":"public-value"}`

	origin := &model.Channel{
		Id:             42,
		Setting:        &origSetting,
		HeaderOverride: &origHeaders,
	}

	copiedSetting := origSetting
	copiedHeaders := origHeaders
	view := &model.Channel{
		Id:             42,
		Setting:        &copiedSetting,
		HeaderOverride: &copiedHeaders,
	}
	sanitizeChannelForRead(view)

	require.NotNil(t, view.Setting)
	assert.NotContains(t, *view.Setting, "super-secret-pass")
	assert.Contains(t, *view.Setting, "proxy.example.com:8080")

	require.NotNil(t, view.HeaderOverride)
	var sanitizedHeaders map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*view.HeaderOverride, &sanitizedHeaders))
	assert.Equal(t, channelSecretPlaceholder, sanitizedHeaders["Authorization"])
	assert.Equal(t, "{api_key}", sanitizedHeaders["X-Api-Key"])
	assert.Equal(t, "public-value", sanitizedHeaders["X-Custom-Header"])

	// Simulate an admin editing an unrelated field and sending back the redacted strings.
	editedSetting := *view.Setting
	editedHeaders := *view.HeaderOverride
	patch := &PatchChannel{
		Channel: model.Channel{
			Id:             42,
			Setting:        &editedSetting,
			HeaderOverride: &editedHeaders,
		},
	}
	restoreRedactedChannelSecrets(patch, origin, map[string]any{
		"setting":         editedSetting,
		"header_override": editedHeaders,
	})

	require.NotNil(t, patch.Setting)
	var restoredSetting map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*patch.Setting, &restoredSetting))
	assert.Equal(t, "http://alice:super-secret-pass@proxy.example.com:8080", restoredSetting["proxy"])

	require.NotNil(t, patch.HeaderOverride)
	var restoredHeaders map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*patch.HeaderOverride, &restoredHeaders))
	assert.Equal(t, "Bearer sk-live-secret-999", restoredHeaders["Authorization"])
	assert.Equal(t, "{api_key}", restoredHeaders["X-Api-Key"])
	assert.Equal(t, "public-value", restoredHeaders["X-Custom-Header"])
}

func TestChannelProxyCredentialsRedactedForEveryKeySpelling(t *testing.T) {
	// The runtime decoder matches the "proxy" tag case-insensitively, so a
	// stored {"Proxy": ...} is a live proxy and must never reach a ChannelRead
	// response in clear text, and must survive an unchanged echo on update.
	const proxyURL = "http://alice:proxySecret@proxy.company.tld:3128"
	for _, key := range []string{"proxy", "Proxy", "PROXY", "pRoXy"} {
		t.Run(key, func(t *testing.T) {
			stored := `{"` + key + `":"` + proxyURL + `"}`
			require.NoError(t, (&model.Channel{Setting: &stored}).ValidateSettings())

			originSetting := stored
			origin := &model.Channel{Id: 7, Setting: &originSetting}
			viewSetting := stored
			view := &model.Channel{Id: 7, Setting: &viewSetting}
			sanitizeChannelForRead(view)
			require.NotNil(t, view.Setting)
			assert.NotContains(t, *view.Setting, "proxySecret")
			assert.Contains(t, *view.Setting, "proxy.company.tld:3128")

			editedSetting := *view.Setting
			patch := &PatchChannel{Channel: model.Channel{Id: 7, Setting: &editedSetting}}
			restoreRedactedChannelSecrets(patch, origin, map[string]any{"setting": editedSetting})
			var restored map[string]any
			require.NoError(t, common.UnmarshalJsonStr(*patch.Setting, &restored))
			assert.Equal(t, proxyURL, restored[key])
		})
	}

	both := `{"proxy":"` + proxyURL + `","Proxy":"` + proxyURL + `"}`
	view := &model.Channel{Id: 7, Setting: &both}
	sanitizeChannelForRead(view)
	assert.NotContains(t, *view.Setting, "proxySecret")
}

func TestSingleTrackRatioSyncTranslatesExternalSourcesToBillingExpr(t *testing.T) {
	// D2-06: OpenRouter, models.dev, and New API sync sources all translate to
	// canonical billingexpr strings and diff against built-in models.
	orExprs, err := convertOpenRouterToBillingExprs(strings.NewReader(`{
		"data": [{
			"id": "openai/gpt-4.1",
			"pricing": {
				"prompt": "0.000003",
				"completion": "0.000012",
				"input_cache_read": "0.00000075"
			}
		}]
	}`))
	require.NoError(t, err)
	require.Contains(t, orExprs, "openai/gpt-4.1")
	assert.Contains(t, orExprs["openai/gpt-4.1"].Expr, "p * 3")
	assert.Contains(t, orExprs["openai/gpt-4.1"].Expr, "c * 12")
	assert.Contains(t, orExprs["openai/gpt-4.1"].Expr, "cr * 0.75")

	mdExprs, err := convertModelsDevToBillingExprs(strings.NewReader(`{
		"openai": {
			"models": {
				"gpt-4.1": {
					"cost": {
						"input": 2.5,
						"output": 10,
						"cache_read": 0.625
					}
				}
			}
		}
	}`))
	require.NoError(t, err)
	require.Contains(t, mdExprs, "gpt-4.1")
	assert.Contains(t, mdExprs["gpt-4.1"].Expr, "p * 2.5")
	assert.Contains(t, mdExprs["gpt-4.1"].Expr, "c * 10")

	naExprs, err := convertNewAPIToBillingExprs(strings.NewReader(`{
		"success": true,
		"data": {
			"model_ratio": {"custom-model": 1.5},
			"completion_ratio": {"custom-model": 4.0},
			"cache_ratio": {"custom-model": 0.25},
			"model_price": {"fixed-model": 0.08}
		}
	}`))
	require.NoError(t, err)
	assert.Contains(t, naExprs["custom-model"].Expr, "p * 3")
	assert.Contains(t, naExprs["custom-model"].Expr, "c * 12")
	assert.Contains(t, naExprs["custom-model"].Expr, "cr * 0.75")
	assert.Equal(t, `tier("request", fixed(0.08))`, naExprs["fixed-model"].Expr)

	// Built-in model gpt-4.1 MUST produce a visible diff when upstream price differs.
	diffs := buildSingleTrackDifferences(
		billing_setting.GetBuiltinBillingExprCopy(),
		[]upstreamSyncResult{{Name: "models.dev", Entries: mdExprs}},
	)
	require.Contains(t, diffs, "gpt-4.1")
	assert.Contains(t, diffs["gpt-4.1"], "billing_expr")
}
