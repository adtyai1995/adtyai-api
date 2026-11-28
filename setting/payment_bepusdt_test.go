package setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateBEpusdtBaseURLSSRFProtection(t *testing.T) {
	got, err := ValidateBEpusdtBaseURL("")
	require.NoError(t, err)
	assert.Equal(t, "", got)

	for _, good := range []string{
		"https://pay.example.com",
		"  https://pay.example.com:8443/api  ",
		"http://bep.example.com",
	} {
		normalized, err := ValidateBEpusdtBaseURL(good)
		require.NoError(t, err, "expected valid URL: %s", good)
		assert.NotEmpty(t, normalized)
	}

	for _, bad := range []string{
		"http://127.0.0.1:8080",
		"https://[::1]:8443",
		"http://localhost:8000",
		"http://sub.localhost",
		"http://169.254.169.254/latest/meta-data",
		"http://metadata.google.internal",
		"http://10.0.0.1",
		"http://172.16.0.1",
		"http://192.168.1.1",
		"http://100.64.0.1",
		"http://0.0.0.0",
		"http://[::ffff:169.254.169.254]",
		"http://[fe80::1%25eth0]",
	} {
		_, err := ValidateBEpusdtBaseURL(bad)
		assert.Error(t, err, "expected SSRF target to be rejected: %s", bad)
	}

	restore := SetBEpusdtAllowPrivateURLForTest(true)
	_, err = ValidateBEpusdtBaseURL("http://127.0.0.1:18080")
	assert.NoError(t, err)
	restore()

	_, err = ValidateBEpusdtBaseURL("http://127.0.0.1:18080")
	assert.Error(t, err)
}
