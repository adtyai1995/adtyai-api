package model

import (
	"crypto/rand"
	"math/big"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Partner referral, hourly settlement, principal consumption events, and negative carry-forward offsets (R-49).

const (
	AdtyPartnerLeadStatusPending  = "pending"
	AdtyPartnerLeadStatusApproved = "approved"
	AdtyPartnerLeadStatusRejected = "rejected"

	AdtyCommissionOffsetScopeSiteEarning  = "site_earning"
	AdtyCommissionOffsetScopeSitePartner  = "site_partner"
	AdtyCommissionOffsetScopeMainReferral = "main_referral"
	AdtyCommissionOffsetScopeSiteInvite   = "site_invite"
)

// AdtyPartnerLead stores a prospective subsite partner inquiry submitted on the main site (/partner).
type AdtyPartnerLead struct {
	ReviewMailPending bool `json:"-" gorm:"not null;default:false"`

	Id                int64  `json:"id" gorm:"primaryKey"`
	ReferrerSiteId    int    `json:"referrer_site_id" gorm:"index;not null;default:0"`
	ReferralCode      string `json:"referral_code" gorm:"type:varchar(32)"`
	ContactName       string `json:"contact_name" gorm:"type:varchar(100);not null"`
	ContactChannel    string `json:"contact_channel" gorm:"type:varchar(32);not null"`
	ContactValue      string `json:"contact_value" gorm:"type:varchar(200);not null"`
	EstimatedVolume   string `json:"estimated_volume" gorm:"type:varchar(128)"`
	Note              string `json:"note" gorm:"type:text"`
	OwnerUsername     string `json:"owner_username" gorm:"type:varchar(20);index"`
	OwnerPasswordHash string `json:"-" gorm:"type:varchar(255)"`
	OwnerEmail        string `json:"owner_email" gorm:"type:varchar(128);index"`
	OwnerDisplayName  string `json:"owner_display_name" gorm:"type:varchar(64)"`
	DesiredSiteName   string `json:"desired_site_name" gorm:"type:varchar(100)"`
	DesiredSubdomain  string `json:"desired_subdomain" gorm:"type:varchar(63);index"`
	Status            string `json:"status" gorm:"type:varchar(24);index;not null;default:'pending'"`
	OpenedSiteId      int    `json:"opened_site_id" gorm:"index;not null;default:0"`
	ReviewedBy        int    `json:"reviewed_by" gorm:"index;not null;default:0"`
	ReviewedAt        int64  `json:"reviewed_at" gorm:"not null;default:0"`
	ReviewNote        string `json:"review_note" gorm:"type:text"`
	IpHash            string `json:"-" gorm:"type:varchar(64);index"`
	DeviceHash        string `json:"-" gorm:"type:varchar(64);index"`
	CreatedAt         int64  `json:"created_at" gorm:"autoCreateTime;index"`
	UpdatedAt         int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtyPartnerLead) TableName() string { return "adty_partner_leads" }

// AdtySitePartnerEarning is the DTO projection of one hourly settled partner
// referral payout stored in unified `referral_commissions` (program_kind='site_partner').
type AdtySitePartnerEarning struct {
	Id                 int64           `json:"id"`
	HourSlot           string          `json:"hour_slot"`
	ReferrerSiteId     int             `json:"referrer_site_id"`
	ReferredSiteId     int             `json:"referred_site_id"`
	SupplyNetUSD       decimal.Decimal `json:"supply_net_usd"`
	RatePercent        decimal.Decimal `json:"rate_percent"`
	GrossCommissionUSD decimal.Decimal `json:"gross_commission_usd"`
	ClawedUSD          decimal.Decimal `json:"clawed_usd"`
	OffsetAppliedUSD   decimal.Decimal `json:"offset_applied_usd"`
	CreditedUSD        decimal.Decimal `json:"credited_usd"`
	Status             string          `json:"status"`
	AvailableAt        int64           `json:"available_at"`
	SettledAt          int64           `json:"settled_at"`
	CreatedAt          int64           `json:"created_at"`
}

const (
	AdtyPrincipalEventTypeOperating  = "operating"
	AdtyPrincipalEventTypeConsume    = "consume"
	AdtyPrincipalEventTypeTierAdjust = "tier_adjust"
)

// AdtyOperatingPrincipalEvent unifies immutable subsite operating principal deltas
// (event_type='operating'), paid personal principal consumption deltas for hourly
// referral settlement (event_type='consume'), and Root tier principal adjustments
// (event_type='tier_adjust').
type AdtyOperatingPrincipalEvent struct {
	ReferralClockUS int64           `json:"-" gorm:"->;column:referral_clock_us;not null;default:0"`
	Id              int64           `json:"id" gorm:"primaryKey"`
	EventType       string          `json:"event_type" gorm:"type:varchar(24);uniqueIndex:ux_adty_op_principal_evt,priority:1;not null;default:'operating'"`
	OperationKey    string          `json:"operation_key" gorm:"type:varchar(191);uniqueIndex:ux_adty_op_principal_evt,priority:2;not null"`
	Direction       string          `json:"direction" gorm:"type:varchar(16);uniqueIndex:ux_adty_op_principal_evt,priority:3;not null"` // spend | refund | adjust
	SiteId          int             `json:"site_id" gorm:"uniqueIndex:ux_adty_op_principal_evt,priority:4;index;not null"`
	UserId          int             `json:"user_id" gorm:"index;not null"`
	Quota           int64           `json:"quota" gorm:"not null"`
	AmountUSD       decimal.Decimal `json:"amount_usd" gorm:"type:decimal(20,8);not null;default:0"`
	Settled         bool            `json:"settled" gorm:"not null"`
	HourSlot        string          `json:"hour_slot" gorm:"type:varchar(48);index"`
	Metadata        string          `json:"metadata,omitempty" gorm:"type:text"`
	CreatedAt       int64           `json:"created_at" gorm:"autoCreateTime;index"`
}

func (AdtyOperatingPrincipalEvent) TableName() string { return "adty_operating_principal_events" }

func (e *AdtyOperatingPrincipalEvent) BeforeCreate(*gorm.DB) error {
	if e.EventType == "" {
		e.EventType = AdtyPrincipalEventTypeOperating
	}
	return nil
}

func (e AdtyOperatingPrincipalEvent) BeforeUpdate(*gorm.DB) error {
	if e.EventType == AdtyPrincipalEventTypeTierAdjust {
		return ErrAdtySiteTierPrincipalAdjustmentImmutable
	}
	return nil
}

func (e AdtyOperatingPrincipalEvent) BeforeDelete(*gorm.DB) error {
	if e.EventType == AdtyPrincipalEventTypeTierAdjust {
		return ErrAdtySiteTierPrincipalAdjustmentImmutable
	}
	return nil
}

// AdtyPrincipalConsumeEvent is a helper DTO stored in adty_operating_principal_events
// with event_type='consume'.
type AdtyPrincipalConsumeEvent struct {
	Id           int64           `json:"id"`
	OperationKey string          `json:"operation_key"`
	Direction    string          `json:"direction"`
	SiteId       int             `json:"site_id"`
	UserId       int             `json:"user_id"`
	Quota        int64           `json:"quota"`
	AmountUSD    decimal.Decimal `json:"amount_usd"`
	Settled      bool            `json:"settled"`
	HourSlot     string          `json:"hour_slot"`
	CreatedAt    int64           `json:"created_at"`
}

func NewAdtyPrincipalConsumeRow(row AdtyPrincipalConsumeEvent) AdtyOperatingPrincipalEvent {
	return AdtyOperatingPrincipalEvent{
		EventType:    AdtyPrincipalEventTypeConsume,
		OperationKey: row.OperationKey,
		Direction:    row.Direction,
		SiteId:       row.SiteId,
		UserId:       row.UserId,
		Quota:        row.Quota,
		AmountUSD:    row.AmountUSD,
		Settled:      row.Settled,
		HourSlot:     row.HourSlot,
		CreatedAt:    row.CreatedAt,
	}
}

type adtyTierAdjustMeta struct {
	Mode              string          `json:"mode"`
	OnlineBeforeUSD   decimal.Decimal `json:"online_before_usd"`
	AdjustBeforeUSD   decimal.Decimal `json:"adjust_before_usd"`
	AdjustAfterUSD    decimal.Decimal `json:"adjust_after_usd"`
	EffectiveAfterUSD decimal.Decimal `json:"effective_after_usd"`
	TierBefore        string          `json:"tier_before"`
	TierAfter         string          `json:"tier_after"`
	Reason            string          `json:"reason"`
	OperatorId        int             `json:"operator_id"`
}

func NewAdtyTierAdjustPrincipalRow(adj AdtySiteTierPrincipalAdjustment) (AdtyOperatingPrincipalEvent, error) {
	raw, err := common.Marshal(adtyTierAdjustMeta{
		Mode:              adj.Mode,
		OnlineBeforeUSD:   adj.OnlineBeforeUSD,
		AdjustBeforeUSD:   adj.AdjustBeforeUSD,
		AdjustAfterUSD:    adj.AdjustAfterUSD,
		EffectiveAfterUSD: adj.EffectiveAfterUSD,
		TierBefore:        adj.TierBefore,
		TierAfter:         adj.TierAfter,
		Reason:            adj.Reason,
		OperatorId:        adj.OperatorId,
	})
	if err != nil {
		return AdtyOperatingPrincipalEvent{}, err
	}
	return AdtyOperatingPrincipalEvent{
		EventType:    AdtyPrincipalEventTypeTierAdjust,
		OperationKey: adj.IdempotencyKey,
		Direction:    "adjust",
		SiteId:       adj.SiteId,
		UserId:       adj.OperatorId,
		Quota:        0,
		AmountUSD:    adj.DeltaUSD,
		Settled:      true,
		Metadata:     string(raw),
		CreatedAt:    adj.CreatedAt,
	}, nil
}

func (e AdtyOperatingPrincipalEvent) ToAdtySiteTierPrincipalAdjustment() (AdtySiteTierPrincipalAdjustment, error) {
	var meta adtyTierAdjustMeta
	if e.Metadata != "" {
		if err := common.UnmarshalJsonStr(e.Metadata, &meta); err != nil {
			return AdtySiteTierPrincipalAdjustment{}, err
		}
	}
	return AdtySiteTierPrincipalAdjustment{
		Id:                e.Id,
		SiteId:            e.SiteId,
		Mode:              meta.Mode,
		DeltaUSD:          e.AmountUSD,
		OnlineBeforeUSD:   meta.OnlineBeforeUSD,
		AdjustBeforeUSD:   meta.AdjustBeforeUSD,
		AdjustAfterUSD:    meta.AdjustAfterUSD,
		EffectiveAfterUSD: meta.EffectiveAfterUSD,
		TierBefore:        meta.TierBefore,
		TierAfter:         meta.TierAfter,
		Reason:            meta.Reason,
		OperatorId:        meta.OperatorId,
		IdempotencyKey:    e.OperationKey,
		CreatedAt:         e.CreatedAt,
	}, nil
}

// AdtyCommissionOffset tracks pending negative carry-forward balances caused by cross-hour refunds
// so future positive hourly settlements automatically offset the deficit without driving wallets negative.
type AdtyCommissionOffset struct {
	Id                 int64           `json:"id" gorm:"primaryKey"`
	Scope              string          `json:"scope" gorm:"type:varchar(32);uniqueIndex:ux_adty_comm_offset,priority:1;not null"`
	OwnerKey           string          `json:"owner_key" gorm:"type:varchar(64);uniqueIndex:ux_adty_comm_offset,priority:2;not null"`
	PendingNegativeUSD decimal.Decimal `json:"pending_negative_usd" gorm:"type:decimal(20,8);not null;default:0"`
	TotalNegativeUSD   decimal.Decimal `json:"total_negative_usd" gorm:"type:decimal(20,8);not null;default:0"`
	UpdatedAt          int64           `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtyCommissionOffset) TableName() string { return "adty_commission_offsets" }

// AdtyHourlySettlementRun tracks completed hourly settlement slots for idempotency and restart catch-up.
// Stored as a SystemTask row with type='hourly_settlement' and task_id='hourly_settlement:<slot>'.
type AdtyHourlySettlementRun struct {
	HourSlot     string `json:"hour_slot"`
	WindowStart  int64  `json:"window_start"`
	WindowEnd    int64  `json:"window_end"`
	Status       string `json:"status"`
	SiteCount    int    `json:"site_count"`
	PartnerCount int    `json:"partner_count"`
	MainRefCount int    `json:"main_ref_count"`
	SiteRefCount int    `json:"site_ref_count"`
	FinishedAt   int64  `json:"finished_at"`
}

func adtyHourlySettlementTaskID(hourSlot string) string {
	return "hourly_settlement:" + strings.TrimSpace(hourSlot)
}

func adtyHourlyRunTaskStatus(status string) SystemTaskStatus {
	switch status {
	case "completed":
		return SystemTaskStatusSucceeded
	case "failed":
		return SystemTaskStatusFailed
	default:
		return SystemTaskStatusRunning
	}
}

func UpsertAdtyHourlySettlementRun(db *gorm.DB, run AdtyHourlySettlementRun) error {
	if db == nil || strings.TrimSpace(run.HourSlot) == "" {
		return nil
	}
	taskID := adtyHourlySettlementTaskID(run.HourSlot)
	now := common.GetTimestamp()
	return db.Transaction(func(tx *gorm.DB) error {
		var existing SystemTask
		res := lockForUpdate(tx).Where("task_id = ?", taskID).Limit(1).Find(&existing)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			var cur AdtyHourlySettlementRun
			_ = common.UnmarshalJsonStr(existing.Payload, &cur)
			cur.HourSlot = run.HourSlot
			if run.WindowStart > 0 {
				cur.WindowStart = run.WindowStart
			}
			if run.WindowEnd > 0 {
				cur.WindowEnd = run.WindowEnd
			}
			cur.Status = run.Status
			if run.FinishedAt > 0 {
				cur.FinishedAt = run.FinishedAt
			}
			raw, err := common.Marshal(cur)
			if err != nil {
				return err
			}
			return tx.Model(&SystemTask{}).Where("id = ?", existing.ID).Updates(map[string]any{
				"status":     adtyHourlyRunTaskStatus(cur.Status),
				"payload":    string(raw),
				"updated_at": now,
			}).Error
		}
		raw, err := common.Marshal(run)
		if err != nil {
			return err
		}
		return tx.Create(&SystemTask{
			TaskID:    taskID,
			Type:      SystemTaskTypeHourlySettlement,
			Status:    adtyHourlyRunTaskStatus(run.Status),
			Payload:   string(raw),
			CreatedAt: now,
			UpdatedAt: now,
		}).Error
	})
}

func FinishAdtyHourlySettlementRun(db *gorm.DB, hourSlot, status string, addSite, addPartner, addMainRef, addSiteRef int, finishedAt int64) error {
	if db == nil || strings.TrimSpace(hourSlot) == "" {
		return nil
	}
	taskID := adtyHourlySettlementTaskID(hourSlot)
	return db.Transaction(func(tx *gorm.DB) error {
		var existing SystemTask
		res := lockForUpdate(tx).Where("task_id = ?", taskID).Limit(1).Find(&existing)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		var cur AdtyHourlySettlementRun
		_ = common.UnmarshalJsonStr(existing.Payload, &cur)
		cur.HourSlot = hourSlot
		cur.Status = status
		cur.SiteCount += addSite
		cur.PartnerCount += addPartner
		cur.MainRefCount += addMainRef
		cur.SiteRefCount += addSiteRef
		cur.FinishedAt = finishedAt
		raw, err := common.Marshal(cur)
		if err != nil {
			return err
		}
		return tx.Model(&SystemTask{}).Where("id = ?", existing.ID).Updates(map[string]any{
			"status":     adtyHourlyRunTaskStatus(status),
			"payload":    string(raw),
			"updated_at": finishedAt,
		}).Error
	})
}

func ListUnfinishedAdtyHourlySettlementRuns(db *gorm.DB, cutoffUnix int64) ([]AdtyHourlySettlementRun, error) {
	if db == nil {
		return nil, nil
	}
	var tasks []SystemTask
	if err := db.Where("type = ? AND status <> ?", SystemTaskTypeHourlySettlement, SystemTaskStatusSucceeded).Find(&tasks).Error; err != nil {
		return nil, err
	}
	out := make([]AdtyHourlySettlementRun, 0, len(tasks))
	for _, t := range tasks {
		var run AdtyHourlySettlementRun
		if t.Payload == "" || common.UnmarshalJsonStr(t.Payload, &run) != nil {
			continue
		}
		if run.Status != "completed" && run.WindowEnd > 0 && run.WindowEnd <= cutoffUnix {
			out = append(out, run)
		}
	}
	return out, nil
}

func ListCompletedAdtyHourlySettlementSlots(db *gorm.DB, slotNames []string) (map[string]bool, error) {
	completed := map[string]bool{}
	if db == nil || len(slotNames) == 0 {
		return completed, nil
	}
	const chunkSize = 2000
	for start := 0; start < len(slotNames); start += chunkSize {
		end := min(start+chunkSize, len(slotNames))
		taskIDs := make([]string, 0, end-start)
		for _, s := range slotNames[start:end] {
			taskIDs = append(taskIDs, adtyHourlySettlementTaskID(s))
		}
		var doneTaskIDs []string
		if err := db.Model(&SystemTask{}).
			Where("type = ? AND task_id IN ? AND status = ?", SystemTaskTypeHourlySettlement, taskIDs, SystemTaskStatusSucceeded).
			Pluck("task_id", &doneTaskIDs).Error; err != nil {
			return nil, err
		}
		for _, tid := range doneTaskIDs {
			if slot, ok := strings.CutPrefix(tid, "hourly_settlement:"); ok {
				completed[slot] = true
			}
		}
	}
	return completed, nil
}

// AdtyPrincipalBatchDelta carries exact batch-level principal consumption (+quota) or refund (-quota).
type AdtyPrincipalBatchDelta struct {
	AllocationID         int64
	ExternalOverlapQuota int64
	BatchId              int64
	SiteId               int
	Source               string
	Quota                int64
	// OriginalOperation is the charge whose settled allocation was returned.
	OriginalOperation string
}

// AdtyAfterPrincipalDeltaTx runs inside the billing/refund transaction for all non-legacy principal
// batch movements (both main-site site_id=0 and subsite site_id>0).
var AdtyAfterPrincipalDeltaTx func(tx *gorm.DB, userID int, operationKey string, deltas []AdtyPrincipalBatchDelta) error

func adtyNotifyPrincipalDeltaTx(tx *gorm.DB, userID int, operationKey string, deltas []AdtyPrincipalBatchDelta) error {
	if len(deltas) == 0 || AdtyAfterPrincipalDeltaTx == nil {
		return nil
	}
	return AdtyAfterPrincipalDeltaTx(tx, userID, operationKey, deltas)
}

const adtyPartnerCodeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

// GenerateAdtyPartnerCode returns a 10-character opaque random code containing no site ID, name, or domain.
func GenerateAdtyPartnerCode() (string, error) {
	var b strings.Builder
	b.Grow(10)
	maxIdx := big.NewInt(int64(len(adtyPartnerCodeAlphabet)))
	for range 10 {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		b.WriteByte(adtyPartnerCodeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// AllocateAdtySitePartnerCodeTx generates a unique opaque partner referral code on adty_sites.
func AllocateAdtySitePartnerCodeTx(tx *gorm.DB) (string, error) {
	for range 24 {
		code, err := GenerateAdtyPartnerCode()
		if err != nil {
			return "", err
		}
		var count int64
		if err := tx.Model(&AdtySite{}).Where("partner_code = ?", code).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return code, nil
		}
	}
	return GenerateAdtyPartnerCode()
}

// backfillAdtySitePartnerCodes ensures every existing subsite has a unique opaque partner code.
func backfillAdtySitePartnerCodes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	hasSiteTable, err := AdtyTableExists(db, &AdtySite{})
	if err != nil || !hasSiteTable {
		return err
	}
	var siteIDs []int
	if err := db.Model(&AdtySite{}).Where("partner_code IS NULL OR partner_code = ''").Pluck("id", &siteIDs).Error; err != nil {
		return err
	}
	for _, id := range siteIDs {
		code, err := AllocateAdtySitePartnerCodeTx(db)
		if err != nil {
			return err
		}
		if err := db.Model(&AdtySite{}).Where("id = ? AND (partner_code IS NULL OR partner_code = '')", id).Update("partner_code", code).Error; err != nil {
			return err
		}
	}
	return nil
}

type adtyPartnerExclusionItem struct {
	BatchId int64
	Kind    string
	Source  string
	Quota   int64
}

func adtyShareExcludedFromPartnerTx(tx *gorm.DB, batchID int64, kind, source string) (bool, error) {
	excluded, err := adtyPartnerExcludedQuotaBatchTx(tx, []adtyPartnerExclusionItem{
		{BatchId: batchID, Kind: kind, Source: source, Quota: 1},
	})
	return excluded > 0, err
}

// adtyPartnerExcludedQuotaBatchTx evaluates partner-excluded quota across a batch
// of fund shares using bulk preloads of AdtyFundBatch and AdtyFinancialAdjustment
// (eliminating per-share N+1 queries, B2-P1-08).
func adtyPartnerExcludedQuotaBatchTx(tx *gorm.DB, items []adtyPartnerExclusionItem) (int64, error) {
	if len(items) == 0 {
		return 0, nil
	}
	batchIDSet := make(map[int64]struct{})
	for _, item := range items {
		if item.Quota <= 0 || item.BatchId <= 0 || strings.HasPrefix(item.Source, "site_adjust:") {
			continue
		}
		if strings.HasPrefix(item.Source, "adjust:") || isAdtyBonusBatchKind(item.Kind) {
			batchIDSet[item.BatchId] = struct{}{}
		}
	}
	batchesByID := make(map[int64]AdtyFundBatch, len(batchIDSet))
	if len(batchIDSet) > 0 {
		batchIDs := make([]int64, 0, len(batchIDSet))
		for id := range batchIDSet {
			batchIDs = append(batchIDs, id)
		}
		var batches []AdtyFundBatch
		if err := tx.Select("id", "site_id", "user_id", "kind", "gift_category", "expires_at").
			Where("id IN ?", batchIDs).Find(&batches).Error; err != nil {
			return 0, err
		}
		for _, b := range batches {
			batchesByID[b.Id] = b
		}
	}

	type userSiteKey struct {
		userID int
		siteID int
	}
	neededAdjKeys := make(map[userSiteKey]struct{})
	for _, item := range items {
		if item.Quota <= 0 || !strings.HasPrefix(item.Source, "adjust:") || item.BatchId <= 0 {
			continue
		}
		if b, ok := batchesByID[item.BatchId]; ok && b.Id > 0 && b.SiteId != nil && *b.SiteId > 0 {
			neededAdjKeys[userSiteKey{userID: b.UserId, siteID: *b.SiteId}] = struct{}{}
		}
	}
	ownerFundedAdjustSources := make(map[userSiteKey]map[string]struct{})
	if len(neededAdjKeys) > 0 {
		hasAdjTable, err := AdtyTableExists(tx, &AdtyFinancialAdjustment{})
		if err != nil {
			return 0, err
		}
		if hasAdjTable {
			userIDSet := make(map[int]struct{}, len(neededAdjKeys))
			siteIDSet := make(map[int]struct{}, len(neededAdjKeys))
			for k := range neededAdjKeys {
				userIDSet[k.userID] = struct{}{}
				siteIDSet[k.siteID] = struct{}{}
			}
			userIDs := make([]int, 0, len(userIDSet))
			for uid := range userIDSet {
				userIDs = append(userIDs, uid)
			}
			siteIDs := make([]int, 0, len(siteIDSet))
			for sid := range siteIDSet {
				siteIDs = append(siteIDs, sid)
			}
			var adjs []AdtyFinancialAdjustment
			if err := tx.Select("user_id", "site_id", "idempotency_key", "funding_source").
				Where("user_id IN ? AND site_id IN ? AND delta_quota > 0 AND funding_source IN ?",
					userIDs, siteIDs, []string{AdtyStaffFundingSourceEarnings, AdtyStaffFundingSourceMargin}).
				Find(&adjs).Error; err != nil {
				return 0, err
			}
			for _, adj := range adjs {
				k := userSiteKey{userID: adj.UserId, siteID: adj.SiteId}
				if _, wanted := neededAdjKeys[k]; !wanted {
					continue
				}
				srcSet := ownerFundedAdjustSources[k]
				if srcSet == nil {
					srcSet = make(map[string]struct{})
					ownerFundedAdjustSources[k] = srcSet
				}
				srcSet[adtyAdjustFundSource(adj.IdempotencyKey)] = struct{}{}
			}
		}
	}

	var excluded int64
	for _, item := range items {
		if item.Quota <= 0 || strings.HasPrefix(item.Source, "site_adjust:") {
			continue
		}
		if strings.HasPrefix(item.Source, "adjust:") {
			isOwnerFunded := false
			if item.BatchId > 0 {
				if b, ok := batchesByID[item.BatchId]; ok && b.Id > 0 && b.SiteId != nil && *b.SiteId > 0 {
					if srcSet := ownerFundedAdjustSources[userSiteKey{userID: b.UserId, siteID: *b.SiteId}]; srcSet != nil {
						_, isOwnerFunded = srcSet[item.Source]
					}
				}
			}
			if !isOwnerFunded {
				excluded += item.Quota
			}
			continue
		}
		if item.Kind == AdtyFundBatchKindExpiringBonus {
			excluded += item.Quota
			continue
		}
		if isAdtyBonusBatchKind(item.Kind) && item.BatchId > 0 {
			if b, ok := batchesByID[item.BatchId]; ok && b.Id > 0 && b.IsExpiringGift() {
				excluded += item.Quota
			}
		}
	}
	return excluded, nil
}

func clampSignedPartnerExcluded(excluded int64, earningQuota int) int64 {
	if excluded <= 0 {
		return 0
	}
	absQuota := int64(earningQuota)
	if absQuota < 0 {
		absQuota = -absQuota
	}
	if excluded > absQuota {
		excluded = absQuota
	}
	if earningQuota < 0 {
		return -excluded
	}
	return excluded
}

// adtyPartnerExcludedQuotaForReversalsTx computes the signed PartnerExcludedQuota
// directly from the batch shares reversed during a task/MJ/Realtime refund (P0-02).
func adtyPartnerExcludedQuotaForReversalsTx(tx *gorm.DB, reversals []AdtyReversedFundShare, earningQuota int, teamPaid bool) (int64, error) {
	if tx == nil || teamPaid || len(reversals) == 0 || earningQuota == 0 {
		return 0, nil
	}
	hasBatch, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil || !hasBatch {
		return 0, err
	}
	items := make([]adtyPartnerExclusionItem, 0, len(reversals))
	for _, share := range reversals {
		if share.Quota <= 0 {
			continue
		}
		items = append(items, adtyPartnerExclusionItem{
			BatchId: share.BatchId,
			Kind:    share.Kind,
			Source:  share.Source,
			Quota:   share.Quota,
		})
	}
	excluded, err := adtyPartnerExcludedQuotaBatchTx(tx, items)
	if err != nil {
		return 0, err
	}
	return clampSignedPartnerExcluded(excluded, earningQuota), nil
}

// adtyPartnerExcludedQuotaTx calculates how much of a subsite operation's earningQuota was funded by
// platform-free Root compensation/trial credits (manual adjustments "adjust:*" or expiring_bonus),
// which are excluded from the referred site's supply base for partner 5% commission (R-49).
// Subsite customer online top-ups, site-owner-funded site_customer vouchers, site-owner-funded
// balance adjustments ("site_adjust:*"), site USDT bonuses, and team balances are all backed by
// real supply revenue and remain included.
func adtyPartnerExcludedQuotaTx(tx *gorm.DB, userID int, operationKey string, earningQuota int, teamPaid bool) (int64, error) {
	if tx == nil || teamPaid || userID <= 0 || operationKey == "" || earningQuota == 0 {
		return 0, nil
	}
	hasAlloc, err := AdtyTableExists(tx, &AdtyFundAllocation{})
	if err != nil || !hasAlloc {
		return 0, err
	}
	hasBatch, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil || !hasBatch {
		return 0, err
	}
	var allocs []AdtyFundAllocation
	if err := tx.Select("batch_id", "kind", "source", "settled").
		Where("user_id = ? AND operation_id = ? AND settled > 0", userID, operationKey).
		Find(&allocs).Error; err != nil {
		return 0, err
	}
	if len(allocs) == 0 {
		return 0, nil
	}
	items := make([]adtyPartnerExclusionItem, 0, len(allocs))
	for _, alloc := range allocs {
		items = append(items, adtyPartnerExclusionItem{
			BatchId: alloc.BatchId,
			Kind:    alloc.Kind,
			Source:  alloc.Source,
			Quota:   alloc.Settled,
		})
	}
	excluded, err := adtyPartnerExcludedQuotaBatchTx(tx, items)
	if err != nil {
		return 0, err
	}
	return clampSignedPartnerExcluded(excluded, earningQuota), nil
}
