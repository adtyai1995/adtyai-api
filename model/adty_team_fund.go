package model

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"strings"
)

type adtyTeamRefundSourcesKey struct{}

// A pointer in the transaction context preserves the exact reversed shares
// through team hooks without changing their public settlement interface.
func withAdtyTeamRefundSources(tx *gorm.DB) (*gorm.DB, *[]AdtyReversedFundShare) {
	sources := new([]AdtyReversedFundShare)
	return tx.WithContext(context.WithValue(tx.Statement.Context, adtyTeamRefundSourcesKey{}, sources)), sources
}

// AdtyTeamFundLot is a projection of a team lot stored in unified adty_fund_batches
// with owner_type='team', owner_id=team_id (Remaining == Available).
type AdtyTeamFundLot struct {
	Id          int64
	TeamId      int64
	Kind        string
	Source      string
	Original    int64
	Available   int64
	EffectiveAt int64
	Reclaimed   int64
}

// AdtyTeamFundAllocation is a projection of a team allocation stored in unified
// adty_fund_allocations with owner_type='team', owner_id=team_id (Held == Quota, Settled == Returned).
type AdtyTeamFundAllocation struct {
	Id           int64
	TeamId       int64
	LotId        int64
	OperationKey string
	RootKey      string
	Quota        int64
	Returned     int64
	Reserved     bool
}

func nextTeamFundAllocSeqTx(tx *gorm.DB, lotID int64, opKey string) (int, error) {
	var maxSeq int
	err := tx.Model(&AdtyFundAllocation{}).
		Where("owner_type = ? AND batch_id = ? AND operation_id = ?", AdtyBalanceOwnerTeam, lotID, opKey).
		Select("COALESCE(MAX(seq), 0)").
		Scan(&maxSeq).Error
	return maxSeq + 1, err
}

// Callers hold the team row lock. All lot changes commit with the balance and ledger.
func ApplyAdtyTeamFundMovementTx(tx *gorm.DB, team *AdtyTeam, kind, ref string, delta int64, effectiveAt ...int64) error {
	if kind == "topup" || kind == "credit" {
		at := common.GetTimestamp()
		if len(effectiveAt) > 0 && effectiveAt[0] > 0 {
			at = effectiveAt[0]
		}
		return tx.Create(&AdtyFundBatch{
			OwnerType:   AdtyBalanceOwnerTeam,
			OwnerId:     team.Id,
			UserId:      0,
			Kind:        kind,
			Source:      ref,
			Original:    delta,
			Remaining:   delta,
			EffectiveAt: at,
			Status:      AdtyFundBatchStatusActive,
		}).Error
	}
	root := ref
	var op BillingOperation
	if kind != "spend" {
		if err := tx.Select("earning_root_key", "kind", "stream_wallet_quota").Where("operation_key = ?", ref).Limit(1).Find(&op).Error; err != nil {
			return err
		}
		if op.EarningRootKey != "" {
			root = op.EarningRootKey
		}
	}
	if kind == "refund" {
		// Task/MJ adjustments refund the original charge; a regular request only
		// releases its own allocations, even when other chunks share its root.
		q := tx.Where("owner_type = ? AND owner_id = ? AND held > settled", AdtyBalanceOwnerTeam, team.Id)
		if op.Kind == "task" || op.Kind == "mj_refund" {
			q = q.Where("root_key = ?", root)
		} else if op.Kind == "request" && op.StreamWalletQuota > 0 {
			// The request settles its own reservation and the direct stream
			// charges already included in its cumulative wallet amount.
			chunks := tx.Model(&BillingOperation{}).Select("operation_key").Where("kind = ? AND earning_root_key = ? AND payer_team_id = ?", "direct", root, team.Id)
			q = q.Where("(operation_id = ? OR operation_id IN (?))", ref, chunks)
		} else {
			q = q.Where("operation_id = ?", ref)
		}
		var shares []AdtyFundAllocation
		if err := q.Order("id desc").Find(&shares).Error; err != nil {
			return err
		}
		left := delta
		for _, share := range shares {
			if left == 0 {
				break
			}
			amount := min(left, share.Held-share.Settled)
			var externalOverlap int64
			if !share.Reserved {
				var err error
				externalOverlap, err = consumeExternalRefundOverlapTx(tx, share, amount)
				if err != nil {
					return err
				}
			}
			if share.BatchId > 0 {
				var lot AdtyFundBatch
				if err := tx.Where("owner_type = ? AND owner_id = ? AND id = ?", AdtyBalanceOwnerTeam, team.Id, share.BatchId).
					First(&lot).Error; err != nil {
					return err
				}
				share.Kind, share.Source = lot.Kind, lot.Source
				if err := tx.Model(&lot).Update("remaining", gorm.Expr("remaining + ?", amount)).Error; err != nil {
					return err
				}
			}
			if err := tx.Model(&AdtyFundAllocation{}).Where("id = ?", share.Id).Update("settled", share.Settled+amount).Error; err != nil {
				return err
			}
			if sources, ok := tx.Statement.Context.Value(adtyTeamRefundSourcesKey{}).(*[]AdtyReversedFundShare); ok && !share.Reserved {
				*sources = append(*sources, AdtyReversedFundShare{AllocationID: share.Id, OriginalOperation: share.OperationId,
					BatchId: share.BatchId, Kind: share.Kind, Source: share.Source, Quota: amount, ExternalOverlapQuota: externalOverlap})
			}
			left -= amount
		}
		// Older operations have no source evidence. The residual credit remains
		// unassigned and cannot make a particular top-up refundable.
		return nil
	}
	var tracked int64
	if err := tx.Model(&AdtyFundBatch{}).
		Where("owner_type = ? AND owner_id = ?", AdtyBalanceOwnerTeam, team.Id).
		Select("COALESCE(SUM(remaining),0)").Scan(&tracked).Error; err != nil {
		return err
	}
	if tracked > team.SharedQuota || -delta > team.SharedQuota {
		return ErrBillingOperationConflict
	}
	left := -delta
	record := func(lotID, amount int64) error {
		seq, err := nextTeamFundAllocSeqTx(tx, lotID, ref)
		if err != nil {
			return err
		}
		return tx.Create(&AdtyFundAllocation{
			OwnerType:   AdtyBalanceOwnerTeam,
			OwnerId:     team.Id,
			UserId:      0,
			BatchId:     lotID,
			OperationId: ref,
			Seq:         seq,
			RootKey:     root,
			Held:        amount,
			Settled:     0,
			Reserved:    kind == "reserve",
		}).Error
	}
	if legacy := min(left, team.SharedQuota-tracked); legacy > 0 {
		if err := record(0, legacy); err != nil {
			return err
		}
		left -= legacy
	}
	for left > 0 {
		var lots []AdtyFundBatch
		if err := tx.Where("owner_type = ? AND owner_id = ? AND remaining > 0", AdtyBalanceOwnerTeam, team.Id).
			Order("effective_at, source, id").Limit(64).Find(&lots).Error; err != nil {
			return err
		}
		if len(lots) == 0 {
			return ErrBillingOperationConflict
		}
		for _, lot := range lots {
			amount := min(left, lot.Remaining)
			if err := tx.Model(&AdtyFundBatch{}).Where("id = ?", lot.Id).Update("remaining", lot.Remaining-amount).Error; err != nil {
				return err
			}
			if err := record(lot.Id, amount); err != nil {
				return err
			}
			left -= amount
			if left == 0 {
				break
			}
		}
	}
	return nil
}

