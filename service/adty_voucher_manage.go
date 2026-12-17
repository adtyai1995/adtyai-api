package service

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// AdtyVoucherListFilter narrows a voucher list; empty fields do not filter.
type AdtyVoucherListFilter struct {
	Status       string
	Purpose      string
	IssuerId     int
	SiteId       int    // codes funded by this site's wallets
	TargetSiteId int    // codes targeted at this site
	BatchNo      string // filter by batch number
}

// ListAdtyVouchers lists codes newest first. Only the tail of each code is
// stored, so the full code can never be shown again after issuance.
func ListAdtyVouchers(filter AdtyVoucherListFilter, offset, limit int) ([]model.AdtyVoucher, int64, error) {
	switch filter.Status {
	case "", model.AdtyVoucherStatusPending, model.AdtyVoucherStatusFrozen, model.AdtyVoucherStatusRedeemed, model.AdtyVoucherStatusCancelled:
	default:
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	switch filter.Purpose {
	case "", model.AdtyVoucherPurposeMainUser, model.AdtyVoucherPurposeSiteMargin, model.AdtyVoucherPurposeSiteCustomer, model.AdtyVoucherPurposeSiteOwner:
	default:
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	if filter.TargetSiteId < 0 {
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	query := model.DB.Model(&model.AdtyVoucher{})
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	if filter.Purpose != "" {
		query = query.Where("purpose = ?", filter.Purpose)
	}
	if filter.IssuerId > 0 {
		query = query.Where("issuer_id = ?", filter.IssuerId)
	}
	if filter.SiteId > 0 {
		query = query.Where("source_site_id = ?", filter.SiteId)
	}
	if filter.TargetSiteId > 0 {
		query = query.Where("target_site_id = ?", filter.TargetSiteId)
	}
	if batchNo := strings.TrimSpace(filter.BatchNo); batchNo != "" {
		query = query.Where("batch_no = ?", batchNo)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	items := make([]model.AdtyVoucher, 0)
	err := query.Order("id desc").Offset(offset).Limit(limit).Find(&items).Error
	return items, total, err
}

func adtyVoucherManageAllowedTx(tx *gorm.DB, actor *model.User, voucher *model.AdtyVoucher, lockedSite *model.AdtySite, ownerOnly bool, expectedSiteID int) error {
	if !ownerOnly && actor.Role == common.RoleRootUser {
		return nil
	}
	if voucher.IssuerId != actor.Id || voucher.InheritedByMain {
		return ErrAdtyVoucherForbidden
	}
	if ownerOnly && (voucher.SourceKind == model.AdtyVoucherSourcePlatform || voucher.SourceSiteId <= 0 || expectedSiteID <= 0 || voucher.SourceSiteId != expectedSiteID) {
		return ErrAdtyVoucherForbidden
	}
	siteID := voucher.SourceSiteId
	if siteID <= 0 {
		siteID = voucher.TargetSiteId
	}
	if siteID > 0 {
		var site *model.AdtySite
		if lockedSite != nil && lockedSite.Id == siteID {
			site = lockedSite
		} else {
			var loaded model.AdtySite
			if err := tx.First(&loaded, siteID).Error; err != nil {
				return err
			}
			site = &loaded
		}
		if site.OwnerUserId != actor.Id {
			return ErrAdtyVoucherForbidden
		}
		if site.Status == model.AdtySiteStatusClosing {
			return ErrAdtySiteClosing
		}
		if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtyVoucherForbidden
		}
	}
	return nil
}

func FreezeAdtyVoucherWithAudit(actorId int, voucherId int64, clientIP ...string) (string, error) {
	return freezeAdtyVoucherWithScope(actorId, voucherId, false, 0, firstAdtyAuditIP(clientIP...))
}

func FreezeAdtySiteVoucherWithAudit(actorId, siteID int, voucherId int64, clientIP ...string) (string, error) {
	return freezeAdtyVoucherWithScope(actorId, voucherId, true, siteID, firstAdtyAuditIP(clientIP...))
}

func freezeAdtyVoucherWithScope(actorId int, voucherId int64, ownerOnly bool, expectedSiteID int, clientIP string) (string, error) {
	var event model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var stub struct {
			SourceSiteId int
			TargetSiteId int
			SourceKind   string
		}
		if err := tx.Model(&model.AdtyVoucher{}).Select("source_site_id", "target_site_id", "source_kind").First(&stub, voucherId).Error; err != nil {
			return err
		}
		if stub.SourceKind == model.AdtyVoucherSourcePlatform {
			if _, err := lockAdtyVoucherLiabilityTx(tx); err != nil {
				return err
			}
		}
		siteID := stub.SourceSiteId
		if siteID <= 0 {
			siteID = stub.TargetSiteId
		}
		var lockedSite *model.AdtySite
		if siteID > 0 {
			var err error
			lockedSite, err = lockAdtyVoucherSite(tx, siteID)
			if err != nil {
				return err
			}
		}
		actor, err := lockAdtyVoucherUser(tx, actorId)
		if err != nil {
			return err
		}
		var voucher model.AdtyVoucher
		if err := model.AdtyLockForUpdate(tx).First(&voucher, voucherId).Error; err != nil {
			return err
		}
		if err := adtyVoucherManageAllowedTx(tx, actor, &voucher, lockedSite, ownerOnly, expectedSiteID); err != nil {
			return err
		}
		if voucher.Status != model.AdtyVoucherStatusPending {
			return common.NewMessage("Invalid parameters")
		}
		updated := tx.Model(&voucher).Where("id = ? AND status = ?", voucher.Id, model.AdtyVoucherStatusPending).
			Update("status", model.AdtyVoucherStatusFrozen)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return common.NewMessage("Invalid parameters")
		}
		event, err = prepareAdtyVoucherStatusAudit(*actor, voucher, "adty.voucher.freeze", "", model.AdtyVoucherStatusPending, model.AdtyVoucherStatusFrozen, clientIP)
		if err != nil {
			return err
		}
		return model.AppendAuditIntentTx(tx, event)
	})
	if err == nil && event.EventId != "" {
		deliverAdtyCommittedAudit(event)
	}
	return event.EventId, err
}

