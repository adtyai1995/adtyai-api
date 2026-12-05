package router

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The origin access log must not carry credentials. They travel in query
// strings (Gemini style ?key=, signed ?access= and ?sig= links) and, for the
// payment result page, in the path. This pins the configuration; the real
// nginx binary was also run against it during review.
func TestOriginNginxAccessLogDropsQueryStringsAndMasksPayResultTokens(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "deploy", "adty", "nginx.conf"))
	require.NoError(t, err)
	conf := string(raw)

	requestMap := regexp.MustCompile(`(?s)map \$uri \$adty_log_request \{(.*?)\n\}`).FindStringSubmatch(conf)
	require.Len(t, requestMap, 2, "the request log mapping must exist")
	assert.Regexp(t, `default\s+"\$request_method \$uri \$server_protocol";`, requestMap[1])
	assert.NotRegexp(t, `default\s+\$request;`, requestMap[1], "the raw request line carries the query string")
	assert.Regexp(t, `~\^/pay/result/\s+"\$request_method /pay/result/\[redacted\] \$server_protocol";`, requestMap[1])

	referrerMap := regexp.MustCompile(`(?s)map \$http_referer \$adty_log_referrer \{(.*?)\n\}`).FindStringSubmatch(conf)
	require.Len(t, referrerMap, 2, "the referrer log mapping must exist")
	assert.Contains(t, referrerMap[1], "pay/result/", "a payment result page must not appear as a referrer")
	assert.Regexp(t, `\[\^\?#\]\*\)\[\?#\]`, referrerMap[1], "the referrer must be cut at its query or fragment")

	// The format the access log uses must go through both mappings.
	format := regexp.MustCompile(`(?s)log_format adty_safe (.*?);`).FindStringSubmatch(conf)
	require.Len(t, format, 2)
	assert.Contains(t, format[1], `"$adty_log_request"`)
	assert.Contains(t, format[1], `"$adty_log_referrer"`)
	assert.NotContains(t, strings.ReplaceAll(format[1], "$adty_log_request", ""), "$request")
}
