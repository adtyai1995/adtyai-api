package config

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testSampleConfig struct {
	Name    string  `json:"name,omitempty"`
	Default string  `json:",omitempty"`
	Ignored string  `json:"-"`
	Count   int64   `json:"count,omitempty"`
	Small   int8    `json:"small"`
	UCount  uint64  `json:"u_count"`
	Ratio   float64 `json:"ratio"`
}

func TestConfigTagParsingAndOverflowValidation(t *testing.T) {
	cfg := &testSampleConfig{
		Name:    "alpha",
		Default: "beta",
		Ignored: "secret",
		Count:   10,
		Small:   5,
		UCount:  7,
		Ratio:   1.5,
	}

	m, err := ConfigToMap(cfg)
	require.NoError(t, err)
	assert.Equal(t, "alpha", m["name"])
	assert.Equal(t, "beta", m["Default"])
	assert.NotContains(t, m, "name,omitempty")
	assert.NotContains(t, m, "-")
	assert.NotContains(t, m, "Ignored")

	require.NoError(t, UpdateConfigFromMap(cfg, map[string]string{
		"name":    "gamma",
		"count":   "42.0",
		"u_count": "12.0",
	}))
	assert.Equal(t, "gamma", cfg.Name)
	assert.Equal(t, int64(42), cfg.Count)
	assert.Equal(t, uint64(12), cfg.UCount)

	assert.NoError(t, ValidateConfigValue(cfg, "count", "100.0"))

	for _, bad := range []string{"9223372036854775808", "-9223372036854775809", "1e30", "NaN", "Inf", "-Inf"} {
		assert.Error(t, ValidateConfigValue(cfg, "count", bad), "count=%s must fail", bad)
	}
	assert.Error(t, ValidateConfigValue(cfg, "small", "200"))
	for _, bad := range []string{"-1", "18446744073709551616", "1e30", "NaN", "Inf"} {
		assert.Error(t, ValidateConfigValue(cfg, "u_count", bad), "u_count=%s must fail", bad)
	}
	for _, bad := range []string{"NaN", "Inf", "-Inf"} {
		assert.Error(t, ValidateConfigValue(cfg, "ratio", bad), "ratio=%s must fail", bad)
	}
}

func TestConfigManagerConcurrentExportAndUpdate(t *testing.T) {
	cm := NewConfigManager()
	cfg := &testSampleConfig{Name: "init", Count: 1}
	cm.Register("sample", cfg)

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 50 {
				_ = UpdateConfigFromMap(cfg, map[string]string{"name": "updated", "count": "99"})
			}
		})
		wg.Go(func() {
			for range 50 {
				exported := cm.ExportAllConfigs()
				assert.Contains(t, exported, "sample.name")
			}
		})
	}
	wg.Wait()
}
