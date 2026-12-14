package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOfficialStatusFormats(t *testing.T) {
	const page = `{"components":[{"id":"desktop","name":"Codex","status":"operational"},{"id":"api","name":"Codex API","status":"degraded_performance"}]}`
	const cloud = `[
		{"affected_products":[{"title":"Vertex Gemini API","current_title":"Gemini on Agent Platform","id":"a"}],"currently_affected_locations":[{"id":"us-east1"}],"most_recent_update":{"status":"SERVICE_DISRUPTION"}},
		{"affected_products":[{"id":"a"}],"currently_affected_locations":[{"id":"us-west1"}],"status_impact":"SERVICE_OUTAGE"},
		{"affected_products":[{"id":"other"}],"status_impact":"SERVICE_OUTAGE"},
		{"affected_products":[{"id":"closed"}],"currently_affected_locations":[{"id":"us-east1"}],"end":"1970-01-01T00:02:03Z","status_impact":"SERVICE_OUTAGE"},
		{"affected_products":[{"id":"resolved"}],"currently_affected_locations":[{"id":"us-east1"}],"most_recent_update":{"status":"AVAILABLE"},"status_impact":"SERVICE_OUTAGE"}]`
	for _, tc := range []struct{ format, component, region, body, want string }{
		{"statuspage", "Codex API", "", page, "degraded"},
		{"statuspage", "desktop", "", page, "operational"},
		{"statuspage", "Codex A", "", page, ""},
		{"statuspage", "Codex", "", `{"components":[{"name":"Codex","status":"unexpected"}]}`, ""},
		{"statuspage", "Images", "", `{"components":[{"name":"Images","status":"under_maintenance"}]}`, "maintenance"},
		{"rss", "DeepSeek", "", `<rss><channel><item><title>DeepSeek degraded performance</title><description>&lt;p&gt;&lt;strong&gt;Status:&lt;/strong&gt; Resolved&lt;/p&gt;</description></item></channel></rss>`, "unknown"},
		{"rss", "Amazon Bedrock", "", `<rss><channel><title>Amazon Bedrock (N. Virginia)</title><item><title>Increased error rates</title></item></channel></rss>`, "degraded"},
		{"rss", "Azure OpenAI", "", `<rss><channel><title>Azure Status</title></channel></rss>`, "unknown"},
		{"rss", "API", "us-east", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>API outage us-west</title></entry><entry><title>API us-east</title><summary>Investigating</summary></entry></feed>`, "degraded"},
		{"rss", "API", "", `<html>unavailable</html>`, ""},
		{"cloud", "Gemini on Agent Platform", "us-east1", cloud, "partial_outage"},
		{"cloud", "a", "us-west1", cloud, "major_outage"},
		{"cloud", "a", "us-central1", cloud, "unknown"},
		{"cloud", "resolved", "us-east1", cloud, "unknown"},
		{"cloud", "closed", "us-east1", cloud, "unknown"},
		{"cloud", "a", "", `null`, ""},
	} {
		doc := officialDocument{body: []byte(tc.body)}
		sample, err := doc.sample(console_setting.OfficialSource{Format: tc.format, Component: tc.component, Region: tc.region}, 123)
		if tc.want == "" {
			assert.Error(t, err, tc.component)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, OfficialSample{Time: 123, Status: tc.want}, sample, tc.component)
	}
}

func TestOfficialStatusFeedEvents(t *testing.T) {
	source := console_setting.OfficialSource{Format: "rss", Component: "Azure OpenAI", Region: "East US", Platform: "azure"}
	for _, tc := range []struct{ text, want string }{
		{"No service outage or degradation", "unknown"},
		{"Not currently under maintenance", "unknown"},
		{"未发现性能下降，暂无服务中断", "unknown"},
		{"Scheduled maintenance tomorrow, possible service outage", "unknown"},
		{"The service will be under maintenance tomorrow", "unknown"},
		{"下周将进行维护", "unknown"},
		{"Maintenance will begin shortly", "unknown"},
		{"Maintenance starts in 2 hours", "unknown"},
		{"Maintenance begins in 30 minutes", "unknown"},
		{"Outage. Service has returned to normal. All requests are succeeding again.", "unknown"},
		{"Maintenance is underway. We will post an update shortly.", "maintenance"},
		{"Scheduled maintenance in progress", "maintenance"},
		{"Maintenance completed", "unknown"},
		{"No outage, but investigating increased error rates", "degraded"},
		{"Outage, no ETA yet", "major_outage"},
		{"Partial outage has not yet been resolved", "partial_outage"},
		{"The issue has not been resolved.", "degraded"},
		{"Outage: service restored", "unknown"},
		{"Outage has ended", "unknown"},
		{"Maintenance complete", "unknown"},
		{"服务中断，尚未恢复", "major_outage"},
	} {
		doc := officialDocument{body: []byte(`<rss><channel><item><title>Azure OpenAI (East US)</title><description>` + tc.text + `</description></item></channel></rss>`)}
		sample, err := doc.sample(source, 123)
		require.NoError(t, err)
		assert.Equal(t, tc.want, sample.Status, tc.text)
	}
	const feed = `<feed xmlns="http://www.w3.org/2005/Atom">
		<entry><id>a</id><updated>2026-01-01T00:00:00Z</updated><title>Azure OpenAI outage - East US</title></entry>
		<entry><id>a</id><updated>2026-01-01T00:01:00Z</updated><summary>Resolved</summary></entry>
		<entry><id>b</id><title>Azure OpenAI outage - East US 2</title></entry>
		<entry><id>c</id><title>Azure OpenAI (east us) degraded performance</title></entry>
		<entry><title>Azure OpenAI outage - East US</title><content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml">Resolved</div></content></entry>
	</feed>`
	doc := officialDocument{body: []byte(feed)}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for _, tc := range []struct {
		offset       int64
		region, want string
	}{
		{0, "East US", "major_outage"}, {60, "East US", "degraded"}, {60, "East US 2", "major_outage"}, {60, " ", "unknown"},
	} {
		source.Region = tc.region
		sample, err := doc.sample(source, at+tc.offset)
		require.NoError(t, err)
		assert.Equal(t, tc.want, sample.Status, tc.region)
	}
}

func TestOfficialStatusFeedScope(t *testing.T) {
	for _, tc := range []struct{ region, title, update, want string }{
		{"East US", "Azure OpenAI outage in West US", "East US is unaffected.", "unknown"},
		{"East US", "Azure OpenAI (East US)", "Outage in UK South. We are investigating.", "unknown"},
		{"East US", "Azure OpenAI outage in East US", "The outage is limited to UK South.", "unknown"},
		{"East US", "Azure OpenAI (East US)", "Affected region: UK South. Investigating increased error rates.", "unknown"},
		{"UK South", "Azure OpenAI (East US)", "Outage in UK South. We are investigating.", "major_outage"},
		{"East US", "Azure OpenAI", "West US outage, East US is unaffected.", "unknown"},
		{"West US", "Azure OpenAI", "West US outage, East US is unaffected.", "major_outage"},
		{"East US", "Azure OpenAI outage in East US", "Azure OpenAI is not affected.", "unknown"},
		{"East US", "Azure Storage outage in East US", "Azure OpenAI is unaffected.", "unknown"},
		{"Central US", "Azure OpenAI outage in South Central US", "", "unknown"},
		{"South Central US", "Azure OpenAI outage in South Central US", "", "major_outage"},
		{"East US", "Azure OpenAI outage", "West US has recovered. The outage is ongoing in East US.", "major_outage"},
		{"West US", "Azure OpenAI outage", "West US has recovered. The outage is ongoing in East US.", "unknown"},
		{"East US", "Azure OpenAI (East US)", "West US outage. Investigating increased error rates in East US.", "degraded"},
		{"East US", "Azure OpenAI (East US)", "Azure Storage outage. Azure OpenAI is unaffected.", "unknown"},
		{"East US", "Azure OpenAI outage in East US", "West US has recovered.", "major_outage"},
		{"East US", "Azure OpenAI (East US)", "The outage is limited to Japan East.", "unknown"},
		{"East US", "Azure OpenAI (East US)", "An outage in Canada Central. Investigating.", "unknown"},
		{"East US", "Azure OpenAI (East US)", "Impact is limited to North Harbor. We are investigating an outage.", "unknown"},
		{"Canada Central", "Azure OpenAI", "Outage in Canada Central.", "major_outage"},
		{"East US", "Azure OpenAI (East US)", "Only Azure Storage is affected. We are investigating an outage.", "unknown"},
	} {
		source := console_setting.OfficialSource{Format: "rss", Component: "Azure OpenAI", Region: tc.region, Platform: "azure"}
		doc := officialDocument{body: []byte(`<rss><channel><title>Azure Status</title><item><title>` + tc.title + `</title><description>` + tc.update + `</description></item></channel></rss>`)}
		sample, err := doc.sample(source, 123)
		require.NoError(t, err)
		assert.Equal(t, tc.want, sample.Status, "%s: %s (%s)", tc.title, tc.update, tc.region)
	}
}

func TestOfficialStatusVendorFeedScope(t *testing.T) {
	byID := make(map[string]console_setting.OfficialSource)
	for _, source := range console_setting.OfficialSources("") {
		byID[source.ID] = source
	}
	custom := byID["deepseek-api"]
	custom.ID, custom.URL = "custom", "https://status.example.org/feed"
	t.Setenv("ADTY_OFFICIAL_STATUS_HOSTS", "status.example.org")
	require.NoError(t, console_setting.ValidateOfficialSource(custom))
	byID[custom.ID] = custom
	for _, tc := range []struct{ id, title, update, want string }{
		{"custom", "DeepSeek outage", "We are investigating.", "major_outage"},
		{"deepseek-api", "DeepSeek website outage", "The API remains available.", "unknown"},
		{"deepseek-api", "DeepSeek website outage", "We are investigating.", "unknown"},
		{"deepseek-api", "DeepSeek", "Website outage and API still operational.", "unknown"},
		{"deepseek-api", "DeepSeek API outage", "Website remains operational.", "major_outage"},
		{"deepseek-api", "DeepSeek website outage and API degradation", "", "degraded"},
		{"deepseek-api", "DeepSeek API outage", "Service has been restored for some users, but the API outage continues for others.", "major_outage"},
		{"deepseek-api", "DeepSeek API outage", "Only the website is affected. We are investigating.", "unknown"},
		{"deepseek-api", "DeepSeek API partial outage", "The partial outage is resolved.", "unknown"},
		{"bedrock-us-east-1", "Amazon Bedrock outage", "The issue has been partially mitigated. The outage is ongoing.", "major_outage"},
		{"bedrock-us-east-1", "Amazon Bedrock outage in us-west-2", "Only us-west-2 is affected.", "unknown"},
		{"bedrock-us-east-1", "Amazon Bedrock outage", "Impact is limited to us-west-2.", "unknown"},
		{"bedrock-us-east-1", "Amazon Bedrock outage in us-east-1", "The issue is fully mitigated.", "unknown"},
		{"deepseek-api", "DeepSeek website outage", "The API is also degraded.", "degraded"},
		{"bedrock-us-east-1", "Amazon Bedrock increased error rates", "We completed the first mitigation step. Errors are ongoing.", "degraded"},
		{"bedrock-us-east-1", "Amazon Bedrock outage", "Mitigation step completed, but the outage is ongoing.", "major_outage"},
		{"bedrock-us-east-1", "Amazon Bedrock outage", "Step completed. Service restored.", "unknown"},
	} {
		doc := officialDocument{body: []byte(`<rss><channel><item><title>` + tc.title + `</title><description>` + tc.update + `</description></item></channel></rss>`)}
		sample, err := doc.sample(byID[tc.id], 123)
		require.NoError(t, err)
		assert.Equal(t, tc.want, sample.Status, "%s: %s", tc.title, tc.update)
	}
}

func TestOfficialStatusMaintenanceWindow(t *testing.T) {
	source := console_setting.OfficialSource{Format: "rss", Component: "API"}
	doc := officialDocument{body: []byte(`<rss><channel><item>
		<title>API scheduled maintenance</title><pubDate>Thu, 01 Jan 2026 00:00:00 Z</pubDate>
		<start>2026-01-01T01:00:00+01:00</start><end>2026-01-01T01:10:00+01:00</end>
	</item><item><title>API outage</title><pubDate>Thu, 01 Jan 2026 00:20:00 +0000</pubDate></item></channel></rss>`)}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for _, tc := range []struct {
		offset int64
		want   string
	}{
		{-1, "unknown"}, {0, "maintenance"}, {600, "unknown"}, {1200, "major_outage"},
	} {
		sample, err := doc.sample(source, at+tc.offset)
		require.NoError(t, err)
		assert.Equal(t, tc.want, sample.Status, tc.offset)
		if tc.want == "maintenance" {
			assert.Equal(t, at+600, sample.ValidUntil)
		} else {
			assert.Zero(t, sample.ValidUntil)
		}
	}
}

func TestOfficialStatusCloudScope(t *testing.T) {
	const body = `[
		{"service_name":"API","begin":"2026-01-01T00:00:00Z","end":"2026-01-01T00:01:00Z","currently_affected_locations":[{"id":"us-east1"}],"status_impact":"SERVICE_DEGRADED"},
		{"service_name":"API","currently_affected_locations":[],"most_recent_update":{"status":"SERVICE_OUTAGE","affected_locations":[{"id":"us-east1"}]}},
		{"service_name":"API","previously_affected_locations":[{"id":"us-east1"}],"status_impact":"SERVICE_OUTAGE"},
		{"service_name":"API","most_recent_update":{"status":"SERVICE_DISRUPTION","affected_locations":[{"id":"us-east10"}]}}
	]`
	doc := officialDocument{body: []byte(body)}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for _, tc := range []struct {
		offset       int64
		region, want string
	}{
		{-1, "us-east1", "unknown"}, {0, "us-east1", "degraded"}, {60, "us-east1", "unknown"},
		{0, "us-east10", "partial_outage"}, {0, "", "unknown"},
	} {
		sample, err := doc.sample(console_setting.OfficialSource{Format: "cloud", Component: "API", Region: tc.region}, at+tc.offset)
		require.NoError(t, err)
		var until int64
		if tc.want == "degraded" {
			until = at + 60
		}
		assert.Equal(t, OfficialSample{Time: at + tc.offset, Status: tc.want, ValidUntil: until}, sample, tc.region)
	}
}

func TestOfficialStatusOverlappingIncidents(t *testing.T) {
	src := console_setting.OfficialSource{Format: "rss", Component: "API"}
	doc := officialDocument{body: []byte(`<rss><channel><title>API</title>
		<item><title>Outage</title><end>2026-01-01T00:01:00Z</end></item>
		<item><title>Degraded</title></item>
		<item><title>Outage</title><end>2026-01-01T00:03:00Z</end></item>
	</channel></rss>`)}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	sample, err := doc.sample(src, at)
	require.NoError(t, err)
	assert.Equal(t, at, sample.Time)
	assert.Equal(t, "major_outage", sample.Status)
	assert.Equal(t, at+180, sample.ValidUntil)
	sample, err = doc.sample(src, at+180)
	require.NoError(t, err)
	assert.Equal(t, OfficialSample{Time: at + 180, Status: "degraded"}, sample)
}

func TestOfficialStatusReadOverlappingIncidents(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			setupOfficialTest(t, backend == "redis", nil)
			now := time.Now().UTC().Truncate(time.Second)
			at := now.Unix() - 120
			end := now.Add(time.Minute)
			for _, format := range []string{"cloud", "rss"} {
				src := console_setting.OfficialSource{ID: "vertex", Platform: "gemini", Name: "Vertex", Component: "API", Region: "us-east1", URL: "https://status.cloud.google.com/", Format: format}
				body := `[ {"service_name":"API","currently_affected_locations":[{"id":"us-east1"}],"status_impact":"SERVICE_DEGRADED","end":"%s"},
					{"service_name":"API","currently_affected_locations":[{"id":"us-east1"}],"status_impact":"SERVICE_OUTAGE","end":"%s"} ]`
				if format == "rss" {
					body = `<rss><channel><item><title>API us-east1 degraded</title><end>%s</end></item><item><title>API us-east1 outage</title><end>%s</end></item></channel></rss>`
				}
				doc := officialDocument{body: []byte(fmt.Sprintf(body, end.Format(time.RFC3339), now.Format(time.RFC3339)))}
				sample, err := doc.sample(src, at)
				require.NoError(t, err)
				require.Equal(t, "major_outage", sample.Status)
				require.NoError(t, saveOfficialResult(t.Context(), src, at, sample, nil))
				rows, diagnostic := ReadOfficialStatus(t.Context(), src)
				require.Empty(t, diagnostic)
				require.Len(t, rows, 1)
				assert.Equal(t, at, rows[0].Time)
				assert.Equal(t, "degraded", rows[0].Status)
				assert.Equal(t, end.Unix(), rows[0].ValidUntil)
				assert.Equal(t, "major_outage", rows[0].HistoricalStatus())
				require.NoError(t, saveOfficialResult(t.Context(), src, now.Unix(), OfficialSample{Time: now.Unix(), Status: "unknown"}, nil))
				rows, diagnostic = ReadOfficialStatus(t.Context(), src)
				require.Empty(t, diagnostic)
				require.Len(t, rows, 2)
				assert.Equal(t, "major_outage", rows[0].Status)
				assert.Equal(t, "unknown", rows[1].Status)
			}
		})
	}
}

func TestOfficialStatusRegionBindings(t *testing.T) {
	groups := console_setting.ParseUptimeKumaGroups(`[{"groupId":"azure-gpt-1"},{"categoryName":"Vertex-Gemini"},{"groupId":"codex-gpt"},{"groupId":"explicit","monitorMode":"official","sourceId":"azure-openai"}]`)
	require.Len(t, groups, 4)
	for i, id := range []string{"azure-openai", "vertex-gemini"} {
		assert.Equal(t, id, console_setting.SuggestedSource(groups[i].CategoryName, groups[i].GroupID))
		assert.Empty(t, groups[i].SourceID)
		assert.Equal(t, "traffic", groups[i].MonitorMode)
	}
	assert.Equal(t, "codex-api", groups[2].SourceID)
	assert.Equal(t, "hybrid", groups[2].MonitorMode)
	assert.Equal(t, "azure-openai", groups[3].SourceID)
	assert.Equal(t, "official", groups[3].MonitorMode)

	catalog := console_setting.OfficialSources("")
	raw, err := common.Marshal(catalog)
	require.NoError(t, err)
	require.NoError(t, console_setting.ValidateMonitorOption("console_setting.official_status_sources", string(raw)))
	for _, src := range catalog {
		assert.Equal(t, src.ID == "vertex-gemini" || src.ID == "azure-openai", src.RequiresRegion(), src.ID)
		switch src.ID {
		case "azure-openai":
			src.Region, src.Component = "East US", " "
			require.Error(t, console_setting.ValidateOfficialSource(src))
			bad, err := common.Marshal([]console_setting.OfficialSource{src})
			require.NoError(t, err)
			require.Error(t, console_setting.ValidateMonitorOption("console_setting.official_status_sources", string(bad)))
		case "bedrock-us-east-1":
			require.Equal(t, "us-east-1", src.Region)
			src.Region = "us-west-2"
			require.Error(t, console_setting.ValidateOfficialSource(src))
			src.Region = ""
			legacy, err := common.Marshal([]console_setting.OfficialSource{src})
			require.NoError(t, err)
			restored := console_setting.OfficialSources(string(legacy))
			require.Len(t, restored, 1)
			assert.Equal(t, "us-east-1", restored[0].Region)
		}
	}
	src := console_setting.OfficialSource{ID: "test", Name: "Test", Platform: "test", Component: "API", StatusPath: "health", Region: "East US", URL: "https://status.openai.com/"}
	for _, format := range []string{"statuspage", "json", "rss", "cloud"} {
		src.Format = format
		if format == "statuspage" || format == "json" {
			require.Error(t, console_setting.ValidateOfficialSource(src))
		} else {
			require.NoError(t, console_setting.ValidateOfficialSource(src))
		}
	}
}

func TestOfficialStatusJSON(t *testing.T) {
	source := console_setting.OfficialSource{Format: "json", StatusPath: "results.0.health", StatusMap: map[string]string{"UP": "operational"}, UptimePath: "ratio", UptimePeriod: "90d"}
	doc := officialDocument{body: []byte(`{"results":[{"health":"UP"}],"ratio":0}`)}
	sample, err := doc.sample(source, 1)
	require.NoError(t, err)
	assert.Equal(t, OfficialSample{Time: 1, Status: "operational", Uptime: new(0.0)}, sample)
	for _, invalid := range []string{`{}`, `{"results":[{"health":"UP"}]}`, `{"results":[{"health":"UP"}],"ratio":99.9}`, `{"results":[{"health":"UP"}],"ratio":null}`, `{"results":[{"health":"UP"}],"ratio":0.5} invalid`} {
		doc.body = []byte(invalid)
		_, err = doc.sample(source, 1)
		assert.Error(t, err, invalid)
	}
}

type officialTransport func(*http.Request) (*http.Response, error)

func (rt officialTransport) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func setupOfficialTest(t *testing.T, useRedis bool, roundTrip officialTransport) *miniredis.Miniredis {
	t.Helper()
	oldRDB, oldRedis, oldMemory := common.RDB, common.RedisEnabled, officialMemory
	oldFailures := officialWriteFailures
	oldSettings := console_setting.GetConsoleSetting()
	client := getAdtyStrictNoRedirectSSRFClient(time.Minute)
	oldClient := adtyStrictSSRFClient
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled, officialMemory = oldRDB, oldRedis, oldMemory
		officialWriteFailures = oldFailures
		adtyStrictSSRFClient = oldClient
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"console_setting.status_stale_minutes":             strconv.Itoa(oldSettings.StatusStaleMinutes),
			"console_setting.official_status_sources":          oldSettings.OfficialStatusSources,
			"console_setting.official_status_interval_minutes": strconv.Itoa(oldSettings.OfficialStatusIntervalMinutes),
			"console_setting.uptime_kuma_groups":               oldSettings.UptimeKumaGroups,
			"console_setting.official_status_enabled":          strconv.FormatBool(oldSettings.OfficialStatusEnabled),
			"console_setting.uptime_kuma_enabled":              strconv.FormatBool(oldSettings.UptimeKumaEnabled),
		}))
	})
	client.Transport = roundTrip
	adtyStrictSSRFClient = client
	common.RedisEnabled = useRedis
	officialMemory = cachex.NewLRUCache[string, officialHistory](16, officialRetention)
	officialWriteFailures = cachex.NewLRUCache[string, int64](16, officialRetention)
	var server *miniredis.Miniredis
	if useRedis {
		server = miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })
		common.RDB = rdb
	}
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"console_setting.official_status_enabled": "true", "console_setting.uptime_kuma_enabled": "true",
	}))
	return server
}

func TestOfficialStatusHistoryAndSync(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var calls atomic.Int32
			code := http.StatusOK
			setupOfficialTest(t, backend == "redis", func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				assert.Equal(t, http.MethodGet, req.Method)
				assert.Empty(t, req.Header.Get("Authorization"))
				assert.Empty(t, req.Header.Get("Cookie"))
				deadline, ok := req.Context().Deadline()
				assert.True(t, ok && time.Until(deadline) <= 10*time.Second)
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(`{"health":"operational","ratio":0.999}`))}, nil
			})
			source := console_setting.OfficialSource{ID: "test", Name: "API", Platform: "openai", URL: "https://status.openai.com/status", Format: "json", StatusPath: "health", UptimePath: "ratio", UptimePeriod: "90d"}
			sample, err := TestOfficialStatus(ctx, source)
			require.NoError(t, err)
			assert.Equal(t, new(0.999), sample.Uptime)
			samples, diagnostic := ReadOfficialStatus(ctx, source)
			assert.Empty(t, samples)
			assert.Empty(t, diagnostic)
			assert.Equal(t, time.Minute, adtyStrictSSRFClient.Timeout)
			source.Enabled = true
			now := time.Now().Unix()
			for _, seconds := range []int64{49 * 3600, 180, 120} {
				at := now - seconds
				require.NoError(t, saveOfficialResult(ctx, source, at, OfficialSample{Time: at, Status: "degraded", ValidUntil: at + 60}, nil))
			}
			missing := source
			missing.ID, missing.StatusPath = "missing", "absent"
			sources := []console_setting.OfficialSource{source, missing}
			require.ErrorContains(t, SyncOfficialStatus(ctx, sources), "missing")
			assert.EqualValues(t, 2, calls.Load())
			samples, diagnostic = ReadOfficialStatus(ctx, source)
			require.Len(t, samples, 3)
			assert.Empty(t, diagnostic)
			assert.Equal(t, new(0.999), samples[2].Uptime, "memory reads preserve the explicit vendor uptime")
			assert.Equal(t, now-180, samples[0].Time)
			assert.Equal(t, now-120, samples[1].Time)
			assert.Equal(t, now-60, samples[1].ValidUntil, "finished events keep their original deadline in history")
			assert.Equal(t, "operational", samples[2].Status)
			*samples[2].Uptime = 0
			unchanged, diagnostic := ReadOfficialStatus(ctx, source)
			require.Empty(t, diagnostic)
			assert.Equal(t, new(0.999), unchanged[2].Uptime, "a reader cannot mutate the stored memory history")
			failed, diagnostic := ReadOfficialStatus(ctx, missing)
			assert.Empty(t, failed)
			assert.NotEmpty(t, diagnostic)
			require.NoError(t, syncOfficialSources(ctx, sources, 5))
			assert.EqualValues(t, 2, calls.Load(), "recent failures respect the interval too")
			code = 503
			require.ErrorContains(t, SyncOfficialStatus(ctx, sources[:1]), "503")
			after, diagnostic := ReadOfficialStatus(ctx, source)
			require.Len(t, after, 3)
			assert.Equal(t, new(0.999), after[2].Uptime)
			assert.Equal(t, samples[2].Time, after[2].Time)
			assert.Contains(t, diagnostic, "503")
			code = http.StatusOK
			require.NoError(t, SyncOfficialStatus(ctx, sources[:1]))
			_, diagnostic = ReadOfficialStatus(ctx, source)
			assert.Empty(t, diagnostic)
			source.StatusPath = "another.service"
			samples, _ = ReadOfficialStatus(ctx, source)
			assert.Empty(t, samples)
		})
	}
}

func TestOfficialStatusPeakAndFreshness(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			setupOfficialTest(t, backend == "redis", func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"components":[{"name":"Codex API","status":"operational"}]}`))}, nil
			})
			src := console_setting.OfficialSources("")[0]
			ctx := t.Context()
			at := time.Now().Unix() - 960
			for _, status := range []string{"degraded", "maintenance", "degraded", "operational"} {
				require.NoError(t, saveOfficialResult(ctx, src, at, OfficialSample{Time: at, Status: status, FreshUntil: at + 900}, nil))
			}
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"console_setting.status_stale_minutes": "30"}))
			rows, diag := ReadOfficialStatus(ctx, src)
			require.Empty(t, diag)
			require.Len(t, rows, 1)
			assert.Equal(t, "operational", rows[0].Status)
			assert.Equal(t, "maintenance", rows[0].HistoricalStatus())
			assert.Equal(t, at+900, rows[0].FreshUntil)
			require.NoError(t, SyncOfficialStatus(ctx, []console_setting.OfficialSource{src}))
			rows, diag = ReadOfficialStatus(ctx, src)
			require.Empty(t, diag)
			require.Len(t, rows, 2)
			assert.Equal(t, rows[1].Time+1800, rows[1].FreshUntil)
			assert.Equal(t, "operational", rows[1].HistoricalStatus())
		})
	}
}

