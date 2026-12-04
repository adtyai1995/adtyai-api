package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupHealthUsesLatestPrimaryProbe(t *testing.T) {
	groups := []console_setting.UptimeKumaGroup{
		{GroupID: "group", CategoryName: "Group", ProbeModel: "primary", Models: []string{"secondary"}},
	}
	targets := map[string][]string{"group": {"primary", "secondary"}}
	for _, tc := range []struct {
		name        string
		statuses    []int
		wantStatus  int
		wantLabel   string
		wantSamples int
	}{
		{"recovered", []int{0, 1, 2}, 1, "up", 2},
		{"failed", []int{1, 0}, 0, "down", 2},
		{"no valid primary result", []int{-1}, -1, "unknown", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probes []model.AdtyModelProbe
			for i, status := range tc.statuses {
				probes = append(probes, model.AdtyModelProbe{
					GroupId: "group", ModelName: "primary", Status: status, CheckedAt: int64(i + 1),
				})
			}
			probes = append(probes, model.AdtyModelProbe{GroupId: "group", ModelName: "secondary", Status: 1, CheckedAt: 4})
			results := buildBuiltInUptimeResults(groups, probes, targets)
			require.Len(t, results, 1)
			group := results[0]
			assert.Equal(t, tc.wantStatus, group.Status)
			assert.Equal(t, tc.wantLabel, group.StatusLabel)
			assert.Len(t, group.Heartbeats, tc.wantSamples)
			if tc.wantSamples == 0 {
				assert.Nil(t, group.Uptime)
				assert.Empty(t, group.LastCheckedAt)
			} else {
				require.NotNil(t, group.Uptime)
				assert.Equal(t, 0.5, *group.Uptime)
				assert.Equal(t, "1970-01-01T00:00:02Z", group.LastCheckedAt)
			}
		})
	}
}
