package service

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type AdtyVoucherIssueInput struct {
	IssuerId          int
	Purpose           string
	SiteId            int
	DesignatedOwnerId int
	OwnerUserId       int
	AmountUSD         decimal.Decimal
	Source            string
	Reason            string
	IntentKey         string
	Count             int
	ClientIP          string
}

type AdtyVoucherIssued struct {
	Id                int64           `json:"id"`
	Code              string          `json:"code"`
	CodeTail          string          `json:"code_tail"`
	Purpose           string          `json:"purpose"`
	Status            string          `json:"status,omitempty"`
	SourceKind        string          `json:"source_kind,omitempty"`
	FrozenEarningsUSD decimal.Decimal `json:"frozen_earnings_usd"`
	FrozenMarginUSD   decimal.Decimal `json:"frozen_margin_usd"`
	TargetSiteId      int             `json:"target_site_id,omitempty"`
	DesignatedOwnerId int             `json:"designated_owner_id,omitempty"`
	AmountUSD         decimal.Decimal `json:"amount_usd"`
	Quota             int64           `json:"quota"`
	IntentKey         string          `json:"intent_key,omitempty"`
	BatchNo           string          `json:"batch_no,omitempty"`
	Reason            string          `json:"reason,omitempty"`
	CreatedAt         int64           `json:"created_at,omitempty"`
	Replayed          bool            `json:"replayed,omitempty"`
	AuditEventID      string          `json:"-"`
}

type AdtyVoucherBatchIssued struct {
	Id                int64               `json:"id"`
	Code              string              `json:"code"`
	CodeTail          string              `json:"code_tail"`
	Purpose           string              `json:"purpose"`
	Status            string              `json:"status,omitempty"`
	SourceKind        string              `json:"source_kind,omitempty"`
	FrozenEarningsUSD decimal.Decimal     `json:"frozen_earnings_usd"`
	FrozenMarginUSD   decimal.Decimal     `json:"frozen_margin_usd"`
	TargetSiteId      int                 `json:"target_site_id,omitempty"`
	DesignatedOwnerId int                 `json:"designated_owner_id,omitempty"`
	AmountUSD         decimal.Decimal     `json:"amount_usd"`
	Quota             int64               `json:"quota"`
	IntentKey         string              `json:"intent_key,omitempty"`
	BatchNo           string              `json:"batch_no,omitempty"`
	Reason            string              `json:"reason,omitempty"`
	CreatedAt         int64               `json:"created_at,omitempty"`
	Replayed          bool                `json:"replayed,omitempty"`
	Count             int                 `json:"count"`
	TotalAmountUSD    decimal.Decimal     `json:"total_amount_usd"`
	Items             []AdtyVoucherIssued `json:"items"`
	AuditEventID      string              `json:"-"`
}

var ErrAdtyVoucherForbidden = common.NewMessage("No permission to perform this action")

func ValidateAdtyVoucherBatch(input AdtyVoucherIssueInput) error {
	input, _, err := normalizeAdtyVoucherIssueInput(input)
	if err != nil {
		return err
	}
	if input.Count < 0 || input.Count > 100 {
		return common.NewMessage("Invalid parameters")
	}
	switch input.Purpose {
	case model.AdtyVoucherPurposeMainUser:
		if input.SiteId != 0 || input.DesignatedOwnerId != 0 || input.Source != "" {
			return common.NewMessage("Invalid parameters")
		}
	case model.AdtyVoucherPurposeSiteMargin:
		if input.SiteId <= 0 {
			return common.NewMessage("Invalid parameters")
		}
	case model.AdtyVoucherPurposeSiteCustomer:
		switch input.Source {
		case "", "auto", model.AdtyVoucherSourceEarnings, model.AdtyVoucherSourceMargin:
		default:
			return common.NewMessage("Invalid parameters")
		}
	default:
		return ErrAdtyVoucherForbidden
	}
	return nil
}

func normalizeAdtyVoucherIssueInput(input AdtyVoucherIssueInput) (AdtyVoucherIssueInput, int64, error) {
	input.Reason = strings.TrimSpace(input.Reason)
	input.Purpose = strings.TrimSpace(input.Purpose)
	input.Source = strings.TrimSpace(input.Source)
	input.IntentKey = strings.TrimSpace(input.IntentKey)
	if input.DesignatedOwnerId < 0 || input.OwnerUserId < 0 || (input.DesignatedOwnerId > 0 && input.OwnerUserId > 0 && input.DesignatedOwnerId != input.OwnerUserId) {
		return input, 0, common.NewMessage("Invalid parameters")
	}
	if input.DesignatedOwnerId == 0 {
		input.DesignatedOwnerId = input.OwnerUserId
	}
	quota, err := adtyVoucherQuota(input.AmountUSD)
	if err != nil || input.IssuerId <= 0 || input.Reason == "" || utf8.RuneCountInString(input.Reason) > 200 || len(input.IntentKey) > 128 {
		return input, 0, common.NewMessage("Invalid parameters")
	}
	return input, quota, nil
}