func TestOfficialStatusReadFailurePG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedServicePG18DB(t)
	model.InitColumnNames()
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.Less(t, version, 190000)
	t.Logf("server_version_num=%d", version)
	var calls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/api/v2/components.json", r.URL.Path)
		_, _ = io.WriteString(w, `{"components":[{"name":"Codex API","status":"operational"},{"name":"Images","status":"degraded"}]}`)
	}))
	t.Cleanup(upstream.Close)
	local, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	cache := setupOfficialTest(t, true, func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.URL.Host = local.Host
		return upstream.Client().Transport.RoundTrip(clone)
	})
	ctx := t.Context()
	sources := console_setting.OfficialSources("")[:2]
	src := sources[0]
	require.NoError(t, SyncOfficialStatus(ctx, sources))
	require.EqualValues(t, 1, calls.Load())
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, diag := ReadOfficialStatus(canceled, src)
	require.NotEmpty(t, diag)
	rows, diag := ReadOfficialStatus(ctx, src)
	require.Empty(t, diag)
	require.NotEmpty(t, rows)
	cache.SetError("ERR unavailable")
	_, diag = ReadOfficialStatus(ctx, src)
	require.NotEmpty(t, diag)
	cache.SetError("")
	// A reader on a different instance has only the shared PG failure generation.
	officialWriteFailures = cachex.NewLRUCache[string, int64](16, officialRetention)
	old, diag := ReadOfficialStatus(ctx, src)
	require.NotEmpty(t, diag)
	assert.Equal(t, rows, old)
	_, diag = ReadOfficialStatus(ctx, sources[1])
	require.Empty(t, diag)
	assert.EqualValues(t, 1, calls.Load())
	require.NoError(t, SyncOfficialStatus(ctx, sources[:1]))
	_, diag = ReadOfficialStatus(ctx, src)
	require.Empty(t, diag)
	assert.EqualValues(t, 2, calls.Load())
}