func adtyTeamLotReserved(tx *gorm.DB, lotID int64) (int64, error) {
	var held int64
	err := tx.Model(&AdtyFundAllocation{}).
		Where("owner_type = ? AND batch_id = ? AND reserved = ?", AdtyBalanceOwnerTeam, lotID, true).
		Select("COALESCE(SUM(held-settled),0)").Scan(&held).Error
	return held, err
}

func reclaimAdtyTeamLotTx(tx *gorm.DB, team *AdtyTeam, tradeNo string, requested int64) (int64, error) {
	var lot AdtyFundBatch
	q := tx.Where("owner_type = ? AND owner_id = ? AND kind = ? AND source = ?", AdtyBalanceOwnerTeam, team.Id, "topup", tradeNo).Limit(1).Find(&lot)
	if q.Error != nil {
		return 0, q.Error
	}
	if q.RowsAffected == 0 {
		return 0, common.NewMessage("This team recharge requires historical principal review")
	}
	if lot.Remaining > team.SharedQuota {
		return 0, ErrBillingOperationConflict
	}
	if requested > lot.Remaining {
		held, err := adtyTeamLotReserved(tx, lot.Id)
		if err != nil {
			return 0, err
		}
		if held > 0 {
			return 0, common.NewMessage("This order has reserved principal awaiting settlement")
		}
	}
	available := lot.Remaining
	amount := min(requested, available)
	if amount > 0 {
		if err := tx.Model(&AdtyFundBatch{}).Where("id = ?", lot.Id).
			Updates(map[string]any{"remaining": lot.Remaining - amount, "reclaimed": lot.Reclaimed + amount}).Error; err != nil {
			return 0, err
		}
	}
	return available, nil
}

