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
	assert.Regexp(t, `~\^/team-register/\s+"\$request_method /team-register/\[redacted\] \$server_protocol";`, requestMap[1],
		"the one-time team registration code sits in the path and must be masked")

	referrerMap := regexp.MustCompile(`(?s)map \$http_referer \$adty_log_referrer \{(.*?)\n\}`).FindStringSubmatch(conf)
	require.Len(t, referrerMap, 2, "the referrer log mapping must exist")
	assert.Contains(t, referrerMap[1], "pay/result/", "a payment result page must not appear as a referrer")
	assert.Contains(t, referrerMap[1], "team-register/", "a team registration page must not appear as a referrer")
	assert.Regexp(t, `\[\^\?#\]\*\)\[\?#\]`, referrerMap[1], "the referrer must be cut at its query or fragment")

	// The format the access log uses must go through both mappings.
	format := regexp.MustCompile(`(?s)log_format adty_safe (.*?);`).FindStringSubmatch(conf)
	require.Len(t, format, 2)
	assert.Contains(t, format[1], `"$adty_log_request"`)
	assert.Contains(t, format[1], `"$adty_log_referrer"`)
	assert.NotContains(t, strings.ReplaceAll(format[1], "$adty_log_request", ""), "$request")
}

// When a request fails upstream (a restart, a timeout, a body over the limit),
// nginx writes the whole request line to the error log, query string included,
// and nothing can mask it there the way the access log mapping does. API keys,
// reset tokens and signed links would land on disk. The only safe setting is a
// level that never carries those lines. The directive sits at http level so it
// replaces the distribution's default error log for every server block.
func TestOriginNginxErrorLogCannotCarryRequestLines(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "deploy", "adty", "nginx.conf"))
	require.NoError(t, err)

	match := regexp.MustCompile(`(?m)^error_log\s+\S+\s+(\w+);`).FindStringSubmatch(string(raw))
	require.Len(t, match, 2, "an http-level error_log directive must be set, otherwise the distribution default applies")
	assert.Contains(t, []string{"crit", "alert", "emerg"}, match[1],
		"error_log level %q logs failed requests with their full request line", match[1])
}
