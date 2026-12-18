package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AdtyHourlySettlementSummary reports the totals settled by RunAdtyHourlySettlement.
type AdtyHourlySettlementSummary struct {
	HourSlot        string `json:"hour_slot"`
	SitesSettled    int    `json:"sites_settled"`
	PartnerSettled  int    `json:"partner_settled"`
	MainRefSettled  int    `json:"main_ref_settled"`
	SiteRefSettled  int    `json:"site_ref_settled"`
	MainRefReleased int    `json:"main_ref_released,omitempty"`
	PartnerReleased int    `json:"partner_released,omitempty"`
	// ReferralRefundsNeedReview reports refunds left unsettled because their
	// original charge or commission rate cannot be determined.
	ReferralRefundsNeedReview bool `json:"referral_refunds_need_review,omitempty"`
}

// AdtySiteHourEstimate reports unsettled current-hour revenue, supply cost, and site spread.
type AdtySiteHourEstimate struct {
	allPendingEarningUSD decimal.Decimal

	PendingRevenueUSD  decimal.Decimal `json:"revenue_usd"`
	PendingPlatformUSD decimal.Decimal `json:"platform_usd"`
	PendingEarningUSD  decimal.Decimal `json:"earning_usd"`
}

var adtyHourlySettlementMu sync.Mutex

const adtyHourlySettlementPGAdvisoryKey = "adty-hourly-settlement"

var errRetryAdtyStep1PartnerLock = errors.New("retry adty hourly step1 partner lock")

func adtyHourlyInt64BatchHash(ids []int64) string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	var b strings.Builder
	for i, id := range sorted {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return fmt.Sprintf("%x", sum[:12])
}

func adtyHourlyStringBatchHash(keys []string) string {
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	var b strings.Builder
	for i, k := range sorted {
		if i > 0 {
			b.WriteByte('\x1f')
		}
		b.WriteString(k)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return fmt.Sprintf("%x", sum[:12])
}

// acquireAdtyHourlySettlementLock serializes hourly settlement and close-flush
// runs across goroutines in this process and (on PostgreSQL) across processes
// via a session-level pg_advisory_lock on a dedicated pinned connection.
// SQLite/MySQL gracefully fall back to the process mutex.
func acquireAdtyHourlySettlementLock() (func(), error) {
	adtyHourlySettlementMu.Lock()
	if model.DB == nil || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return adtyHourlySettlementMu.Unlock, nil
	}
	sqlDB, err := model.DB.DB()
	if err != nil || sqlDB == nil {
		adtyHourlySettlementMu.Unlock()
		return nil, err
	}
	// Avoid exhausting a single-connection pool (e.g. restricted test pools);
	// per-site pg_advisory_xact_lock still serializes transactions.
	if sqlDB.Stats().MaxOpenConnections == 1 {
		return adtyHourlySettlementMu.Unlock, nil
	}
	lockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	conn, err := sqlDB.Conn(lockCtx)
	if err != nil {
		adtyHourlySettlementMu.Unlock()
		return nil, err
	}
	if _, err := conn.ExecContext(lockCtx, "SELECT pg_advisory_lock(hashtext($1))", adtyHourlySettlementPGAdvisoryKey); err != nil {
		discardHourlySettlementLockConn(conn)
		adtyHourlySettlementMu.Unlock()
		return nil, err
	}
	return func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
		var unlocked bool
		unlockErr := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock(hashtext($1))", adtyHourlySettlementPGAdvisoryKey).Scan(&unlocked)
		unlockCancel()
		if unlockErr != nil || !unlocked {
			if unlockErr != nil {
				common.SysError(common.LogText("hourly settlement: pg_advisory_unlock failed: %s", unlockErr.Error()))
			}
			discardHourlySettlementLockConn(conn)
		} else {
			_ = conn.Close()
		}
		adtyHourlySettlementMu.Unlock()
	}, nil
}

// discardHourlySettlementLockConn marks the physical connection bad so database/sql
// closes it instead of returning a potentially session-locked connection to the pool.
func discardHourlySettlementLockConn(conn *sql.Conn) {
	if conn == nil {
		return
	}
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

func lockAdtyHourlySiteTx(tx *gorm.DB, siteID int) error {
	if tx == nil || siteID <= 0 || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return nil
	}
	key := fmt.Sprintf("adty-hourly-site:%d", siteID)
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", key).Error
}

