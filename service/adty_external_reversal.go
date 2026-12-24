package service

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ApplyAdtyExternalReversalForActor records a Root-verified cumulative
// provider reversal. Only the original payment's free principal and bonus
// lots can be reclaimed; unresolved consumption and reservations remain
// explicit in ReversalDetails and never cause a debit of another payment.
func ApplyAdtyExternalReversalForActor(input model.AdtyExternalReversalInput) (*model.AdtyFinancialAdjustment, error) {
	return applyAdtyExternalReversalForActor(input, nil)
}

func ValidateOrphanResolution(id int64, operatorID int, request model.PaymentOrphanReviewRequest) error {
	if request.Status == model.PaymentOrphanStatusRefunded {
		_, err := prepareOrphanReversal(id, request)
		return err
	}
	_, err := request.NormalizeReview(operatorID)
	return err
}

func prepareOrphanReversal(id int64, request model.PaymentOrphanReviewRequest) (model.AdtyExternalReversalInput, error) {
	if id <= 0 || request.Status != model.PaymentOrphanStatusRefunded || strings.TrimSpace(request.DismissalReason) != "" {
		return model.AdtyExternalReversalInput{}, model.ErrAdtyExternalReversalInvalid
	}
	var event model.PaymentOrphanEvent
	if err := model.DB.Select("event_id").First(&event, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.AdtyExternalReversalInput{}, model.ErrPaymentOrphanNotFound
		}
		return model.AdtyExternalReversalInput{}, err
	}
	input := model.AdtyExternalReversalInput{
		TradeNo: request.TradeNo, ExternalEventID: event.EventID, CumulativeExternalAmount: request.ExternalAmount,
		ExternalCurrency: request.ExternalCurrency, Proof: request.Proof, Reason: request.Note,
		IdempotencyKey: "payment-orphan:" + strconv.FormatInt(id, 10), OrphanID: id,
	}
	return model.NormalizeAdtyExternalReversalInput(input)
}

// ReconcileAdtyPaymentOrphanForActor uses the existing reviewed fact. The
// event ID is only a hint until the event is locked under its payment order.
func ReconcileAdtyPaymentOrphanForActor(id int64, request model.PaymentOrphanReviewRequest, actor model.AdtyRefundActor,
	prepareAudit func(*model.PaymentOrphanReview) model.AuditLog) (*model.PaymentOrphanReview, *model.AuditLog, error) {
	input, err := prepareOrphanReversal(id, request)
	if err != nil {
		return nil, nil, err
	}
	input.Actor = actor
	var review *model.PaymentOrphanReview
	var audit *model.AuditLog
	_, err = applyAdtyExternalReversalForActor(input, func(tx *gorm.DB, linked *model.PaymentOrphanReview, replay bool) error {
		review = linked
		if replay {
			return nil
		}
		entry := prepareAudit(linked)
		audit = &entry
		return model.AppendAuditIntentTx(tx, entry)
	})
	if err != nil {
		return nil, nil, err
	}
	return review, audit, nil
}