// InheritAdtyVouchersOnCloseTx keeps unredeemed customer codes under the original
// audience after the site closes. Unused site-owner and site-margin codes are
// revoked and their source holds are released; it does not widen use.
func InheritAdtyVouchersOnCloseTx(tx *gorm.DB, siteId int, movedUserIDs []int) error {
	if _, err := revokeUnusedOwnerAndMarginVouchersOnCloseTx(tx, siteId); err != nil {
		return err
	}
	if err := tx.Model(&model.AdtyVoucher{}).
		Where("(target_site_id = ? OR source_site_id = ?) AND status IN ?", siteId, siteId, []string{model.AdtyVoucherStatusPending, model.AdtyVoucherStatusFrozen}).
		Update("inherited_by_main", true).Error; err != nil {
		return err
	}
	if len(movedUserIDs) > 0 {
		if err := tx.Model(&model.User{}).
			Where("id IN ? AND inherited_from_site_id = 0", movedUserIDs).
			Update("inherited_from_site_id", siteId).Error; err != nil {
			return err
		}
	}
	return nil
}

func CancelAdtyVoucherWithAudit(actorId int, voucherId int64, clientIP ...string) (string, error) {
	return cancelAdtyVoucherWithScope(actorId, voucherId, false, 0, firstAdtyAuditIP(clientIP...))
}

func CancelAdtySiteVoucherWithAudit(actorId, siteID int, voucherId int64, clientIP ...string) (string, error) {
	return cancelAdtyVoucherWithScope(actorId, voucherId, true, siteID, firstAdtyAuditIP(clientIP...))
}