// lockAdtyVoucherIssuerTx enforces the canonical lock order:
// options (adty_store.voucher_liability.main) -> AdtySite -> User(id ASC) -> AdtySiteWallet.
func lockAdtyVoucherIssuerTx(tx *gorm.DB, input AdtyVoucherIssueInput) (*model.AdtySite, *model.User, error) {
	if input.Purpose == model.AdtyVoucherPurposeMainUser || input.Purpose == model.AdtyVoucherPurposeSiteMargin {
		if _, err := lockAdtyVoucherLiabilityTx(tx); err != nil {
			return nil, nil, err
		}
	}
	var lockedSite *model.AdtySite
	if input.SiteId > 0 && (input.Purpose == model.AdtyVoucherPurposeSiteMargin || input.Purpose == model.AdtyVoucherPurposeSiteCustomer || input.Purpose == model.AdtyVoucherPurposeSiteOwner) {
		site, err := lockAdtyVoucherSite(tx, input.SiteId)
		if err != nil {
			return nil, nil, err
		}
		lockedSite = site
	}
	if input.Purpose == model.AdtyVoucherPurposeSiteMargin && lockedSite != nil && lockedSite.OwnerUserId > 0 && lockedSite.OwnerUserId < input.IssuerId {
		if _, err := lockAdtyVoucherUser(tx, lockedSite.OwnerUserId); err != nil {
			return nil, nil, err
		}
	}
	issuer, err := lockAdtyVoucherUser(tx, input.IssuerId)
	if err != nil {
		return nil, nil, err
	}
	return lockedSite, issuer, nil
}

// validateAdtyVoucherIssuerPermissionTx enforces issuer authorization and site
// open status BEFORE any idempotency replay lookup so revoked issuers or closing/closed
// sites can never replay historical intent_key rows.
func validateAdtyVoucherIssuerPermissionTx(issuer *model.User, lockedSite *model.AdtySite, input AdtyVoucherIssueInput) error {
	switch input.Purpose {
	case model.AdtyVoucherPurposeMainUser:
		if issuer.Role != common.RoleRootUser {
			return ErrAdtyVoucherForbidden
		}
		if input.SiteId != 0 || input.DesignatedOwnerId != 0 || input.Source != "" {
			return common.NewMessage("Invalid parameters")
		}
	case model.AdtyVoucherPurposeSiteMargin:
		if issuer.Role != common.RoleRootUser {
			return ErrAdtyVoucherForbidden
		}
		if input.SiteId <= 0 || lockedSite == nil {
			return common.NewMessage("Invalid parameters")
		}
		if lockedSite.Status != model.AdtySiteStatusActive || lockedSite.OwnerUserId <= 0 {
			return common.NewMessage("Invalid parameters")
		}
		if input.DesignatedOwnerId != 0 && input.DesignatedOwnerId != lockedSite.OwnerUserId {
			return common.NewMessage("Invalid parameters")
		}
	case model.AdtyVoucherPurposeSiteCustomer:
		if lockedSite == nil {
			return common.NewMessage("Invalid parameters")
		}
		if lockedSite.OwnerUserId != issuer.Id {
			return ErrAdtyVoucherForbidden
		}
		if lockedSite.Status == model.AdtySiteStatusClosing {
			return ErrAdtySiteClosing
		}
		if lockedSite.Status != model.AdtySiteStatusActive {
			return ErrAdtyVoucherForbidden
		}
		if lockedSite.HasAdtySettlementHold() {
			return ErrAdtySiteSettlementHeld
		}
		if input.DesignatedOwnerId != 0 && input.DesignatedOwnerId != lockedSite.OwnerUserId {
			return common.NewMessage("Invalid parameters")
		}
		switch input.Source {
		case "", "auto", model.AdtyVoucherSourceEarnings, model.AdtyVoucherSourceMargin:
		default:
			return common.NewMessage("Invalid parameters")
		}
	case model.AdtyVoucherPurposeSiteOwner:
		return ErrAdtyVoucherForbidden
	default:
		return common.NewMessage("Invalid parameters")
	}
	return nil
}