func applyAdtyExternalReversalForActor(input model.AdtyExternalReversalInput, onReview func(*gorm.DB, *model.PaymentOrphanReview, bool) error) (*model.AdtyFinancialAdjustment, error) {
	if model.DB == nil {
		return nil, gorm.ErrInvalidDB
	}
	normalized, err := model.NormalizeAdtyExternalReversalInput(input)
	if err != nil {
		return nil, err
	}
	if normalized.Actor.OperatorID <= 0 || normalized.Actor.Role != common.RoleRootUser ||
		normalized.Actor.OwnerSiteID != 0 || normalized.Actor.DenyAdminTarget {
		return nil, model.ErrUserQuotaPermission
	}

	var adjustment *model.AdtyFinancialAdjustment
	var auditEvent *model.AuditLog
	var changedUserID int
	var referralQuotaUsers map[int]struct{}
	var reclaimedQuota int64
	var tierCollector *model.AdtyPostCommitTierRefreshCollector
	apply := func(rawTx *gorm.DB) error {
		adjustment, auditEvent, changedUserID, reclaimedQuota = nil, nil, 0, 0
		referralQuotaUsers = make(map[int]struct{})
		tx, collector := model.WithAdtyPostCommitTierRefresh(rawTx)
		tierCollector = collector

		var hint model.PaymentOrder
		if err := tx.Select("trade_no", "user_id", "team_id", "site_id", "site_owner_user_id").
			Where("trade_no = ?", normalized.TradeNo).Limit(1).Find(&hint).Error; err != nil {
			return err
		}
		if hint.TradeNo == "" {
			return gorm.ErrRecordNotFound
		}
		referral, err := discoverExternalReferralTx(tx, &hint)
		if err != nil {
			return err
		}
		earnings, err := discoverExternalEarningsTx(tx, &hint)
		if err != nil {
			return err
		}
		// Source batches may have followed customers through a site close. Gather
		// their current financial sites before taking the payment-order lock.
		siteIDs := make(map[int]struct{})
		if hint.SiteId > 0 {
			siteIDs[hint.SiteId] = struct{}{}
		}
		for _, entry := range referral {
			if entry.Spend.SiteId > 0 {
				siteIDs[entry.Spend.SiteId] = struct{}{}
			}
		}
		for _, entry := range earnings {
			siteIDs[entry.Sale.SiteId] = struct{}{}
			if entry.ParentID > 0 {
				siteIDs[entry.ParentID] = struct{}{}
			}
		}
		var batchSites []int
		if err := tx.Model(&model.AdtyFundBatch{}).
			Where("owner_type = ? AND owner_id = ? AND user_id = ? AND source = ? AND site_id > 0",
				model.AdtyBalanceOwnerUser, int64(hint.UserId), hint.UserId, hint.TradeNo).
			Distinct("site_id").Pluck("site_id", &batchSites).Error; err != nil {
			return err
		}
		for _, siteID := range batchSites {
			siteIDs[siteID] = struct{}{}
		}
		orderedSites := make([]int, 0, len(siteIDs))
		for siteID := range siteIDs {
			orderedSites = append(orderedSites, siteID)
		}
		sort.Ints(orderedSites)
		lockedSites := make(map[int]model.AdtySite, len(orderedSites))
		for _, siteID := range orderedSites {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
				return err
			}
			lockedSites[siteID] = site
		}

		var order model.PaymentOrder
		if err := model.AdtyLockForUpdate(tx).Where("trade_no = ?", normalized.TradeNo).Take(&order).Error; err != nil {
			return err
		}
		if order.UserId != hint.UserId || order.SiteId != hint.SiteId || order.TeamId != hint.TeamId {
			return model.ErrBillingOperationConflict
		}
		var team model.AdtyTeam
		if order.TeamId > 0 {
			if err := model.AdtyLockForUpdate(tx).First(&team, order.TeamId).Error; err != nil {
				return err
			}
		}

		userIDs := map[int]struct{}{normalized.Actor.OperatorID: {}, order.UserId: {}}
		for _, entry := range referral {
			if entry.Commission.AffiliateUserId > 0 {
				userIDs[entry.Commission.AffiliateUserId] = struct{}{}
			}
		}
		if order.SiteOwnerUserId > 0 {
			userIDs[order.SiteOwnerUserId] = struct{}{}
		}
		if team.LeaderUserId > 0 {
			userIDs[team.LeaderUserId] = struct{}{}
		}
		for _, site := range lockedSites {
			if site.OwnerUserId > 0 {
				userIDs[site.OwnerUserId] = struct{}{}
			}
		}
		orderedUsers := make([]int, 0, len(userIDs))
		for userID := range userIDs {
			if userID > 0 {
				orderedUsers = append(orderedUsers, userID)
			}
		}
		sort.Ints(orderedUsers)
		users := make(map[int]model.User, len(orderedUsers))
		for _, userID := range orderedUsers {
			var user model.User
			res := model.AdtyLockForUpdate(tx).Unscoped().Where("id = ?", userID).Limit(1).Find(&user)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				users[userID] = user
			}
		}
		root, hasRoot := users[normalized.Actor.OperatorID]
		if !hasRoot || root.DeletedAt.Valid || root.Id != normalized.Actor.OperatorID || root.Role != common.RoleRootUser ||
			root.Status != common.UserStatusEnabled || root.SiteId != 0 || root.StaffSiteId != 0 {
			return model.ErrUserQuotaPermission
		}

		var replay bool
		adjustment, replay, err = model.PrepareAdtyExternalReversalTx(tx, &order, normalized)
		if err != nil {
			return err
		}
		if adjustment == nil || adjustment.ReversalDetails.Data == nil {
			return model.ErrAdtyExternalReversalInvalid
		}
		activeRefund, err := model.HasActiveManualRefundOccupancyTx(tx, order.TradeNo)
		if err != nil {
			return err
		}
		if activeRefund && !replay {
			return model.ErrAdtyExternalReversalInvalid
		}
		orphan, err := model.LockAdtyExternalReversalOrphanTx(tx, &order, normalized)
		if err != nil {
			return err
		}
		if replay {
			if orphan != nil && (orphan.Status != model.PaymentOrphanStatusReversalReconciled || orphan.Review.AdjustmentID != adjustment.Id) {
				return model.ErrAdtyIdempotencyConflict
			}
			if onReview != nil {
				return onReview(tx, orphan.Review, true)
			}
			return nil
		}
		if orphan != nil && orphan.Status == model.PaymentOrphanStatusReversalReconciled {
			return model.ErrAdtyIdempotencyConflict
		}
		// B-01: Block new external reversals while any reviewing fund anomaly covers
		// the order, customer, team leader, involved site/owner, or referral affiliate.
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:    order.SiteId,
			AccountID: order.UserId,
			OrderRef:  order.TradeNo,
		}); err != nil {
			return err
		}
		if order.TeamId > 0 && team.LeaderUserId > 0 && team.LeaderUserId != order.UserId {
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:    order.SiteId,
				AccountID: team.LeaderUserId,
				OrderRef:  order.TradeNo,
			}); err != nil {
				return err
			}
		}
		for _, siteID := range orderedSites {
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:    siteID,
				AccountID: lockedSites[siteID].OwnerUserId,
				OrderRef:  order.TradeNo,
			}); err != nil {
				return err
			}
		}
		for _, entry := range referral {
			commSiteID := entry.Commission.SiteId
			if commSiteID <= 0 {
				commSiteID = order.SiteId
			}
			if entry.Commission.AffiliateUserId > 0 || commSiteID > 0 {
				if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
					SiteID:    commSiteID,
					AccountID: entry.Commission.AffiliateUserId,
					OrderRef:  order.TradeNo,
				}); err != nil {
					return err
				}
			}
			if src := strings.TrimSpace(entry.Commission.SourceTradeNo); src != "" && src != order.TradeNo {
				if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
					SiteID:    commSiteID,
					AccountID: entry.Commission.AffiliateUserId,
					OrderRef:  src,
				}); err != nil {
					return err
				}
			}
		}
		earningKeys := make([]string, 0, len(earnings))
		for k := range earnings {
			earningKeys = append(earningKeys, k)
		}
		slices.Sort(earningKeys)
		for _, k := range earningKeys {
			entry := earnings[k]
			src := strings.TrimSpace(entry.CommissionSourceTradeNo)
			if entry.ParentID <= 0 || src == "" || src == order.TradeNo {
				continue
			}
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:    entry.ParentID,
				AccountID: lockedSites[entry.ParentID].OwnerUserId,
				OrderRef:  src,
			}); err != nil {
				return err
			}
		}
		facts := adjustment.ReversalDetails.Data
		principalToReclaim := facts.ProcessingPrincipalQuota
		bonusToReclaim := facts.ProcessingBonusQuota
		if principalToReclaim < 0 || bonusToReclaim < 0 {
			return model.ErrAdtyExternalReversalInvalid
		}
		finish := func() error {
			var err error
			auditEvent, err = finalizeAdtyExternalReversalTx(tx, adjustment, &order, orphan, root)
			if err != nil {
				return err
			}
			if onReview != nil {
				return onReview(tx, orphan.Review, false)
			}
			return nil
		}
		// A fully covered provider fact only links the historical debit. In
		// particular it must not touch current gifts, allocations or wallets.
		if principalToReclaim == 0 && bonusToReclaim == 0 {
			balance := team.SharedQuota
			if order.TeamId == 0 {
				customer := users[order.UserId]
				available, err := externalReversalAvailableQuota(customer)
				if err != nil {
					return err
				}
				balance = int64(available)
				adjustment.RawBefore, adjustment.RawAfter = customer.Quota, customer.Quota
			}
			adjustment.DeltaQuota = 0
			adjustment.BalanceBefore, adjustment.BalanceAfter = balance, balance
			return finish()
		}
		if err := lockExternalRevenueTx(tx, &order, referral, earnings); err != nil {
			return err
		}
		model.RecordAdtyPostCommitTierRefreshTx(tx, order.SiteId)

		// Gift-guarantee hooks and the original site operating-principal debit
		// share a wallet lock chain. Lock each wallet kind across sites in
		// ascending site order before touching a source lot or earning event.
		for _, kind := range []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating} {
			var wallets []model.AdtySiteWallet
			if len(orderedSites) == 0 {
				break
			}
			if err := model.AdtyLockForUpdate(tx).Where("site_id IN ? AND kind = ?", orderedSites, kind).
				Order("site_id ASC").Find(&wallets).Error; err != nil {
				return err
			}
		}
		if bonusToReclaim > 0 {
			if err := shrinkExternalReversalPendingGiftTx(tx, &order, adjustment); err != nil {
				return err
			}
			bonusToReclaim -= facts.CanceledPendingBonusQuota
		}

		shares := make([]model.AdtyExternalReversalBatchShare, 0)
		var balanceBefore, balanceAfter int64
		var rawBefore, rawAfter int
		var permanentBonusRevoke int64
		if order.TeamId > 0 {
			if bonusToReclaim > 0 {
				return model.ErrAdtyExternalReversalInvalid
			}
		} else {
			customer, hasCustomer := users[order.UserId]
			var available int
			if hasCustomer {
				expired, err := model.ExpireOverdueAdtyGiftBatchesForUserTx(tx, customer.Id, time.Now())
				if err != nil {
					return err
				}
				if expired > 0 {
					changedUserID = customer.Id
					if err := tx.Unscoped().First(&customer, customer.Id).Error; err != nil {
						return err
					}
				}
				available, err = externalReversalAvailableQuota(customer)
				if err != nil {
					return err
				}
			}
			principalCap := min(principalToReclaim, int64(available))
			shares, err = model.ReclaimAdtyExternalReversalLotsTx(tx, order.UserId, order.TradeNo, principalCap, 0)
			if err != nil {
				return err
			}
			var reclaimedPrincipal int64
			for _, share := range shares {
				reclaimedPrincipal += share.Taken
			}
			// The balance cap follows actual source recovery. Consumed or
			// missing principal cannot reserve the gift lot's available quota.
			bonusCap := min(bonusToReclaim, int64(available)-reclaimedPrincipal)
			bonusShares, err := model.ReclaimAdtyExternalReversalLotsTx(tx, order.UserId, order.TradeNo, 0, bonusCap)
			if err != nil {
				return err
			}
			shares = append(shares, bonusShares...)
			for _, share := range shares {
				if share.Kind == model.AdtyFundBatchKindPrincipal && share.SiteID > 0 {
					lockedSite, locked := lockedSites[share.SiteID]
					if !locked {
						return errExternalReversalParticipantsChanged
					}
					if lockedSite.Status != model.AdtySiteStatusClosed {
						if err := adtyReduceOperatingPrincipalTx(tx, share.SiteID, order.UserId, share.Taken,
							"financial_adjustment", strconv.FormatInt(adjustment.Id, 10),
							fmt.Sprintf("external-reversal:%d:principal:%d", adjustment.Id, share.BatchID)); err != nil {
							return err
						}
						model.RecordAdtyPostCommitTierRefreshTx(tx, share.SiteID)
					}
				}
				if share.Kind == model.AdtyFundBatchKindPrincipal {
					facts.ReclaimedPrincipalQuota += share.Taken
				} else {
					facts.ReclaimedBonusQuota += share.Taken
					if share.PermanentBonusRevoke {
						permanentBonusRevoke += share.Taken
					}
				}
				facts.Sources = append(facts.Sources, model.AdtyExternalReversalSource{BatchID: share.BatchID,
					Kind: share.Kind, Source: order.TradeNo, OwnerType: model.AdtyBalanceOwnerUser,
					OwnerID: int64(order.UserId), Quota: share.Taken, ReclaimedQuota: share.Taken,
					InFlightQuota: share.Held})
			}
			actual := facts.ReclaimedPrincipalQuota + facts.ReclaimedBonusQuota
			balanceBefore = int64(available)
			balanceAfter = balanceBefore - actual
			rawBefore = customer.Quota
			rawAfter = customer.Quota
			if actual > 0 {
				before, debited, err := model.AdtyDebitUserQuotaTx(tx, customer.Id, actual)
				if err != nil {
					return err
				}
				if before != balanceBefore || debited != actual {
					return model.ErrBillingOperationConflict
				}
				ledgerKey := fmt.Sprintf("external-reversal:%d:wallet", adjustment.Id)
				ledger := &model.AdtyBalanceLedger{UserId: customer.Id, DeltaQuota: -actual,
					BalanceBefore: balanceBefore, BalanceAfter: balanceAfter, Type: "external_reversal",
					RefType: "financial_adjustment", RefId: strconv.FormatInt(adjustment.Id, 10),
					Reason: normalized.Reason, OperatorId: root.Id, IdempotencyKey: &ledgerKey}
				if err := model.InsertAdtyLedgerTx(tx, ledger); err != nil {
					return err
				}
				adjustment.LedgerId = ledger.Id
				changedUserID, reclaimedQuota = customer.Id, actual
				rawAfter = int(int64(customer.Quota) - actual)
			}
		}
		if order.TeamId > 0 {
			var teamBefore int64
			var teamShares []model.AdtyExternalReversalBatchShare
			teamBefore, teamShares, err = model.ReclaimAdtyExternalReversalTeamLotTx(tx, &team, order.TradeNo, principalToReclaim)
			if err != nil {
				return err
			}
			var taken int64
			balanceBefore, balanceAfter = teamBefore, teamBefore
			for _, share := range teamShares {
				taken += share.Taken
				facts.ReclaimedPrincipalQuota += share.Taken
				shares = append(shares, share)
				facts.Sources = append(facts.Sources, model.AdtyExternalReversalSource{BatchID: share.BatchID,
					Kind: share.Kind, Source: order.TradeNo, OwnerType: model.AdtyBalanceOwnerTeam,
					OwnerID: order.TeamId, Quota: share.Taken, ReclaimedQuota: share.Taken, InFlightQuota: share.Held})
			}
			if taken > 0 {
				if team.SharedQuota < taken || team.SharedQuota-taken < 0 {
					return model.ErrBillingOperationConflict
				}
				team.SharedQuota -= taken
				teamUpdate := tx.Model(&model.AdtyTeam{}).Where("id = ? AND shared_quota >= ?", team.Id, taken).
					Update("shared_quota", gorm.Expr("shared_quota - ?", taken))
				if teamUpdate.Error != nil {
					return teamUpdate.Error
				}
				if teamUpdate.RowsAffected != 1 {
					return model.ErrBillingOperationConflict
				}
				ledger := &model.AdtyTeamLedger{TeamId: team.Id, DeltaQuota: -taken,
					BalanceBefore: teamBefore, BalanceAfter: team.SharedQuota, Type: "external_reversal",
					RefId: strconv.FormatInt(adjustment.Id, 10), ActorUserId: root.Id,
					IdempotencyKey: fmt.Sprintf("external-reversal:%d:team", adjustment.Id)}
				if err := model.CreateAdtyTeamLedgerTx(tx, ledger); err != nil {
					return err
				}
				adjustment.LedgerId = ledger.Id
				balanceBefore, balanceAfter, reclaimedQuota = teamBefore, team.SharedQuota, taken
			}
		}

		facts.ConsumedQuota = 0
		facts.InFlightQuota = 0
		facts.UnattributedQuota = 0
		planKind := func(ownerType string, ownerID int64, userID int, kind string, requested int64) error {
			requested = max(requested, int64(0))
			attributed, consumed, inFlight, err := model.PlanAdtyExternalReversalSourcesByKindTx(tx,
				ownerType, ownerID, userID, order.TradeNo, kind, requested)
			if err != nil {
				return err
			}
			facts.ConsumedQuota += consumed
			facts.InFlightQuota += inFlight
			for _, share := range attributed {
				source := model.AdtyExternalReversalSource{AllocationID: share.AllocationID,
					BatchID: share.BatchID, OperationID: share.OperationID, OwnerType: share.OwnerType,
					OwnerID: share.OwnerID, Kind: share.Kind, Source: share.Source, Quota: share.Quota,
					ConsumedQuota: share.ConsumedQuota, InFlightQuota: share.InFlightQuota,
					ReversalQuota: share.AttributedQuota}
				entry, hasReferral := referral[share.OperationID]
				earning, hasSale := earnings[share.OperationID]
				personalPrincipal := ownerType == model.AdtyBalanceOwnerUser && kind == model.AdtyFundBatchKindPrincipal
				referralTrack := &facts.MainReferral
				if entry.Spend.SiteId > 0 || !hasReferral && order.SiteId > 0 {
					referralTrack = &facts.SiteInvite
				}
				var personal, partner, spread model.AdtyExternalReversalTrack
				var quotaUser int
				needsSale := hasSale || entry.Spend.SiteId > 0
				if !needsSale && !hasReferral && order.SiteId > 0 {
					hasOpTable, opTblErr := model.AdtyTableExists(tx, &model.BillingOperation{})
					if opTblErr != nil {
						return opTblErr
					}
					if !hasOpTable {
						needsSale = true
					} else {
						var op model.BillingOperation
						if opErr := tx.Select("operation_key, site_id").
							Where("operation_key = ?", share.OperationID).Limit(1).Find(&op).Error; opErr != nil {
							return opErr
						}
						// Fail closed unless the billing operation proves the spend itself ran on the
						// main site (for example, a permanent bonus carried over after subsite close).
						if op.OperationKey == "" || op.SiteId > 0 {
							needsSale = true
						}
					}
				}
				err := tx.Transaction(func(inner *gorm.DB) error {
					if personalPrincipal {
						if !hasReferral || entry.NeedsReview {
							return errReferralRefundNeedsReview
						}
						var err error
						personal, quotaUser, err = applyExternalReferralTx(inner, adjustment.Id, share, entry)
						if err != nil {
							return err
						}
					}
					if needsSale {
						if !hasSale {
							return errReferralRefundNeedsReview
						}
						var err error
						partner, spread, err = applyExternalSaleTx(inner, adjustment.Id, share, earning)
						if err != nil {
							return err
						}
					}
					return model.RecordAdtyExternalReversalAttributionTx(inner, share.AllocationID, share.AttributedQuota)
				})
				if errors.Is(err, errReferralRefundNeedsReview) {
					source.ReviewReason = "Original revenue accounting could not be verified"
					if personalPrincipal {
						referralTrack.NeedsReview, referralTrack.ReviewReason = true, source.ReviewReason
					}
					if needsSale {
						facts.SitePartner.NeedsReview, facts.SitePartner.ReviewReason = true, source.ReviewReason
						facts.SiteSpread.NeedsReview, facts.SiteSpread.ReviewReason = true, source.ReviewReason
					}
				} else if err != nil {
					return err
				} else {
					source.ExternalAttributedQuota = share.AttributedQuota
					addExternalReversalTrack(referralTrack, personal)
					addExternalReversalTrack(&facts.SitePartner, partner)
					addExternalReversalTrack(&facts.SiteSpread, spread)
					if quotaUser > 0 {
						referralQuotaUsers[quotaUser] = struct{}{}
					}
				}
				facts.Sources = append(facts.Sources, source)
			}
			facts.UnattributedQuota += requested - consumed - inFlight
			return nil
		}
		if order.TeamId > 0 {
			if err := planKind(model.AdtyBalanceOwnerTeam, order.TeamId, 0, "topup",
				principalToReclaim-facts.ReclaimedPrincipalQuota); err != nil {
				return err
			}
		} else {
			if err := planKind(model.AdtyBalanceOwnerUser, int64(order.UserId), order.UserId,
				model.AdtyFundBatchKindPrincipal, principalToReclaim-facts.ReclaimedPrincipalQuota); err != nil {
				return err
			}
			if err := planKind(model.AdtyBalanceOwnerUser, int64(order.UserId), order.UserId,
				model.AdtyFundBatchKindBonus, bonusToReclaim-facts.ReclaimedBonusQuota); err != nil {
				return err
			}
			if err := releaseSiteGiftGuaranteeForSourceTx(tx, order.UserId, order.TradeNo, permanentBonusRevoke); err != nil {
				return err
			}
		}
		facts.UnrecoveredPrincipalQuota = max(principalToReclaim-facts.ReclaimedPrincipalQuota, 0)
		facts.UnrecoveredBonusQuota = max(bonusToReclaim-facts.ReclaimedBonusQuota, 0)
		facts.UnrecoveredQuota = facts.UnrecoveredPrincipalQuota + facts.UnrecoveredBonusQuota
		facts.UnrecoveredUSD = decimal.NewFromInt(facts.UnrecoveredQuota).Div(common.QuotaPerUnitDecimal())
		facts.NeedsReview = facts.UnrecoveredQuota > 0 || facts.ConsumedQuota > 0 || facts.InFlightQuota > 0 || facts.UnattributedQuota > 0
		if facts.NeedsReview {
			facts.ReviewReason = "Verified provider reversal includes unrecovered, consumed, reserved, or unattributed original-source shares"
			if err := upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
				Kind: "external_reversal_shortfall", Ref: strconv.FormatInt(adjustment.Id, 10),
				OrderRef: order.TradeNo, SiteID: order.SiteId, AccountID: order.UserId,
				Difference: facts.UnrecoveredUSD.String(),
				Evidence: mustAnomalyEvidence(map[string]any{"adjustment_id": adjustment.Id,
					"cumulative_principal_quota": facts.CumulativePrincipalQuota,
					"reclaimed_principal_quota":  facts.ReclaimedPrincipalQuota,
					"reclaimed_bonus_quota":      facts.ReclaimedBonusQuota,
					"consumed_quota":             facts.ConsumedQuota, "in_flight_quota": facts.InFlightQuota,
					"unattributed_quota": facts.UnattributedQuota}),
			}); err != nil {
				return err
			}
		}
		adjustment.DeltaQuota = -reclaimedQuota
		adjustment.BalanceBefore, adjustment.BalanceAfter = balanceBefore, balanceAfter
		adjustment.RawBefore, adjustment.RawAfter = rawBefore, rawAfter
		return finish()
	}
	for range 3 {
		err = model.DB.Transaction(apply)
		if !errors.Is(err, errExternalReversalParticipantsChanged) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	if adjustment == nil {
		return nil, model.ErrAdtyExternalReversalInvalid
	}
	if auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if changedUserID > 0 {
		referralQuotaUsers[changedUserID] = struct{}{}
	}
	for userID := range referralQuotaUsers {
		model.AdtySyncUserQuotaCache(userID, "verified provider reversal")
	}
	model.FlushAdtyPostCommitTierRefresh(tierCollector)
	return adjustment, nil
}