// ReclaimAdtyExternalReversalTeamLotTx reduces only free balance from the
// original team top-up lot. The caller holds the team row lock and must append
// the shared-balance update and ledger in the same transaction. The returned
// balance is the locked pre-deduction value needed to make that ledger
// immutable and verifiable.
func ReclaimAdtyExternalReversalTeamLotTx(tx *gorm.DB, team *AdtyTeam, tradeNo string, requested int64) (int64, []AdtyExternalReversalBatchShare, error) {
	if tx == nil || team == nil || team.Id <= 0 || strings.TrimSpace(tradeNo) == "" || requested < 0 || team.SharedQuota < 0 || team.SharedQuota > int64(common.MaxWalletQuota) {
		return 0, nil, ErrAdtyExternalReversalInvalid
	}
	before := team.SharedQuota
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return 0, nil, err
	}
	hasAllocations, err := AdtyTableExists(tx, &AdtyFundAllocation{})
	if err != nil {
		return 0, nil, err
	}
	if !hasAllocations {
		return 0, nil, ErrAdtyFundAllocationMissing
	}
	var tracked int64
	if err := tx.Model(&AdtyFundBatch{}).
		Where("owner_type = ? AND owner_id = ?", AdtyBalanceOwnerTeam, team.Id).
		Select("COALESCE(SUM(remaining), 0)").Scan(&tracked).Error; err != nil {
		return 0, nil, err
	}
	if tracked < 0 || tracked > team.SharedQuota {
		return 0, nil, ErrBillingOperationConflict
	}
	var rows []AdtyFundBatch
	if err := AdtyLockForUpdate(tx).
		Where("owner_type = ? AND owner_id = ? AND user_id = 0 AND kind = ? AND source = ?",
			AdtyBalanceOwnerTeam, team.Id, "topup", tradeNo).
		Order("id ASC").Find(&rows).Error; err != nil {
		return 0, nil, err
	}
	shares := make([]AdtyExternalReversalBatchShare, 0, len(rows))
	left := requested
	for i := range rows {
		batch := &rows[i]
		if batch.Remaining < 0 || batch.Reclaimed < 0 {
			return 0, nil, ErrBillingOperationConflict
		}
		held, err := adtyTeamLotReserved(tx, batch.Id)
		if err != nil {
			return 0, nil, err
		}
		if held < 0 {
			return 0, nil, ErrBillingOperationConflict
		}
		take := min(left, batch.Remaining)
		if take > 0 {
			result := tx.Model(&AdtyFundBatch{}).
				Where("id = ? AND owner_type = ? AND owner_id = ? AND source = ? AND remaining >= ?",
					batch.Id, AdtyBalanceOwnerTeam, team.Id, tradeNo, take).
				Updates(map[string]any{"remaining": gorm.Expr("remaining - ?", take), "reclaimed": gorm.Expr("reclaimed + ?", take)})
			if result.Error != nil {
				return 0, nil, result.Error
			}
			if result.RowsAffected != 1 {
				return 0, nil, ErrBillingOperationConflict
			}
		}
		if take > 0 || held > 0 {
			siteID, err := adtyResolveFundBatchSiteIDTx(tx, batch)
			if err != nil {
				return 0, nil, err
			}
			shares = append(shares, AdtyExternalReversalBatchShare{BatchID: batch.Id, Kind: batch.Kind, SiteID: siteID,
				Taken: take, Held: held, Expired: batch.ExpiredQuota})
		}
		left -= take
		if left == 0 {
			break
		}
	}
	return before, shares, nil
}

