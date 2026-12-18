package service

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type adtySiteHourStep1Result struct {
	Settled           bool
	PartnerSettled    bool
	ClearedReviewHold bool
	ReferrerSiteID    int
	ReferrerStopped   bool
	PartnerSupplyUSD  decimal.Decimal
}

func settleAdtySiteHourStep1(siteID int, hourSlot string, windowEnd int64, nowUnix int64) (adtySiteHourStep1Result, error) {
	var res adtySiteHourStep1Result
	if siteID <= 0 || model.DB == nil {
		return res, nil
	}

	// Peek referrer_site_id unlocked so we can lock both sites and their wallets
	// in strict ascending site_id order inside ONE atomic transaction (eliminating
	// Step 1 / Step 2 crash commission loss without AB-BA deadlocks).
	peekRefID := 0
	var peekSite model.AdtySite
	if err := model.DB.Select("id", "referrer_site_id", "referrer_stopped_at").
		Where("id = ?", siteID).Limit(1).Find(&peekSite).Error; err != nil {
		return res, err
	}
	if peekSite.Id == 0 {
		return res, nil
	}
	if peekSite.ReferrerSiteId > 0 && peekSite.ReferrerSiteId != siteID {
		peekRefID = peekSite.ReferrerSiteId
	}

	var err error
	for attempt := 0; attempt < 3; attempt++ {
		res = adtySiteHourStep1Result{}
		retryRefID := 0
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			if err := lockAdtyHourlySiteTx(tx, siteID); err != nil {
				return err
			}
			// Canonical lock order:
			// AdtySite(id ASC) -> AdtySiteWallet(site_id ASC, earnings -> operating) -> Events / Daily -> AdtyCommissionOffset -> AdtySitePartnerEarning.
			siteIDsToLock := []int{siteID}
			if peekRefID > 0 && peekRefID != siteID {
				if peekRefID < siteID {
					siteIDsToLock = []int{peekRefID, siteID}
				} else {
					siteIDsToLock = []int{siteID, peekRefID}
				}
			}
			var site *model.AdtySite
			var referrerSite *model.AdtySite
			for _, id := range siteIDsToLock {
				var row model.AdtySite
				find := model.AdtyLockForUpdate(tx).Where("id = ?", id).Limit(1).Find(&row)
				if find.Error != nil {
					return find.Error
				}
				if find.RowsAffected == 0 {
					continue
				}
				cp := row
				if id == siteID {
					site = &cp
				}
				if id == peekRefID {
					referrerSite = &cp
				}
			}
			if site == nil {
				return nil
			}
			// Re-verify referrer_site_id under lock: if late-bound concurrently, retry
			// with the updated referrer ID so canonical ascending site lock order holds.
			// Keep activeRefID populated even when ReferrerStoppedAt > 0 so pre-stop/
			// pre-close events (ev.CreatedAt <= cutoff) still settle without loss (R1-P1-7).
			activeRefID := 0
			if site.ReferrerSiteId > 0 && site.ReferrerSiteId != siteID {
				activeRefID = site.ReferrerSiteId
			}
			if activeRefID > 0 && activeRefID != peekRefID {
				retryRefID = activeRefID
				return errRetryAdtyStep1PartnerLock
			}
			res.ReferrerSiteID = site.ReferrerSiteId
			res.ReferrerStopped = site.ReferrerStoppedAt > 0

			for _, id := range siteIDsToLock {
				if id == siteID {
					if site.Status == model.AdtySiteStatusClosed {
						if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating); err != nil {
							return err
						}
					} else if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletOperating); err != nil {
						return err
					}
				} else if activeRefID > 0 && id == activeRefID && referrerSite != nil &&
					referrerSite.Status != model.AdtySiteStatusDeleting {
					if referrerSite.Status == model.AdtySiteStatusClosed {
						if err := preLockAdtySiteWalletsTx(tx, activeRefID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
							return err
						}
					} else if err := preLockAdtySiteWalletsTx(tx, activeRefID, model.AdtySiteWalletEarnings); err != nil {
						return err
					}
				}
			}

			hasOpTable, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
			if err != nil {
				return err
			}
			var opEvents []model.AdtyOperatingPrincipalEvent
			if hasOpTable {
				if err := model.AdtyLockForUpdate(tx).
					Where("event_type = ? AND site_id = ? AND settled = ? AND created_at < ?", model.AdtyPrincipalEventTypeOperating, siteID, false, windowEnd).
					Order("id ASC").
					Find(&opEvents).Error; err != nil {
					return err
				}
			}

			hasEarnTable, err := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{})
			if err != nil {
				return err
			}
			var unresolvedReview int64
			if hasEarnTable {
				if err := tx.Model(&model.AdtySiteEarningEvent{}).
					Where("site_id = ? AND review_status = ?", siteID, model.AdtyEarningNeedsReview).
					Count(&unresolvedReview).Error; err != nil {
					return err
				}
			}
			if unresolvedReview == 0 {
				_, hadReviewHold := site.AdtySettlementHolds()[model.AdtyHoldEarningReview]
				if err := model.SetAdtySettlementHoldTx(tx, site, model.AdtyHoldEarningReview, ""); err != nil {
					return err
				}
				res.ClearedReviewHold = hadReviewHold && !site.HasAdtySettlementHold()
			} else if err := model.SetAdtySettlementHoldTx(tx, site, model.AdtyHoldEarningReview, model.AdtyEarningReviewHoldReason); err != nil {
				return err
			}
			holdPositive := site.Status == model.AdtySiteStatusPending || site.HasAdtySettlementHold() || unresolvedReview > 0

			var earningEvents []model.AdtySiteEarningEvent
			if hasEarnTable {
				var deliveryErr error
				earningEvents, deliveryErr = adtyReadyEarningEventsTx(tx, siteID, windowEnd, nil)
				if deliveryErr != nil {
					return deliveryErr
				}
			}

			if len(opEvents) == 0 && len(earningEvents) == 0 {
				return nil
			}

			// 1a) Aggregate and settle operating principal movements for this site.
			if len(opEvents) > 0 {
				var netOpQuota int64
				opIDs := make([]int64, 0, len(opEvents))
				for _, ev := range opEvents {
					netOpQuota += ev.Quota
					opIDs = append(opIDs, ev.Id)
				}
				opBatchHash := adtyHourlyInt64BatchHash(opIDs)
				if netOpQuota != 0 {
					netOpUSD := decimal.NewFromInt(netOpQuota).Div(common.QuotaPerUnitDecimal()).Round(8)
					if !netOpUSD.IsZero() {
						if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
							SiteID:    siteID,
							AccountID: site.OwnerUserId,
						}); err != nil {
							return err
						}
						changeType := "principal_refund"
						if netOpUSD.IsNegative() {
							changeType = "principal_consume"
						}
						postDelta := netOpUSD
						shortfall := decimal.Zero
						availOp := decimal.Zero
						if postDelta.IsNegative() {
							var opWallet model.AdtySiteWallet
							if err := model.AdtyLockForUpdate(tx).
								Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletOperating).
								First(&opWallet).Error; err != nil {
								return err
							}
							availOp = opWallet.Balance.Sub(opWallet.FrozenUSD).Sub(opWallet.ExcessFrozenUSD).Round(8)
							if availOp.IsNegative() {
								availOp = decimal.Zero
							}
							if postDelta.Abs().GreaterThan(availOp) {
								shortfall = postDelta.Abs().Sub(availOp).Round(8)
								if availOp.IsPositive() {
									postDelta = availOp.Neg()
								} else {
									postDelta = decimal.Zero
								}
								common.SysError(common.LogText(
									"hourly settlement operating shortfall persisted site=%d slot=%s batch=%s requested=%s available=%s posted=%s shortfall=%s events=%d",
									siteID, hourSlot, opBatchHash, netOpUSD.StringFixed(8), availOp.StringFixed(8), postDelta.StringFixed(8), shortfall.StringFixed(8), len(opIDs),
								))
								hasAnomalyTable, tblErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{})
								if tblErr != nil {
									return tblErr
								}
								if !hasAnomalyTable {
									return fmt.Errorf("adty_anomaly_dispositions table missing while recording operating shortfall site=%d slot=%s shortfall=%s", siteID, hourSlot, shortfall.StringFixed(8))
								}
								if err := upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
									Kind:       AdtyAnomalyOperatingShortfall,
									Ref:        fmt.Sprintf("site:%d:slot:%s:%s", siteID, hourSlot, opBatchHash),
									OrderRef:   "",
									SiteID:     siteID,
									AccountID:  0,
									Difference: shortfall.StringFixed(8),
									Evidence: mustAnomalyEvidence(map[string]any{
										"site_id":       siteID,
										"owner_user_id": site.OwnerUserId,
										"hour_slot":     hourSlot,
										"batch_hash":    opBatchHash,
										"requested_usd": netOpUSD.StringFixed(8),
										"available_usd": availOp.StringFixed(8),
										"posted_usd":    postDelta.StringFixed(8),
										"shortfall_usd": shortfall.StringFixed(8),
										"event_count":   len(opIDs),
										"reason":        "hourly operating principal debit capped by available operating balance",
									}),
								}); err != nil {
									return err
								}
								if err := model.SetAdtySettlementHoldTx(tx, site, model.AdtyHoldOperatingShortfall, AdtyAnomalyOperatingShortfall); err != nil {
									return err
								}
								holdPositive = true
							}
						}
						if !postDelta.IsZero() {
							if _, err := applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletOperating, postDelta, AdtySiteWalletChange{
								Type:           changeType,
								RefType:        "hourly_settlement",
								RefID:          hourSlot,
								Reason:         fmt.Sprintf("hourly operating principal %s", hourSlot),
								AccountID:      site.OwnerUserId,
								IdempotencyKey: fmt.Sprintf("operating:hourly:%d:%s:%s", siteID, hourSlot, opBatchHash),
								AllowOverdraft: false,
							}); err != nil {
								return err
							}
						}
					}
				}
				const opUpdateChunk = 1000
				for start := 0; start < len(opIDs); start += opUpdateChunk {
					end := min(start+opUpdateChunk, len(opIDs))
					if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
						Where("id IN ?", opIDs[start:end]).
						Updates(map[string]any{"settled": true, "hour_slot": hourSlot}).Error; err != nil {
						return err
					}
				}
			}

			// 1b) Project eligible earning events and aggregate site spread + partner supply base.
			// When holdPositive is active (site pending, settle_hold_reason set, or unresolved
			// needs_review events remain), only negative deductions (and explicit skipped entries)
			// are processed; positive spread events stay unprojected until the hold clears.
			totalSpreadUSD := decimal.Zero
			var spreadPosting hourlySpreadPosting
			totalPartnerSupplyUSD := decimal.Zero
			earningOpKeys := make([]string, 0, len(earningEvents))
			settledAt := nowUnix
			if settledAt <= 0 {
				settledAt = time.Now().Unix()
			}
			if len(earningEvents) > 0 {
				opsByKey, loadErr := adtyBatchLoadBillingOpsTx(tx, earningEvents)
				if loadErr != nil {
					return loadErr
				}
				partnerRootCreated, rootErr := adtyBatchLoadPartnerRootCreatedAtTx(tx, earningEvents)
				if rootErr != nil {
					return rootErr
				}
				type dailyBucketKey struct {
					ownerID int
					userID  int
					day     string
					kind    string
				}
				type dailyBucket struct {
					key   dailyBucketKey
					entry adtySiteEarningEntry
				}
				bucketIndex := make(map[dailyBucketKey]int)
				buckets := make([]dailyBucket, 0)
				lineInputs := make([]adtyDurableEarningLineInput, 0, len(earningEvents))

				for i := range earningEvents {
					ev := &earningEvents[i]
					if ev.Projected || ev.ReviewStatus == model.AdtyEarningNeedsReview {
						continue
					}
					var opPtr *model.BillingOperation
					if op, found := opsByKey[ev.OperationKey]; found {
						opCopy := op
						opPtr = &opCopy
					}
					revenue, platform, earning, splitErr := adtyDurableEarningSplitWithOp(ev, opPtr)
					if splitErr != nil {
						return splitErr
					}
					if holdPositive && !model.AdtyEarningIsSkipped(ev.ReviewStatus) && (earning.IsPositive() || (earning.IsZero() && ev.Quota >= 0)) {
						continue
					}
					kind := model.AdtySiteEarningUsage
					if ev.Quota < 0 {
						kind = model.AdtySiteEarningRefund
					}
					if model.AdtyEarningIsSkipped(ev.ReviewStatus) {
						kind = model.AdtySiteEarningSkipped
					}
					earningOpKeys = append(earningOpKeys, ev.OperationKey)
					resolvedOwnerID := ev.SiteOwnerUserId
					if resolvedOwnerID == 0 && site.OwnerUserId > 0 {
						resolvedOwnerID = site.OwnerUserId
					}
					bk := dailyBucketKey{
						ownerID: resolvedOwnerID,
						userID:  ev.UserId,
						day:     ev.Day,
						kind:    kind,
					}
					if idx, exists := bucketIndex[bk]; exists {
						b := &buckets[idx]
						b.entry.Quota += ev.AccountedQuota()
						b.entry.Revenue = b.entry.Revenue.Add(revenue)
						b.entry.Platform = b.entry.Platform.Add(platform)
						b.entry.Earning = b.entry.Earning.Add(earning)
						if ev.RiskFlag != "" {
							b.entry.Reason = ev.RiskFlag
						}
					} else {
						bucketIndex[bk] = len(buckets)
						buckets = append(buckets, dailyBucket{
							key: bk,
							entry: adtySiteEarningEntry{
								SiteId:          ev.SiteId,
								SiteOwnerUserId: resolvedOwnerID,
								UserId:          ev.UserId,
								OperationKey:    ev.OperationKey,
								Kind:            kind,
								Reason:          ev.RiskFlag,
								Quota:           ev.AccountedQuota(),
								Revenue:         revenue,
								Platform:        platform,
								Earning:         earning,
								MarkAvailable:   kind != model.AdtySiteEarningSkipped,
								ImmediateCredit: false,
								SettledAt:       settledAt,
							},
						})
					}
					lineInputs = append(lineInputs, adtyDurableEarningLineInput{
						Event:    ev,
						Revenue:  revenue,
						Platform: platform,
						Earning:  earning,
					})
					if kind != model.AdtySiteEarningSkipped {
						totalSpreadUSD = totalSpreadUSD.Add(earning)
						spreadPosting.record(*ev, earning)
					}
					if activeRefID > 0 && referrerSite != nil && referrerSite.Status != model.AdtySiteStatusDeleting &&
						!model.AdtyEarningIsSkipped(ev.ReviewStatus) {
						partnerAt := adtyPartnerCutoffTime(ev, partnerRootCreated)
						if partnerAt >= site.ReferrerBoundAt &&
							(site.ReferrerStoppedAt == 0 || partnerAt <= site.ReferrerStoppedAt) &&
							(referrerSite.ClosedAt == 0 || partnerAt <= referrerSite.ClosedAt) {
							totalPartnerSupplyUSD = totalPartnerSupplyUSD.Add(adtyPartnerEligibleSupplyUSD(ev, platform))
						}
					}
				}
				for i := range buckets {
					if err := upsertAdtySiteEarningTx(tx, buckets[i].key.day+"+op", buckets[i].entry); err != nil {
						return err
					}
				}
				if err := recordDurableAdtySiteEarningLinesBatchTx(tx, siteID, lineInputs, opsByKey); err != nil {
					return err
				}
			}
			totalSpreadUSD = totalSpreadUSD.Round(8)
			totalPartnerSupplyUSD = totalPartnerSupplyUSD.Round(8)
			res.PartnerSupplyUSD = totalPartnerSupplyUSD
			earnBatchHash := ""
			if len(earningOpKeys) > 0 {
				earnBatchHash = adtyHourlyStringBatchHash(earningOpKeys)
			}

			// 1c) Apply cross-bucket site-owner negative carry-forward offset (site_earning + site_partner)
			// and post 1 aggregated earnings ledger.
			if !totalSpreadUSD.IsZero() || len(spreadPosting.refunds) > 0 {
				if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
					SiteID:    siteID,
					AccountID: site.OwnerUserId,
				}); err != nil {
					return err
				}
				if holdPositive && totalSpreadUSD.IsPositive() {
					return fmt.Errorf("hourly settlement refused positive earnings credit while site=%d is held", siteID)
				}
				ownerKey := fmt.Sprintf("site:%d", siteID)
				idemKey := fmt.Sprintf("site-earning-hourly:%d:%s:%s", siteID, hourSlot, earnBatchHash)
				var walletDelta, offsetApplied, carry decimal.Decimal
				if totalSpreadUSD.IsPositive() {
					var offErr error
					walletDelta, offsetApplied, offErr = applySiteOwnerCrossBucketOffsetTx(tx, siteID, model.AdtyCommissionOffsetScopeSiteEarning, ownerKey, totalSpreadUSD)
					if offErr != nil {
						return offErr
					}
				} else if totalSpreadUSD.IsNegative() {
					deficit := totalSpreadUSD.Neg().Round(8)
					var earnWallet model.AdtySiteWallet
					if err := model.AdtyLockForUpdate(tx).
						Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletEarnings).
						First(&earnWallet).Error; err != nil {
						return err
					}
					avail := earnWallet.Balance.Sub(earnWallet.FrozenUSD).Sub(earnWallet.ExcessFrozenUSD).Round(8)
					if avail.IsNegative() {
						avail = decimal.Zero
					}
					deduct := decimal.Min(avail, deficit).Round(8)
					walletDelta = deduct.Neg()
					carry = deficit.Sub(deduct).Round(8)
				}
				if !walletDelta.IsZero() || len(spreadPosting.refunds) > 0 {
					if _, err := applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletEarnings, walletDelta, AdtySiteWalletChange{
						Type:           "site_earning_settlement",
						RefType:        "site_earning",
						RefID:          hourSlot,
						Reason:         fmt.Sprintf("hourly site earnings %s", hourSlot),
						AccountID:      site.OwnerUserId,
						IdempotencyKey: idemKey,
						AllowOverdraft: totalSpreadUSD.IsPositive(),
						hourlySpread:   &spreadPosting,
					}); err != nil {
						return err
					}
				}
				if site.Status == model.AdtySiteStatusClosed && (offsetApplied.IsPositive() || walletDelta.IsPositive()) {
					if err := reconcileClosedSiteNegativeAnomalyTx(tx, site, fmt.Sprintf("hourly-positive-%d-%s-%s", site.Id, hourSlot, earnBatchHash)); err != nil {
						return err
					}
				}
				if carry.IsPositive() {
					if err := addSiteOwnerNegativeCarryTx(tx, model.AdtyCommissionOffsetScopeSiteEarning, ownerKey, carry); err != nil {
						return err
					}
					// Reconcile a post-close refund immediately against free margin.
					if site.Status == model.AdtySiteStatusClosed {
						if err := settleAdtySiteCloseResidualNegativeTx(tx, site, "post-close-hour:"+hourSlot+":"+earnBatchHash); err != nil {
							return err
						}
					}
				}
			}

			// Refund attribution above reads only earlier, already projected sales.
			if len(earningOpKeys) > 0 {
				// Persist an explicit unposted marker before partner processing.
				// A referrer hold may defer this posting past a process restart.
				for keys := range slices.Chunk(earningOpKeys, 1000) {
					if err := tx.Model(&model.AdtySiteEarningEvent{}).
						Where("operation_key IN ? AND partner_accounting IS NULL", keys).
						Update("partner_accounting", model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{Version: 1}}).Error; err != nil {
						return err
					}
				}
				updates := map[string]any{"projected": true, "settled_at": settledAt}
				if slot := strings.TrimSpace(hourSlot); slot != "" {
					updates["hour_slot"] = slot
				}
				for keys := range slices.Chunk(earningOpKeys, 1000) {
					if err := tx.Model(&model.AdtySiteEarningEvent{}).
						Where("operation_key IN ?", keys).Updates(updates).Error; err != nil {
						return err
					}
				}
			}

			// Step 2 (atomic with Step 1): settle partner referral commission from B's
			// eligible supply to referrer site A in the same transaction so a crash
			// between Step 1 and Step 2 can never lose partner commission.
			if activeRefID > 0 && referrerSite != nil && len(earningOpKeys) > 0 {
				partnerOK, partnerErr := settleAdtyPartnerEventsTx(tx, referrerSite, site, hourSlot, earningOpKeys, nowUnix)
				if partnerErr != nil {
					return partnerErr
				}
				res.PartnerSettled = partnerOK
			}
			// Keep the posted daily net basis stable after later provider reversals.
			// Partner settlement may rewrite the same JSON from its earlier snapshot,
			// so persist this projection marker only after it has completed.
			for keys := range slices.Chunk(earningOpKeys, 1000) {
				var projectedEvents []model.AdtySiteEarningEvent
				if err := tx.Where("operation_key IN ? AND quota > 0", keys).Find(&projectedEvents).Error; err != nil {
					return err
				}
				for i := range projectedEvents {
					facts := projectedEvents[i].PartnerAccounting.Data
					if facts == nil || facts.ExternalReversal == nil {
						continue
					}
					facts.ExternalReversal.ProjectedExternalQuota = facts.ExternalReversal.Quota
					if err := saveAdtyPartnerEventFactsTx(tx, &projectedEvents[i]); err != nil {
						return err
					}
				}
			}

			res.Settled = true
			return nil
		})
		if errors.Is(err, errRetryAdtyStep1PartnerLock) && retryRefID > 0 {
			peekRefID = retryRefID
			continue
		}
		break
	}
	if err != nil {
		return res, err
	}
	if res.ClearedReviewHold {
		if _, recErr := reconcileDeferredPartnerHoursForReferrerLocked(siteID, nowUnix); recErr != nil {
			common.SysError(common.LogText("hourly settlement step1 deferred partner reconciliation failed site=%d: %s", siteID, recErr.Error()))
		}
	}
	if res.Settled {
		nowTime := time.Unix(nowUnix, 0)
		if _, resumeErr := ResumePendingAdtyGiftFulfillments(siteID); resumeErr != nil {
			common.SysError(common.LogText("hourly settlement resume gift fulfillments failed site=%d: %s", siteID, resumeErr.Error()))
		}
		if resumeErr := ResumeAdtySiteInviteCoverage(siteID, nowTime); resumeErr != nil {
			common.SysError(common.LogText("hourly settlement resume invite coverage failed site=%d: %s", siteID, resumeErr.Error()))
		}
		if res.PartnerSettled && res.ReferrerSiteID > 0 {
			if _, resumeErr := ResumePendingAdtyGiftFulfillments(res.ReferrerSiteID); resumeErr != nil {
				common.SysError(common.LogText("hourly settlement resume referrer gift fulfillments failed site=%d: %s", res.ReferrerSiteID, resumeErr.Error()))
			}
			if resumeErr := ResumeAdtySiteInviteCoverage(res.ReferrerSiteID, nowTime); resumeErr != nil {
				common.SysError(common.LogText("hourly settlement resume referrer invite coverage failed site=%d: %s", res.ReferrerSiteID, resumeErr.Error()))
			}
		}
	}
	return res, nil
}