var errExternalReversalParticipantsChanged = errors.New("external reversal participants changed")

func externalReversalAvailableQuota(customer model.User) (int, error) {
	logical := decimal.NewFromInt(int64(customer.Quota)).Add(decimal.NewFromInt(int64(customer.QuotaPending)))
	return common.WalletQuotaFromDecimalStrict(decimal.Max(logical, decimal.Zero))
}

func finalizeAdtyExternalReversalTx(tx *gorm.DB, adjustment *model.AdtyFinancialAdjustment, order *model.PaymentOrder,
	orphan *model.PaymentOrphanEvent, root model.User) (*model.AuditLog, error) {
	facts := adjustment.ReversalDetails.Data
	if err := tx.Model(adjustment).Updates(map[string]any{
		"reversal_details": adjustment.ReversalDetails,
		"delta_quota":      adjustment.DeltaQuota,
		"balance_before":   adjustment.BalanceBefore,
		"balance_after":    adjustment.BalanceAfter,
		"raw_before":       adjustment.RawBefore,
		"raw_after":        adjustment.RawAfter,
		"ledger_id":        adjustment.LedgerId,
	}).Error; err != nil {
		return nil, err
	}
	if err := model.LinkAdtyExternalReversalOrphanTx(tx, orphan, adjustment); err != nil {
		return nil, err
	}
	auditSiteID := order.SiteId
	before := map[string]any{"cumulative_principal_quota": facts.PriorPrincipalQuota, "order_status": order.Status}
	after := map[string]any{"adjustment_id": adjustment.Id, "external_event_id": facts.Request.ExternalEventID,
		"cumulative_external_amount": facts.Request.CumulativeExternalAmount,
		"cumulative_principal_quota": facts.CumulativePrincipalQuota,
		"processing_principal_quota": facts.ProcessingPrincipalQuota,
		"processing_bonus_quota":     facts.ProcessingBonusQuota,
		"reclaimed_principal_quota":  facts.ReclaimedPrincipalQuota,
		"reclaimed_bonus_quota":      facts.ReclaimedBonusQuota,
		"unrecovered_quota":          facts.UnrecoveredQuota, "needs_review": facts.NeedsReview,
		"proof_recorded": facts.Request.Proof != "", "idempotency_key": facts.Request.IdempotencyKey}
	if orphan != nil {
		after["orphan_id"], after["review_id"] = orphan.ID, orphan.ReviewID
		after["refund_ledger_id"] = orphan.Review.RefundLedgerID
	}
	event, err := model.PrepareOfficialAuditLog(nil, model.OfficialAuditWrite{
		UserId: root.Id, Username: root.Username, ActorRole: root.Role, SiteID: model.OfficialAuditSiteIDPointer(auditSiteID),
		ObjectType: "financial_adjustment", ObjectID: strconv.FormatInt(adjustment.Id, 10),
		Action: "adty.topup.external_reversal", Category: model.AuditCategoryOperation,
		Content: "Verified provider reversal", Before: before, After: after, Reason: facts.Request.Reason,
		ApprovalRef: facts.Request.IdempotencyKey, Result: model.AuditResultSuccess, Success: true})
	if err != nil {
		return nil, err
	}
	if err := model.AppendAuditIntentTx(tx, event); err != nil {
		return nil, err
	}
	return &event, nil
}

