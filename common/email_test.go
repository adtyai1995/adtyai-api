package common

import (
	"net/smtp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseEmailRecipients(t *testing.T) {
	got, err := parseEmailRecipients("alice@example.com; bob@example.com; ")
	require.NoError(t, err)
	assert.Equal(t, []string{"alice@example.com", "bob@example.com"}, got)

	got, err = parseEmailRecipients("Alice <alice@example.com>;")
	require.NoError(t, err)
	assert.Equal(t, []string{"alice@example.com"}, got)

	for _, bad := range []string{
		"",
		" ; ; ",
		"not-an-email",
		"alice@example.com\r\nbcc:evil@example.com",
		"alice@example.com; bad",
	} {
		_, err := parseEmailRecipients(bad)
		assert.Error(t, err, "expected invalid recipient error for %q", bad)
	}

	many := make([]string, maxSMTPRecipients+1)
	for i := range many {
		many[i] = "u@example.com"
	}
	_, err = parseEmailRecipients(strings.Join(many, ";"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Too many")
}

func TestResolveSMTPFromStrictValidation(t *testing.T) {
	env, hdr, err := resolveSMTPFrom("Support <noreply@example.com>", "fallback@example.com", "", "")
	require.NoError(t, err)
	assert.Equal(t, "noreply@example.com", env)
	assert.Contains(t, hdr, "Support")
	assert.Contains(t, hdr, "noreply@example.com")

	env, hdr, err = resolveSMTPFrom("", "fallback@example.com", "ADTY", "Override <other@example.com>")
	require.NoError(t, err)
	assert.Equal(t, "fallback@example.com", env)
	assert.Contains(t, hdr, "Override")
	assert.Contains(t, hdr, "fallback@example.com")

	for _, bad := range []string{
		"",
		"not-an-address",
		"bad<user>@example.com",
		"user@example.com\r\nX-Injected: 1",
	} {
		_, _, err := resolveSMTPFrom(bad, "", "ADTY", "")
		assert.Error(t, err, "expected error for invalid sender %q", bad)
	}
}

func TestSMTPAutoAuthPlainAndLoginWithoutNTLM(t *testing.T) {
	auth := autoSMTPAuthWithConfig(smtpConfigSnapshot{
		server:  "smtp.example.com",
		account: "user@example.com",
		token:   "secret-pass",
	})

	// Unencrypted remote server must be rejected.
	_, _, err := auth.Start(&smtp.ServerInfo{Name: "smtp.example.com", TLS: false, Auth: []string{"PLAIN"}})
	assert.Error(t, err)

	// TLS with PLAIN uses PLAIN.
	mech, _, err := auth.Start(&smtp.ServerInfo{Name: "smtp.example.com", TLS: true, Auth: []string{"PLAIN", "LOGIN"}})
	require.NoError(t, err)
	assert.Equal(t, "PLAIN", mech)

	// TLS with LOGIN only uses LOGIN challenge/response.
	mech, _, err = auth.Start(&smtp.ServerInfo{Name: "smtp.example.com", TLS: true, Auth: []string{"LOGIN"}})
	require.NoError(t, err)
	assert.Equal(t, "LOGIN", mech)
	resp, err := auth.Next([]byte("Username:"), true)
	require.NoError(t, err)
	assert.Equal(t, "user@example.com", string(resp))
	resp, err = auth.Next([]byte("Password:"), true)
	require.NoError(t, err)
	assert.Equal(t, "secret-pass", string(resp))

	// NTLM-only server must not select NTLM (falls back to PLAIN).
	mech, _, err = auth.Start(&smtp.ServerInfo{Name: "smtp.example.com", TLS: true, Auth: []string{"NTLM"}})
	require.NoError(t, err)
	assert.Equal(t, "PLAIN", mech)
}