func TestOfficialStatusRedisFailureRecovery(t *testing.T) {
	ctx := t.Context()
	var server *miniredis.Miniredis
	fail := true
	server = setupOfficialTest(t, true, func(*http.Request) (*http.Response, error) {
		if fail {
			server.SetError("ERR cache write unavailable")
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"components":[{"name":"Codex API","status":"operational"}]}`))}, nil
	})
	src := console_setting.OfficialSources("")[0]
	at := time.Now().Unix() - 301
	require.NoError(t, saveOfficialResult(ctx, src, at, OfficialSample{Time: at, Status: "operational"}, nil))
	err := syncOfficialSources(ctx, []console_setting.OfficialSource{src}, 5)
	require.ErrorIs(t, err, errOfficialCache)
	assert.ErrorContains(t, err, "503")
	server.SetError("")
	_, diagnostic := ReadOfficialStatus(ctx, src)
	assert.NotEmpty(t, diagnostic)
	// Another node has no process-local record of this write failure.
	officialWriteFailures = cachex.NewLRUCache[string, int64](16, officialRetention)
	rows, diagnostic := ReadOfficialStatus(ctx, src)
	assert.NotEmpty(t, diagnostic)
	require.Len(t, rows, 1)
	assert.Equal(t, at, rows[0].Time)
	// The outage prevented early lease release. Expire the lease as Redis would.
	server.FastForward(31 * time.Second)
	fail = false
	require.NoError(t, SyncOfficialStatus(ctx, []console_setting.OfficialSource{src}))
	rows, diagnostic = ReadOfficialStatus(ctx, src)
	assert.Empty(t, diagnostic)
	require.Len(t, rows, 2)
	assert.Equal(t, "operational", rows[1].Status)

	// A write failure before any shared marker has reached Redis must
	// still withdraw the previous verdict on the writer.
	server.SetError("ERR cache write unavailable")
	require.ErrorIs(t, saveOfficialResult(ctx, src, time.Now().Unix(), OfficialSample{}, context.DeadlineExceeded), errOfficialCache)
	server.SetError("")
	rows, diagnostic = ReadOfficialStatus(ctx, src)
	assert.NotEmpty(t, diagnostic)
	assert.Len(t, rows, 2)
	require.NoError(t, SyncOfficialStatus(ctx, []console_setting.OfficialSource{src}))
	_, diagnostic = ReadOfficialStatus(ctx, src)
	assert.Empty(t, diagnostic)

	key := officialHistoryKey(src)
	require.NoError(t, common.RDB.HDel(ctx, key, "error").Err())
	_, diagnostic = ReadOfficialStatus(ctx, src)
	assert.NotEmpty(t, diagnostic)
	require.NoError(t, common.RDB.Del(ctx, key).Err())
	_, diagnostic = ReadOfficialStatus(ctx, src)
	assert.NotEmpty(t, diagnostic)
}

func TestOfficialStatusLeaseFailure(t *testing.T) {
	t.Run("local", func(t *testing.T) { checkOfficialLeaseFailure(t, false) })
	t.Run("postgres18", func(t *testing.T) {
		t.Cleanup(model.InitColumnNames)
		db := openIsolatedServicePG18DB(t)
		model.InitColumnNames()
		var version int
		require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
		require.Less(t, version, 190000)
		t.Logf("server_version_num=%d", version)
		checkOfficialLeaseFailure(t, true)
	})
}

func checkOfficialLeaseFailure(t *testing.T, shared bool) {
	ctx := t.Context()
	var calls atomic.Int32
	cache := setupOfficialTest(t, true, func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"components":[{"name":"Codex API","status":"degraded"},{"name":"Responses","status":"operational"}]}`))}, nil
	})
	catalog := console_setting.OfficialSources("")
	fast, slow, sibling, unrelated := catalog[0], catalog[1], catalog[2], catalog[4]
	slow.IntervalMinutes = 15
	at := time.Now().Unix() - 301
	for _, src := range []console_setting.OfficialSource{fast, slow, sibling, unrelated} {
		require.NoError(t, saveOfficialResult(ctx, src, at, OfficialSample{Time: at, Status: "operational"}, nil))
	}
	// Reject writes before any shared Redis marker can be stored, but
	// continue to serve the old metadata and samples to every reader.
	cache.Server().SetPreHook(func(peer *server.Peer, cmd string, args ...string) bool {
		if cmd == "SET" {
			peer.WriteError("READONLY cannot write")
			return true
		}
		return false
	})
	require.ErrorIs(t, syncOfficialSources(ctx, []console_setting.OfficialSource{fast, slow}, 5), errOfficialCache)
	assert.Zero(t, calls.Load())
	writer := officialWriteFailures
	if shared {
		officialWriteFailures = cachex.NewLRUCache[string, int64](16, officialRetention)
	}
	rows, diagnostic := ReadOfficialStatus(ctx, fast)
	require.NotEmpty(t, diagnostic)
	assert.Equal(t, []OfficialSample{{Time: at, Status: "operational"}}, rows)
	for _, src := range []console_setting.OfficialSource{slow, unrelated} {
		_, diagnostic = ReadOfficialStatus(ctx, src)
		assert.Empty(t, diagnostic, src.ID)
	}
	cache.Server().SetPreHook(func(peer *server.Peer, cmd string, args ...string) bool {
		if cmd == "HGET" && args[0] == officialHistoryKey(slow) {
			peer.WriteError("ERR unavailable")
			return true
		}
		return false
	})
	require.ErrorIs(t, syncOfficialSources(ctx, []console_setting.OfficialSource{slow, sibling}, 5), errOfficialCache)
	assert.EqualValues(t, 1, calls.Load())
	rows, diagnostic = ReadOfficialStatus(ctx, sibling)
	require.Empty(t, diagnostic)
	require.Len(t, rows, 2)
	cache.Server().SetPreHook(nil)
	_, diagnostic = ReadOfficialStatus(ctx, slow)
	assert.NotEmpty(t, diagnostic)
	require.NoError(t, syncOfficialSources(ctx, []console_setting.OfficialSource{fast, slow}, 5))
	officialWriteFailures = writer
	_, diagnostic = ReadOfficialStatus(ctx, slow)
	assert.NotEmpty(t, diagnostic, "recovering one component cannot clear another failure")
	rows, diagnostic = ReadOfficialStatus(ctx, fast)
	require.Empty(t, diagnostic)
	require.Len(t, rows, 2)
	assert.Equal(t, "degraded", rows[1].Status)
	assert.EqualValues(t, 2, calls.Load())
}