// applyAdtyCommissionOffsetTx applies pending negative carry-forward balance for (scope, ownerKey)
// against rawDelta under a FOR UPDATE row lock. PendingNegativeUSD is always stored >= 0.
func applyAdtyCommissionOffsetTx(tx *gorm.DB, scope, ownerKey string, rawDelta decimal.Decimal) (effective decimal.Decimal, offsetApplied decimal.Decimal, err error) {
	scope = strings.TrimSpace(scope)
	ownerKey = strings.TrimSpace(ownerKey)
	rawDelta = rawDelta.Round(8)
	if tx == nil || scope == "" || ownerKey == "" {
		return decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
	}
	if rawDelta.IsZero() {
		return decimal.Zero, decimal.Zero, nil
	}
	seed := model.AdtyCommissionOffset{
		Scope:              scope,
		OwnerKey:           ownerKey,
		PendingNegativeUSD: decimal.Zero,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "scope"}, {Name: "owner_key"}},
		DoNothing: true,
	}).Create(&seed).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	var row model.AdtyCommissionOffset
	if err := model.AdtyLockForUpdate(tx).
		Where("scope = ? AND owner_key = ?", scope, ownerKey).
		First(&row).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	pending := row.PendingNegativeUSD.Round(8)
	if pending.IsNegative() {
		pending = decimal.Zero
	}
	effective = rawDelta.Sub(pending).Round(8)
	if effective.IsPositive() {
		offsetApplied = pending
		if !row.PendingNegativeUSD.IsZero() {
			if err := tx.Model(&model.AdtyCommissionOffset{}).
				Where("id = ?", row.Id).
				Update("pending_negative_usd", decimal.Zero).Error; err != nil {
				return decimal.Zero, decimal.Zero, err
			}
		}
		return effective, offsetApplied, nil
	}
	if rawDelta.IsPositive() {
		offsetApplied = rawDelta
	} else {
		offsetApplied = decimal.Zero
	}
	newPending := effective.Neg().Round(8)
	if newPending.IsNegative() {
		newPending = decimal.Zero
	}
	updates := map[string]any{}
	if !newPending.Equal(row.PendingNegativeUSD) {
		updates["pending_negative_usd"] = newPending
	}
	if rawDelta.IsNegative() {
		baseTotal := row.TotalNegativeUSD.Round(8)
		if pending.GreaterThan(baseTotal) {
			baseTotal = pending
		}
		updates["total_negative_usd"] = baseTotal.Add(rawDelta.Abs()).Round(8)
	}
	if len(updates) > 0 {
		if err := tx.Model(&model.AdtyCommissionOffset{}).
			Where("id = ?", row.Id).
			Updates(updates).Error; err != nil {
			return decimal.Zero, decimal.Zero, err
		}
	}
	return decimal.Zero, offsetApplied, nil
}

func adtyPartnerEligibleSupplyUSD(event *model.AdtySiteEarningEvent, platform decimal.Decimal) decimal.Decimal {
	if event == nil || event.Quota == 0 || platform.IsZero() {
		return decimal.Zero
	}
	if event.PartnerExcludedQuota == 0 {
		return platform.Round(8)
	}
	absQuota := event.AccountedQuota()
	if absQuota < 0 {
		absQuota = -absQuota
	}
	absExcl := event.PartnerExcludedQuota
	if data := event.PartnerAccounting.Data; data != nil && event.Quota > 0 && data.ExternalReversal != nil {
		absExcl -= data.ExternalReversal.ExcludedQuota
	}
	if data := event.PartnerAccounting.Data; data != nil && event.Quota < 0 && !model.AdtyEarningIsSkipped(event.ReviewStatus) {
		absExcl += data.UnearnedExcludedQuota + data.ExternalOverlapExcludedQuota
	}
	if absExcl < 0 {
		absExcl = -absExcl
	}
	if absExcl >= absQuota {
		return decimal.Zero
	}
	eligibleAbs := absQuota - absExcl
	return platform.Mul(decimal.NewFromInt(eligibleAbs)).Div(decimal.NewFromInt(absQuota)).Round(8)
}

type adtyHourlySlotSpec struct {
	HourSlot    string
	WindowStart int64
	WindowEnd   int64
}

func adtySettlementHourStart(now time.Time, loc *time.Location) time.Time {
	t := now.In(loc)
	return t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
}

