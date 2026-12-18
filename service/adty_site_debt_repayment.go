package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type AdtyDebtRepaymentAllocationInput struct {
	OffsetID  int64  `json:"offset_id"`
	AmountUSD string `json:"amount_usd"`
}

type AdtyClosedSiteDebtRepaymentRequest struct {
	Proof          string                             `json:"proof"`
	Reason         string                             `json:"reason"`
	IdempotencyKey string                             `json:"idempotency_key"`
	Allocations    []AdtyDebtRepaymentAllocationInput `json:"allocations"`
}

func NormalizeAdtyDebtRepaymentRequest(request AdtyClosedSiteDebtRepaymentRequest) (AdtyClosedSiteDebtRepaymentRequest, error) {
	request.Proof, request.Reason, request.IdempotencyKey = strings.TrimSpace(request.Proof), strings.TrimSpace(request.Reason), strings.TrimSpace(request.IdempotencyKey)
	if request.Proof == "" || len(request.Proof) > 1024 || request.Reason == "" || utf8.RuneCountInString(request.Reason) > 200 || request.IdempotencyKey == "" || len(request.IdempotencyKey) > 64 || len(request.Allocations) == 0 || len(request.Allocations) > 100 {
		return request, ErrAdtySiteWalletInvalidOperation
	}
	request.Allocations = slices.Clone(request.Allocations)
	slices.SortFunc(request.Allocations, func(a, b AdtyDebtRepaymentAllocationInput) int {
		if a.OffsetID < b.OffsetID {
			return -1
		}
		if a.OffsetID > b.OffsetID {
			return 1
		}
		return 0
	})
	var previous int64
	for i, allocation := range request.Allocations {
		amount, err := common.ParseBoundedDecimalString(allocation.AmountUSD, 12, 8)
		if allocation.OffsetID <= 0 || allocation.OffsetID == previous || err != nil || !amount.IsPositive() {
			return request, ErrAdtySiteWalletInvalidOperation
		}
		request.Allocations[i].AmountUSD = amount.String()
		previous = allocation.OffsetID
	}
	return request, nil
}

func adtyDebtDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func requireAdtyDebtRoot(tx *gorm.DB, actorID int) error {
	var actor model.User
	if err := tx.Select("id", "role", "status", "staff_site_id").First(&actor, actorID).Error; err != nil {
		return err
	}
	if actor.Role != common.RoleRootUser || actor.Status != common.UserStatusEnabled || actor.StaffSiteId != 0 {
		return ErrVerificationForbidden
	}
	return nil
}

func adtyClosedSiteDebtQuery(tx *gorm.DB, siteID int) *gorm.DB {
	return tx.Where("(scope = ? AND owner_key = ?) OR (scope = ? AND owner_key LIKE ?)", model.AdtyCommissionOffsetScopeSiteEarning, fmt.Sprintf("site:%d", siteID), model.AdtyCommissionOffsetScopeSitePartner, fmt.Sprintf("partner:%d:%%", siteID))
}

type AdtyClosedSiteDebtState struct {
	Offsets            []model.AdtyCommissionOffset  `json:"offsets"`
	Repayments         []model.AdtySiteDebtRepayment `json:"repayments"`
	RequestedRepayment *model.AdtySiteDebtRepayment  `json:"requested_repayment"`
}

func GetAdtyClosedSiteDebtState(siteID, actorID int, requestKey ...string) (*AdtyClosedSiteDebtState, error) {
	if siteID <= 0 || actorID <= 0 {
		return nil, ErrAdtySiteWalletInvalidOperation
	}
	if err := requireAdtyDebtRoot(model.DB, actorID); err != nil {
		return nil, err
	}
	var site model.AdtySite
	if err := model.DB.First(&site, siteID).Error; err != nil {
		return nil, err
	}
	result := &AdtyClosedSiteDebtState{Offsets: []model.AdtyCommissionOffset{}, Repayments: []model.AdtySiteDebtRepayment{}}
	if err := adtyClosedSiteDebtQuery(model.DB, siteID).Where("pending_negative_usd > 0").Order("scope, owner_key").Find(&result.Offsets).Error; err != nil {
		return nil, err
	}
	if err := model.DB.Where("site_id = ?", siteID).Order("id DESC").Limit(100).Find(&result.Repayments).Error; err != nil {
		return nil, err
	}
	if len(requestKey) > 0 && requestKey[0] != "" {
		key := strings.TrimSpace(requestKey[0])
		if len(key) > 64 {
			return nil, ErrAdtySiteWalletInvalidOperation
		}
		var record model.AdtySiteDebtRepayment
		lookup := model.DB.Where("site_id = ? AND idempotency_key = ?", siteID, adtyDebtDigest(fmt.Sprintf("site:%d:debt:%s", siteID, key))).Limit(1).Find(&record)
		if lookup.Error != nil {
			return nil, lookup.Error
		}
		if lookup.RowsAffected > 0 {
			result.RequestedRepayment = &record
		}
	}
	return result, nil
}