func TestOfficialStatusConcurrentLease(t *testing.T) {
	ctx := t.Context()
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	cache := setupOfficialTest(t, true, func(*http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"components":[{"name":"Codex API","status":"operational"}]}`))}, nil
	})
	sources := console_setting.OfficialSources("")[:2]
	at := time.Now().Unix() - 301
	require.NoError(t, saveOfficialResult(ctx, sources[1], at, OfficialSample{Time: at, Status: "operational"}, nil))
	done := make(chan error, 1)
	go func() { done <- SyncOfficialStatus(ctx, sources[:1]) }()
	select {
	case err := <-done:
		t.Fatalf("first poll returned before HTTP: %v", err)
	case <-entered:
	}
	assert.NoError(t, syncOfficialSources(ctx, sources[1:], 5))
	assert.ErrorContains(t, SyncOfficialStatus(ctx, sources[1:]), "already in progress")
	// A different node's failed lease attempt happens after the first
	// request began. The older response must not clear the failure.
	cache.SetError("ERR cache write unavailable")
	assert.ErrorIs(t, SyncOfficialStatus(ctx, sources[:1]), errOfficialCache)
	cache.SetError("")
	close(release)
	require.NoError(t, <-done)
	_, diagnostic := ReadOfficialStatus(ctx, sources[1])
	assert.Empty(t, diagnostic)
	_, diagnostic = ReadOfficialStatus(ctx, sources[0])
	assert.NotEmpty(t, diagnostic)
	require.NoError(t, SyncOfficialStatus(ctx, sources[:1]))
	_, diagnostic = ReadOfficialStatus(ctx, sources[0])
	assert.Empty(t, diagnostic)
	require.NoError(t, syncOfficialSources(ctx, sources[:1], 5))
	assert.EqualValues(t, 2, calls.Load())
}

func TestOfficialStatusIndependentComponents(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	setupOfficialTest(t, true, func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"components":[{"name":"Images","status":"major_outage"},{"name":"Responses","status":"operational"}]}`))}, nil
	})
	sources := console_setting.OfficialSources("")[:3]
	sources[1].URL = strings.Replace(sources[1].URL, "status.openai.com", "STATUS.OPENAI.COM", 1)
	require.NoError(t, common.RDB.HSet(ctx, officialHistoryKey(sources[0]), "attempt", "invalid").Err())
	err := syncOfficialSources(ctx, sources, 5)
	require.ErrorIs(t, err, errOfficialCache)
	assert.ErrorContains(t, err, sources[0].ID)
	assert.EqualValues(t, 1, calls.Load())
	for i, want := range []string{"major_outage", "operational"} {
		rows, diagnostic := ReadOfficialStatus(ctx, console_setting.OfficialSources("")[i+1])
		require.Empty(t, diagnostic)
		require.Len(t, rows, 1)
		assert.Equal(t, want, rows[0].Status)
	}
}