func adtyDiscoverPendingHourSlots(now time.Time, loc *time.Location) (latestSlot string, slots []adtyHourlySlotSpec, err error) {
	currentHourStart := adtySettlementHourStart(now, loc)
	latestStart := currentHourStart.Add(-time.Hour)
	latestSlot = latestStart.Format("2006-01-02T15")
	cutoffUnix := currentHourStart.Unix()

	bySlot := map[string]adtyHourlySlotSpec{
		latestSlot: {
			HourSlot:    latestSlot,
			WindowStart: latestStart.Unix(),
			WindowEnd:   cutoffUnix,
		},
	}
	hasUnsettledEvent := map[string]bool{}
	addTimestamp := func(ts int64) int64 {
		if ts <= 0 || ts >= cutoffUnix {
			return cutoffUnix
		}
		t := time.Unix(ts, 0).In(loc)
		hStart := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
		hEnd := hStart.Add(time.Hour)
		if hEnd.Unix() > cutoffUnix {
			hEnd = currentHourStart
		}
		slot := hStart.Format("2006-01-02T15")
		hasUnsettledEvent[slot] = true
		if existing, ok := bySlot[slot]; ok {
			if hEnd.Unix() > existing.WindowEnd {
				existing.WindowEnd = hEnd.Unix()
				bySlot[slot] = existing
			}
		} else {
			bySlot[slot] = adtyHourlySlotSpec{
				HourSlot:    slot,
				WindowStart: hStart.Unix(),
				WindowEnd:   hEnd.Unix(),
			}
		}
		nextCursor := hEnd.Unix()
		if nextCursor <= ts {
			nextCursor = ts + 1
		}
		return nextCursor
	}

	// Step through distinct hour buckets using indexed scalar MIN(created_at)
	// queries instead of plucking unbounded event timestamps into memory.
	discoverBuckets := func(tblModel any, whereSQL string, args ...any) error {
		cursor := int64(1)
		for cursor < cutoffUnix {
			var minTS int64
			qArgs := make([]any, 0, len(args)+2)
			qArgs = append(qArgs, args...)
			qArgs = append(qArgs, cursor, cutoffUnix)
			if err := model.DB.Model(tblModel).
				Where(whereSQL+" AND created_at >= ? AND created_at < ?", qArgs...).
				Select("COALESCE(MIN(created_at), 0)").
				Scan(&minTS).Error; err != nil {
				return err
			}
			if minTS <= 0 || minTS >= cutoffUnix {
				break
			}
			nextCursor := addTimestamp(minTS)
			if nextCursor <= cursor {
				cursor = minTS + 1
			} else {
				cursor = nextCursor
			}
		}
		return nil
	}

	if ok, tblErr := model.AdtyTableExists(model.DB, &model.AdtyOperatingPrincipalEvent{}); tblErr != nil {
		return latestSlot, nil, tblErr
	} else if ok {
		if err := discoverBuckets(&model.AdtyOperatingPrincipalEvent{}, "event_type IN ? AND settled = ?", []string{model.AdtyPrincipalEventTypeOperating, model.AdtyPrincipalEventTypeConsume}, false); err != nil {
			return latestSlot, nil, err
		}
	}
	if ok, tblErr := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{}); tblErr != nil {
		return latestSlot, nil, tblErr
	} else if ok {
		// Exclude positive unprojected events belonging to currently held/pending sites
		// (or sites with unresolved needs_review rows) so held sites do not re-trigger
		// historical slots on every tick; once the hold clears, those slots re-enter immediately.
		earnFilter := "projected = ? AND (review_status <> ? OR review_status IS NULL) AND (" +
			"quota < 0 OR review_status IN ? OR NOT EXISTS (" +
			"SELECT 1 FROM adty_sites s WHERE s.id = adty_site_earning_events.site_id AND (s.status = ? OR " + model.AdtySettlementHeldSQL("s") + "))" +
			" AND NOT EXISTS (" +
			"SELECT 1 FROM adty_site_earning_events r WHERE r.site_id = adty_site_earning_events.site_id AND r.review_status = ?))"
		if err := discoverBuckets(&model.AdtySiteEarningEvent{},
			earnFilter,
			false, model.AdtyEarningNeedsReview, []string{model.AdtyEarningOriginalSkipped, model.AdtyEarningTaskUnearned}, model.AdtySiteStatusPending, model.AdtyEarningNeedsReview); err != nil {
			return latestSlot, nil, err
		}
	}

	completed := map[string]bool{}
	hasTaskTable, tblErr := model.AdtyTableExists(model.DB, &model.SystemTask{})
	if tblErr != nil {
		return latestSlot, nil, tblErr
	}
	if hasTaskTable {
		// Re-discover unfinished (running/failed) historical runs so crash recovery
		// always reconciles partner commissions and referral steps even after Step 1 committed.
		unfinished, err := model.ListUnfinishedAdtyHourlySettlementRuns(model.DB, cutoffUnix)
		if err != nil {
			return latestSlot, nil, err
		}
		for _, run := range unfinished {
			if strings.TrimSpace(run.HourSlot) == "" {
				continue
			}
			if _, exists := bySlot[run.HourSlot]; !exists {
				bySlot[run.HourSlot] = adtyHourlySlotSpec{
					HourSlot:    run.HourSlot,
					WindowStart: run.WindowStart,
					WindowEnd:   run.WindowEnd,
				}
			}
		}
		if len(bySlot) > 0 {
			slotNames := make([]string, 0, len(bySlot))
			for s := range bySlot {
				slotNames = append(slotNames, s)
			}
			completed, err = model.ListCompletedAdtyHourlySettlementSlots(model.DB, slotNames)
			if err != nil {
				return latestSlot, nil, err
			}
		}
	}

	slots = make([]adtyHourlySlotSpec, 0, len(bySlot))
	for name, spec := range bySlot {
		if completed[name] && !hasUnsettledEvent[name] {
			continue
		}
		slots = append(slots, spec)
	}
	sort.Slice(slots, func(i, j int) bool {
		if slots[i].WindowEnd != slots[j].WindowEnd {
			return slots[i].WindowEnd < slots[j].WindowEnd
		}
		return slots[i].HourSlot < slots[j].HourSlot
	})
	return latestSlot, slots, nil
}