// The payment order, user and any original guarantee wallets are locked.
func shrinkExternalReversalPendingGiftTx(tx *gorm.DB, order *model.PaymentOrder, adjustment *model.AdtyFinancialAdjustment) error {
	status := order.GiftFulfillmentStatus
	if status != model.AdtyGiftFulfillmentPending && status != model.AdtyGiftFulfillmentPendingReview {
		return nil
	}
	facts := adjustment.ReversalDetails.Data
	var gift model.AdtyGiftFulfillment
	if err := model.AdtyLockForUpdate(tx).Where("trade_no = ?", order.TradeNo).Take(&gift).Error; err != nil {
		return err
	}
	if gift.UserId != order.UserId || gift.SiteId != order.SiteId || gift.Status != status || gift.BonusQuota < 0 {
		return model.ErrBillingOperationConflict
	}
	scale := common.QuotaPerUnitDecimal()
	originalQuota := order.BonusUSD.Mul(scale).Floor().IntPart()
	targetQuota := min(gift.BonusQuota, originalQuota-facts.CumulativeBonusQuota)
	amount := decimal.RequireFromString(facts.Request.CumulativeExternalAmount)
	remainingUSD := order.BonusUSD.Mul(order.PaidAmount.Sub(amount)).DivRound(order.PaidAmount, 8)
	// Preserve the integer remainder of the original promise. Rounding the
	// reclaimed and retained portions down separately would lose a quota.
	remainingUSD = decimal.Min(gift.BonusUSD, decimal.Max(remainingUSD, decimal.NewFromInt(targetQuota).Div(scale)))
	if targetQuota == gift.BonusQuota && remainingUSD.Equal(gift.BonusUSD) {
		return nil
	}
	canceled := gift.BonusQuota - targetQuota
	if canceled < 0 || canceled > facts.CumulativeBonusQuota-facts.PriorBonusQuota {
		return model.ErrBillingOperationConflict
	}
	action := "shrunk_on_provider_reversal"
	if targetQuota == 0 {
		status, action = model.AdtyGiftFulfillmentCanceled, "canceled_on_provider_reversal"
		remainingUSD = decimal.Zero
	}
	history := adtyGiftFulfillmentHistory(gift.History, map[string]any{
		"at": common.GetTimestamp(), "action": action, "adjustment_id": adjustment.Id,
		"bonus_usd": remainingUSD.String(), "bonus_quota": targetQuota, "canceled_quota": canceled,
	})
	if err := tx.Model(&gift).Updates(map[string]any{
		"status": status, "bonus_usd": remainingUSD, "bonus_quota": targetQuota,
		"history": history, "updated_at": common.GetTimestamp(),
	}).Error; err != nil {
		return err
	}
	if status != order.GiftFulfillmentStatus {
		if err := tx.Model(order).Update("gift_fulfillment_status", status).Error; err != nil {
			return err
		}
	}
	facts.CanceledPendingBonusQuota = canceled
	return nil
}