func TestOfficialStatusUnconfirmedRegion(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	setupOfficialTest(t, false, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`<rss><channel><item><title>Azure OpenAI outage (East US)</title></item></channel></rss>`))}, nil
	})
	template := console_setting.OfficialSource{ID: "azure-openai", Name: "Azure", Platform: "azure", Format: "rss", Component: "Azure OpenAI", Region: " ", URL: "https://azure.status.microsoft/en-us/status/feed/", Enabled: true}
	now := time.Now().Unix()
	require.NoError(t, saveOfficialResult(ctx, template, now, OfficialSample{Time: now, Status: "operational"}, nil))
	rows, _ := ReadOfficialStatus(ctx, template)
	assert.Empty(t, rows)
	_, err := TestOfficialStatus(ctx, template)
	require.ErrorContains(t, err, "region")
	require.ErrorContains(t, SyncOfficialStatus(ctx, []console_setting.OfficialSource{template}), "region")
	assert.Zero(t, calls.Load())
	confirmed := template
	confirmed.ID, confirmed.Region = "azure-east", "East US"
	require.NoError(t, SyncOfficialStatus(ctx, []console_setting.OfficialSource{template, confirmed}))
	assert.EqualValues(t, 1, calls.Load())
	rows, diag := ReadOfficialStatus(ctx, confirmed)
	assert.Empty(t, diag)
	require.Len(t, rows, 1)
	assert.Equal(t, "major_outage", rows[0].Status)
}

