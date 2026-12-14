package service

import (
	"encoding/xml"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/tidwall/gjson"
)

// Parse each representation once even when several components share one URL.
type officialDocument struct {
	body       []byte
	components []officialComponent
	incidents  []officialIncident
	feed       *officialFeed
}

type officialComponent struct {
	ID, Name, Status string
}

func (d *officialDocument) sample(source console_setting.OfficialSource, now int64) (OfficialSample, error) {
	sample := OfficialSample{Time: now, Status: "unknown"}
	var raw string
	switch source.Format {
	case "statuspage":
		if d.components == nil {
			var page struct{ Components []officialComponent }
			if common.Unmarshal(d.body, &page) != nil || page.Components == nil {
				return OfficialSample{}, errors.New("Invalid Statuspage response")
			}
			d.components = page.Components
		}
		component := strings.TrimSpace(source.Component)
		matches := 0
		for _, c := range d.components {
			if c.ID == component {
				matches, raw = 1, c.Status
				break
			}
			if strings.EqualFold(strings.TrimSpace(c.Name), component) {
				matches++
				raw = c.Status
			}
		}
		if matches != 1 {
			return OfficialSample{}, errors.New("Expected one matching official status component")
		}
	case "json":
		if !common.Valid(d.body) {
			return OfficialSample{}, errors.New("Invalid official status JSON")
		}
		// ValidateOfficialSource permits only dotted keys and array indices.
		state := gjson.GetBytes(d.body, source.StatusPath)
		if state.Type == gjson.Null || state.Type == gjson.JSON {
			return OfficialSample{}, errors.New("Missing or invalid official status field")
		}
		raw = strings.TrimSpace(state.String())
		if mapped, ok := source.StatusMap[raw]; ok {
			raw = mapped
		}
		if source.UptimePath != "" {
			ratio := gjson.GetBytes(d.body, source.UptimePath)
			if ratio.Type != gjson.Number || ratio.Num < 0 || ratio.Num > 1 {
				return OfficialSample{}, errors.New("Official uptime must be a number between 0 and 1")
			}
			sample.Uptime = new(ratio.Num)
		}
	case "rss":
		if d.feed == nil {
			var feed officialFeed
			if xml.Unmarshal(d.body, &feed) != nil || (feed.XMLName.Local != "feed" && (feed.XMLName.Local != "rss" || feed.Channel == nil)) {
				return OfficialSample{}, errors.New("Invalid RSS or Atom status feed")
			}
			d.feed = &feed
		}
		return d.feed.sample(source, now), nil
	case "cloud":
		if d.incidents == nil {
			var incidents []officialIncident
			if common.Unmarshal(d.body, &incidents) != nil || incidents == nil {
				return OfficialSample{}, errors.New("Invalid cloud incident response")
			}
			d.incidents = incidents
		}
		return cloudIncidentSample(d.incidents, source, now), nil
	default:
		return OfficialSample{}, errors.New("Unknown status source format")
	}
	switch status := strings.ToLower(strings.TrimSpace(raw)); status {
	case "operational", "degraded", "partial_outage", "major_outage", "maintenance", "unknown":
		sample.Status = status
	case "degraded_performance":
		sample.Status = "degraded"
	case "under_maintenance":
		sample.Status = "maintenance"
	default:
		return OfficialSample{}, errors.New("Unrecognized official service status")
	}
	return sample, nil
}

type officialCloudTarget struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	CurrentTitle string `json:"current_title"`
}

func matchesCloudTarget(targets []officialCloudTarget, name string) bool {
	return slices.ContainsFunc(targets, func(target officialCloudTarget) bool {
		return target.ID == name || strings.EqualFold(target.Title, name) || strings.EqualFold(target.CurrentTitle, name)
	})
}

type officialIncident struct {
	Begin       string                `json:"begin"`
	End         string                `json:"end"`
	ServiceName string                `json:"service_name"`
	Products    []officialCloudTarget `json:"affected_products"`
	Regions     []officialCloudTarget `json:"currently_affected_locations"`
	Impact      string                `json:"status_impact"`
	Latest      struct {
		When    string                `json:"when"`
		Status  string                `json:"status"`
		Regions []officialCloudTarget `json:"affected_locations"`
	} `json:"most_recent_update"`
}

// Explicit bounds describe a half-open interval. An invalid timestamp cannot
// establish a current incident. Undated updates may still describe a live one.
func officialEventWindow(begin, end string, now int64) (int64, bool) {
	if begin != "" {
		start, err := time.Parse(time.RFC3339, begin)
		if err != nil || start.After(time.Unix(now, 0)) {
			return 0, false
		}
	}
	if end == "" {
		return 0, true
	}
	stop, err := time.Parse(time.RFC3339, end)
	return stop.Unix(), err == nil && stop.Unix() > now
}

// OfficialStatusSeverity orders current incidents and historical peaks alike.
// Unknown, stale and missing readings have no impact.
func OfficialStatusSeverity(status string) int {
	switch status {
	case "major_outage":
		return 5
	case "partial_outage":
		return 4
	case "maintenance":
		return 3
	case "degraded":
		return 2
	case "operational":
		return 1
	default:
		return 0
	}
}

// Each severity remains supported until the last matching incident ends.
// A zero deadline outlasts every dated incident of the same severity.
type officialImpacts map[string]int64

func (impacts officialImpacts) include(status string, until int64) {
	if prev, ok := impacts[status]; !ok || prev != 0 && (until == 0 || until > prev) {
		impacts[status] = until
	}
}

func (impacts officialImpacts) current(now int64) (string, int64) {
	status := "unknown"
	for candidate, until := range impacts {
		if (until == 0 || now < until) && OfficialStatusSeverity(candidate) > OfficialStatusSeverity(status) {
			status = candidate
		}
	}
	return status, impacts[status]
}

func (impacts officialImpacts) sample(now int64) OfficialSample {
	status, until := impacts.current(now)
	sample := OfficialSample{Time: now, Status: status, ValidUntil: until}
	if until != 0 && len(impacts) > 1 {
		sample.Impacts = impacts
	}
	return sample
}

func cloudIncidentSample(incidents []officialIncident, source console_setting.OfficialSource, now int64) OfficialSample {
	impacts := make(officialImpacts)
	component, region := strings.TrimSpace(source.Component), strings.TrimSpace(source.Region)
	if component == "" || region == "" {
		return impacts.sample(now)
	}
	for _, incident := range incidents {
		if !matchesCloudTarget(incident.Products, component) && (len(incident.Products) != 0 || !strings.EqualFold(incident.ServiceName, component)) {
			continue
		}
		until, active := officialEventWindow(incident.Begin, incident.End, now)
		if !active {
			continue
		}
		if _, current := officialEventWindow(incident.Latest.When, "", now); !current {
			continue
		}
		// An explicit empty current list supersedes earlier affected locations.
		regions := incident.Regions
		if regions == nil {
			regions = incident.Latest.Regions
		}
		if !matchesCloudTarget(regions, region) {
			continue
		}
		impact := incident.Latest.Status
		if impact == "" {
			impact = incident.Impact
		}
		switch impact {
		case "SERVICE_OUTAGE":
			impacts.include("major_outage", until)
		case "SERVICE_DISRUPTION":
			impacts.include("partial_outage", until)
		case "SERVICE_DEGRADED":
			impacts.include("degraded", until)
		}
	}
	return impacts.sample(now)
}