type externalReferralEntry struct {
	Spend       model.AdtyOperatingPrincipalEvent
	Commission  model.ReferralCommission
	NeedsReview bool
}

type externalEarningEntry struct {
	Sale                    model.AdtySiteEarningEvent
	ParentID                int
	CommissionID            int
	CommissionSourceTradeNo string
	NeedsReview             bool
}

func discoverExternalEarningsTx(tx *gorm.DB, order *model.PaymentOrder) (map[string]externalEarningEntry, error) {
	entries := make(map[string]externalEarningEntry)
	hasTable, err := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{})
	if err != nil || !hasTable {
		return entries, err
	}
	ownerType, ownerID := model.AdtyBalanceOwnerUser, int64(order.UserId)
	if order.TeamId > 0 {
		ownerType, ownerID = model.AdtyBalanceOwnerTeam, order.TeamId
	}
	keys := tx.Table("adty_fund_allocations AS a").Select("a.operation_id").
		Joins("JOIN adty_fund_batches AS b ON b.id = a.batch_id").
		Where("b.owner_type = ? AND b.owner_id = ? AND b.source = ? AND a.owner_type = b.owner_type AND a.owner_id = b.owner_id AND a.user_id = b.user_id",
			ownerType, ownerID, order.TradeNo)
	var sales []model.AdtySiteEarningEvent
	if err := tx.Where("operation_key IN (?) AND quota > 0 AND site_id > 0", keys).Order("operation_key ASC").Find(&sales).Error; err != nil {
		return nil, err
	}
	for _, sale := range sales {
		entry := externalEarningEntry{Sale: sale, NeedsReview: order.TeamId == 0 && sale.UserId != order.UserId}
		if model.AdtyEarningIsSkipped(sale.ReviewStatus) {
			entries[sale.OperationKey] = entry
			continue
		}
		if facts := sale.PartnerAccounting.Data; facts != nil && facts.Basis != nil {
			entry.CommissionID = facts.Basis.CommissionID
		}
		var rows []model.ReferralCommission
		if entry.CommissionID > 0 {
			if err := tx.Where("id = ? AND program_kind = ? AND referred_site_id = ?", entry.CommissionID,
				model.ReferralProgramSitePartner, sale.SiteId).Find(&rows).Error; err != nil {
				return nil, err
			}
			entry.NeedsReview = entry.NeedsReview || len(rows) != 1
		} else if sale.Projected && (sale.PartnerAccounting.Data == nil || sale.PartnerAccounting.Data.Basis == nil) {
			if err := tx.Where("program_kind = ? AND referred_site_id = ? AND hour_slot = ?",
				model.ReferralProgramSitePartner, sale.SiteId, sale.HourSlot).Limit(2).Find(&rows).Error; err != nil {
				return nil, err
			}
			entry.NeedsReview = entry.NeedsReview || len(rows) > 1
			if len(rows) == 0 {
				var site model.AdtySite
				if err := tx.Select("id", "referrer_site_id", "referrer_bound_at").First(&site, sale.SiteId).Error; err != nil {
					return nil, err
				}
				// Binding is immutable once created. A sale from a site
				// that could have an outstanding posting needs review.
				entry.NeedsReview = entry.NeedsReview || site.ReferrerSiteId > 0
			}
		}
		if len(rows) == 1 {
			entry.ParentID, entry.CommissionID, entry.CommissionSourceTradeNo = rows[0].SiteId, rows[0].Id, rows[0].SourceTradeNo
		}
		entries[sale.OperationKey] = entry
	}
	return entries, nil
}