// fundAndPersistAdtyVoucherRowsTx validates issuer permissions, freezes liability
// or site-owner funding, and persists all voucher rows in the batch.
func fundAndPersistAdtyVoucherRowsTx(
	tx *gorm.DB,
	issuer *model.User,
	lockedSite *model.AdtySite,
	input AdtyVoucherIssueInput,
	rows []model.AdtyVoucher,
	totalAmount decimal.Decimal,
) (sourceKind string, totalFrozenEarnings, totalFrozenMargin decimal.Decimal, err error) {
	switch input.Purpose {
	case model.AdtyVoucherPurposeMainUser:
		if issuer.Role != common.RoleRootUser {
			return "", decimal.Zero, decimal.Zero, ErrAdtyVoucherForbidden
		}
		if input.SiteId != 0 || input.DesignatedOwnerId != 0 || input.Source != "" {
			return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
		}
		if err := freezeAdtyVoucherLiabilityTx(tx, totalAmount); err != nil {
			return "", decimal.Zero, decimal.Zero, err
		}
		for i := range rows {
			rows[i].SourceKind = model.AdtyVoucherSourcePlatform
		}
	case model.AdtyVoucherPurposeSiteMargin:
		if issuer.Role != common.RoleRootUser || input.SiteId <= 0 || lockedSite == nil {
			return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
		}
		site := lockedSite
		if site.Status != model.AdtySiteStatusActive || site.OwnerUserId <= 0 {
			return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
		}
		designatedOwnerID := input.DesignatedOwnerId
		if designatedOwnerID == 0 {
			designatedOwnerID = site.OwnerUserId
		} else if designatedOwnerID != site.OwnerUserId {
			return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
		}
		if designatedOwnerID > input.IssuerId {
			if _, err := lockAdtyVoucherUser(tx, designatedOwnerID); err != nil {
				return "", decimal.Zero, decimal.Zero, err
			}
		}
		if err := freezeAdtyVoucherLiabilityTx(tx, totalAmount); err != nil {
			return "", decimal.Zero, decimal.Zero, err
		}
		for i := range rows {
			rows[i].SourceKind = model.AdtyVoucherSourcePlatform
			rows[i].TargetSiteId = site.Id
			rows[i].DesignatedOwnerId = designatedOwnerID
		}
	case model.AdtyVoucherPurposeSiteCustomer:
		if lockedSite == nil {
			return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
		}
		site := lockedSite
		if site.OwnerUserId != issuer.Id {
			return "", decimal.Zero, decimal.Zero, ErrAdtyVoucherForbidden
		}
		if site.Status == model.AdtySiteStatusClosing {
			return "", decimal.Zero, decimal.Zero, ErrAdtySiteClosing
		}
		if site.Status != model.AdtySiteStatusActive {
			return "", decimal.Zero, decimal.Zero, ErrAdtyVoucherForbidden
		}
		if site.HasAdtySettlementHold() {
			return "", decimal.Zero, decimal.Zero, ErrAdtySiteSettlementHeld
		}
		if input.DesignatedOwnerId != 0 && input.DesignatedOwnerId != site.OwnerUserId {
			return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
		}
		switch input.Source {
		case "", "auto", model.AdtyVoucherSourceEarnings, model.AdtyVoucherSourceMargin:
		default:
			return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
		}
		for i := range rows {
			hash := rows[i].CodeHash
			split, freezeErr := adtyFreezeOwnerAutoFundingTx(tx, site.Id, issuer.Id, input.AmountUSD, hash[:16], "voucher issuance freeze", "voucher-freeze:"+hash, "voucher-freeze:"+hash+":margin")
			if freezeErr != nil {
				if errors.Is(freezeErr, ErrAdtySiteWalletInsufficient) {
					return "", decimal.Zero, decimal.Zero, ErrAdtyVoucherFunds
				}
				return "", decimal.Zero, decimal.Zero, freezeErr
			}
			rows[i].SourceKind = split.SourceKind()
			rows[i].FrozenEarningsUSD = split.EarningsUSD
			rows[i].FrozenMarginUSD = split.MarginUSD
			rows[i].SourceSiteId = site.Id
			rows[i].TargetSiteId = site.Id
			// R10-06: Persist each voucher row immediately after freezing its funding
			// so subsequent iterations in a batch see prior frozen earnings via ownerEarningsWalletTx.
			if err := tx.Create(&rows[i]).Error; err != nil {
				return "", decimal.Zero, decimal.Zero, err
			}
		}
	case model.AdtyVoucherPurposeSiteOwner:
		return "", decimal.Zero, decimal.Zero, ErrAdtyVoucherForbidden
	default:
		return "", decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
	}

	for i := range rows {
		if rows[i].Id == 0 {
			if err := tx.Create(&rows[i]).Error; err != nil {
				return "", decimal.Zero, decimal.Zero, err
			}
		}
		totalFrozenEarnings = totalFrozenEarnings.Add(rows[i].FrozenEarningsUSD)
		totalFrozenMargin = totalFrozenMargin.Add(rows[i].FrozenMarginUSD)
	}
	sourceKind = rows[0].SourceKind
	if input.Purpose == model.AdtyVoucherPurposeSiteCustomer {
		sourceKind = AdtyOwnerFundingSplit{
			EarningsUSD: totalFrozenEarnings,
			MarginUSD:   totalFrozenMargin,
		}.SourceKind()
	}
	return sourceKind, totalFrozenEarnings, totalFrozenMargin, nil
}

