package channel

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSanitizeDoRequestErrorRedactsAPIKeyAndPreservesCleanErrors(t *testing.T) {
	apiKey := "custom_provider_secret_987654"
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ApiKey: apiKey,
		},
	}

	t.Run("redacts raw, base64, and url.Error embedded API keys", func(t *testing.T) {
		b64 := base64.StdEncoding.EncodeToString([]byte(apiKey))
		urlErr := &url.Error{
			Op:  "Post",
			URL: "https://api.example.com/v1/keys/" + apiKey + "/chat?foo=bar",
			Err: errors.New("upstream rejected credentials " + apiKey + " (" + b64 + ")"),
		}
		sanitized := sanitizeDoRequestError(urlErr, relayErrorSecrets(info)...)
		require.Error(t, sanitized)
		assert.NotContains(t, sanitized.Error(), apiKey)
		assert.NotContains(t, sanitized.Error(), b64)
		assert.Contains(t, sanitized.Error(), "[REDACTED]")
	})

	t.Run("preserves sentinel errors without secrets", func(t *testing.T) {
		sanitized := sanitizeDoRequestError(context.Canceled, relayErrorSecrets(info)...)
		assert.ErrorIs(t, sanitized, context.Canceled)
	})
}