func cancelAdtyVoucherWithScope(actorId int, voucherId int64, ownerOnly bool, expectedSiteID int, clientIP string) (string, error) {
	var event model.AuditLog
	closedSiteID := 0
	tierRefreshSiteID := 0
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		closedSiteID = 0
		tierRefreshSiteID = 0
		var stub struct {
			SourceSiteId int
			TargetSiteId int
			SourceKind   string
		}
		if err := tx.Model(&model.AdtyVoucher{}).Select("source_site_id", "target_site_id", "source_kind").First(&stub, voucherId).Error; err != nil {
			return err
		}
		if stub.SourceKind == model.AdtyVoucherSourcePlatform {
			if _, err := lockAdtyVoucherLiabilityTx(tx); err != nil {
				return err
			}
		}
		siteID := stub.SourceSiteId
		if siteID <= 0 {
			siteID = stub.TargetSiteId
		}
		var lockedSite *model.AdtySite
		if siteID > 0 {
			var err error
			lockedSite, err = lockAdtyVoucherSite(tx, siteID)
			if err != nil {
				return err
			}
			if lockedSite != nil && lockedSite.Status == model.AdtySiteStatusClosed {
				closedSiteID = lockedSite.Id
			}
		}
		actor, err := lockAdtyVoucherUser(tx, actorId)
		if err != nil {
			return err
		}
		var voucher model.AdtyVoucher
		if err := model.AdtyLockForUpdate(tx).First(&voucher, voucherId).Error; err != nil {
			return err
		}
		if err := adtyVoucherManageAllowedTx(tx, actor, &voucher, lockedSite, ownerOnly, expectedSiteID); err != nil {
			return err
		}
		beforeStatus := voucher.Status
		if err := cancelAdtyVoucherTx(tx, &voucher); err != nil {
			return err
		}
		// P1-16 / F-P2-20: Releasing ExcessFrozenUSD on an active/closing site updates margin
		// hold state; trigger a post-commit auto-tier refresh check (qualifying margin = Balance).
		if voucher.SourceKind != model.AdtyVoucherSourcePlatform && voucher.SourceSiteId > 0 {
			_, marginUSD, legacySingleMargin := adtyVoucherFrozenSplit(&voucher)
			if marginUSD.IsPositive() && !legacySingleMargin {
				tierRefreshSiteID = voucher.SourceSiteId
			}
		}
		event, err = prepareAdtyVoucherStatusAudit(*actor, voucher, "adty.voucher.cancel", "", beforeStatus, model.AdtyVoucherStatusCancelled, clientIP)
		if err != nil {
			return err
		}
		return model.AppendAuditIntentTx(tx, event)
	})
	if err == nil && event.EventId != "" {
		deliverAdtyCommittedAudit(event)
	}
	if err == nil && closedSiteID > 0 {
		if netErr := settleClosedSitesPendingInviteOffsets(closedSiteID, fmt.Sprintf("vch-cancel-%d-%d", voucherId, time.Now().UnixNano())); netErr != nil {
			common.SysError(common.LogText("voucher cancel closed-site offset settle failed site=%d voucher=%d: %s", closedSiteID, voucherId, netErr.Error()))
		}
	}
	if err == nil && tierRefreshSiteID > 0 && closedSiteID == 0 {
		if _, tierErr := RefreshAdtySiteAutoTier(tierRefreshSiteID, time.Now().Unix()); tierErr != nil {
			common.SysLog(common.LogText("site auto tier refresh after voucher cancel failed for site %d: %s", tierRefreshSiteID, tierErr.Error()))
		}
	}
	return event.EventId, err
}

func revokeUnusedOwnerAndMarginVouchersOnCloseTx(tx *gorm.DB, siteId int) ([]model.AuditLog, error) {
	var vouchers []model.AdtyVoucher
	if err := model.AdtyLockForUpdate(tx).
		Where("(target_site_id = ? OR source_site_id = ?) AND purpose IN ? AND status IN ?", siteId, siteId, []string{model.AdtyVoucherPurposeSiteOwner, model.AdtyVoucherPurposeSiteMargin}, []string{model.AdtyVoucherStatusPending, model.AdtyVoucherStatusFrozen}).
		Order("id ASC").
		Find(&vouchers).Error; err != nil {
		return nil, err
	}
	audits := make([]model.AuditLog, 0, len(vouchers))
	for i := range vouchers {
		before := vouchers[i]
		if err := cancelAdtyVoucherTx(tx, &vouchers[i]); err != nil {
			return nil, err
		}
		event, err := prepareAdtyVoucherStatusAudit(model.User{}, before, "adty.voucher.cancel", "unused owner or margin voucher revoked on site close", before.Status, model.AdtyVoucherStatusCancelled)
		if err != nil {
			return nil, err
		}
		if err := model.AppendAuditIntentTx(tx, event); err != nil {
			return nil, err
		}
		audits = append(audits, event)
	}
	return audits, nil
}