func adtyVoucherIssuedFromRow(row model.AdtyVoucher, code, intentKey, auditEventID string) AdtyVoucherIssued {
	return AdtyVoucherIssued{
		Id:                row.Id,
		Code:              code,
		CodeTail:          row.CodeTail,
		Purpose:           row.Purpose,
		Status:            row.Status,
		SourceKind:        row.SourceKind,
		FrozenEarningsUSD: row.FrozenEarningsUSD,
		FrozenMarginUSD:   row.FrozenMarginUSD,
		TargetSiteId:      row.TargetSiteId,
		DesignatedOwnerId: row.DesignatedOwnerId,
		AmountUSD:         row.AmountUSD,
		Quota:             row.Quota,
		IntentKey:         intentKey,
		BatchNo:           row.BatchNo,
		Reason:            row.Reason,
		CreatedAt:         row.CreatedAt,
		AuditEventID:      auditEventID,
	}
}

func IssueAdtyVoucher(input AdtyVoucherIssueInput) (*AdtyVoucherIssued, error) {
	input, quota, err := normalizeAdtyVoucherIssueInput(input)
	if err != nil {
		return nil, err
	}
	code, err := newAdtyVoucherCode()
	if err != nil {
		return nil, err
	}
	hash := model.AdtyVoucherCodeHash(code)
	tail := code[len(code)-4:]
	var issued *AdtyVoucherIssued
	var auditEvent *model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		lockedSite, issuer, err := lockAdtyVoucherIssuerTx(tx, input)
		if err != nil {
			return err
		}
		if err := validateAdtyVoucherIssuerPermissionTx(issuer, lockedSite, input); err != nil {
			return err
		}
		if input.IntentKey != "" {
			replay, err := findAdtyVoucherIssueReplayTx(tx, issuer.Id, input, quota)
			if err != nil {
				return err
			}
			if replay != nil {
				issued = replay
				return nil
			}
		}
		var intentKeyPtr *string
		if input.IntentKey != "" {
			k := input.IntentKey
			intentKeyPtr = &k
		}
		rows := []model.AdtyVoucher{{
			CodeHash: hash, CodeTail: tail, Purpose: input.Purpose, Status: model.AdtyVoucherStatusPending,
			AmountUSD: input.AmountUSD, Quota: quota, IssuerId: issuer.Id, Reason: input.Reason, IntentKey: intentKeyPtr,
		}}
		if _, _, _, err := fundAndPersistAdtyVoucherRowsTx(tx, issuer, lockedSite, input, rows, input.AmountUSD); err != nil {
			return err
		}
		row := rows[0]
		auditSiteID := row.TargetSiteId
		if auditSiteID == 0 {
			auditSiteID = input.SiteId
		}
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, input.IssuerId, auditSiteID, "voucher", strconv.FormatInt(row.Id, 10), "adty.voucher.issue", input.Reason, "", input.ClientIP,
			nil,
			map[string]any{
				"voucher_id": row.Id, "purpose": row.Purpose, "amount_usd": row.AmountUSD.String(),
				"quota": row.Quota, "status": model.AdtyVoucherStatusPending, "source": row.SourceKind,
				"frozen_earnings_usd": row.FrozenEarningsUSD.String(), "frozen_margin_usd": row.FrozenMarginUSD.String(),
				"site_id": auditSiteID, "target_site_id": row.TargetSiteId, "designated_owner_id": row.DesignatedOwnerId,
				"code_tail": tail, "intent_key": input.IntentKey,
			},
			model.AuditResultSuccess)
		if err != nil {
			return err
		}
		eventID := ""
		if auditEvent != nil {
			eventID = auditEvent.EventId
		}
		item := adtyVoucherIssuedFromRow(row, code, input.IntentKey, eventID)
		issued = &item
		return nil
	})
	if err != nil && input.IntentKey != "" && isAdtyUniqueConflictError(err) {
		if replay, lookErr := findAdtyVoucherIssueReplayTx(model.DB, input.IssuerId, input, quota); lookErr != nil {
			return nil, lookErr
		} else if replay != nil {
			return replay, nil
		}
	}
	if err == nil && issued != nil && !issued.Replayed && auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return issued, err
}

