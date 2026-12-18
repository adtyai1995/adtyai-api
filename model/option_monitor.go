package model

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"gorm.io/gorm"
)

const (
	monitorSourcesKey = "console_setting.official_status_sources"
	monitorGroupsKey  = "console_setting.uptime_kuma_groups"
	monitorVersionKey = "adty_monitor_version_lock"
)

var ErrMonitorConflict = common.NewMessage("Monitoring settings changed. Reload to review the latest settings.")
var monitorOptionMutex sync.Mutex

var monitorDefaults = func() map[string]string {
	defaults, err := config.ConfigToMap(console_setting.DefaultConsoleSetting())
	if err != nil {
		panic(err)
	}
	values := make(map[string]string)
	for _, field := range []string{
		"uptime_kuma_enabled", "active_probe_enabled", "traffic_enabled", "official_status_enabled",
		"model_probe_interval_minutes", "image_probe_interval_minutes", "model_probe_timeout_seconds",
		"status_stale_minutes", "status_min_samples", "status_failure_threshold", "status_recovery_threshold",
		"official_status_interval_minutes", "official_status_sources", "uptime_kuma_groups",
	} {
		values["console_setting."+field] = defaults[field]
	}
	return values
}()

func isMonitorOption(key string) bool {
	_, ok := monitorDefaults[key]
	return ok || key == monitorVersionKey
}

type MonitorOptions struct {
	routes        map[string]AdtyProbeRoute
	configVersion string
	Version       string                            `json:"version"`
	Values        map[string]string                 `json:"values"`
	Groups        []console_setting.UptimeKumaGroup `json:"groups"`
	Sources       []console_setting.OfficialSource  `json:"sources"`
}

// Include effective defaults and legacy interpretations in the version. The
// private row also distinguishes two revisions that happen to have equal values.
func monitorConfig(values map[string]string, revision string) (MonitorOptions, error) {
	snapshot := MonitorOptions{
		Version: revision,
		Values:  values,
		Groups:  console_setting.ParseMonitorGroups(values[monitorGroupsKey], values[monitorSourcesKey]),
		Sources: console_setting.OfficialSources(values[monitorSourcesKey]),
	}
	raw, err := common.Marshal(snapshot)
	if err != nil {
		return MonitorOptions{}, err
	}
	snapshot.configVersion = fmt.Sprintf("%x", sha256.Sum256(raw))
	return snapshot, nil
}

func (snapshot MonitorOptions) applyProbeRoutes(routes map[string]AdtyProbeRoute) (MonitorOptions, error) {
	snapshot.routes = routes
	versions := make(map[string]string, len(routes))
	for id, route := range routes {
		versions[id] = route.Revision
	}
	// Only the opaque version crosses the API boundary. Channel credentials
	// and the internal route list must never be returned in the snapshot.
	raw, err := common.Marshal([]any{snapshot.configVersion, versions})
	if err != nil {
		return MonitorOptions{}, err
	}
	snapshot.Version = fmt.Sprintf("%x", sha256.Sum256(raw))
	return snapshot, nil
}

func (snapshot MonitorOptions) withProbeRoutes(db *gorm.DB, lockRoutes bool) (MonitorOptions, error) {
	routes, err := adtyProbeRoutes(db, snapshot.Groups, lockRoutes)
	if err != nil {
		return MonitorOptions{}, err
	}
	return snapshot.applyProbeRoutes(routes)
}

// ProbeConfigVersion fences all settings. After a batch is confirmed, a
// channel edit invalidates only the affected member's independent revision.
func (s MonitorOptions) ProbeConfigVersion() string { return s.configVersion }

func (s MonitorOptions) ProbeRoute(groupID string) (AdtyProbeRoute, bool) {
	route, ok := s.routes[groupID]
	return route, ok
}

func ReadMonitorOptions(db *gorm.DB) (MonitorOptions, error) {
	snapshot, err := readMonitorConfig(db)
	if err != nil {
		return MonitorOptions{}, err
	}
	return snapshot.withProbeRoutes(db, false)
}

