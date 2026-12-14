package service

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// AdtyWithdrawalPolicy captures the domain-specific invariants of each of the
// three withdrawal rails sharing unified `adty_withdrawals`:
//   - MainReferralWithdrawalAdapter (`main_referral`)
//   - SiteInviteHoldWithdrawalAdapter (`site_invite`)
//   - SiteOwnerEarningsWithdrawalAdapter (`site_owner`)
type AdtyWithdrawalPolicy interface {
	Domain() string
	UnfreezesSiteWalletHoldOnReject() bool
	AllowsPayingIntermediateState() bool
}

// MainReferralWithdrawalAdapter governs main-site affiliate commission withdrawals
// backed by `adty_accounts(domain='main_referral', kind='commission')`.
type MainReferralWithdrawalAdapter struct{}

func (MainReferralWithdrawalAdapter) Domain() string                        { return model.AdtyWithdrawalDomainMainReferral }
func (MainReferralWithdrawalAdapter) UnfreezesSiteWalletHoldOnReject() bool { return false }
func (MainReferralWithdrawalAdapter) AllowsPayingIntermediateState() bool   { return false }

// SiteInviteHoldWithdrawalAdapter governs subsite customer invite withdrawals.
// Red-line invariants:
//  1. Rejection or cancellation releases only `frozen_usd` on commission rows and
//     NEVER auto-unfreezes the site's earnings/margin wallet holds.
//  2. Once the subsite is closed, review and payout authority hand over exclusively
//     to main-site referral finance admins.
type SiteInviteHoldWithdrawalAdapter struct{}

func (SiteInviteHoldWithdrawalAdapter) Domain() string                        { return model.AdtyWithdrawalDomainSiteInvite }
func (SiteInviteHoldWithdrawalAdapter) UnfreezesSiteWalletHoldOnReject() bool { return false }
func (SiteInviteHoldWithdrawalAdapter) AllowsPayingIntermediateState() bool   { return false }

// SiteOwnerEarningsWithdrawalAdapter governs subsite owner earnings withdrawals
// backed by `adty_accounts(domain='site_owner', kind='earnings')`, preserving
// `paying`, `recall`, and `ConfirmAdtySiteWithdrawalFailedWithAudit`.
type SiteOwnerEarningsWithdrawalAdapter struct{}

func (SiteOwnerEarningsWithdrawalAdapter) Domain() string                        { return model.AdtyWithdrawalDomainSiteOwner }
func (SiteOwnerEarningsWithdrawalAdapter) UnfreezesSiteWalletHoldOnReject() bool { return true }
func (SiteOwnerEarningsWithdrawalAdapter) AllowsPayingIntermediateState() bool   { return true }

// adtyWithdrawalReceiptKey computes the canonical SHA-256 anti-replay digest
// shared across all three withdrawal domains.
func adtyWithdrawalReceiptKey(method, network, reference string) string {
	reference = canonicalWithdrawalReference(method, reference)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(
		strings.TrimSpace(method)+"|"+strings.TrimSpace(network)+"|"+strings.TrimSpace(reference),
	)))
}

func canonicalWithdrawalReference(method, reference string) string {
	reference = strings.TrimSpace(reference)
	if method != "usdt" {
		return reference
	}
	raw := strings.TrimPrefix(strings.TrimPrefix(reference, "0x"), "0X")
	if len(raw) != 64 {
		return reference
	}
	if _, err := hex.DecodeString(raw); err != nil {
		return reference
	}
	return strings.ToLower(raw)
}