func adtyVoucherBatchFromSingle(issued *AdtyVoucherIssued) *AdtyVoucherBatchIssued {
	if issued == nil {
		return nil
	}
	item := *issued
	return &AdtyVoucherBatchIssued{
		Id:                item.Id,
		Code:              item.Code,
		CodeTail:          item.CodeTail,
		Purpose:           item.Purpose,
		Status:            item.Status,
		SourceKind:        item.SourceKind,
		FrozenEarningsUSD: item.FrozenEarningsUSD,
		FrozenMarginUSD:   item.FrozenMarginUSD,
		TargetSiteId:      item.TargetSiteId,
		DesignatedOwnerId: item.DesignatedOwnerId,
		AmountUSD:         item.AmountUSD,
		Quota:             item.Quota,
		IntentKey:         item.IntentKey,
		BatchNo:           item.BatchNo,
		Reason:            item.Reason,
		CreatedAt:         item.CreatedAt,
		Replayed:          item.Replayed,
		Count:             1,
		TotalAmountUSD:    item.AmountUSD,
		Items:             []AdtyVoucherIssued{item},
		AuditEventID:      item.AuditEventID,
	}
}

func IssueAdtyVoucherBatch(input AdtyVoucherIssueInput) (*AdtyVoucherBatchIssued, error) {
	if input.Count < 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if input.Count == 0 {
		input.Count = 1
	}
	if input.Count > 100 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if input.Count == 1 {
		issued, err := IssueAdtyVoucher(input)
		if err != nil {
			return nil, err
		}
		return adtyVoucherBatchFromSingle(issued), nil
	}

	count := input.Count
	input, quota, err := normalizeAdtyVoucherIssueInput(input)
	if err != nil {
		return nil, err
	}

	batchNo, err := newAdtyVoucherBatchNo()
	if err != nil {
		return nil, err
	}
	codes := make([]string, count)
	hashes := make([]string, count)
	tails := make([]string, count)
	seenHash := make(map[string]struct{}, count)
	for i := 0; i < count; i++ {
		for {
			code, genErr := newAdtyVoucherCode()
			if genErr != nil {
				return nil, genErr
			}
			hash := model.AdtyVoucherCodeHash(code)
			if _, dup := seenHash[hash]; dup {
				continue
			}
			seenHash[hash] = struct{}{}
			codes[i] = code
			hashes[i] = hash
			tails[i] = code[len(code)-4:]
			break
		}
	}

	totalAmount := input.AmountUSD.Mul(decimal.NewFromInt(int64(count)))
	var batch *AdtyVoucherBatchIssued
	var auditEvent *model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		lockedSite, issuer, err := lockAdtyVoucherIssuerTx(tx, input)
		if err != nil {
			return err
		}
		if err := validateAdtyVoucherIssuerPermissionTx(issuer, lockedSite, input); err != nil {
			return err
		}
		if input.IntentKey != "" {
			replay, err := findAdtyVoucherBatchReplayTx(tx, issuer.Id, input, quota, count)
			if err != nil {
				return err
			}
			if replay != nil {
				batch = replay
				return nil
			}
		}

		var intentKeyPtr *string
		if input.IntentKey != "" {
			k := input.IntentKey
			intentKeyPtr = &k
		}
		rows := make([]model.AdtyVoucher, count)
		for i := 0; i < count; i++ {
			rows[i] = model.AdtyVoucher{
				CodeHash:  hashes[i],
				CodeTail:  tails[i],
				Purpose:   input.Purpose,
				Status:    model.AdtyVoucherStatusPending,
				AmountUSD: input.AmountUSD,
				Quota:     quota,
				IssuerId:  issuer.Id,
				Reason:    input.Reason,
				BatchNo:   batchNo,
			}
			if i == 0 {
				rows[i].IntentKey = intentKeyPtr
			}
		}

		batchSourceKind, totalFrozenEarnings, totalFrozenMargin, err := fundAndPersistAdtyVoucherRowsTx(tx, issuer, lockedSite, input, rows, totalAmount)
		if err != nil {
			return err
		}
		voucherIDs := make([]int64, count)
		for i := range rows {
			voucherIDs[i] = rows[i].Id
		}

		auditSiteID := rows[0].TargetSiteId
		if auditSiteID == 0 {
			auditSiteID = input.SiteId
		}
		auditEvent, err = appendAdtyOfficialAuditWithIPTx(tx, input.IssuerId, auditSiteID, "voucher", batchNo, "adty.voucher.issue", input.Reason, "", input.ClientIP,
			nil,
			map[string]any{
				"batch_no": batchNo, "count": count, "voucher_id": rows[0].Id, "voucher_ids": voucherIDs,
				"purpose": rows[0].Purpose, "amount_usd": input.AmountUSD.String(), "total_amount_usd": totalAmount.String(),
				"quota": quota, "status": model.AdtyVoucherStatusPending, "source": batchSourceKind,
				"frozen_earnings_usd": totalFrozenEarnings.String(), "frozen_margin_usd": totalFrozenMargin.String(),
				"site_id": auditSiteID, "target_site_id": rows[0].TargetSiteId,
				"designated_owner_id": rows[0].DesignatedOwnerId, "intent_key": input.IntentKey,
			},
			model.AuditResultSuccess)
		if err != nil {
			return err
		}

		eventID := ""
		if auditEvent != nil {
			eventID = auditEvent.EventId
		}
		items := make([]AdtyVoucherIssued, count)
		for i, row := range rows {
			itemIntentKey := ""
			if i == 0 {
				itemIntentKey = input.IntentKey
			}
			items[i] = adtyVoucherIssuedFromRow(row, codes[i], itemIntentKey, eventID)
		}
		first := items[0]
		batch = &AdtyVoucherBatchIssued{
			Id:                first.Id,
			Code:              first.Code,
			CodeTail:          first.CodeTail,
			Purpose:           first.Purpose,
			Status:            first.Status,
			SourceKind:        batchSourceKind,
			FrozenEarningsUSD: totalFrozenEarnings,
			FrozenMarginUSD:   totalFrozenMargin,
			TargetSiteId:      first.TargetSiteId,
			DesignatedOwnerId: first.DesignatedOwnerId,
			AmountUSD:         first.AmountUSD,
			Quota:             first.Quota,
			IntentKey:         input.IntentKey,
			BatchNo:           batchNo,
			Reason:            first.Reason,
			CreatedAt:         first.CreatedAt,
			Count:             count,
			TotalAmountUSD:    totalAmount,
			Items:             items,
			AuditEventID:      eventID,
		}
		return nil
	})
	if err != nil && input.IntentKey != "" && isAdtyUniqueConflictError(err) {
		if replay, lookErr := findAdtyVoucherBatchReplayTx(model.DB, input.IssuerId, input, quota, count); lookErr != nil {
			return nil, lookErr
		} else if replay != nil {
			return replay, nil
		}
	}
	if err == nil && batch != nil && !batch.Replayed && auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return batch, err
}