func adtyListPendingStep1SiteIDs(windowEnd int64) ([]int, error) {
	seen := map[int]struct{}{}
	if ok, err := model.AdtyTableExists(model.DB, &model.AdtyOperatingPrincipalEvent{}); err != nil {
		return nil, err
	} else if ok {
		var ids []int
		if err := model.DB.Model(&model.AdtyOperatingPrincipalEvent{}).
			Distinct("site_id").
			Where("event_type = ? AND site_id > 0 AND settled = ? AND created_at < ?", model.AdtyPrincipalEventTypeOperating, false, windowEnd).
			Pluck("site_id", &ids).Error; err != nil {
			return nil, err
		}
		for _, id := range ids {
			if id > 0 {
				seen[id] = struct{}{}
			}
		}
	}
	if ok, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{}); err != nil {
		return nil, err
	} else if ok {
		var ids []int
		if err := model.DB.Model(&model.AdtySiteEarningEvent{}).
			Distinct("site_id").
			Where("site_id > 0 AND projected = ? AND created_at < ? AND (review_status <> ? OR review_status IS NULL)",
				false, windowEnd, model.AdtyEarningNeedsReview).
			Pluck("site_id", &ids).Error; err != nil {
			return nil, err
		}
		for _, id := range ids {
			if id > 0 {
				seen[id] = struct{}{}
			}
		}
	}
	out := make([]int, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Ints(out)
	return out, nil
}

// ReleaseMainReferralsAfterHourlyRefunds keeps a scoped administrative release
// behind the same closed-hour refund processing as the scheduled run.
func ReleaseMainReferralsAfterHourlyRefunds(now time.Time, siteID *int) (int, error) {
	unlock, err := acquireAdtyHourlySettlementLock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	// Commissions whose invitee still has an unsettled closed-hour refund are
	// skipped row by row inside the batch; other affiliates are released.
	cutoff := adtySettlementHourStart(now, model.AdtyBusinessLocation(model.DB)).Unix()
	return RunReferralSettlementOnceForSite(cutoff, 500, siteID)
}

// Out-of-band releases must leave closed-hour refunds to the hourly job first.
// The check is scoped to one invitee: a disputed refund of one customer must
// not hold back commissions earned from other customers.
func referralReleaseCutoffTx(tx *gorm.DB, siteID, inviteeID int, now time.Time) (int64, error) {
	cutoff := adtySettlementHourStart(now, model.AdtyBusinessLocation(tx)).Unix()
	pending, err := referralInviteeHasUnsettledRefundTx(tx, siteID, inviteeID, cutoff)
	if err != nil || pending {
		return 0, err
	}
	return cutoff, nil
}