// checkAdtyWithdrawalReceiptUniqueTx ensures a payout reference (USDT tx hash
// or Alipay transfer/proof reference) has not been used for the same method and
// saved network across withdrawal domains. USDT receipts on different networks
// remain distinct; operators must verify the original chain's transfer facts.
func checkAdtyWithdrawalReceiptUniqueTx(tx *gorm.DB, method, network, reference string, excludeID int64) error {
	receiptKey := adtyWithdrawalReceiptKey(method, network, reference)
	var dupCount int64
	if err := tx.Model(&model.AdtyWithdrawal{}).
		Where("receipt_key = ? AND id <> ?", receiptKey, excludeID).
		Count(&dupCount).Error; err != nil {
		return err
	}
	if dupCount > 0 {
		return common.NewMessage("This payout reference was already used for another withdrawal")
	}
	// Old rows retain their original digests. Compare their recorded references
	// canonically too, so upgrading does not make an already-used transfer reusable.
	prior, err := legacyReceiptCandidates(tx, method, reference, excludeID)
	if err != nil {
		return err
	}
	for _, row := range prior {
		reference := row.TxID
		if reference == "" {
			reference = row.ProofNote
		}
		if reference != "" && adtyWithdrawalReceiptKey(row.Method, row.Network, reference) == receiptKey {
			return common.NewMessage("This payout reference was already used for another withdrawal")
		}
	}
	return nil
}

var withdrawalLowerHex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// legacyReceiptCandidates returns the earlier receipt-bearing or paid withdrawals
// whose recorded reference could be the same payout as reference, so the caller
// hashes a handful of rows instead of the whole payout history while it holds
// the site and withdrawal row locks. It narrows with a text match in the
// database that never excludes a row the exact comparison would accept:
//   - a hash is matched in lower case, wherever it sits in the stored text, so
//     "0X"-prefixed, upper-case and space-padded spellings are all found;
//   - any other reference is compared exactly, so it must appear verbatim.
//
// The caller still compares each candidate exactly.
func legacyReceiptCandidates(tx *gorm.DB, method, reference string, excludeID int64) ([]model.AdtyWithdrawal, error) {
	query := tx.Select("method", "network", "tx_id", "proof_note").
		Where("id<>? AND (receipt_key IS NOT NULL OR status=?)", excludeID, model.AdtyWithdrawalStatusPaid)
	needle := strings.TrimSpace(canonicalWithdrawalReference(method, reference))
	switch {
	case needle == "":
		// Nothing to narrow by: compare every candidate.
	case withdrawalLowerHex64.MatchString(needle):
		pattern := "%" + needle + "%"
		query = query.Where("(LOWER(tx_id) LIKE ? OR LOWER(proof_note) LIKE ?)", pattern, pattern)
	default:
		pattern := "%" + escapeLikePattern(needle) + "%"
		query = query.Where(`(tx_id LIKE ? ESCAPE '\' OR proof_note LIKE ? ESCAPE '\')`, pattern, pattern)
	}
	var rows []model.AdtyWithdrawal
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// escapeLikePattern makes text match literally inside a LIKE pattern that uses
// backslash as its escape character.
func escapeLikePattern(text string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)
}

