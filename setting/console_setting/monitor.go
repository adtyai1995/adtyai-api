package console_setting

import (
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// Status sources describe public vendor services, never inference endpoints.
type OfficialSource struct {
	ID              string            `json:"id"`
	Platform        string            `json:"platform"`
	Name            string            `json:"name"`
	URL             string            `json:"url"`
	PageURL         string            `json:"pageUrl"`
	Format          string            `json:"format"`
	Component       string            `json:"component"`
	Region          string            `json:"region"`
	StatusPath      string            `json:"statusPath"`
	UptimePath      string            `json:"uptimePath"`
	UptimePeriod    string            `json:"uptimePeriod"`
	StatusMap       map[string]string `json:"statusMap"`
	IntervalMinutes int               `json:"intervalMinutes"`
	Enabled         bool              `json:"enabled"`
}

// OfficialURLKey preserves the case-sensitive path and query of an approved feed.
func OfficialURLKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return u.String()
}

// A catalog ID remains editable. Never infer a product from an ID alone.
func (s OfficialSource) MatchesPreset() bool {
	for _, preset := range builtInOfficialSources() {
		if preset.ID == s.ID {
			return s.Platform == preset.Platform && s.Format == preset.Format && s.Component == preset.Component && OfficialURLKey(s.URL) == preset.URL
		}
	}
	return false
}

// RequiresRegion describes the binding policy, independent of the current
// Region value. The catalog may contain unbound, regionless templates.
func (s OfficialSource) RequiresRegion() bool {
	switch s.Format {
	case "cloud":
		return true
	case "rss":
		if s.Platform == "azure" || s.Platform == "vertex" || s.ID == "azure-openai" || s.ID == "vertex-gemini" {
			return true
		}
		// Cloning a provider-wide feed under another ID must not widen its scope.
		u, err := url.Parse(s.URL)
		return err == nil && slices.Contains([]string{"azure.status.microsoft", "azurestatuscdn.azureedge.net", "status.cloud.google.com"}, strings.ToLower(u.Hostname()))
	default:
		return false
	}
}

// FeedRegion is the scope guaranteed by a regional feed URL. Older
// Bedrock catalogs recorded that region only in the URL and display name.
func (s OfficialSource) FeedRegion() string {
	if s.Format != "rss" {
		return ""
	}
	path, _, _ := strings.Cut(OfficialURLKey(s.URL), "?")
	region, ok := strings.CutPrefix(path, "https://status.aws.amazon.com/rss/bedrock-")
	if !ok {
		return ""
	}
	region, ok = strings.CutSuffix(region, ".rss")
	if !ok || !monitorSlug.MatchString(region) {
		return ""
	}
	return region
}

var monitorSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var monitorPath = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*$`)

func OfficialHosts() []string {
	hosts := []string{"status.openai.com", "status.claude.com", "status.anthropic.com", "status.deepseek.com", "status.moonshot.cn", "status.x.ai", "status.cloud.google.com", "azure.status.microsoft", "azurestatuscdn.azureedge.net", "health.aws.amazon.com", "status.aws.amazon.com", "status.minimax.cn", "status.minimax.io", "status.aliyun.com"}
	for _, host := range strings.Split(os.Getenv("ADTY_OFFICIAL_STATUS_HOSTS"), ",") {
		host = strings.ToLower(strings.TrimSpace(host))
		if host != "" && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func ValidateOfficialSource(s OfficialSource) error {
	if !monitorSlug.MatchString(s.ID) || !monitorSlug.MatchString(s.Platform) || strings.TrimSpace(s.Name) == "" || len(s.Name) > 160 || len(s.Component) > 200 || len(s.Region) > 100 || s.IntervalMinutes < 0 || s.IntervalMinutes > 60 {
		return common.NewMessage("Invalid official status source")
	}
	for i, raw := range []string{s.URL, s.PageURL} {
		if i == 1 && raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 1024 || u.Scheme != "https" || u.User != nil || u.Host != u.Hostname() || u.Fragment != "" || !slices.Contains(OfficialHosts(), strings.ToLower(u.Hostname())) {
			return common.NewMessage("Use an approved HTTPS status host")
		}
	}
	if (s.Format == "statuspage" || s.Format == "json") && s.Region != "" {
		return common.NewMessage("Only RSS and cloud incident sources support a region")
	}
	switch s.Format {
	case "statuspage", "cloud":
		if strings.TrimSpace(s.Component) == "" {
			return common.NewMessage("Select a service component")
		}
	case "json":
		if !monitorPath.MatchString(s.StatusPath) || len(s.StatusPath) > 200 || len(s.StatusMap) > 50 || (s.UptimePath != "" && (!monitorPath.MatchString(s.UptimePath) || strings.TrimSpace(s.UptimePeriod) == "" || len(s.UptimePeriod) > 64)) {
			return common.NewMessage("Invalid status field or uptime period")
		}
		for _, v := range s.StatusMap {
			switch v {
			case "operational", "degraded", "partial_outage", "major_outage", "maintenance", "unknown":
			default:
				return common.NewMessage("Invalid service status mapping")
			}
		}
	case "rss":
		region := s.FeedRegion()
		if (s.RequiresRegion() || region != "") && strings.TrimSpace(s.Component) == "" {
			return common.NewMessage("Select a service component")
		}
		if region != "" && strings.TrimSpace(s.Region) != "" && !strings.EqualFold(strings.TrimSpace(s.Region), region) {
			return common.NewMessage("Invalid official status source")
		}
	default:
		return common.NewMessage("Unknown status source format")
	}
	return nil
}

// Empty means the installation has never customized its catalog. An explicit [] stays empty.
func OfficialSources(raw string) []OfficialSource {
	if raw == "" {
		return builtInOfficialSources()
	}
	var sources []OfficialSource
	if common.UnmarshalJsonStr(raw, &sources) != nil {
		return nil
	}
	for i := range sources {
		if strings.TrimSpace(sources[i].Region) == "" {
			sources[i].Region = sources[i].FeedRegion()
		}
	}
	return sources
}

func builtInOfficialSources() []OfficialSource {
	var sources []OfficialSource
	add := func(id, platform, host, endpoint, format, component string) {
		page := "https://" + host + "/"
		sources = append(sources, OfficialSource{ID: id, Platform: platform, Name: component, PageURL: page, URL: page + endpoint, Format: format, Component: component, Enabled: true})
	}
	for _, entry := range [][2]string{{"codex-api", "Codex API"}, {"openai-images", "Images"}, {"openai-responses", "Responses"}, {"openai-chat", "Chat Completions"}} {
		add(entry[0], "openai", "status.openai.com", "api/v2/components.json", "statuspage", entry[1])
	}
	add("claude-code", "anthropic", "status.claude.com", "api/v2/summary.json", "statuspage", "Claude Code")
	add("claude-api", "anthropic", "status.claude.com", "api/v2/summary.json", "statuspage", "Claude API (api.anthropic.com)")
	add("kimi-code", "moonshot", "status.moonshot.cn", "api/v2/summary.json", "statuspage", "Kimi Code")
	add("moonshot-api", "moonshot", "status.moonshot.cn", "api/v2/summary.json", "statuspage", "Open API")
	add("vertex-gemini", "gemini", "status.cloud.google.com", "incidents.json", "cloud", "Gemini on Agent Platform")
	add("deepseek-api", "deepseek", "status.deepseek.com", "feed.rss?lang=en", "rss", "DeepSeek")
	add("azure-openai", "azure", "azure.status.microsoft", "en-us/status/feed/", "rss", "Azure OpenAI")
	add("bedrock-us-east-1", "aws", "status.aws.amazon.com", "rss/bedrock-us-east-1.rss", "rss", "Amazon Bedrock")
	sources[len(sources)-1].Region = "us-east-1"
	sources[len(sources)-1].Name = "Amazon Bedrock (us-east-1)"
	sources[len(sources)-1].PageURL = "https://health.aws.amazon.com/health/status"
	return sources
}

func ValidateMonitorOption(key, value string) error {
	var lo, hi int
	switch key {
	case "console_setting.official_status_sources":
		sources := OfficialSources(value)
		if value == "" || sources == nil || len(sources) > 150 || len(value) > 512*1024 {
			return common.NewMessage("Invalid official status catalog")
		}
		seen := make(map[string]bool)
		for _, source := range sources {
			if seen[source.ID] {
				return common.NewMessage("Duplicate official status source ID")
			}
			seen[source.ID] = true
			if err := ValidateOfficialSource(source); err != nil {
				return err
			}
		}
		return nil
	case "console_setting.active_probe_enabled", "console_setting.traffic_enabled", "console_setting.official_status_enabled":
		if value != "true" && value != "false" {
			return common.NewMessage("Invalid monitoring switch")
		}
		return nil
	case "console_setting.status_min_samples":
		lo, hi = 1, 1000000
	case "console_setting.status_failure_threshold":
		lo, hi = 1, 18
	case "console_setting.status_recovery_threshold":
		lo, hi = 1, 20
	case "console_setting.official_status_interval_minutes":
		lo, hi = 1, 60
	case "console_setting.status_stale_minutes":
		lo, hi = 5, 360
	default:
		return nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < lo || n > hi {
		return common.NewMessage("Monitoring setting is outside the allowed range")
	}
	return nil
}

func validateMonitorGroup(g map[string]any) error {
	mode, ok := g["monitorMode"].(string)
	if (!ok && g["monitorMode"] != nil) || !slices.Contains([]string{"", "active", "official", "hybrid", "traffic"}, mode) {
		return common.NewMessage("Invalid monitoring mode")
	}
	scope, ok := g["trafficScope"].(string)
	if (!ok && g["trafficScope"] != nil) || (scope != "" && scope != "group" && scope != "model") {
		return common.NewMessage("Invalid traffic scope")
	}
	id, ok := g["sourceId"].(string)
	if (!ok && g["sourceId"] != nil) || ((mode == "hybrid" || mode == "official" || id != "") && !monitorSlug.MatchString(id)) {
		return common.NewMessage("Select an official status source")
	}
	return nil
}

// Legacy configuration is interpreted without rewriting the operator's stored JSON.
// Only unambiguous line names get official bindings. No legacy setting opts into paid probes.
func normalizeMonitorGroup(g *UptimeKumaGroup, presets map[string]bool) {
	if g.TrafficScope == "" {
		g.TrafficScope = "model"
		if g.MonitorMode == "" && g.EffectiveProbeModel() == "" {
			g.TrafficScope = "group"
		}
	}
	if g.MonitorMode != "" {
		return
	}
	// The legacy group has no record of its deployment region. Keep the
	// product suggestion for the editor, and wait for an explicit binding.
	if id := SuggestedSource(g.CategoryName, g.GroupID); presets[id] {
		g.MonitorMode, g.SourceID = "hybrid", id
	} else {
		g.MonitorMode, g.SourceID = "traffic", ""
	}
}

// SuggestedSource only proposes a product for an unambiguous line name. Do
// not infer region, subscription type or provider from a model name alone.
func SuggestedSource(names ...string) string {
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if dash := strings.LastIndexByte(key, '-'); dash > 0 {
			if _, err := strconv.ParseUint(key[dash+1:], 10, 32); err == nil {
				key = key[:dash]
			}
		}
		switch key {
		case "codex-gpt":
			return "codex-api"
		case "gpt-image":
			return "openai-images"
		case "claude-code":
			return "claude-code"
		case "deepseek":
			return "deepseek-api"
		case "vertex-gemini":
			return "vertex-gemini"
		case "azure-gpt":
			return "azure-openai"
		case "kimi-code":
			return "kimi-code"
		}
	}
	return ""
}