func addExternalReversalTrack(total *model.AdtyExternalReversalTrack, delta model.AdtyExternalReversalTrack) {
	total.ResponsibleUSD = total.ResponsibleUSD.Add(delta.ResponsibleUSD)
	total.RecoveredUSD = total.RecoveredUSD.Add(delta.RecoveredUSD)
	total.CarryUSD = total.CarryUSD.Add(delta.CarryUSD)
}

func applyExternalSaleTx(tx *gorm.DB, adjustmentID int64, share model.AdtyExternalAttributedShare, entry externalEarningEntry) (partner, spread model.AdtyExternalReversalTrack, err error) {
	if entry.NeedsReview {
		return partner, spread, errReferralRefundNeedsReview
	}
	sale := entry.Sale
	if err = tx.First(&sale, "operation_key = ?", sale.OperationKey).Error; err != nil {
		return
	}
	if model.AdtyEarningIsSkipped(sale.ReviewStatus) {
		return
	}
	if sale.ReviewStatus == model.AdtyEarningNeedsReview {
		return partner, spread, errReferralRefundNeedsReview
	}
	quota := share.AttributedQuota
	var excluded int64
	switch share.Kind {
	case model.AdtyFundBatchKindExpiringBonus, model.AdtyFundBatchKindBonus:
		var batch model.AdtyFundBatch
		if err = tx.First(&batch, share.BatchID).Error; err != nil {
			return
		}
		if batch.IsExpiringGift() {
			excluded = quota
		}
	}
	var previousQuota int64
	if facts := sale.PartnerAccounting.Data; facts != nil && facts.ExternalReversal != nil {
		previousQuota = facts.ExternalReversal.Quota
	}
	if previousQuota < 0 || quota > int64(sale.Quota)-previousQuota {
		return partner, spread, errReferralRefundNeedsReview
	}
	var commission *model.ReferralCommission
	if entry.CommissionID > 0 {
		commission = &model.ReferralCommission{}
		if err = tx.First(commission, entry.CommissionID).Error; err != nil {
			return
		}
	}
	switch {
	case !sale.Projected || commission != nil:
		partner.ResponsibleUSD, _, err = applyPartnerConsumeReversalTx(tx, &sale, commission, model.ReferralReversalVerifiedProvider, quota, excluded)
		if err != nil {
			return
		}
	case sale.PartnerAccounting.Data != nil && sale.PartnerAccounting.Data.Settled:
		// An allegedly settled posting without a source commission is ambiguous.
		return partner, spread, errReferralRefundNeedsReview
	default:
		if sale.PartnerAccounting.Data == nil {
			sale.PartnerAccounting.Data = &model.AdtyPartnerEventAccounting{Version: 1}
		}
		if sale.PartnerAccounting.Data.ExternalReversal == nil {
			sale.PartnerAccounting.Data.ExternalReversal = &model.AdtyEarningExternalReversal{}
		}
		fact := sale.PartnerAccounting.Data.ExternalReversal
		fact.Quota += quota
		fact.ExcludedQuota += excluded
		if err = saveAdtyPartnerEventFactsTx(tx, &sale); err != nil {
			return
		}
	}
	if partner.ResponsibleUSD.IsPositive() {
		partner.RecoveredUSD, partner.CarryUSD, err = recoverExternalPartnerTx(tx, adjustmentID, share.AllocationID, commission, partner.ResponsibleUSD)
		if err != nil {
			return
		}
	}
	if !sale.Projected {
		return
	}
	original := originalPartnerSale(sale)
	_, _, originalSpread, splitErr := adtyDurableEarningSplitTx(tx, &original)
	if splitErr != nil {
		return partner, spread, splitErr
	}
	if originalSpread.IsNegative() {
		return partner, spread, errReferralRefundNeedsReview
	}
	portion := func(q int64) decimal.Decimal {
		return originalSpread.Mul(decimal.NewFromInt(q)).DivRound(decimal.NewFromInt(int64(sale.Quota)), 8)
	}
	spread.ResponsibleUSD = portion(previousQuota + quota).Sub(portion(previousQuota))
	if spread.ResponsibleUSD.IsPositive() {
		var wallet model.AdtySiteWallet
		if err = tx.Where("site_id = ? AND kind = ?", sale.SiteId, model.AdtySiteWalletEarnings).First(&wallet).Error; err != nil {
			return
		}
		spread.RecoveredUSD, spread.CarryUSD, err = applyOriginalSpreadRefundTx(tx, &wallet, &sale, spread.ResponsibleUSD, adjustmentID, share.AllocationID)
	}
	return
}