// reconcilePersistedPartnerHourForSlotLocked is a durable crash-recovery safety net
// (caller must hold acquireAdtyHourlySettlementLock): recomputes PartnerSupplyUSD
// inside the locked two-site transaction and settles only the unsettled delta.
func reconcilePersistedPartnerHourForSlotLocked(hourSlot string, onlySiteID int, nowUnix int64) (int, error) {
	hourSlot = strings.TrimSpace(hourSlot)
	if hourSlot == "" || model.DB == nil {
		return 0, nil
	}
	hasEarnTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil || !hasEarnTable {
		return 0, err
	}
	hasPartnerTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil || !hasPartnerTable {
		return 0, err
	}
	q := model.DB.Model(&model.AdtySiteEarningEvent{}).
		Distinct("site_id").
		Where("site_id > 0 AND projected = ? AND hour_slot = ?", true, hourSlot)
	if onlySiteID > 0 {
		q = q.Where("site_id = ?", onlySiteID)
	}
	var projectedSiteIDs []int
	if err := q.Order("site_id ASC").Pluck("site_id", &projectedSiteIDs).Error; err != nil {
		return 0, err
	}
	if len(projectedSiteIDs) == 0 {
		return 0, nil
	}

	settledCount := 0
	var firstErr error
	const siteChunk = 2000
	for start := 0; start < len(projectedSiteIDs); start += siteChunk {
		end := min(start+siteChunk, len(projectedSiteIDs))
		var sites []model.AdtySite
		if err := model.DB.Select("id", "referrer_site_id").
			Where("id IN ? AND referrer_site_id > 0", projectedSiteIDs[start:end]).
			Order("id ASC").
			Find(&sites).Error; err != nil {
			return settledCount, err
		}
		for _, site := range sites {
			if site.ReferrerSiteId <= 0 || site.ReferrerSiteId == site.Id {
				continue
			}
			ok, pErr := reconcileSitePartnerHourForSiteLockedTx(site.ReferrerSiteId, site.Id, hourSlot, nowUnix)
			if pErr != nil {
				common.SysError(common.LogText("hourly settlement step2 durable recovery failed referrer=%d referred=%d slot=%s: %s",
					site.ReferrerSiteId, site.Id, hourSlot, pErr.Error()))
				firstErr = mergeHourlySettleErr(firstErr, pErr)
			} else if ok {
				settledCount++
				nowTime := time.Unix(nowUnix, 0)
				if _, resumeErr := ResumePendingAdtyGiftFulfillments(site.ReferrerSiteId); resumeErr != nil {
					common.SysError(common.LogText("hourly settlement resume referrer gift fulfillments failed site=%d: %s", site.ReferrerSiteId, resumeErr.Error()))
				}
				if resumeErr := ResumeAdtySiteInviteCoverage(site.ReferrerSiteId, nowTime); resumeErr != nil {
					common.SysError(common.LogText("hourly settlement resume referrer invite coverage failed site=%d: %s", site.ReferrerSiteId, resumeErr.Error()))
				}
			}
		}
	}
	return settledCount, firstErr
}

