package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const AdtyStorePaymentSceneConfigKey = AdtyStoreOptionPrefix + "payment_scene_config"
const adtyStorePaymentSceneConfigKey = AdtyStorePaymentSceneConfigKey

// Scene identifiers are configured by Root; business names identify implemented
// accounting flows. The policy contains no merchant credentials.
type AdtyPaymentScene struct {
	Key        string          `json:"key"`
	Name       string          `json:"name"`
	Business   string          `json:"business"`
	Enabled    bool            `json:"enabled"`
	Providers  []string        `json:"providers"`
	Methods    []string        `json:"methods"`
	ChannelIDs []int           `json:"channel_ids"`
	Currencies []string        `json:"currencies"`
	SiteScope  string          `json:"site_scope"`
	TeamIDs    []int64         `json:"team_ids,omitempty"`
	SiteIDs    []int           `json:"site_ids"`
	UserTypes  []string        `json:"user_types"`
	MinUSD     decimal.Decimal `json:"min_usd"`
	MaxUSD     decimal.Decimal `json:"max_usd"`
}

type AdtyPaymentSceneConfig struct {
	ID        int    `json:"id"`
	Version   int64  `json:"version"`
	Payload   string `json:"payload"`
	UpdatedBy int    `json:"updated_by"`
	UpdatedAt int64  `json:"updated_at"`
}

var ErrAdtyPaymentSceneConflict = errors.New("payment scene configuration version conflict")

// IsAllowedAdtyPaymentSceneBusiness reports whether business is one of the
// three active payment scene types (wallet_topup, team_topup, owner_margin_topup).
// owner_self_use_topup is retired and retained only for historical order reads.
func IsAllowedAdtyPaymentSceneBusiness(business string) bool {
	switch business {
	case AdtyBusinessWalletTopup, AdtyBusinessTeamTopup, AdtyBusinessOwnerMarginTopup:
		return true
	default:
		return false
	}
}

func seedAdtyPaymentScenesOn(db *gorm.DB) error {
	scenes := []AdtyPaymentScene{{
		Key: "wallet_topup", Name: "Wallet top-up", Business: "wallet_topup", Enabled: true,
		Providers: []string{PaymentProviderAdtyBEpusdt, PaymentProviderAdtyEpay},
		Methods:   []string{}, ChannelIDs: []int{}, Currencies: []string{}, SiteScope: "all", SiteIDs: []int{}, UserTypes: []string{},
	}}
	payload, err := common.Marshal(scenes)
	if err != nil {
		return err
	}
	_, err = InsertOptionStoreJSONIfAbsent(db, adtyStorePaymentSceneConfigKey, &AdtyPaymentSceneConfig{
		ID: 1, Version: 1, Payload: string(payload),
	})
	return err
}

func GetAdtyPaymentSceneConfig(db *gorm.DB, lock bool) (*AdtyPaymentSceneConfig, error) {
	var config AdtyPaymentSceneConfig
	var found bool
	var err error
	if lock {
		found, err = ReadOptionStoreJSONForUpdate(db, adtyStorePaymentSceneConfigKey, &config)
	} else {
		found, err = ReadOptionStoreJSON(db, adtyStorePaymentSceneConfigKey, &config)
	}
	if err != nil {
		return nil, err
	}
	if !found {
		return &config, gorm.ErrRecordNotFound
	}
	if config.ID == 0 {
		config.ID = 1
	}
	return &config, nil
}

// SaveAdtyPaymentSceneConfig stores or replaces the payment scene config directly in options.
func SaveAdtyPaymentSceneConfig(db *gorm.DB, cfg *AdtyPaymentSceneConfig) error {
	if cfg == nil {
		return errors.New("nil payment scene config")
	}
	if cfg.ID == 0 {
		cfg.ID = 1
	}
	return WriteOptionStoreJSON(db, adtyStorePaymentSceneConfigKey, cfg)
}

// SaveAdtyPaymentSceneConfigCAS verifies expected version under the already-locked
// option row and writes version+1 with the updated payload.
func SaveAdtyPaymentSceneConfigCAS(tx *gorm.DB, expectedVersion int64, payload string, updatedBy int, updatedAt int64) error {
	current, err := GetAdtyPaymentSceneConfig(tx, true)
	if err != nil {
		return err
	}
	if current.Version != expectedVersion {
		return ErrAdtyPaymentSceneConflict
	}
	next := &AdtyPaymentSceneConfig{
		ID:        1,
		Version:   expectedVersion + 1,
		Payload:   payload,
		UpdatedBy: updatedBy,
		UpdatedAt: updatedAt,
	}
	return WriteOptionStoreJSON(tx, adtyStorePaymentSceneConfigKey, next)
}