func TestOfficialStatusScheduledBindings(t *testing.T) {
	var calls atomic.Int32
	setupOfficialTest(t, false, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		assert.Equal(t, "status.openai.com", req.URL.Host)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"components":[{"name":"Codex API","status":"operational"},{"name":"Images","status":"partial_outage"}]}`))}, nil
	})
	sources := console_setting.OfficialSources("")
	var images, codex console_setting.OfficialSource
	for i, s := range sources {
		switch s.ID {
		case "openai-images":
			images = s
		case "codex-api":
			codex = s
		case "claude-code":
			sources[i].Enabled = false
		}
	}
	require.NotEmpty(t, images.ID)
	require.NotEmpty(t, codex.ID)
	custom := codex
	custom.ID, custom.URL = "custom", "https://status.openai.com/custom"
	sources = append(sources, custom)
	raw, err := common.Marshal(sources)
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"console_setting.official_status_sources":          string(raw),
		"console_setting.official_status_interval_minutes": "5",
		"console_setting.uptime_kuma_groups": `[
			{"groupId":"a","monitorMode":"official","sourceId":"codex-api"},
			{"groupId":"b","monitorMode":"hybrid","sourceId":"openai-images"},
			{"groupId":"c","monitorMode":"hybrid","sourceId":"claude-api","enabled":false},
			{"groupId":"d","monitorMode":"active","sourceId":"moonshot-api"},
			{"groupId":"e","monitorMode":"traffic","sourceId":"deepseek-api"},
			{"groupId":"f","monitorMode":"official","sourceId":"claude-code"}]`,
	}))
	runOfficialStatusTask(t.Context())
	runOfficialStatusTask(t.Context())
	assert.EqualValues(t, 1, calls.Load())
	for _, source := range []console_setting.OfficialSource{codex, images} {
		samples, diagnostic := ReadOfficialStatus(t.Context(), source)
		assert.Empty(t, diagnostic)
		assert.Len(t, samples, 1)
	}
	images.IntervalMinutes, images.Name, images.StatusMap = 1, "Image service", map[string]string{}
	original, _ := ReadOfficialStatus(t.Context(), images)
	assert.Len(t, original, 1, "editing the display label and interval keeps existing history")
	// Reusing a preset ID for a different product must not auto-bind legacy groups.
	images.ID = codex.ID
	raw, err = common.Marshal([]console_setting.OfficialSource{images})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"console_setting.official_status_sources": string(raw),
		"console_setting.uptime_kuma_groups":      `[{"groupId":"legacy","categoryName":"Codex-GPT-2","probeModel":"gpt-4o"}]`,
	}))
	runOfficialStatusTask(t.Context())
	assert.EqualValues(t, 1, calls.Load())
	// New sources on the same URL have independent due times.
	images.ID, codex.ID = "fast", "slow"
	at := time.Now().Unix() - 120
	for _, source := range []console_setting.OfficialSource{images, codex} {
		require.NoError(t, saveOfficialResult(t.Context(), source, at, OfficialSample{Time: at, Status: "degraded"}, nil))
	}
	require.NoError(t, syncOfficialSources(t.Context(), []console_setting.OfficialSource{images, codex}, 5))
	assert.EqualValues(t, 2, calls.Load())
	fast, _ := ReadOfficialStatus(t.Context(), images)
	slow, _ := ReadOfficialStatus(t.Context(), codex)
	require.Len(t, fast, 2)
	assert.Equal(t, "partial_outage", fast[1].Status)
	assert.Equal(t, []OfficialSample{{Time: at, Status: "degraded"}}, slow)
}

func TestOfficialStatusOutboundLimits(t *testing.T) {
	var calls atomic.Int32
	setupOfficialTest(t, false, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch req.URL.Path {
		case "/redirect":
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://example.org/other"}}, Body: http.NoBody}, nil
		case "/incidents.json":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", 4<<20) + "[]"))}, nil
		default:
			return nil, context.DeadlineExceeded
		}
	})
	source := console_setting.OfficialSource{ID: "cloud", Name: "API", Platform: "gemini", Format: "cloud", Component: "Gemini", Region: "us-central1", URL: "http://status.cloud.google.com/"}
	_, err := TestOfficialStatus(t.Context(), source)
	require.Error(t, err)
	assert.Zero(t, calls.Load())
	source.URL = "https://status.cloud.google.com/redirect"
	_, err = TestOfficialStatus(t.Context(), source)
	require.ErrorContains(t, err, "302")
	assert.EqualValues(t, 1, calls.Load())
	source.URL = "https://status.cloud.google.com/incidents.json"
	sample, err := TestOfficialStatus(t.Context(), source)
	require.NoError(t, err)
	assert.Equal(t, "unknown", sample.Status)
	source.Format, source.Region = "statuspage", ""
	_, err = TestOfficialStatus(t.Context(), source)
	require.ErrorContains(t, err, "too large")
	source.URL = "https://status.cloud.google.com/timeout?lang=en"
	_, err = TestOfficialStatus(t.Context(), source)
	require.ErrorContains(t, err, "timed out")
	assert.NotContains(t, err.Error(), source.URL)
}
