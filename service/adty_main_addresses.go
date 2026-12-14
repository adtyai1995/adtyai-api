package service

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
)

// A node can lag a remote main or Edge save. Missing keys retain deployment
// defaults, but a committed empty address takes precedence over local settings.
func adtyRoutingOptionsTx(tx *gorm.DB) (string, string, *adty_setting.ResellerSetting, error) {
	const edgeHostKey = "adty_reseller_setting.edge_main_site_host"
	const edgeEnabledKey = "adty_reseller_setting.edge_main_site_enabled"
	keys := []string{"ServerAddress", "adty_site_setting.api_base_url", edgeHostKey, edgeEnabledKey}
	var options []model.Option
	if err := tx.Where(map[string]any{"key": keys}).Find(&options).Error; err != nil {
		return "", "", nil, err
	}
	server, api, cfg := system_setting.GetServerAddress(), adty_setting.GetSiteSetting().APIBaseURL, resellerSetting()
	for _, option := range options {
		switch option.Key {
		case "ServerAddress":
			server = option.Value
		case "adty_site_setting.api_base_url":
			api = option.Value
		case edgeHostKey:
			cfg.EdgeMainSiteHost = option.Value
		case edgeEnabledKey:
			cfg.EdgeMainSiteEnabled = option.Value == "true"
		}
	}
	return server, api, cfg, nil
}

func AdtyMainAddressesTx(tx *gorm.DB) (string, string, error) {
	server, api, _, err := adtyRoutingOptionsTx(tx)
	return server, api, err
}

// The caller holds the same transaction lock used by Edge and subsite writers.
func ValidateAdtyMainAddressTx(tx *gorm.DB, key, value string) error {
	if err := ValidateAdtyChatDomainSeparation(value); err != nil {
		return err
	}
	server, api, cfg, err := adtyRoutingOptionsTx(tx)
	if err != nil {
		return err
	}
	if key == "ServerAddress" {
		server = value
	} else {
		api = value
	}
	if err := validateMainSiteDomainSeparation(server, api, cfg); err != nil {
		return err
	}
	host := hostOfURL(value)
	if host == "" {
		return nil
	}
	reserved, err := AdtySubsiteHostReservedTx(tx, host)
	if err != nil {
		return err
	}
	if reserved {
		return ErrAdtyCustomDomainTaken
	}
	return nil
}

func checkCustomHostReservationsTx(tx *gorm.DB, hosts ...string) error {
	if err := model.LockResellerOptionsTx(tx); err != nil {
		return err
	}
	server, api, err := AdtyMainAddressesTx(tx)
	if err != nil {
		return err
	}
	for _, host := range hosts {
		if host == hostOfURL(server) || host == hostOfURL(api) {
			return ErrAdtyCustomDomainInvalid
		}
	}
	return nil
}