func readMonitorConfig(db *gorm.DB) (MonitorOptions, error) {
	var rows []Option
	keys := append(slices.Collect(maps.Keys(monitorDefaults)), monitorVersionKey)
	if err := db.Where(map[string]any{"key": keys}).Find(&rows).Error; err != nil {
		return MonitorOptions{}, err
	}
	values := maps.Clone(monitorDefaults)
	var revision string
	for _, row := range rows {
		if row.Key == monitorVersionKey {
			revision = row.Value
		} else {
			values[row.Key] = row.Value
		}
	}
	return monitorConfig(values, revision)
}

func validateMonitorValue(key, value string) error {
	if _, ok := monitorDefaults[key]; !ok || value == "" {
		return common.NewMessage("Invalid parameters")
	}
	if len(value) > 2<<20 {
		return common.NewMessage("Option value exceeds maximum allowed size")
	}
	switch key {
	case "console_setting.uptime_kuma_enabled":
		if value != "true" && value != "false" {
			return common.NewMessage("Invalid monitoring switch")
		}
	case monitorGroupsKey:
		// The Option hook validates the full schema and model assignments on write.
		if !strings.HasPrefix(strings.TrimSpace(value), "[") {
			return common.NewMessage("Invalid parameters")
		}
	case "console_setting.model_probe_interval_minutes", "console_setting.image_probe_interval_minutes", "console_setting.model_probe_timeout_seconds":
		if strings.TrimSpace(value) != value {
			return common.NewMessage("Invalid parameters")
		}
		return console_setting.ValidateConsoleSettings(value, key)
	}
	return console_setting.ValidateMonitorOption(key, value)
}

type MonitorAudit func(before, after MonitorOptions) AuditLog