// RevokeUnusedOwnerAndMarginVouchersOnClosedSites cancels leftover unused
// site-owner and site-margin codes on sites that are already closed, and
// releases their source holds. Later closes are handled by
// InheritAdtyVouchersOnCloseTx; this backfills historical pending or
// inherited_by_main rows that were never revoked.
func RevokeUnusedOwnerAndMarginVouchersOnClosedSites() error {
	if model.DB == nil {
		return nil
	}
	var leftovers []model.AdtyVoucher
	if err := model.DB.Select("id", "target_site_id", "source_site_id").
		Where("purpose IN ? AND status IN ?", []string{model.AdtyVoucherPurposeSiteOwner, model.AdtyVoucherPurposeSiteMargin}, []string{model.AdtyVoucherStatusPending, model.AdtyVoucherStatusFrozen}).
		Find(&leftovers).Error; err != nil {
		return err
	}
	siteIDs := map[int]struct{}{}
	for _, voucher := range leftovers {
		if voucher.TargetSiteId > 0 {
			siteIDs[voucher.TargetSiteId] = struct{}{}
		}
		if voucher.SourceSiteId > 0 {
			siteIDs[voucher.SourceSiteId] = struct{}{}
		}
	}
	sortedSiteIDs := make([]int, 0, len(siteIDs))
	for siteID := range siteIDs {
		sortedSiteIDs = append(sortedSiteIDs, siteID)
	}
	slices.Sort(sortedSiteIDs)
	// R14-027: Run each closed site in its own transaction so a reviewing restriction
	// or transient error on one site never rolls back or starves other closed sites.
	var firstErr error
	for _, siteID := range sortedSiteIDs {
		var committedAudits []model.AuditLog
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			// NEW-P1-14: Pre-lock options (voucher_liability.main) BEFORE AdtySite
			// because revoking site_margin vouchers releases platform liability.
			if hasOpt, optErr := model.AdtyTableExists(tx, &model.Option{}); optErr != nil {
				return optErr
			} else if hasOpt {
				if _, err := lockAdtyVoucherLiabilityTx(tx); err != nil {
					return err
				}
			}
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id", "status").Where("id = ?", siteID).Limit(1).Find(&site).Error; err != nil {
				return err
			}
			if site.Id == 0 || site.Status != model.AdtySiteStatusClosed {
				return nil
			}
			var revErr error
			committedAudits, revErr = revokeUnusedOwnerAndMarginVouchersOnCloseTx(tx, siteID)
			return revErr
		})
		if err != nil {
			common.SysError(common.LogText("revoke unused closed-site vouchers failed site=%d: %s", siteID, err.Error()))
			if firstErr == nil {
				firstErr = err
			}
		} else if len(committedAudits) > 0 {
			DeliverAdtyCommittedAudits(committedAudits)
		}
	}
	return firstErr
}

func cancelAdtyVoucherTx(tx *gorm.DB, voucher *model.AdtyVoucher) error {
	if voucher.Status != model.AdtyVoucherStatusPending && voucher.Status != model.AdtyVoucherStatusFrozen {
		return common.NewMessage("Invalid parameters")
	}
	updated := tx.Model(voucher).Where("id = ? AND status IN ?", voucher.Id, []string{model.AdtyVoucherStatusPending, model.AdtyVoucherStatusFrozen}).
		Update("status", model.AdtyVoucherStatusCancelled)
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return common.NewMessage("Invalid parameters")
	}
	return releaseAdtyVoucherSourceTx(tx, voucher)
}

