package adty_setting

import (
	"math"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

func TestValidateResellerPatchTrialGrantNonFiniteRejected(t *testing.T) {
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	nan := math.NaN()
	neg := -1.0
	zero := 0.0
	pos := 5.0

	for _, bad := range []*float64{&posInf, &negInf, &nan, &neg} {
		s := DefaultResellerSetting()
		s.TrialGrantMaxUSD = bad
		assert.Error(t, ValidateResellerPatch(&s, false, map[string]string{"trial_grant_max_usd": "x"}))

		s2 := DefaultResellerSetting()
		s2.TrialGrantDailyUSD = bad
		assert.Error(t, ValidateResellerPatch(&s2, false, map[string]string{"trial_grant_daily_usd": "x"}))
	}

	for _, good := range []*float64{&zero, &pos} {
		s := DefaultResellerSetting()
		s.TrialGrantMaxUSD = good
		s.TrialGrantDailyUSD = good
		assert.NoError(t, ValidateResellerPatch(&s, false, map[string]string{
			"trial_grant_max_usd":   "5",
			"trial_grant_daily_usd": "5",
		}))
	}
}

func TestValidPublicEdgeIPv4AndPatchNormalization(t *testing.T) {
	assert.True(t, ValidPublicEdgeIPv4("47.242.10.20"))
	assert.True(t, ValidPublicEdgeIPv4(" 1.1.1.1 "))

	for _, bad := range []string{
		"",
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"100.64.0.1",
		"169.254.169.254",
		"192.0.2.1",
		"198.18.0.1",
		"198.51.100.1",
		"203.0.113.1",
		"0177.0.0.1",
		"127.1",
		"2130706433",
		"::1",
		"::ffff:8.8.8.8",
		"2606:4700:4700::1111",
	} {
		assert.False(t, ValidPublicEdgeIPv4(bad), "expected rejected IP: %s", bad)
	}

	s := DefaultResellerSetting()
	assert.Equal(t, []string{"adtyai-fz.top"}, s.RootDomains)
	assert.Equal(t, "adtyai-fz.top", s.AliyunDomain)
	assert.Equal(t, "cn.adtyaicf.top", s.DomainMainlandTarget)
	assert.Equal(t, "edge.adtyaicf.top", s.CnameTarget)
	assert.Equal(t, "origin.adtyaicf.top", s.FallbackOrigin)
	assert.Equal(t, "acme.adtyaicf.top", s.EdgeACMEAliasSuffix)

	for _, reserved := range []string{
		"invalid", "sites.example.invalid", "SITES.EXAMPLE.INVALID.",
		"localhost", "sub.localhost",
		"example", "shop.example", "SUB.EXAMPLE.",
		"test", "sites.test", "API.TEST.",
	} {
		assert.True(t, IsReservedOrPlaceholderDomain(reserved), "expected reserved/placeholder domain: %s", reserved)
	}
	for _, routable := range []string{
		"adtyai-fz.top", "cn.adtyaicf.top", "edge.adtyaicf.top",
		"sites.example.com", "shop.example.org", "app.test.com",
	} {
		assert.False(t, IsReservedOrPlaceholderDomain(routable), "expected routable domain: %s", routable)
	}

	// RFC 2606 .invalid / .example / .test placeholder domains must be rejected from live activation.
	s.DomainAutomationEnabled = true
	s.CloudflareApiToken = "tok"
	s.CloudflareZoneId = "zone"
	s.AliyunAccessKeyID = "ak"
	s.AliyunAccessKeySecret = "sk"
	for _, placeholder := range []struct {
		root, aliyun, cname, fallback, mainland string
	}{
		{"sites.example.invalid", "sites.example.invalid", "edge.example.invalid", "origin.example.invalid", "cn.example.invalid"},
		{"sites.example", "sites.example", "edge.example", "origin.example", "cn.example"},
		{"sites.test", "sites.test", "edge.test", "origin.test", "cn.test"},
	} {
		p := s
		p.RootDomains = []string{placeholder.root}
		p.AliyunDomain = placeholder.aliyun
		p.CnameTarget = placeholder.cname
		p.FallbackOrigin = placeholder.fallback
		p.DomainMainlandTarget = placeholder.mainland
		assert.False(t, p.CloudflareConfigured(), "placeholder cname %s must not pass CloudflareConfigured", placeholder.cname)
		assert.Error(t, ValidateResellerPatch(&p, false, map[string]string{
			"DOMAIN_AUTOMATION_ENABLED": "true",
			"Aliyun_Domain":             placeholder.aliyun,
		}))
	}
	s.AliyunDomain = "  SITES.EXAMPLE.COM. "
	s.RootDomains = []string{" Sites.Example.Com "}
	s.CnameTarget = " EDGE.EXAMPLE.COM. "
	s.FallbackOrigin = " ORIGIN.EXAMPLE.COM. "
	s.DomainMainlandTarget = " CN.EXAMPLE.COM. "
	assert.True(t, s.CloudflareConfigured())
	assert.NoError(t, ValidateResellerPatch(&s, false, map[string]string{
		"DOMAIN_AUTOMATION_ENABLED": "true",
		"Aliyun_Domain":             "SITES.EXAMPLE.COM",
	}))
}

func TestLimitAndEpaySettingBoundsAndBonusLockRace(t *testing.T) {
	assert.NoError(t, ValidateLimitSettingOption(LimitSettingKeyDefaultRPM, "0"))
	assert.NoError(t, ValidateLimitSettingOption(LimitSettingKeyDefaultRPM, "1000"))
	assert.Error(t, ValidateLimitSettingOption(LimitSettingKeyDefaultRPM, "-1"))
	assert.Error(t, ValidateLimitSettingOption(LimitSettingKeyDefaultRPM, "1000001"))
	assert.Error(t, ValidateLimitSettingOption(LimitSettingKeyDefaultTPM, "-5"))
	assert.Error(t, ValidateLimitSettingOption(LimitSettingKeyDefaultConcurrency, "100001"))
	assert.NoError(t, ValidateLimitSetting(&LimitSetting{DefaultRPM: 60, DefaultTPM: 100000, DefaultConcurrency: 10}))
	assert.Error(t, ValidateLimitSetting(&LimitSetting{DefaultRPM: -1}))

	assert.NoError(t, ValidateEpaySettingOption(EpaySettingKeyUnpaidThreshold, "10"))
	assert.NoError(t, ValidateEpaySettingOption(EpaySettingKeyUnpaidThreshold, "0"))
	assert.Error(t, ValidateEpaySettingOption(EpaySettingKeyUnpaidThreshold, "-1"))
	assert.Error(t, ValidateEpaySettingOption(EpaySettingKeyProbeIntervalMinutes, "0"))
	assert.Error(t, ValidateEpaySettingOption(EpaySettingKeyQueryAfterSeconds, "5"))
	assert.NoError(t, ValidateEpaySettingOption(EpaySettingKeyExpiredQuerySeconds, "0"))
	assert.Error(t, ValidateEpaySettingOption(EpaySettingKeyExpiredQuerySeconds, "-1"))
	assert.NoError(t, ValidateEpaySetting(GetEpaySetting()))

	origFn := getBonusLockForUpdateFn()
	t.Cleanup(func() { RegisterBonusLockForUpdate(origFn) })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				RegisterBonusLockForUpdate(func(db *gorm.DB) *gorm.DB { return db })
				_ = getBonusLockForUpdateFn()
			}
		})
	}
	wg.Wait()
}