// reconcilePersistedPartnerHourForSlot acquires the hourly settlement lock before reconciling.
func reconcilePersistedPartnerHourForSlot(hourSlot string, onlySiteID int, nowUnix int64) (int, error) {
	unlock, err := acquireAdtyHourlySettlementLock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	return reconcilePersistedPartnerHourForSlotLocked(hourSlot, onlySiteID, nowUnix)
}

// reconcileDeferredPartnerHoursForReferrerLocked reconciles historical projected hour slots
// of child sites referred by referrerSiteID (caller must hold acquireAdtyHourlySettlementLock).
func reconcileDeferredPartnerHoursForReferrerLocked(referrerSiteID int, nowUnix int64) (int, error) {
	if referrerSiteID <= 0 || model.DB == nil {
		return 0, nil
	}
	hasEarnTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil || !hasEarnTable {
		return 0, err
	}
	hasPartnerTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil || !hasPartnerTable {
		return 0, err
	}
	var childIDs []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("referrer_site_id = ? AND id <> ?", referrerSiteID, referrerSiteID).
		Order("id ASC").
		Pluck("id", &childIDs).Error; err != nil {
		return 0, err
	}
	if len(childIDs) == 0 {
		return 0, nil
	}
	type childSlot struct {
		SiteId   int
		HourSlot string
	}
	isPG := model.DB.Dialector != nil && model.DB.Dialector.Name() == "postgres"
	unsettledPartnerCond := `COALESCE(CAST(json_extract(partner_accounting, '$.settled') AS TEXT), 'false') NOT IN ('true', '1')`
	if isPG {
		unsettledPartnerCond = `COALESCE(partner_accounting ->> 'settled', 'false') <> 'true'`
	}
	var pairs []childSlot
	if err := model.DB.Model(&model.AdtySiteEarningEvent{}).
		Select("DISTINCT site_id, hour_slot").
		Where("site_id IN ? AND projected = ? AND hour_slot <> '' AND "+unsettledPartnerCond, childIDs, true).
		Order("hour_slot ASC, site_id ASC").
		Scan(&pairs).Error; err != nil {
		return 0, err
	}
	settledCount := 0
	var firstErr error
	for _, p := range pairs {
		if strings.TrimSpace(p.HourSlot) == "" || p.SiteId <= 0 {
			continue
		}
		n, recErr := reconcilePersistedPartnerHourForSlotLocked(p.HourSlot, p.SiteId, nowUnix)
		settledCount += n
		firstErr = mergeHourlySettleErr(firstErr, recErr)
	}
	return settledCount, firstErr
}