// The anchor serializes all nodes, including the first write when none of the
// optional rows exist yet. Always take a fresh SQL snapshot after waiting.
func saveMonitorOptionsTx(tx *gorm.DB, expected string, changes map[string]string, audit MonitorAudit) (MonitorOptions, error) {
	if len(changes) == 0 {
		return MonitorOptions{}, common.NewMessage("Invalid parameters")
	}
	// Canonical lock order: options (key ASC) -> adty_groups (id ASC) -> channels (id ASC) -> abilities.
	// Seed and lock monitorVersionKey first ("adty_monitor_version_lock" < "console_setting.*"),
	// then lock any existing known monitor option rows from changes without seeding empty rows.
	if err := preLockOptionKeysTx(tx, []string{monitorVersionKey}); err != nil {
		return MonitorOptions{}, err
	}
	extraOptionKeys := make([]string, 0, len(changes))
	for key := range changes {
		if _, ok := monitorDefaults[key]; ok {
			extraOptionKeys = append(extraOptionKeys, key)
		}
	}
	if len(extraOptionKeys) > 0 {
		slices.Sort(extraOptionKeys)
		extraOptionKeys = slices.Compact(extraOptionKeys)
		if _, err := lockOptionRowsTx(tx, extraOptionKeys); err != nil {
			return MonitorOptions{}, err
		}
	}
	before, err := readMonitorConfig(tx)
	if err != nil {
		return MonitorOptions{}, err
	}
	// Speculatively build candidate after config in memory so before and after
	// probe targets are locked in ONE canonical pass (avoiding a second FOR SHARE
	// pass over adty_groups/channels/abilities that could deadlock with group writes).
	values := maps.Clone(before.Values)
	var candidate console_setting.ConsoleSetting
	var afterCandidate MonitorOptions
	var validationErr error
	revision := common.GetUUID()
	for key, value := range changes {
		if err := validateMonitorValue(key, value); err != nil {
			validationErr = err
			break
		}
		values[key] = value
	}
	if validationErr == nil {
		// Check all fields with the runtime decoder before committing. A bad
		// inherited SQL row must not turn a committed save into a publication error.
		if err := config.UpdateConfigFromMap(&candidate, monitorFields(values)); err != nil {
			validationErr = common.NewMessage("Invalid parameters")
		} else if parsed, err := monitorConfig(values, revision); err != nil {
			validationErr = err
		} else {
			afterCandidate = parsed
		}
	}
	unionTargets := collectAdtyProbeTargets(before.Groups)
	if validationErr == nil {
		unionTargets = append(unionTargets, collectAdtyProbeTargets(afterCandidate.Groups)...)
	}
	allRoutes, err := adtyProbeRoutesByTarget(tx, unionTargets, true)
	if err != nil {
		return MonitorOptions{}, err
	}
	before, err = before.applyProbeRoutes(projectAdtyProbeRoutes(before.Groups, allRoutes))
	if err != nil {
		return MonitorOptions{}, err
	}
	if expected != before.Version {
		return MonitorOptions{}, ErrMonitorConflict
	}
	if validationErr != nil {
		return MonitorOptions{}, validationErr
	}
	after, err := afterCandidate.applyProbeRoutes(projectAdtyProbeRoutes(afterCandidate.Groups, allRoutes))
	if err != nil {
		return MonitorOptions{}, err
	}
	_, groupsChanged := changes[monitorGroupsKey]
	_, sourcesChanged := changes[monitorSourcesKey]
	// A channel edit can invalidate a previously saved target. Check the merged
	// configuration for every activation or cadence edit, even when paid probes
	// are off. A switch-only stop must always work, including during an outage.
	checkTargets := false
	if sourcesChanged {
		previous := make(map[string]console_setting.OfficialSource, len(before.Sources))
		for _, src := range before.Sources {
			previous[src.ID] = src
		}
		for _, src := range after.Sources {
			old := previous[src.ID]
			if (src.Enabled && !old.Enabled) || src.IntervalMinutes != old.IntervalMinutes {
				checkTargets = true
				break
			}
		}
	}
	for key, value := range changes {
		switch key {
		case "console_setting.uptime_kuma_enabled", "console_setting.active_probe_enabled",
			"console_setting.traffic_enabled", "console_setting.official_status_enabled":
			checkTargets = checkTargets || value == "true" && value != before.Values[key]
		case "console_setting.model_probe_interval_minutes", "console_setting.image_probe_interval_minutes",
			"console_setting.official_status_interval_minutes":
			checkTargets = checkTargets || value != before.Values[key]
		}
	}
	if !groupsChanged && checkTargets && candidate.UptimeKumaGroups != "" {
		if err := validateAdtyProbeModelAssignments(tx, candidate.UptimeKumaGroups); err != nil {
			return MonitorOptions{}, err
		}
	}
	if groupsChanged || sourcesChanged || checkTargets {
		if err := validateMonitorReferences(before, after); err != nil {
			return MonitorOptions{}, err
		}
	}
	writes := maps.Clone(changes)
	writes[monitorVersionKey] = revision
	if err := saveValidatedOptionsTx(tx, slices.Collect(maps.Keys(writes)), writes); err != nil {
		return MonitorOptions{}, err
	}
	if err := AppendAuditIntentTx(tx, audit(before, after)); err != nil {
		return MonitorOptions{}, err
	}
	return after, nil
}

func UpdateMonitorOptions(expected string, changes map[string]string, audit MonitorAudit) (MonitorOptions, error) {
	monitorOptionMutex.Lock()
	defer monitorOptionMutex.Unlock()
	var after MonitorOptions
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		after, err = saveMonitorOptionsTx(tx, expected, changes, audit)
		return err
	})
	if err != nil {
		return MonitorOptions{}, err
	}
	if err := applyMonitorOptions(after.Values); err != nil {
		return MonitorOptions{}, err
	}
	publishOptionsReload()
	return after, nil
}

func monitorFields(values map[string]string) map[string]string {
	fields := make(map[string]string, len(values))
	for k, v := range values {
		fields[strings.TrimPrefix(k, "console_setting.")] = v
	}
	return fields
}

func applyMonitorOptions(values map[string]string) error {
	fields := monitorFields(values)
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	if err := console_setting.ApplyMonitorOptionsLocked(fields); err != nil {
		return err
	}
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	maps.Copy(common.OptionMap, values)
	return nil
}
