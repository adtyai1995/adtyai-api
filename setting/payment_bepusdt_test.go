package setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateBEpusdtBaseURLStatic(t *testing.T) {
	got, err := ValidateBEpusdtBaseURLStatic("")
	require.NoError(t, err)
	assert.Equal(t, "", got)

	for _, good := range []string{
		"https://pay.example.com",
		"  https://pay.example.com:8443/api  ",
		"https://1.1.1.1",
	} {
		normalized, err := ValidateBEpusdtBaseURLStatic(good)
		require.NoError(t, err, "expected valid static URL: %s", good)
		assert.NotEmpty(t, normalized)
	}

	for _, bad := range []string{
		"http://bep.example.com",
		"http://1.0.0.1",
		"https://pay.example.com?",
		"https://pay.example.com?a=1",
		"https://pay.example.com#",
		"https://pay.example.com#frag",
		"https://user:pass@pay.example.com",
		"http://127.0.0.1:8080",
		"http://127.0.0.1..",
		"https://[::1]:8443",
		"http://localhost:8000",
		"http://localhost..",
		"http://sub.localhost..",
		"http://169.254.169.254/latest/meta-data",
		"http://metadata.google.internal..",
		"http://10.0.0.1",
		"http://172.16.0.1",
		"http://192.168.1.1",
		"http://100.64.0.1",
		"http://0.0.0.0",
		"http://0177.0.0.1",
		"http://0x7f000001",
		"http://2130706433",
		"http://127.1",
		"http://[::ffff:169.254.169.254]",
		"http://[fe80::1%25eth0]",
	} {
		_, err := ValidateBEpusdtBaseURLStatic(bad)
		assert.Error(t, err, "expected static check to reject: %s", bad)
	}
}

func TestValidateBEpusdtBaseURLSSRFProtection(t *testing.T) {
	got, err := ValidateBEpusdtBaseURL("")
	require.NoError(t, err)
	assert.Equal(t, "", got)

	for _, good := range []string{
		"https://1.1.1.1",
		"  https://8.8.8.8:8443/api  ",
	} {
		normalized, err := ValidateBEpusdtBaseURL(good)
		require.NoError(t, err, "expected valid URL: %s", good)
		assert.NotEmpty(t, normalized)
	}

	for _, bad := range []string{
		"http://1.0.0.1",
		"http://bep.example.com",
		"https://pay.example.com?",
		"https://pay.example.com#",
		"https://nonexistent.invalid",
		"http://127.0.0.1:8080",
		"https://[::1]:8443",
		"http://localhost:8000",
		"http://localhost..",
		"http://sub.localhost",
		"http://169.254.169.254/latest/meta-data",
		"http://metadata.google.internal",
		"http://10.0.0.1",
		"http://172.16.0.1",
		"http://192.168.1.1",
		"http://100.64.0.1",
		"http://0.0.0.0",
		"http://0177.0.0.1",
		"http://2130706433",
		"http://127.1",
		"http://[::ffff:169.254.169.254]",
		"http://[fe80::1%25eth0]",
	} {
		_, err := ValidateBEpusdtBaseURL(bad)
		assert.Error(t, err, "expected SSRF target to be rejected: %s", bad)
	}

	restore := SetBEpusdtAllowPrivateURLForTest(true)
	_, err = ValidateBEpusdtBaseURL("http://127.0.0.1:18080")
	assert.NoError(t, err)
	_, err = ValidateBEpusdtBaseURL("http://localhost:18080")
	assert.NoError(t, err)
	// C-P1-01: Even in test mode, non-loopback plain HTTP remains rejected.
	_, err = ValidateBEpusdtBaseURL("http://1.0.0.1")
	assert.Error(t, err)
	restore()

	_, err = ValidateBEpusdtBaseURL("http://127.0.0.1:18080")
	assert.Error(t, err)
}
