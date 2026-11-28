package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/tidwall/gjson"
)

func TestShouldSkipMidjourneyQuota_RequiresActionOriginMode(t *testing.T) {
	cases := []struct {
		name            string
		originRelayMode int
		action          string
		wantSkip        bool
	}{
		{
			name:            "action_inpaint_allowed",
			originRelayMode: relayconstant.RelayModeMidjourneyAction,
			action:          constant.MjActionInPaint,
			wantSkip:        true,
		},
		{
			name:            "action_custom_zoom_allowed",
			originRelayMode: relayconstant.RelayModeMidjourneyAction,
			action:          constant.MjActionCustomZoom,
			wantSkip:        true,
		},
		{
			name:            "action_upscale_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyAction,
			action:          constant.MjActionUpscale,
			wantSkip:        false,
		},
		{
			name:            "direct_change_inpaint_spoof_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyChange,
			action:          constant.MjActionInPaint,
			wantSkip:        false,
		},
		{
			name:            "direct_change_custom_zoom_spoof_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyChange,
			action:          constant.MjActionCustomZoom,
			wantSkip:        false,
		},
		{
			name:            "simple_change_inpaint_spoof_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneySimpleChange,
			action:          constant.MjActionInPaint,
			wantSkip:        false,
		},
		{
			name:            "modal_inpaint_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyModal,
			action:          constant.MjActionInPaint,
			wantSkip:        false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldSkipMidjourneyQuota(tc.originRelayMode, tc.action); got != tc.wantSkip {
				t.Fatalf("shouldSkipMidjourneyQuota(%d, %q) = %v, want %v", tc.originRelayMode, tc.action, got, tc.wantSkip)
			}
		})
	}
}

func TestRewriteMidjourneyResponseCode_OnlyModifiesTopLevelCode(t *testing.T) {
	raw := []byte(`{"code": 21, "description": "example literal \"code\":21 should stay intact", "result": "task-1"}`)
	updated := rewriteMidjourneyResponseCode(raw, 21, 1)
	if gjson.GetBytes(updated, "code").Int() != 1 {
		t.Fatalf("expected top-level code rewritten to 1, got %s", string(updated))
	}
	if got := gjson.GetBytes(updated, "description").String(); got != `example literal "code":21 should stay intact` {
		t.Fatalf("expected description text untouched, got %q", got)
	}

	unchanged := rewriteMidjourneyResponseCode([]byte(`{"code": 22, "description": "queued"}`), 21, 1)
	if gjson.GetBytes(unchanged, "code").Int() != 22 {
		t.Fatalf("expected non-matching code untouched, got %s", string(unchanged))
	}
}