// referralInviteeHasUnsettledRefundTx reports whether the invitee has a consume
// refund created before cutoff that the hourly settlement has not posted yet.
func referralInviteeHasUnsettledRefundTx(tx *gorm.DB, siteID, inviteeID int, cutoff int64) (bool, error) {
	hasEvents, err := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
	if err != nil || !hasEvents {
		return false, err
	}
	var pending model.AdtyOperatingPrincipalEvent
	res := tx.Select("id").Where("event_type = ? AND direction = ? AND site_id = ? AND user_id = ? AND settled = ? AND created_at < ?",
		model.AdtyPrincipalEventTypeConsume, "refund", siteID, inviteeID, false, cutoff).Limit(1).Find(&pending)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// referralUnsettledRefundExclusion is the SQL form of referralInviteeHasUnsettledRefundTx
// for batch release queries. commissionAlias names the referral_commissions table.
func referralUnsettledRefundExclusion(commissionAlias string) string {
	return "NOT EXISTS (SELECT 1 FROM adty_operating_principal_events ure WHERE ure.event_type = ? AND ure.direction = ? AND ure.site_id = " +
		commissionAlias + ".site_id AND ure.user_id = " + commissionAlias + ".invitee_user_id AND ure.settled = ? AND ure.created_at < ?)"
}

func hourlySettlementErrorBlocksRelease(err error) bool {
	return err != nil && !errors.Is(err, errReferralRefundNeedsReview) && !errors.Is(err, model.ErrAdtyFundWriteRestricted)
}

// Keep unknown failures ahead of known, scoped holds even when they occur later.
func mergeHourlySettleErr(first, next error) error {
	if next == nil {
		return first
	}
	if first == nil || !hourlySettlementErrorBlocksRelease(first) && hourlySettlementErrorBlocksRelease(next) ||
		errors.Is(first, errReferralRefundNeedsReview) && !errors.Is(next, errReferralRefundNeedsReview) {
		return next
	}
	return first
}

// RunAdtyHourlySettlement settles all completed hours before the current hour in business timezone,
// executing Steps 1 -> 2 -> 3 -> 4 in strict order and recording AdtyHourlySettlementRun rows.
func RunAdtyHourlySettlement(now time.Time) (*AdtyHourlySettlementSummary, error) {
	if model.DB == nil {
		return &AdtyHourlySettlementSummary{}, nil
	}
	unlock, lockErr := acquireAdtyHourlySettlementLock()
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlock()

	loc, _, err := loadAdtyBusinessLocation()
	if err != nil {
		return nil, err
	}
	latestSlot, slots, err := adtyDiscoverPendingHourSlots(now, loc)
	if err != nil {
		return nil, err
	}
	summary := &AdtyHourlySettlementSummary{HourSlot: latestSlot}
	nowUnix := now.Unix()
	if _, cfErr := ApplyDueAdtySiteCostFactors(nowUnix); cfErr != nil {
		common.SysError(common.LogText("hourly settlement apply due site cost factors failed: %s", cfErr.Error()))
	}
	if _, tcfErr := ApplyDueAdtySiteTierCostFactors(nowUnix); tcfErr != nil {
		common.SysError(common.LogText("hourly settlement apply due site tier cost factors failed: %s", tcfErr.Error()))
	}

	hasTaskTable, err := model.AdtyTableExists(model.DB, &model.SystemTask{})
	if err != nil {
		return summary, err
	}

	var firstErr error

	for _, slot := range slots {
		if hasTaskTable {
			runRow := model.AdtyHourlySettlementRun{
				HourSlot:    slot.HourSlot,
				WindowStart: slot.WindowStart,
				WindowEnd:   slot.WindowEnd,
				Status:      "running",
			}
			if err := model.UpsertAdtyHourlySettlementRun(model.DB, runRow); err != nil {
				common.SysError(common.LogText("hourly settlement run start failed slot=%s: %s", slot.HourSlot, err.Error()))
				firstErr = mergeHourlySettleErr(firstErr, err)
				continue
			}
		}

		slotSiteCount := 0
		slotPartnerCount := 0
		slotMainRefCount := 0
		slotSiteRefCount := 0
		var slotErr error

		// Step 1 & Step 2: per subsite operating + earnings spread + partner commission (atomic in 1 tx).
		siteIDs, listErr := adtyListPendingStep1SiteIDs(slot.WindowEnd)
		if listErr != nil {
			slotErr = listErr
			common.SysError(common.LogText("hourly settlement list sites failed slot=%s: %s", slot.HourSlot, listErr.Error()))
		} else {
			for _, siteID := range siteIDs {
				step1Res, step1Err := settleAdtySiteHourStep1(siteID, slot.HourSlot, slot.WindowEnd, nowUnix)
				if step1Err != nil {
					common.SysError(common.LogText("hourly settlement step1 failed site=%d slot=%s: %s", siteID, slot.HourSlot, step1Err.Error()))
					slotErr = mergeHourlySettleErr(slotErr, step1Err)
					continue
				}
				if step1Res.Settled {
					slotSiteCount++
				}
				if step1Res.PartnerSettled {
					slotPartnerCount++
				}
			}
		}
		// Durable Step 2 crash-recovery reconciliation for any already-projected site in this slot.
		reconciledPartners, recErr := reconcilePersistedPartnerHourForSlotLocked(slot.HourSlot, 0, nowUnix)
		slotPartnerCount += reconciledPartners
		slotErr = mergeHourlySettleErr(slotErr, recErr)

		// Step 3: main-site referral consumption commissions.
		mainCount, mainErr := settleMainReferralConsumeHourTx(slot.HourSlot, slot.WindowEnd, nowUnix)
		if mainErr != nil {
			common.SysError(common.LogText("hourly settlement step3 main referral failed slot=%s: %s", slot.HourSlot, mainErr.Error()))
			slotErr = mergeHourlySettleErr(slotErr, mainErr)
		}
		slotMainRefCount = mainCount

		// Step 4: subsite customer invite consumption commissions.
		siteRefCount, siteRefErr := settleSiteInviteConsumeHourTx(slot.HourSlot, slot.WindowEnd, nowUnix, 0)
		if siteRefErr != nil {
			common.SysError(common.LogText("hourly settlement step4 site invite failed slot=%s: %s", slot.HourSlot, siteRefErr.Error()))
			slotErr = mergeHourlySettleErr(slotErr, siteRefErr)
		}
		slotSiteRefCount = siteRefCount

		summary.SitesSettled += slotSiteCount
		summary.PartnerSettled += slotPartnerCount
		summary.MainRefSettled += slotMainRefCount
		summary.SiteRefSettled += slotSiteRefCount

		firstErr = mergeHourlySettleErr(firstErr, slotErr)
		if hasTaskTable {
			status := "completed"
			if slotErr != nil {
				status = "failed"
			}
			if err := model.FinishAdtyHourlySettlementRun(model.DB, slot.HourSlot, status,
				slotSiteCount, slotPartnerCount, slotMainRefCount, slotSiteRefCount, time.Now().Unix()); err != nil {
				firstErr = mergeHourlySettleErr(firstErr, err)
			}
		}
	}

	// Durable catch-up for any historical deferred partner slots whose referrer hold cleared.
	deferredPartners, defErr := reconcileAllDeferredPartnerHoursLocked(nowUnix)
	summary.PartnerSettled += deferredPartners
	firstErr = mergeHourlySettleErr(firstErr, defErr)
	// R10-P1-03 / R10-P1-04 / Post-R10 P1-03 & P1-07:
	// Settle any pending legacy/converted daily earning rows, release covered site_invite
	// commissions for active affiliates, and settle closed-site negative offsets (sinv: + site:/partner:).
	dailyErr := settlePendingAdtySiteEarningDailies(0, now)
	firstErr = mergeHourlySettleErr(firstErr, dailyErr)
	// Refund disputes and anomaly reviews are checked per commission. A storage
	// or other unknown failure still blocks releases until refund processing recovers.
	releaseThrough := adtySettlementHourStart(now, loc)
	if !hourlySettlementErrorBlocksRelease(firstErr) {
		var relErr error
		summary.MainRefReleased, relErr = releaseHourlyReferralCommissions(releaseThrough)
		firstErr = mergeHourlySettleErr(firstErr, relErr)
	}
	partnerReleased, partnerRelErr := ReleaseAdtySitePartnerCommissions(releaseThrough.Unix())
	summary.PartnerReleased += partnerReleased
	if partnerRelErr != nil {
		common.SysError(common.LogText("hourly settlement release partner commissions failed: %s", partnerRelErr.Error()))
		firstErr = mergeHourlySettleErr(firstErr, partnerRelErr)
	}
	if summary.PartnerReleased > 0 {
		common.SysLog(common.LogText("hourly settlement released %d due partner commissions", summary.PartnerReleased))
	}
	netErr := settleClosedSitesPendingInviteOffsets(0, fmt.Sprintf("hourly-%d-%d", nowUnix, time.Now().UnixNano()))
	firstErr = mergeHourlySettleErr(firstErr, netErr)

	if errors.Is(firstErr, errReferralRefundNeedsReview) {
		// Disputed refunds stay unsettled for reconciliation and are retried by
		// the next hourly run; they are not a failure of this run.
		summary.ReferralRefundsNeedReview = true
		common.SysError(common.LogText("hourly settlement: referral refunds await reconciliation: %s", firstErr.Error()))
		return summary, nil
	}
	return summary, firstErr
}

func releaseHourlyReferralCommissions(releaseThrough time.Time) (mainReleased int, firstErr error) {
	if relErr := ReleaseAdtySiteInviteCommissions(releaseThrough); relErr != nil {
		common.SysError(common.LogText("hourly settlement release site invite commissions failed: %s", relErr.Error()))
		firstErr = relErr
	}
	const (
		mainRefReleaseBatch      = 500
		mainRefReleaseMaxBatches = 20
	)
	var mainRefCursor ReferralSettlementCursor
	for range mainRefReleaseMaxBatches {
		released, scanned, refRelErr := RunReferralSettlementOnceBatchForSite(releaseThrough.Unix(), mainRefReleaseBatch, nil, &mainRefCursor)
		mainReleased += released
		if refRelErr != nil {
			common.SysError(common.LogText("hourly settlement release main referral commissions failed: %s", refRelErr.Error()))
			if firstErr == nil {
				firstErr = refRelErr
			}
			if scanned == 0 {
				break
			}
		}
		if scanned < mainRefReleaseBatch {
			break
		}
	}
	if mainReleased > 0 {
		common.SysLog(common.LogText("hourly settlement released %d due main referral commissions", mainReleased))
	}
	return mainReleased, firstErr
}

// adtyReferredChildrenToFlushForClose returns referred child site IDs whose
// unprojected events must be flushed before/after referrer siteID closes: all
// active referred children (when includeActive is true) plus any stopped child
// sites that still hold unprojected pre-stop positive or negative earning events.
func adtyReferredChildrenToFlushForClose(siteID int, includeActive bool) ([]int, error) {
	var children []model.AdtySite
	if err := model.DB.Select("id", "referrer_bound_at", "referrer_stopped_at").
		Where("referrer_site_id = ? AND id <> ?", siteID, siteID).
		Order("id ASC").
		Find(&children).Error; err != nil {
		return nil, err
	}
	if len(children) == 0 {
		return nil, nil
	}
	hasEarnEvents, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(children))
	for _, ch := range children {
		if ch.ReferrerStoppedAt == 0 {
			if includeActive {
				out = append(out, ch.Id)
			}
			continue
		}
		if !hasEarnEvents {
			continue
		}
		var cnt int64
		if err := model.DB.Model(&model.AdtySiteEarningEvent{}).
			Where("site_id = ? AND projected = ? AND (quota < 0 OR (created_at >= ? AND created_at <= ?))",
				ch.Id, false, ch.ReferrerBoundAt, ch.ReferrerStoppedAt).
			Count(&cnt).Error; err != nil {
			return nil, err
		}
		if cnt > 0 {
			out = append(out, ch.Id)
		}
	}
	return out, nil
}