func recoverExternalPartnerTx(tx *gorm.DB, adjustmentID, allocationID int64, row *model.ReferralCommission, wanted decimal.Decimal) (recovered, carry decimal.Decimal, err error) {
	var unfunded decimal.Decimal
	newClawed := row.ClawedUSD
	newCredited := row.CreditedUSD
	if row.Status == model.ReferralCommissionStatusPending {
		pending := decimal.Max(row.CommissionAmount.Sub(row.OffsetAppliedUSD).Sub(row.CreditedUSD).Sub(row.ClawedUSD), decimal.Zero)
		unfunded = decimal.Min(wanted, pending)
		newClawed = newClawed.Add(unfunded).Round(8)
		updates := map[string]any{"clawed_usd": newClawed}
		if unfunded.Equal(pending) {
			updates["status"] = "settled"
			updates["available_at"] = common.GetTimestamp()
		}
		if err = tx.Model(row).Updates(updates).Error; err != nil {
			return
		}
		row.ClawedUSD = newClawed
		if unfunded.Equal(pending) {
			row.Status = "settled"
		}
	}
	recovered = unfunded
	remainder := wanted.Sub(unfunded)
	if !remainder.IsPositive() {
		return
	}
	var wallet model.AdtySiteWallet
	if err = tx.Where("site_id = ? AND kind = ?", row.SiteId, model.AdtySiteWalletEarnings).First(&wallet).Error; err != nil {
		return
	}
	available := decimal.Max(wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD), decimal.Zero)
	cash := decimal.Min(available, remainder)
	if cash.IsPositive() {
		_, err = applyAdtySiteWalletChangeTx(tx, row.SiteId, model.AdtySiteWalletEarnings, cash.Neg(), AdtySiteWalletChange{
			Type: "external_reversal", RefType: "financial_adjustment", RefID: strconv.FormatInt(adjustmentID, 10),
			Reason:         "Verified provider reversal of original partner commission",
			IdempotencyKey: fmt.Sprintf("external-reversal:%d:partner:%d", adjustmentID, allocationID),
		})
		if err != nil {
			return
		}
		// Keep credited_usd aligned with exact net earnings-wallet cashflow and
		// preserve commission_amount - offset_applied_usd - credited_usd - clawed_usd.
		newCredited = newCredited.Sub(cash).Round(8)
		newClawed = newClawed.Add(cash).Round(8)
		if err = tx.Model(row).Updates(map[string]any{
			"credited_usd": newCredited,
			"clawed_usd":   newClawed,
		}).Error; err != nil {
			return
		}
		row.CreditedUSD = newCredited
		row.ClawedUSD = newClawed
		recovered = recovered.Add(cash)
	}
	carry = remainder.Sub(cash)
	if carry.IsPositive() {
		err = addSiteOwnerNegativeCarryTx(tx, model.AdtyCommissionOffsetScopeSitePartner,
			fmt.Sprintf("partner:%d:%d", row.SiteId, row.ReferredSiteId), carry)
	}
	return
}

// Discover the original spend and posting before taking participant locks.
// The source identity is the allocation's own operation, not its root key.
func discoverExternalReferralTx(tx *gorm.DB, order *model.PaymentOrder) (map[string]externalReferralEntry, error) {
	entries := make(map[string]externalReferralEntry)
	if order.TeamId != 0 {
		return entries, nil
	}
	var keys []string
	if err := tx.Table("adty_fund_allocations AS a").
		Joins("JOIN adty_fund_batches AS b ON b.id = a.batch_id").
		Where("b.owner_type = ? AND b.owner_id = ? AND b.user_id = ? AND b.source = ? AND b.kind = ? AND a.owner_type = b.owner_type AND a.owner_id = b.owner_id AND a.user_id = b.user_id AND a.settled > 0",
			model.AdtyBalanceOwnerUser, order.UserId, order.UserId, order.TradeNo, model.AdtyFundBatchKindPrincipal).
		Distinct("a.operation_id").Pluck("a.operation_id", &keys).Error; err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return entries, nil
	}
	var spends []model.AdtyOperatingPrincipalEvent
	if err := tx.Where("event_type = ? AND direction = 'spend' AND user_id = ? AND operation_key IN ?",
		model.AdtyPrincipalEventTypeConsume, order.UserId, keys).Order("id ASC").Find(&spends).Error; err != nil {
		return nil, err
	}
	for _, spend := range spends {
		if prior, exists := entries[spend.OperationKey]; exists {
			prior.NeedsReview = true
			entries[spend.OperationKey] = prior
			continue
		}
		entry := externalReferralEntry{Spend: spend}
		if spend.Settled && !entry.NeedsReview {
			basis, err := loadReferralSpendBasisTx(tx, spend)
			if errors.Is(err, errReferralRefundNeedsReview) {
				entry.NeedsReview = true
			} else if err != nil {
				return nil, err
			} else if basis.Gross.IsPositive() {
				var rows []model.ReferralCommission
				query := tx.Where("site_id = ? AND source_trade_no = ? AND invitee_user_id = ?", spend.SiteId, basis.TradeNo, spend.UserId)
				if spend.SiteId == 0 {
					query = query.Where("program_kind IN ('', ?) AND source_type = ?", model.ReferralProgramMain, model.ReferralSourceConsume)
				} else {
					query = query.Where("program_kind = ?", model.ReferralProgramSiteInvite)
				}
				if err := query.Limit(2).Find(&rows).Error; err != nil {
					return nil, err
				}
				if len(rows) != 1 || rows[0].AffiliateUserId <= 0 || spend.SiteId == 0 && rows[0].AffiliateId <= 0 {
					entry.NeedsReview = true
				} else {
					entry.Commission = rows[0]
				}
			}
		}
		entries[spend.OperationKey] = entry
	}
	return entries, nil
}

func lockExternalRevenueTx(tx *gorm.DB, order *model.PaymentOrder, observed map[string]externalReferralEntry, earnings map[string]externalEarningEntry) error {
	var eventIDs []int64
	for _, e := range observed {
		eventIDs = append(eventIDs, e.Spend.Id)
	}
	if len(eventIDs) != 0 {
		var events []model.AdtyOperatingPrincipalEvent
		if err := model.AdtyLockForUpdate(tx).Where("id IN ?", eventIDs).Order("id ASC").Find(&events).Error; err != nil {
			return err
		}
	}
	current, err := discoverExternalReferralTx(tx, order)
	if err != nil {
		return err
	}
	if len(current) != len(observed) {
		return errExternalReversalParticipantsChanged
	}
	if len(earnings) > 0 {
		var sales []model.AdtySiteEarningEvent
		if err := model.AdtyLockForUpdate(tx).Where("operation_key IN ?", slices.Sorted(maps.Keys(earnings))).
			Order("operation_key ASC").Find(&sales).Error; err != nil {
			return err
		}
	}
	currentEarnings, err := discoverExternalEarningsTx(tx, order)
	if err != nil {
		return err
	}
	if len(currentEarnings) != len(earnings) {
		return errExternalReversalParticipantsChanged
	}
	for key, old := range earnings {
		now, found := currentEarnings[key]
		if !found || old.Sale.SiteId != now.Sale.SiteId || old.Sale.UserId != now.Sale.UserId ||
			old.ParentID != now.ParentID || old.CommissionID != now.CommissionID ||
			old.CommissionSourceTradeNo != now.CommissionSourceTradeNo {
			return errExternalReversalParticipantsChanged
		}
		earnings[key] = now
	}
	affiliateIDs := make(map[int]struct{})
	for key, old := range observed {
		now, ok := current[key]
		if !ok || old.Spend.Id != now.Spend.Id || old.Spend.SiteId != now.Spend.SiteId ||
			old.Commission.Id != now.Commission.Id || old.Commission.AffiliateId != now.Commission.AffiliateId ||
			old.Commission.AffiliateUserId != now.Commission.AffiliateUserId || old.NeedsReview != now.NeedsReview {
			return errExternalReversalParticipantsChanged
		}
		observed[key] = now
		if now.Commission.AffiliateId > 0 {
			affiliateIDs[now.Commission.AffiliateId] = struct{}{}
		}
	}
	var affiliates []model.ReferralAffiliate
	if len(affiliateIDs) != 0 {
		if err := model.AdtyLockForUpdate(tx).Where("id IN ?", slices.Sorted(maps.Keys(affiliateIDs))).Order("id ASC").Find(&affiliates).Error; err != nil {
			return err
		}
	}
	commissionIDs := make(map[int64]struct{})
	for _, entry := range earnings {
		if entry.CommissionID > 0 {
			commissionIDs[int64(entry.CommissionID)] = struct{}{}
		}
	}
	withdrawalIDs := make(map[int64]struct{})
	collectWithdrawals := func(withdrawals []model.AdtyWithdrawal) {
		for _, withdrawal := range withdrawals {
			withdrawalIDs[withdrawal.Id] = struct{}{}
			for _, item := range withdrawal.Items {
				if item.CommissionId > 0 {
					commissionIDs[item.CommissionId] = struct{}{}
				}
			}
		}
	}
	for _, affiliate := range affiliates {
		withdrawals, err := listMainReferralWithdrawalsForAffiliateTx(tx, affiliate.Id, affiliate.UserId)
		if err != nil {
			return err
		}
		collectWithdrawals(withdrawals)
	}
	type siteInviter struct{ siteID, userID int }
	inviters := make(map[siteInviter]struct{})
	for _, entry := range observed {
		row := entry.Commission
		if row.Id <= 0 {
			continue
		}
		commissionIDs[int64(row.Id)] = struct{}{}
		if row.SiteId > 0 {
			inviters[siteInviter{row.SiteId, row.AffiliateUserId}] = struct{}{}
		}
	}
	for scope := range inviters {
		withdrawals, err := listSiteInviteWithdrawalsByScopeTx(tx, scope.siteID, scope.userID)
		if err != nil {
			return err
		}
		collectWithdrawals(withdrawals)
		var frozen []int64
		if err := tx.Model(&model.ReferralCommission{}).Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND frozen_usd > 0",
			model.ReferralProgramSiteInvite, scope.siteID, scope.userID).Pluck("id", &frozen).Error; err != nil {
			return err
		}
		for _, id := range frozen {
			commissionIDs[id] = struct{}{}
		}
	}
	if len(commissionIDs) != 0 {
		var rows []model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id IN ?", slices.Sorted(maps.Keys(commissionIDs))).Order("id ASC").Find(&rows).Error; err != nil {
			return err
		}
	}
	if len(withdrawalIDs) != 0 {
		var withdrawals []model.AdtyWithdrawal
		if err := model.AdtyLockForUpdate(tx).Where("id IN ?", slices.Sorted(maps.Keys(withdrawalIDs))).Order("id ASC").Find(&withdrawals).Error; err != nil {
			return err
		}
	}
	return nil
}

