package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const adtyStoreSetupKey = AdtyStoreOptionPrefix + "system_setup"

type Setup struct {
	ID            uint   `json:"id"`
	Version       string `json:"version"`
	InitializedAt int64  `json:"initialized_at"`
}

func GetSetup() *Setup {
	return GetSetupTx(DB)
}

func GetSetupTx(db *gorm.DB) *Setup {
	if db == nil {
		return nil
	}
	var setup Setup
	found, err := ReadOptionStoreJSON(db, adtyStoreSetupKey, &setup)
	if err != nil || !found {
		return nil
	}
	return &setup
}

func GetSetupTxWithErr(db *gorm.DB) (*Setup, error) {
	if db == nil {
		return nil, gorm.ErrRecordNotFound
	}
	var setup Setup
	found, err := ReadOptionStoreJSON(db, adtyStoreSetupKey, &setup)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, gorm.ErrRecordNotFound
	}
	return &setup, nil
}

func SaveSetupTx(tx *gorm.DB, setup *Setup) error {
	if setup.ID == 0 {
		setup.ID = 1
	}
	return WriteOptionStoreJSON(tx, adtyStoreSetupKey, setup)
}

// IsSetupComplete reads persisted installation facts without changing runtime
// configuration. It is used once when preparing the public homepage handler.
// Any missing fact or database error keeps the frontend setup-check fallback.
func IsSetupComplete() bool {
	if DB == nil {
		return false
	}
	var roots, options int64
	if err := DB.Model(&User{}).Where("role = ?", common.RoleRootUser).Count(&roots).Error; err != nil || roots == 0 {
		return false
	}
	if GetSetup() == nil {
		return false
	}
	if err := DB.Model(&Option{}).Where(map[string]any{"key": []string{"SelfUseModeEnabled", "DemoSiteEnabled"}}).Count(&options).Error; err != nil {
		return false
	}
	return options == 2
}