func findAdtyVoucherBatchReplayTx(tx *gorm.DB, issuerId int, input AdtyVoucherIssueInput, quota int64, count int) (*AdtyVoucherBatchIssued, error) {
	if tx == nil || issuerId <= 0 || input.IntentKey == "" {
		return nil, nil
	}
	var existing model.AdtyVoucher
	lookup := tx.Where("issuer_id = ? AND intent_key = ?", issuerId, input.IntentKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return nil, nil
	}
	if !adtyVoucherIntentMatches(existing, input, quota) {
		return nil, ErrAdtyVoucherIntentConflict
	}
	var rows []model.AdtyVoucher
	if existing.BatchNo != "" {
		if err := tx.Where("issuer_id = ? AND batch_no = ?", issuerId, existing.BatchNo).Order("id ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
	} else {
		rows = []model.AdtyVoucher{existing}
	}
	if len(rows) != count {
		return nil, ErrAdtyVoucherIntentConflict
	}
	items := make([]AdtyVoucherIssued, len(rows))
	totalAmount := decimal.Zero
	totalFrozenEarnings := decimal.Zero
	totalFrozenMargin := decimal.Zero
	for i, row := range rows {
		totalAmount = totalAmount.Add(row.AmountUSD)
		totalFrozenEarnings = totalFrozenEarnings.Add(row.FrozenEarningsUSD)
		totalFrozenMargin = totalFrozenMargin.Add(row.FrozenMarginUSD)
		itemIntent := ""
		if row.IntentKey != nil {
			itemIntent = *row.IntentKey
		}
		items[i] = AdtyVoucherIssued{
			Id:                row.Id,
			Code:              "",
			CodeTail:          row.CodeTail,
			Purpose:           row.Purpose,
			Status:            row.Status,
			SourceKind:        row.SourceKind,
			FrozenEarningsUSD: row.FrozenEarningsUSD,
			FrozenMarginUSD:   row.FrozenMarginUSD,
			TargetSiteId:      row.TargetSiteId,
			DesignatedOwnerId: row.DesignatedOwnerId,
			AmountUSD:         row.AmountUSD,
			Quota:             row.Quota,
			IntentKey:         itemIntent,
			BatchNo:           row.BatchNo,
			Reason:            row.Reason,
			CreatedAt:         row.CreatedAt,
			Replayed:          true,
		}
	}
	first := items[0]
	batchSourceKind := first.SourceKind
	if first.Purpose == model.AdtyVoucherPurposeSiteCustomer {
		batchSourceKind = AdtyOwnerFundingSplit{
			EarningsUSD: totalFrozenEarnings,
			MarginUSD:   totalFrozenMargin,
		}.SourceKind()
	}
	return &AdtyVoucherBatchIssued{
		Id:                first.Id,
		Code:              "",
		CodeTail:          first.CodeTail,
		Purpose:           first.Purpose,
		Status:            first.Status,
		SourceKind:        batchSourceKind,
		FrozenEarningsUSD: totalFrozenEarnings,
		FrozenMarginUSD:   totalFrozenMargin,
		TargetSiteId:      first.TargetSiteId,
		DesignatedOwnerId: first.DesignatedOwnerId,
		AmountUSD:         first.AmountUSD,
		Quota:             first.Quota,
		IntentKey:         input.IntentKey,
		BatchNo:           first.BatchNo,
		Reason:            first.Reason,
		CreatedAt:         first.CreatedAt,
		Replayed:          true,
		Count:             len(items),
		TotalAmountUSD:    totalAmount,
		Items:             items,
	}, nil
}

func findAdtyVoucherIssueReplayTx(tx *gorm.DB, issuerId int, input AdtyVoucherIssueInput, quota int64) (*AdtyVoucherIssued, error) {
	if tx == nil || issuerId <= 0 || input.IntentKey == "" {
		return nil, nil
	}
	var existing model.AdtyVoucher
	lookup := tx.Where("issuer_id = ? AND intent_key = ?", issuerId, input.IntentKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return nil, nil
	}
	if !adtyVoucherIntentMatches(existing, input, quota) {
		return nil, ErrAdtyVoucherIntentConflict
	}
	if existing.BatchNo != "" {
		var batchCount int64
		if err := tx.Model(&model.AdtyVoucher{}).Where("issuer_id = ? AND batch_no = ?", issuerId, existing.BatchNo).Count(&batchCount).Error; err != nil {
			return nil, err
		}
		if batchCount > 1 {
			return nil, ErrAdtyVoucherIntentConflict
		}
	}
	return &AdtyVoucherIssued{
		Id:                existing.Id,
		Code:              "",
		CodeTail:          existing.CodeTail,
		Purpose:           existing.Purpose,
		Status:            existing.Status,
		SourceKind:        existing.SourceKind,
		FrozenEarningsUSD: existing.FrozenEarningsUSD,
		FrozenMarginUSD:   existing.FrozenMarginUSD,
		TargetSiteId:      existing.TargetSiteId,
		DesignatedOwnerId: existing.DesignatedOwnerId,
		AmountUSD:         existing.AmountUSD,
		Quota:             existing.Quota,
		IntentKey:         input.IntentKey,
		BatchNo:           existing.BatchNo,
		Reason:            existing.Reason,
		CreatedAt:         existing.CreatedAt,
		Replayed:          true,
	}, nil
}

func adtyVoucherIntentMatches(existing model.AdtyVoucher, input AdtyVoucherIssueInput, quota int64) bool {
	if existing.Purpose != input.Purpose || !existing.AmountUSD.Equal(input.AmountUSD) || existing.Quota != quota {
		return false
	}
	if existing.Reason != "" && existing.Reason != input.Reason {
		return false
	}
	switch input.Purpose {
	case model.AdtyVoucherPurposeMainUser:
		return input.SiteId == 0 && input.DesignatedOwnerId == 0 && input.Source == "" && existing.TargetSiteId == 0
	case model.AdtyVoucherPurposeSiteMargin:
		if input.SiteId <= 0 || existing.TargetSiteId != input.SiteId {
			return false
		}
		if input.DesignatedOwnerId > 0 && existing.DesignatedOwnerId != input.DesignatedOwnerId {
			return false
		}
		return true
	case model.AdtyVoucherPurposeSiteCustomer, model.AdtyVoucherPurposeSiteOwner:
		if input.SiteId <= 0 || existing.TargetSiteId != input.SiteId || existing.SourceSiteId != input.SiteId {
			return false
		}
		switch input.Source {
		case "", "auto", model.AdtyVoucherSourceEarnings, model.AdtyVoucherSourceMargin:
			return true
		default:
			return false
		}
	default:
		return false
	}
}

// AdtyVoucherIssuance is the main-site issuance cap and the part already
// frozen by unredeemed codes or spent by redeemed ones.
type AdtyVoucherIssuance struct {
	LimitUSD  string `json:"limit_usd"`
	FrozenUSD string `json:"frozen_usd"`
	SpentUSD  string `json:"spent_usd"`
}

func LoadAdtyVoucherIssuance() (AdtyVoucherIssuance, error) {
	row, err := model.GetAdtyVoucherLiability(model.DB, "main")
	if err != nil {
		return AdtyVoucherIssuance{}, err
	}
	return AdtyVoucherIssuance{LimitUSD: row.LimitUSD.String(), FrozenUSD: row.FrozenUSD.String(), SpentUSD: row.SpentUSD.String()}, nil
}

func SetAdtyVoucherIssuanceLimit(actorId int, limit decimal.Decimal) error {
	_, err := SetAdtyVoucherIssuanceLimitWithAudit(actorId, limit)
	return err
}

func SetAdtyVoucherIssuanceLimitWithAudit(actorId int, limit decimal.Decimal, clientIP ...string) (string, error) {
	if !limit.IsPositive() {
		return "", common.NewMessage("Invalid parameters")
	}
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// NEW-P1-14 / Canonical Lock Order #1 -> #5: lock options (voucher_liability.main)
		// BEFORE locking users so concurrent voucher/option updates never deadlock.
		row, err := lockAdtyVoucherLiabilityTx(tx)
		if err != nil {
			return err
		}
		actor, err := lockAdtyVoucherUser(tx, actorId)
		if err != nil {
			return err
		}
		if actor.Role != common.RoleRootUser {
			return common.NewMessage("No permission to perform this action")
		}
		if limit.LessThan(row.FrozenUSD.Add(row.SpentUSD)) {
			return ErrAdtyVoucherLimitBelowCommitted
		}
		before := map[string]any{"limit_usd": row.LimitUSD.String()}
		after := map[string]any{"limit_usd": limit.String()}
		row.LimitUSD = limit
		if err := model.SaveAdtyVoucherLiabilityTx(tx, row); err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, actorId, 0, "voucher_limit", "global", "adty.voucher.limit.update", "", "", firstAdtyAuditIP(clientIP...), before, after, model.AuditResultSuccess)
		return auditErr
	})
	if err != nil {
		return "", err
	}
	if auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
		return auditEvent.EventId, nil
	}
	return "", nil
}