func applyExternalReferralTx(tx *gorm.DB, adjustmentID int64, share model.AdtyExternalAttributedShare, entry externalReferralEntry) (model.AdtyExternalReversalTrack, int, error) {
	var result model.AdtyExternalReversalTrack
	var spend model.AdtyOperatingPrincipalEvent
	if err := tx.First(&spend, entry.Spend.Id).Error; err != nil {
		return result, 0, err
	}
	trade, wanted, err := reverseReferralSpendAccountingTx(tx, spend, model.ReferralReversalVerifiedProvider, share.AttributedQuota)
	if err != nil {
		return result, 0, err
	}
	var quotaUser int
	if wanted.IsPositive() {
		var row model.ReferralCommission
		if entry.Commission.Id <= 0 || trade != entry.Commission.SourceTradeNo {
			return result, 0, errReferralRefundNeedsReview
		}
		if err := tx.First(&row, entry.Commission.Id).Error; err != nil {
			return result, 0, err
		}
		if row.SiteId > 0 {
			return applyExternalSiteInviteTx(tx, row, wanted)
		}
		account, err := lockReferralAccountTx(tx, row.AffiliateId)
		if err != nil {
			return result, 0, err
		}
		var beforeTotal, beforeBook decimal.Decimal
		if prior := row.ExternalReversal.Data; prior != nil {
			beforeTotal, beforeBook = prior.TotalUSD, prior.BookReducedUSD
		}
		beforeConverted, err := referralCommissionConvertedClawedTx(tx, row.Id)
		if err != nil {
			return result, 0, err
		}
		if err := clawBackSettledCommissionByCauseTx(tx, account, &row, wanted, trade, model.ReferralReversalVerifiedProvider,
			model.ReferralCommissionLedger{CommissionId: row.Id, Type: "commission_clawback_partial",
				RefType: model.ReferralSourceConsume, RefId: trade,
				ExternalRefId: fmt.Sprintf("external-reversal:%d:allocation:%d", adjustmentID, share.AllocationID),
				Remark:        "verified provider reversal"}); err != nil {
			return result, 0, err
		}
		if err := tx.First(&row, row.Id).Error; err != nil {
			return result, 0, err
		}
		afterConverted, err := referralCommissionConvertedClawedTx(tx, row.Id)
		if err != nil {
			return result, 0, err
		}
		if facts := row.ExternalReversal.Data; facts != nil {
			result.ResponsibleUSD = facts.TotalUSD.Sub(beforeTotal)
			converted := afterConverted.Sub(beforeConverted)
			result.RecoveredUSD = decimal.Min(result.ResponsibleUSD, facts.BookReducedUSD.Sub(beforeBook).Add(converted))
			result.CarryUSD = result.ResponsibleUSD.Sub(result.RecoveredUSD)
			if converted.IsPositive() {
				quotaUser = row.AffiliateUserId
			}
		}
	}
	return result, quotaUser, nil
}

func applyExternalSiteInviteTx(tx *gorm.DB, row model.ReferralCommission, wanted decimal.Decimal) (model.AdtyExternalReversalTrack, int, error) {
	var result model.AdtyExternalReversalTrack
	var beforeTotal, beforeDebt decimal.Decimal
	if facts := row.ExternalReversal.Data; facts != nil {
		beforeTotal, beforeDebt = facts.TotalUSD, facts.DebtUSD
	}
	customer := model.PaymentOrder{TradeNo: row.SourceTradeNo, UserId: row.InviteeUserId, SiteId: row.SiteId}
	if err := adtySiteInviteCommissionReversalTx(tx, &customer, model.ReferralReversalVerifiedProvider, wanted); err != nil {
		return result, 0, err
	}
	var after model.ReferralCommission
	if err := tx.First(&after, row.Id).Error; err != nil {
		return result, 0, err
	}
	var quotaUser int
	if facts := after.ExternalReversal.Data; facts != nil {
		result.ResponsibleUSD = facts.TotalUSD.Sub(beforeTotal)
		debt := facts.DebtUSD.Sub(beforeDebt).Add(after.RecoveryUSD.Sub(row.RecoveryUSD)).Add(after.PendingPayoutClawUSD.Sub(row.PendingPayoutClawUSD))
		result.CarryUSD = decimal.Max(decimal.Zero, decimal.Min(debt, result.ResponsibleUSD))
		result.RecoveredUSD = result.ResponsibleUSD.Sub(result.CarryUSD)
		if after.ConvertedClawedUSD.Sub(row.ConvertedClawedUSD).GreaterThan(after.RecoveryUSD.Sub(row.RecoveryUSD)) {
			quotaUser = row.AffiliateUserId
		}
	}
	return result, quotaUser, nil
}