// findAdtyWithdrawalTx loads one withdrawal scoped strictly to domain.
func findAdtyWithdrawalTx(tx *gorm.DB, domain string, id int64, lock bool) (*model.AdtyWithdrawal, error) {
	q := tx
	if lock {
		q = model.AdtyLockForUpdate(tx)
	}
	var row model.AdtyWithdrawal
	if err := q.Where("id = ? AND domain = ?", id, domain).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// findAdtyOwnerWithdrawalTx loads one site-owner withdrawal (earnings OR
// archived full margin refund) for Root review transitions (GAP-P1-12).
func findAdtyOwnerWithdrawalTx(tx *gorm.DB, id int64, lock bool) (*model.AdtyWithdrawal, error) {
	q := tx
	if lock {
		q = model.AdtyLockForUpdate(tx)
	}
	var row model.AdtyWithdrawal
	if err := q.Where("id = ? AND domain IN ?", id, []string{
		model.AdtyWithdrawalDomainSiteOwner,
		model.AdtyWithdrawalDomainSiteOwnerMarginRefund,
	}).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// listMainReferralWithdrawalsForAffiliateTx loads all main-site referral
// withdrawals for an affiliate in one index-backed query on (domain, user_id),
// merging any legacy rows that only carry affiliate_id without duplicates.
func listMainReferralWithdrawalsForAffiliateTx(tx *gorm.DB, affiliateID, userID int, statuses ...string) ([]model.AdtyWithdrawal, error) {
	if tx == nil {
		return nil, nil
	}
	load := func(where string, args ...any) ([]model.AdtyWithdrawal, error) {
		q := tx.Model(&model.AdtyWithdrawal{}).
			Select("id", "domain", "user_id", "affiliate_id", "method", "status", "items").
			Where("domain = ?", model.AdtyWithdrawalDomainMainReferral)
		if where != "" {
			q = q.Where(where, args...)
		}
		if len(statuses) > 0 {
			q = q.Where("status IN ?", statuses)
		}
		var rows []model.AdtyWithdrawal
		if err := q.Order("id ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
		return rows, nil
	}
	if userID > 0 {
		rows, err := load("user_id = ?", userID)
		if err != nil {
			return nil, err
		}
		if affiliateID > 0 {
			legacy, err := load("affiliate_id = ? AND user_id <> ?", affiliateID, userID)
			if err != nil {
				return nil, err
			}
			if len(legacy) > 0 {
				seen := make(map[int64]struct{}, len(rows))
				for _, r := range rows {
					seen[r.Id] = struct{}{}
				}
				for _, r := range legacy {
					if _, dup := seen[r.Id]; !dup {
						seen[r.Id] = struct{}{}
						rows = append(rows, r)
					}
				}
				slices.SortFunc(rows, func(a, b model.AdtyWithdrawal) int {
					return cmp.Compare(a.Id, b.Id)
				})
			}
		}
		return rows, nil
	}
	if affiliateID > 0 {
		return load("affiliate_id = ?", affiliateID)
	}
	return load("")
}

// listMainReferralWithdrawalsByCommissionTx returns all main-site referral
// withdrawals whose inline Items reference commissionID, narrowed by the
// commission's affiliate/user when available so queries stay index-backed.
func listMainReferralWithdrawalsByCommissionTx(tx *gorm.DB, commissionID int, statuses ...string) ([]model.AdtyWithdrawal, error) {
	if tx == nil || commissionID <= 0 {
		return nil, nil
	}
	var comm struct {
		AffiliateId     int
		AffiliateUserId int
	}
	_ = tx.Model(&model.ReferralCommission{}).
		Select("affiliate_id", "affiliate_user_id").
		Where("id = ?", commissionID).
		Limit(1).
		Scan(&comm).Error

	candidates, err := listMainReferralWithdrawalsForAffiliateTx(tx, comm.AffiliateId, comm.AffiliateUserId, statuses...)
	if err != nil {
		return nil, err
	}
	matched := make([]model.AdtyWithdrawal, 0, len(candidates))
	for _, w := range candidates {
		for _, it := range w.Items {
			if int(it.CommissionId) == commissionID {
				matched = append(matched, w)
				break
			}
		}
	}
	return matched, nil
}

// listSiteInviteWithdrawalsByScopeTx returns all site-invite withdrawals for
// (siteID, userID) optionally narrowed by status.
func listSiteInviteWithdrawalsByScopeTx(tx *gorm.DB, siteID, userID int, statuses ...string) ([]model.AdtyWithdrawal, error) {
	if tx == nil {
		return nil, nil
	}
	q := tx.Model(&model.AdtyWithdrawal{}).Where("domain = ?", model.AdtyWithdrawalDomainSiteInvite)
	if siteID > 0 {
		q = q.Where("site_id = ?", siteID)
	}
	if userID > 0 {
		q = q.Where("user_id = ?", userID)
	}
	if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}
	var rows []model.AdtyWithdrawal
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