func RecordAdtyClosedSiteDebtRepaymentWithAudit(siteID, actorID int, request AdtyClosedSiteDebtRepaymentRequest, clientIP ...string) (*model.AdtySiteDebtRepayment, string, bool, error) {
	request, err := NormalizeAdtyDebtRepaymentRequest(request)
	if err != nil || siteID <= 0 || actorID <= 0 {
		return nil, "", false, ErrAdtySiteWalletInvalidOperation
	}
	raw, err := common.Marshal(request)
	if err != nil {
		return nil, "", false, err
	}
	fingerprint := adtyDebtDigest(fmt.Sprintf("%d|%s", siteID, raw))
	key := adtyDebtDigest(fmt.Sprintf("site:%d:debt:%s", siteID, request.IdempotencyKey))
	var record model.AdtySiteDebtRepayment
	var replayed bool
	var audit *model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := requireAdtyDebtRoot(tx, actorID); err != nil {
			return err
		}
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
			return err
		}
		found := tx.Where("idempotency_key = ?", key).Limit(1).Find(&record)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			if record.SiteID != siteID || record.RequestFingerprint != fingerprint {
				return model.ErrAdtyIdempotencyConflict
			}
			replayed = true
			return nil
		}
		if site.Status != model.AdtySiteStatusClosed {
			return ErrAdtySiteWalletInvalidOperation
		}
		if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
		var wallets []model.AdtySiteWallet
		if err := tx.Where("domain = ? AND site_id = ? AND kind IN ?", model.AdtyAccountDomainSiteOwner, siteID, []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin}).Find(&wallets).Error; err != nil {
			return err
		}
		if len(wallets) != 2 {
			return ErrAdtySiteWalletInvalidOperation
		}
		for _, wallet := range wallets {
			if !wallet.Balance.IsZero() || !wallet.FrozenUSD.IsZero() || !wallet.ExcessFrozenUSD.IsZero() {
				return ErrAdtySiteWalletInvalidOperation
			}
		}
		var offsets []model.AdtyCommissionOffset
		if err := adtyClosedSiteDebtQuery(model.AdtyLockForUpdate(tx), siteID).Order("scope ASC, owner_key ASC").Find(&offsets).Error; err != nil {
			return err
		}
		byID := make(map[int64]model.AdtyCommissionOffset, len(offsets))
		var pending decimal.Decimal
		for _, offset := range offsets {
			byID[offset.Id] = offset
			pending = pending.Add(offset.PendingNegativeUSD)
		}
		record = model.AdtySiteDebtRepayment{SiteID: siteID, OperatorID: actorID, Proof: request.Proof, Reason: request.Reason, IdempotencyKey: key, EvidenceKey: adtyDebtDigest(request.Proof), RequestFingerprint: fingerprint}
		for _, item := range request.Allocations {
			offset, exists := byID[item.OffsetID]
			amount, _ := decimal.NewFromString(item.AmountUSD)
			if !exists || amount.GreaterThan(offset.PendingNegativeUSD) {
				return ErrAdtySiteWalletInvalidOperation
			}
			record.Allocations = append(record.Allocations, model.AdtySiteDebtRepaymentAllocation{OffsetID: offset.Id, Scope: offset.Scope, OwnerKey: offset.OwnerKey, AmountUSD: amount, BeforeUSD: offset.PendingNegativeUSD, AfterUSD: offset.PendingNegativeUSD.Sub(amount)})
			record.AmountUSD = record.AmountUSD.Add(amount)
		}
		audit, err = recordSiteAuditWithIntentTx(tx, siteID, "debt.repayment", actorID,
			map[string]any{"pending_usd": pending.String()}, map[string]any{"pending_usd": pending.Sub(record.AmountUSD).String(), "allocations": record.Allocations, "evidence_key": record.EvidenceKey}, request.Reason, clientIP...)
		if err != nil {
			return err
		}
		if audit == nil {
			return errors.New("repayment audit intent unavailable")
		}
		record.AuditEventID = audit.EventId
		if err := tx.Create(&record).Error; err != nil {
			if model.IsAdtyUniqueViolation(err) {
				return model.ErrAdtyIdempotencyConflict
			}
			return err
		}
		for _, allocation := range record.Allocations {
			if err := tx.Model(&model.AdtyCommissionOffset{}).Where("id = ?", allocation.OffsetID).Update("pending_negative_usd", allocation.AfterUSD).Error; err != nil {
				return err
			}
		}
		if pending.Equal(record.AmountUSD) {
			return resolveSiteCloseNegativeAnomalyOnDebtRepaymentTx(tx, siteID)
		}
		return nil
	})
	if err != nil {
		return nil, "", false, err
	}
	if !replayed && audit != nil {
		deliverAdtyCommittedAudit(*audit)
	}
	return &record, record.AuditEventID, replayed, nil
}