// FlushAdtySiteBeforeClose immediately flushes all unsettled operating events, earning events,
// partner referral commissions (both as referred site B paying A and for all child sites B1..Bn
// paying A), and site invite commissions for siteID right before the site closes.
func FlushAdtySiteBeforeClose(siteID int, now int64) error {
	if siteID <= 0 || model.DB == nil {
		return nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	unlock, lockErr := acquireAdtyHourlySettlementLock()
	if lockErr != nil {
		return lockErr
	}
	defer unlock()

	slot := fmt.Sprintf("close-%d", now)
	windowEnd := now + 1
	var firstErr error

	// 1. Flush siteID itself (operating + earning spread + atomic partner commission paid to its referrer A).
	if _, err := settleAdtySiteHourStep1(siteID, slot, windowEnd, now); err != nil {
		firstErr = err
	} else if _, pErr := reconcilePersistedPartnerHourForSlotLocked(slot, siteID, now); pErr != nil && firstErr == nil {
		firstErr = pErr
	}

	// 2. Flush all child sites B1..Bn referred by siteID (active OR stopped with
	// unprojected pre-stop events) so siteID collects partner commission up to close.
	childIDs, childErr := adtyReferredChildrenToFlushForClose(siteID, true)
	if childErr != nil {
		if firstErr == nil {
			firstErr = childErr
		}
	} else {
		for _, childID := range childIDs {
			if _, cErr := settleAdtySiteHourStep1(childID, slot, windowEnd, now); cErr != nil {
				common.SysError(common.LogText("close flush child site=%d for referrer=%d failed: %s", childID, siteID, cErr.Error()))
				if firstErr == nil {
					firstErr = cErr
				}
				continue
			}
			if _, pErr := reconcilePersistedPartnerHourForSlotLocked(slot, childID, now); pErr != nil {
				common.SysError(common.LogText("close flush partner payout referrer=%d child=%d failed: %s", siteID, childID, pErr.Error()))
				if firstErr == nil {
					firstErr = pErr
				}
			}
		}
	}
	// 2b. Reconcile any previously deferred historical child partner hours for siteID before closing.
	if _, pErr := reconcileDeferredPartnerHoursForReferrerLocked(siteID, now); pErr != nil {
		common.SysError(common.LogText("close flush deferred partner reconciliation referrer=%d failed: %s", siteID, pErr.Error()))
		if firstErr == nil {
			firstErr = pErr
		}
	}

	// 3. Release matured partner commissions FIRST so newly credited earnings
	// are immediately available to cover pending subsite invite commissions before close.
	if _, pRelErr := releaseAdtySitePartnerCommissionsForSite(now, siteID); pRelErr != nil {
		common.SysError(common.LogText("close flush release partner commissions failed site=%d: %s", siteID, pRelErr.Error()))
		if firstErr == nil {
			firstErr = pRelErr
		}
	}
	// 4. Flush siteID's subsite customer invite commissions up to now.
	if _, invErr := settleSiteInviteConsumeHourTx(slot, windowEnd, now, siteID); invErr != nil {
		common.SysError(common.LogText("close flush site invite commissions failed site=%d: %s", siteID, invErr.Error()))
		if firstErr == nil {
			firstErr = invErr
		}
	}
	if resumeErr := ResumeAdtySiteInviteCoverage(siteID, time.Unix(now, 0)); resumeErr != nil {
		common.SysError(common.LogText("close flush resume invite coverage failed site=%d: %s", siteID, resumeErr.Error()))
	}
	if relErr := releaseAdtySiteInviteCommissionsForSite(time.Unix(now, 0), siteID); relErr != nil {
		common.SysError(common.LogText("close flush release invite commissions failed site=%d: %s", siteID, relErr.Error()))
	}
	if dailyErr := settlePendingAdtySiteEarningDailies(siteID, time.Unix(now, 0)); dailyErr != nil && firstErr == nil {
		firstErr = dailyErr
	}

	return firstErr
}

// FlushAdtySiteAfterClose settles any final in-flight pre-close events (operating,
// earning spread, partner referral, and site invite commissions) that landed in the
// brief window between FlushAdtySiteBeforeClose and the ExecuteAdtySiteClose commit.
func FlushAdtySiteAfterClose(siteID int, referredChildIDs []int, now int64) error {
	if siteID <= 0 || model.DB == nil {
		return nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	unlock, lockErr := acquireAdtyHourlySettlementLock()
	if lockErr != nil {
		return lockErr
	}
	defer unlock()

	slot := fmt.Sprintf("close-tail-%d", now)
	windowEnd := now + 1
	var firstErr error

	if _, err := settleAdtySiteHourStep1(siteID, slot, windowEnd, now); err != nil {
		firstErr = err
	} else if _, pErr := reconcilePersistedPartnerHourForSlotLocked(slot, siteID, now); pErr != nil && firstErr == nil {
		firstErr = pErr
	}

	flushChildIDs := make([]int, 0, len(referredChildIDs))
	for _, cid := range referredChildIDs {
		if cid > 0 && cid != siteID && !slices.Contains(flushChildIDs, cid) {
			flushChildIDs = append(flushChildIDs, cid)
		}
	}
	if extraStopped, extraErr := adtyReferredChildrenToFlushForClose(siteID, false); extraErr != nil {
		if firstErr == nil {
			firstErr = extraErr
		}
	} else {
		for _, cid := range extraStopped {
			if cid > 0 && cid != siteID && !slices.Contains(flushChildIDs, cid) {
				flushChildIDs = append(flushChildIDs, cid)
			}
		}
	}
	slices.Sort(flushChildIDs)

	for _, childID := range flushChildIDs {
		if _, cErr := settleAdtySiteHourStep1(childID, slot, windowEnd, now); cErr != nil {
			common.SysError(common.LogText("post-close tail flush child site=%d for referrer=%d failed: %s", childID, siteID, cErr.Error()))
			if firstErr == nil {
				firstErr = cErr
			}
			continue
		}
		if _, pErr := reconcilePersistedPartnerHourForSlotLocked(slot, childID, now); pErr != nil {
			common.SysError(common.LogText("post-close tail flush partner payout referrer=%d child=%d failed: %s", siteID, childID, pErr.Error()))
			if firstErr == nil {
				firstErr = pErr
			}
		}
	}
	// Reconcile any previously deferred historical child partner hours (active or stopped) after close commit.
	if _, pErr := reconcileDeferredPartnerHoursForReferrerLocked(siteID, now); pErr != nil {
		common.SysError(common.LogText("post-close tail flush deferred partner reconciliation referrer=%d failed: %s", siteID, pErr.Error()))
		if firstErr == nil {
			firstErr = pErr
		}
	}

	if _, pRelErr := releaseAdtySitePartnerCommissionsForSite(now, siteID); pRelErr != nil {
		common.SysError(common.LogText("post-close tail flush release partner commissions failed site=%d: %s", siteID, pRelErr.Error()))
		if firstErr == nil {
			firstErr = pRelErr
		}
	}
	if _, invErr := settleSiteInviteConsumeHourTx(slot, windowEnd, now, siteID); invErr != nil {
		common.SysError(common.LogText("post-close tail flush site invite commissions failed site=%d: %s", siteID, invErr.Error()))
		if firstErr == nil {
			firstErr = invErr
		}
	}
	if resumeErr := ResumeAdtySiteInviteCoverage(siteID, time.Unix(now, 0)); resumeErr != nil {
		common.SysError(common.LogText("post-close tail flush resume invite coverage failed site=%d: %s", siteID, resumeErr.Error()))
	}
	if relErr := releaseAdtySiteInviteCommissionsForSite(time.Unix(now, 0), siteID); relErr != nil {
		common.SysError(common.LogText("post-close tail flush release invite commissions failed site=%d: %s", siteID, relErr.Error()))
	}
	if dailyErr := settlePendingAdtySiteEarningDailies(siteID, time.Unix(now, 0)); dailyErr != nil && firstErr == nil {
		firstErr = dailyErr
	}
	// Settle any final in-flight negative offsets left after post-close tail flush.
	// Run closed-site sinv: netting FIRST (canonical order: AdtySite -> ReferralCommission -> AdtySiteWallet -> AdtyCommissionOffset)
	// so released frozen holds can also help settle any owner residual negative debt.
	if negErr := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		res := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).Limit(1).Find(&site)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		tailRef := fmt.Sprintf("tail-%d", now)
		if err := settleClosedSiteInviteOffsetsTx(tx, &site, tailRef); err != nil {
			return err
		}
		return settleAdtySiteCloseResidualNegativeTx(tx, &site, tailRef)
	}); negErr != nil {
		common.SysError(common.LogText("post-close tail residual negative settlement failed site=%d: %s", siteID, negErr.Error()))
		if firstErr == nil {
			firstErr = negErr
		}
	}
	return firstErr
}

// startAdtyHourlySettlementTask runs on the master node, ticking every minute and triggering
// RunAdtyHourlySettlement on startup (after 15s delay) and whenever the hour rolls over in bizLoc.
func startAdtyHourlySettlementTask() {
	lastRunSlot := ""
	runAdtyTickerTaskWithOptions("hourly_settlement", 15*time.Second, time.Minute, true, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		loc, _, err := loadAdtyBusinessLocation()
		if err != nil {
			common.SysError(common.LogText("hourly settlement: %s", err.Error()))
			return
		}
		localNow := now.In(loc)
		currentHourStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), localNow.Hour(), 0, 0, 0, loc)
		targetSlot := currentHourStart.Add(-time.Hour).Format("2006-01-02T15")
		if lastRunSlot == targetSlot {
			return
		}
		if _, err := RunAdtyHourlySettlement(now); err != nil {
			common.SysError(common.LogText("hourly settlement slot=%s: %s", targetSlot, err.Error()))
			return
		}
		lastRunSlot = targetSlot
	})
}
