package service

import (
	"crypto/sha256"
	"fmt"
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
	return fmt.Sprintf("%x", sha256.Sum256([]byte(
		strings.TrimSpace(method)+"|"+strings.TrimSpace(network)+"|"+strings.TrimSpace(reference),
	)))
}

// checkAdtyWithdrawalReceiptUniqueTx ensures a payout reference (USDT tx hash
// or Alipay transfer/proof reference) has never been used by any withdrawal
// across all domains.
func checkAdtyWithdrawalReceiptUniqueTx(tx *gorm.DB, receiptKey string, excludeID int64) error {
	var dupCount int64
	if err := tx.Model(&model.AdtyWithdrawal{}).
		Where("receipt_key = ? AND id <> ?", receiptKey, excludeID).
		Count(&dupCount).Error; err != nil {
		return err
	}
	if dupCount > 0 {
		return common.NewMessage("This payout reference was already used for another withdrawal")
	}
	return nil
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

	q := tx.Model(&model.AdtyWithdrawal{}).Where("domain = ?", model.AdtyWithdrawalDomainMainReferral)
	if comm.AffiliateId > 0 || comm.AffiliateUserId > 0 {
		q = q.Where("affiliate_id = ? OR user_id = ?", comm.AffiliateId, comm.AffiliateUserId)
	}
	if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}
	var candidates []model.AdtyWithdrawal
	if err := q.Order("id ASC").Find(&candidates).Error; err != nil {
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
