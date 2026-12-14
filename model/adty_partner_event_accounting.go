package model

import "gorm.io/gorm"

func setAdtyPartnerRefundSourcesTx(tx *gorm.DB, event *AdtySiteEarningEvent, shares []AdtyReversedFundShare, team bool) error {
	facts := &AdtyPartnerEventAccounting{Version: 1}
	event.PartnerAccounting.Data = facts
	if event.Quota >= 0 {
		return nil
	}
	byOperation := make(map[string][]AdtyReversedFundShare)
	var keys []string
	var total, overlap int64
	for _, share := range shares {
		if share.OriginalOperation == "" || share.Quota <= 0 {
			continue
		}
		if share.ExternalOverlapQuota < 0 || share.ExternalOverlapQuota > share.Quota {
			return ErrBillingOperationConflict
		}
		if _, found := byOperation[share.OriginalOperation]; !found {
			keys = append(keys, share.OriginalOperation)
		}
		byOperation[share.OriginalOperation] = append(byOperation[share.OriginalOperation], share)
		total += share.Quota
		overlap += share.ExternalOverlapQuota
	}
	// Reservation releases are not refunds of earned consumption. Incomplete
	// historical evidence remains unknown rather than being assigned to a root.
	if total != -int64(event.Quota) {
		if overlap > 0 {
			return ErrBillingOperationConflict
		}
		return nil
	}
	facts.SourcesKnown = true
	facts.ExternalOverlapQuota = overlap
	for _, key := range keys {
		var quota, sourceOverlap int64
		var overlapShares []AdtyReversedFundShare
		for _, share := range byOperation[key] {
			quota += share.Quota
			sourceOverlap += share.ExternalOverlapQuota
			if share.ExternalOverlapQuota > 0 {
				share.Quota = share.ExternalOverlapQuota
				overlapShares = append(overlapShares, share)
			}
		}
		excluded, err := adtyPartnerExcludedQuotaForReversalsTx(tx, byOperation[key], -int(quota), team)
		if err != nil {
			return err
		}
		overlapExcluded, err := adtyPartnerExcludedQuotaForReversalsTx(tx, overlapShares, -int(sourceOverlap), team)
		if err != nil {
			return err
		}
		facts.ExternalOverlapExcludedQuota -= overlapExcluded
		facts.Sources = append(facts.Sources, AdtyPartnerRefundSource{OperationKey: key, Quota: quota, ExcludedQuota: -excluded,
			ExternalOverlapQuota: sourceOverlap, ExternalOverlapExcludedQuota: -overlapExcluded})
	}
	return nil
}