func adtyVoucherFrozenSplit(voucher *model.AdtyVoucher) (earnUSD, marginUSD decimal.Decimal, legacySingleMargin bool) {
	if voucher.FrozenEarningsUSD.IsPositive() || voucher.FrozenMarginUSD.IsPositive() {
		return voucher.FrozenEarningsUSD, voucher.FrozenMarginUSD, false
	}
	if voucher.SourceKind == model.AdtyVoucherSourceMargin {
		return decimal.Zero, voucher.AmountUSD, true
	}
	return voucher.AmountUSD, decimal.Zero, false
}

func releaseAdtyVoucherSourceTx(tx *gorm.DB, voucher *model.AdtyVoucher) error {
	if voucher.SourceKind == model.AdtyVoucherSourcePlatform {
		return releaseAdtyVoucherLiabilityTx(tx, voucher.AmountUSD)
	}
	earnUSD, marginUSD, legacySingleMargin := adtyVoucherFrozenSplit(voucher)
	if marginUSD.IsPositive() && !earnUSD.IsPositive() && voucher.SourceSiteId > 0 {
		if err := preLockAdtySiteWalletsTx(tx, voucher.SourceSiteId, model.AdtySiteWalletEarnings); err != nil {
			return err
		}
	}
	if earnUSD.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, voucher.SourceSiteId, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "voucher_release", RefType: "voucher", RefID: voucher.CodeHash[:16], Reason: "voucher cancellation release", IdempotencyKey: "voucher-release:" + voucher.CodeHash,
			HoldDelta: earnUSD.Neg(),
		}); err != nil {
			if errors.Is(err, ErrAdtySiteWalletInsufficient) {
				return ErrAdtyVoucherFunds
			}
			return err
		}
	}
	if marginUSD.IsPositive() {
		marginKey := "voucher-release:" + voucher.CodeHash + ":margin"
		if legacySingleMargin {
			marginKey = "voucher-release:" + voucher.CodeHash
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, voucher.SourceSiteId, model.AdtySiteWalletMargin, decimal.Zero, AdtySiteWalletChange{
			Type: "voucher_release", RefType: "voucher", RefID: voucher.CodeHash[:16], Reason: "voucher cancellation release", IdempotencyKey: marginKey,
			HoldDelta: marginUSD.Neg(), MarginExcessOnly: !legacySingleMargin,
		}); err != nil {
			if errors.Is(err, ErrAdtySiteWalletInsufficient) {
				return ErrAdtyVoucherFunds
			}
			return err
		}
	}
	return nil
}

func prepareAdtyVoucherStatusAudit(actor model.User, voucher model.AdtyVoucher, action, reason, beforeStatus, afterStatus string, clientIP ...string) (model.AuditLog, error) {
	siteID := voucher.TargetSiteId
	if siteID == 0 {
		siteID = voucher.SourceSiteId
	}
	return model.PrepareOfficialAuditLog(nil, model.OfficialAuditWrite{
		UserId: actor.Id, Username: actor.Username, ActorRole: actor.Role,
		Ip:     strings.TrimSpace(firstAdtyAuditIP(clientIP...)),
		SiteID: model.OfficialAuditSiteIDPointer(siteID), ObjectType: "voucher", ObjectID: strconv.FormatInt(voucher.Id, 10),
		Action: action, Content: action, Reason: reason, Result: model.AuditResultSuccess, Success: true,
		Before: map[string]any{
			"voucher_id": voucher.Id, "purpose": voucher.Purpose, "amount_usd": voucher.AmountUSD.String(),
			"quota": voucher.Quota, "status": beforeStatus, "source_kind": voucher.SourceKind,
			"source_site_id": voucher.SourceSiteId, "target_site_id": voucher.TargetSiteId,
		},
		After: map[string]any{
			"voucher_id": voucher.Id, "purpose": voucher.Purpose, "amount_usd": voucher.AmountUSD.String(),
			"quota": voucher.Quota, "status": afterStatus, "source_kind": voucher.SourceKind,
			"source_site_id": voucher.SourceSiteId, "target_site_id": voucher.TargetSiteId,
		},
	})
}