func adtyVoucherQuota(amount decimal.Decimal) (int64, error) {
	if !amount.IsPositive() || amount.Exponent() < -2 || amount.GreaterThan(decimal.NewFromInt(100000)) {
		return 0, common.NewMessage("Invalid parameters")
	}
	computed := amount.Mul(common.QuotaPerUnitDecimal())
	if !computed.Equal(computed.Truncate(0)) {
		return 0, common.NewMessage("Invalid parameters")
	}
	quota, err := common.WalletQuotaFromDecimalStrict(computed)
	if err != nil || quota <= 0 {
		return 0, common.NewMessage("Invalid parameters")
	}
	return int64(quota), nil
}

func newAdtyVoucherCode() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return strings.TrimRight(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), "="), nil
}

func newAdtyVoucherBatchNo() (string, error) {
	raw := make([]byte, 3)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return fmt.Sprintf("VB%d-%s", time.Now().Unix(), strings.ToUpper(hex.EncodeToString(raw))), nil
}

func lockAdtyVoucherLiabilityTx(tx *gorm.DB) (*model.AdtyVoucherLiability, error) {
	return model.LockAdtyVoucherLiabilityTx(tx, "main")
}

func freezeAdtyVoucherLiabilityTx(tx *gorm.DB, amount decimal.Decimal) error {
	row, err := lockAdtyVoucherLiabilityTx(tx)
	if err != nil {
		return err
	}
	if row.LimitUSD.LessThanOrEqual(decimal.Zero) {
		return ErrAdtyVoucherLimit
	}
	if row.FrozenUSD.Add(row.SpentUSD).Add(amount).GreaterThan(row.LimitUSD) {
		return ErrAdtyVoucherLimitExceeded
	}
	row.FrozenUSD = row.FrozenUSD.Add(amount)
	return model.SaveAdtyVoucherLiabilityTx(tx, row)
}

func spendAdtyVoucherLiabilityTx(tx *gorm.DB, amount decimal.Decimal) error {
	row, err := lockAdtyVoucherLiabilityTx(tx)
	if err != nil {
		return err
	}
	if row.FrozenUSD.LessThan(amount) {
		return ErrAdtyVoucherFunds
	}
	row.FrozenUSD = row.FrozenUSD.Sub(amount)
	row.SpentUSD = row.SpentUSD.Add(amount)
	return model.SaveAdtyVoucherLiabilityTx(tx, row)
}

func releaseAdtyVoucherLiabilityTx(tx *gorm.DB, amount decimal.Decimal) error {
	row, err := lockAdtyVoucherLiabilityTx(tx)
	if err != nil {
		return err
	}
	if row.FrozenUSD.LessThan(amount) {
		return ErrAdtyVoucherFunds
	}
	row.FrozenUSD = row.FrozenUSD.Sub(amount)
	return model.SaveAdtyVoucherLiabilityTx(tx, row)
}
