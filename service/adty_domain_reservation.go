package service

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// AdtySubsiteHostReservedTx checks ownership rather than routability. Pending
// bindings and legacy sites without managed DNS must also reserve their names.
func AdtySubsiteHostReservedTx(tx *gorm.DB, host string) (bool, error) {
	host = AdtyNormalizeHost(host)
	var count int64
	if err := tx.Model(&model.AdtySiteDomain{}).Where("hostname = ? AND status <> ?", host, model.AdtySiteDomainRemoved).Count(&count).Error; err != nil {
		return false, err
	}
	if count != 0 {
		return true, nil
	}
	label, root, ok := strings.Cut(host, ".")
	if !ok {
		return false, nil
	}
	// Legacy api-s<ID>[-N] names are reserved as a family: the selected
	// suffix can change when another binding is added or removed.
	sites := tx.Model(&model.AdtySite{}).Where("subdomain = ? AND root_domain = ?", label, root)
	if id := adtyDefaultAPISiteID(label); id != 0 {
		sites = sites.Or("id = ? AND root_domain = ?", id, root)
	}
	if err := sites.Count(&count).Error; err != nil {
		return false, err
	}
	return count != 0, nil
}