// reconcileDeferredPartnerHoursForReferrer acquires the hourly settlement lock and reconciles
// any deferred historical partner hours for referrerSiteID.
func reconcileDeferredPartnerHoursForReferrer(referrerSiteID int, nowUnix int64) (int, error) {
	if referrerSiteID <= 0 || model.DB == nil {
		return 0, nil
	}
	unlock, err := acquireAdtyHourlySettlementLock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	return reconcileDeferredPartnerHoursForReferrerLocked(referrerSiteID, nowUnix)
}

// reconcileAllDeferredPartnerHoursLocked is a durable hourly-run safety net that catches
// any deferred partner slots whose referrer hold cleared (even if an earlier post-clear
// reconciliation hit a transient DB error or process restart).
func reconcileAllDeferredPartnerHoursLocked(nowUnix int64) (int, error) {
	if model.DB == nil {
		return 0, nil
	}
	hasEarnTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil || !hasEarnTable {
		return 0, err
	}
	hasPartnerTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil || !hasPartnerTable {
		return 0, err
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil || !hasSiteTable {
		return 0, err
	}
	type deferredPair struct {
		ReferrerSiteId int
		SiteId         int
		HourSlot       string
	}
	isPG := model.DB.Dialector != nil && model.DB.Dialector.Name() == "postgres"
	unsettledPartnerCond := `COALESCE(CAST(json_extract(e.partner_accounting, '$.settled') AS TEXT), 'false') NOT IN ('true', '1')`
	if isPG {
		unsettledPartnerCond = `COALESCE(e.partner_accounting ->> 'settled', 'false') <> 'true'`
	}
	hasUserTable, err := model.AdtyTableExists(model.DB, &model.User{})
	if err != nil {
		return 0, err
	}
	positiveReferrerCond := "NOT " + model.AdtySettlementHeldSQL("r") + " AND (s.referrer_stopped_at = 0 OR e.created_at <= s.referrer_stopped_at) AND (r.closed_at = 0 OR e.created_at <= r.closed_at)"
	if hasUserTable {
		positiveReferrerCond += " AND r.owner_user_id > 0 AND EXISTS (SELECT 1 FROM users u WHERE u.id = r.owner_user_id AND u.deleted_at IS NULL)"
	}
	var pairs []deferredPair
	if err := model.DB.Table("adty_site_earning_events e").
		Select("DISTINCT s.referrer_site_id AS referrer_site_id, e.site_id AS site_id, e.hour_slot AS hour_slot").
		Joins("JOIN adty_sites s ON s.id = e.site_id AND s.referrer_site_id > 0 AND s.referrer_site_id <> s.id").
		Joins("JOIN adty_sites r ON r.id = s.referrer_site_id AND r.status NOT IN ?",
			[]string{model.AdtySiteStatusPending, model.AdtySiteStatusDeleting}).
		Joins("LEFT JOIN referral_commissions rc ON rc.program_kind = ? AND rc.site_id = s.referrer_site_id AND rc.referred_site_id = e.site_id AND rc.hour_slot = e.hour_slot",
			model.ReferralProgramSitePartner).
		Where("e.projected = ? AND e.hour_slot <> '' AND (e.review_status IS NULL OR e.review_status NOT IN ?) AND "+unsettledPartnerCond+" AND (rc.id IS NULL OR e.partner_accounting IS NOT NULL OR e.settled_at > rc.settle_at OR e.created_at > rc.settle_at) AND e.created_at >= s.referrer_bound_at AND (e.quota < 0 OR ("+positiveReferrerCond+"))",
			true, []string{model.AdtyEarningNeedsReview, model.AdtyEarningOriginalSkipped, model.AdtyEarningTaskUnearned}).
		Order("e.hour_slot ASC, e.site_id ASC").
		Scan(&pairs).Error; err != nil {
		return 0, err
	}
	settledCount := 0
	var firstErr error
	resumedReferrerSites := make(map[int]struct{})
	for _, p := range pairs {
		if p.ReferrerSiteId <= 0 || p.SiteId <= 0 || strings.TrimSpace(p.HourSlot) == "" {
			continue
		}
		ok, pErr := reconcileSitePartnerHourForSiteLockedTx(p.ReferrerSiteId, p.SiteId, p.HourSlot, nowUnix)
		if pErr != nil {
			common.SysError(common.LogText("hourly settlement deferred partner catch-up failed referrer=%d referred=%d slot=%s: %s",
				p.ReferrerSiteId, p.SiteId, p.HourSlot, pErr.Error()))
			firstErr = mergeHourlySettleErr(firstErr, pErr)
			continue
		}
		if ok {
			settledCount++
			resumedReferrerSites[p.ReferrerSiteId] = struct{}{}
		}
	}
	if len(resumedReferrerSites) > 0 {
		siteIDs := make([]int, 0, len(resumedReferrerSites))
		for sid := range resumedReferrerSites {
			siteIDs = append(siteIDs, sid)
		}
		sort.Ints(siteIDs)
		nowTime := time.Unix(nowUnix, 0)
		for _, sid := range siteIDs {
			if _, resumeErr := ResumePendingAdtyGiftFulfillments(sid); resumeErr != nil {
				common.SysError(common.LogText("hourly settlement deferred partner resume referrer gift fulfillments failed site=%d: %s", sid, resumeErr.Error()))
			}
			if resumeErr := ResumeAdtySiteInviteCoverage(sid, nowTime); resumeErr != nil {
				common.SysError(common.LogText("hourly settlement deferred partner resume referrer invite coverage failed site=%d: %s", sid, resumeErr.Error()))
			}
		}
	}
	return settledCount, firstErr
}