// The caller holds the original order and refund locks. Release exactly the
// amount the reclaim step actually deducted, including for a closed team.
func releaseAdtyTeamRefundTx(tx *gorm.DB, ext *PaymentOrder, row *AdtyManualRefund, operatorID int) error {
	var team AdtyTeam
	if err := AdtyLockForUpdate(tx).First(&team, ext.TeamId).Error; err != nil {
		return err
	}
	amount := row.DeductedPrincipalQuota
	var debitRows []AdtyBalanceLedger
	if err := tx.Where("owner_type = ? AND type = ? AND ref_id = ?", AdtyBalanceOwnerTeam, "manual_refund", row.RefundId).Limit(2).Find(&debitRows).Error; err != nil {
		return err
	}
	if amount <= 0 || len(debitRows) != 1 {
		return ErrBillingOperationConflict
	}
	debit := debitRows[0].ToAdtyTeamLedger()
	if debit.TeamId != team.Id || debit.DeltaQuota != -amount || debit.BalanceBefore-debit.BalanceAfter != amount || debit.IdempotencyKey != "manual_refund:"+row.ReclaimIdemKey {
		return ErrBillingOperationConflict
	}
	key := "refund_release:" + row.RefundId
	var releaseRows []AdtyBalanceLedger
	result := tx.Where("owner_type = ? AND (idempotency_key = ? OR (type = ? AND ref_id = ?))", AdtyBalanceOwnerTeam, key, "refund_release", row.RefundId).Limit(2).Find(&releaseRows)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		prior := releaseRows[0].ToAdtyTeamLedger()
		if len(releaseRows) != 1 || prior.Type != "refund_release" || prior.BalanceAfter-prior.BalanceBefore != amount || prior.TeamId != team.Id || prior.DeltaQuota != amount || prior.RefId != row.RefundId {
			return ErrBillingOperationConflict
		}
		var lotCount int64
		if err := tx.Model(&AdtyFundBatch{}).Where("owner_type = ? AND owner_id = ? AND kind = 'topup' AND source = ?", AdtyBalanceOwnerTeam, team.Id, ext.TradeNo).Count(&lotCount).Error; err != nil {
			return err
		}
		if lotCount != 1 {
			return ErrBillingOperationConflict
		}
		return nil
	}
	if team.SharedQuota > common.MaxWalletQuota-amount {
		return ErrBillingOperationConflict
	}
	if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
		return err
	}
	lot := tx.Model(&AdtyFundBatch{}).Where("owner_type = ? AND owner_id = ? AND kind = 'topup' AND source = ? AND reclaimed >= ?", AdtyBalanceOwnerTeam, team.Id, ext.TradeNo, amount).
		Updates(map[string]any{"remaining": gorm.Expr("remaining + ?", amount), "reclaimed": gorm.Expr("reclaimed - ?", amount)})
	if lot.Error != nil {
		return lot.Error
	}
	if lot.RowsAffected != 1 {
		return ErrBillingOperationConflict
	}
	after := team.SharedQuota + amount
	if err := tx.Model(&team).UpdateColumn("shared_quota", after).Error; err != nil {
		return err
	}
	return CreateAdtyTeamLedgerTx(tx, &AdtyTeamLedger{
		TeamId: team.Id, RefId: row.RefundId, Type: "refund_release",
		ActorUserId: operatorID, IdempotencyKey: key,
		DeltaQuota: amount, BalanceBefore: after - amount, BalanceAfter: after,
	})
}

// Scan by primary key so inconclusive cases do not block later repairs.
func backfillAdtyTerminatedTeamRefunds(db *gorm.DB) error {
	var cursor int64
	for {
		var rows []AdtyManualRefund
		if err := db.Where("id > ? AND status = ?", cursor, AdtyManualRefundStatusTerminated).
			Where("EXISTS (SELECT 1 FROM payment_orders o WHERE o.trade_no=adty_manual_refunds.trade_no AND o.team_id>0)").
			Order("id").Limit(100).Find(&rows).Error; err != nil {
			return err
		}
		for _, candidate := range rows {
			err := db.Transaction(func(tx *gorm.DB) error {
				var ext PaymentOrder
				if err := AdtyLockForUpdate(tx).Where("trade_no = ?", candidate.TradeNo).First(&ext).Error; err != nil {
					return err
				}
				var row AdtyManualRefund
				if err := AdtyLockForUpdate(tx).First(&row, candidate.Id).Error; err != nil {
					return err
				}
				if row.Status != AdtyManualRefundStatusTerminated || ext.TeamId == 0 {
					return nil
				}
				var reviewed int64
				if err := tx.Model(&AdtyAnomalyDisposition{}).Where("kind=? AND ref=?", "team_refund_release_review", row.RefundId).Count(&reviewed).Error; err != nil {
					return err
				}
				if reviewed > 0 {
					return nil
				}
				if row.DeductedPrincipalQuota == 0 {
					var ledgerCount int64
					if err := tx.Model(&AdtyBalanceLedger{}).Where("owner_type = ? AND type IN ? AND ref_id = ?", AdtyBalanceOwnerTeam, []string{"manual_refund", "refund_release"}, row.RefundId).Count(&ledgerCount).Error; err != nil {
						return err
					}
					if ledgerCount == 0 && (row.ReclaimedAt == 0 || row.ShortfallQuota == row.RequestQuota) {
						return nil
					}
				} else {
					err := releaseAdtyTeamRefundTx(tx, &ext, &row, row.TerminateOperatorId)
					if err == nil {
						return nil
					}
					// R14-005: Preserve active reviewing restrictions during startup backfill
					// without crashing InitDB or creating false-positive review anomalies.
					if errors.Is(err, ErrAdtyFundWriteRestricted) {
						return nil
					}
					if !errors.Is(err, ErrBillingOperationConflict) && !errors.Is(err, gorm.ErrRecordNotFound) {
						return err
					}
				}
				return tx.Create(&AdtyAnomalyDisposition{Kind: "team_refund_release_review", Ref: row.RefundId, OrderRef: ext.TradeNo, SiteId: ext.SiteId, TeamId: ext.TeamId, AccountId: ext.UserId, Status: "open", Note: "Verify original team refund debit, lot and release before returning principal"}).Error
			})
			if err != nil {
				return err
			}
			cursor = candidate.Id
		}
		if len(rows) < 100 {
			return nil
		}
	}
}
