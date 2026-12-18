package service

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func isOwnerTopupBusiness(business string) bool {
	return business == model.AdtyBusinessOwnerMarginTopup
}

func creditAdtyOwnerMarginTopUpTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	if ext == nil || !ext.IsOwnerMargin() || ext.SiteId <= 0 || !ext.FaceUSD.IsPositive() {
		return model.ErrInvalidTopUpQuota
	}
	if err := ensureAdtySiteWalletsTx(tx, ext.SiteId); err != nil {
		return err
	}
	// Callers (CompleteAdtyTopUpTx / LockOrderPaymentOrphansForCreditTx / LockPaymentOrphanOrderTx)
	// already acquired AdtySiteTier (FOR SHARE, code ASC) -> AdtySite (FOR UPDATE) upfront.
	tiers, err := lockReadyAdtySiteTiersForShareTx(tx)
	if err != nil {
		return err
	}
	var site model.AdtySite
	if err := tx.Where("id = ?", ext.SiteId).Limit(1).Find(&site).Error; err != nil {
		return err
	}
	now := time.Now().Unix()
	var afterUpdate func(*gorm.DB) error
	if site.Id > 0 && len(tiers) > 0 {
		afterUpdate = func(innerTx *gorm.DB) error {
			changed, costChanged, refreshErr := refreshAdtySiteAutoTierTx(innerTx, &site, tiers, now)
			if refreshErr != nil {
				return refreshErr
			}
			ext.OwnerMarginTierChanged = changed
			ext.OwnerMarginCostFactorChanged = costChanged
			return nil
		}
	}
	accountID := ext.UserId
	if site.Id > 0 && site.OwnerUserId > 0 {
		accountID = site.OwnerUserId
	}
	_, err = applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletMargin, ext.FaceUSD, AdtySiteWalletChange{
		Type:                "margin_topup",
		RefType:             "topup",
		RefID:               ext.TradeNo,
		OperatorID:          ext.UserId,
		AccountID:           accountID,
		IdempotencyKey:      "margin_topup:" + ext.TradeNo,
		OpenMarginCycle:     true,
		AfterWalletUpdateTx: afterUpdate,
	})
	return err
}

// SiteID is supplied by trusted host resolution, never a checkout body.
type AdtyPaymentScope struct {
	TeamID   int64
	Business string
	SiteID   int
}

func adtyPaymentScopeIdentity(db *gorm.DB, user *model.User, scopes []AdtyPaymentScope, lock bool) (int, string, error) {
	scope := AdtyPaymentScope{Business: model.AdtyBusinessWalletTopup}
	if len(scopes) > 0 {
		scope = scopes[0]
	}
	if scope.Business == model.AdtyBusinessTeamTopup {
		var team model.AdtyTeam
		q := db
		if lock {
			q = model.AdtyLockForUpdate(db)
		}
		if scope.TeamID <= 0 || (scope.SiteID > 0 && scope.SiteID != user.SiteId) {
			return 0, "", ErrAdtyTeamForbidden
		}
		if err := q.Where("id=? AND site_id=? AND leader_user_id=? AND status=?", scope.TeamID, user.SiteId, user.Id, model.AdtyTeamStatusActive).First(&team).Error; err != nil {
			return 0, "", ErrAdtyTeamForbidden
		}
		return team.SiteId, scope.Business, nil
	}
	if scope.Business == "" || scope.Business == model.AdtyBusinessWalletTopup {
		if scope.SiteID > 0 && scope.SiteID != user.SiteId {
			return 0, "", common.NewMessage("This payment method is not available")
		}
		return user.SiteId, model.AdtyBusinessWalletTopup, nil
	}
	if !isOwnerTopupBusiness(scope.Business) || user.StaffSiteId != 0 || user.Status != common.UserStatusEnabled {
		return 0, "", common.NewMessage("This payment method is not available")
	}
	var site model.AdtySite
	q := db
	if lock {
		q = model.AdtyLockForUpdate(q)
	}
	if scope.SiteID > 0 {
		if err := q.First(&site, scope.SiteID).Error; err != nil {
			return 0, "", err
		}
		if site.OwnerUserId != user.Id || (site.Status != model.AdtySiteStatusActive && !(scope.Business == model.AdtyBusinessOwnerMarginTopup && site.Status == model.AdtySiteStatusClosing)) {
			return 0, "", common.NewMessage("This payment method is not available")
		}
		return site.Id, scope.Business, nil
	}
	if scope.Business != model.AdtyBusinessOwnerMarginTopup {
		return 0, "", common.NewMessage("This payment method is not available")
	}
	statuses := []string{model.AdtySiteStatusActive}
	if scope.Business == model.AdtyBusinessOwnerMarginTopup {
		statuses = append(statuses, model.AdtySiteStatusClosing)
	}
	res := q.Where("owner_user_id = ? AND status IN ?", user.Id, statuses).Order("id ASC").Limit(1).Find(&site)
	if res.Error != nil {
		return 0, "", res.Error
	}
	if res.RowsAffected == 0 || site.Id <= 0 {
		return 0, "", common.NewMessage("This payment method is not available")
	}
	return site.Id, scope.Business, nil
}

// ResolveAdtyOwnerTopupSiteID resolves the owned site ID for owner margin top-ups
// on both main and subsite hosts. Active sites and sites in their close notice
// period may add margin, but a closed site cannot receive new owner top-ups.
func ResolveAdtyOwnerTopupSiteID(userID, requestSiteID int) int {
	return resolveAdtyOwnerTopupSiteIDWithStatuses(userID, requestSiteID, []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing})
}

// ResolveAdtyOwnerTopupReadSiteID resolves the owned site ID for read-only
// owner margin top-up history and payment gateway return lookup, matching
// AdtyOwnerSite and AdtyPayResultTarget (active, paused, or closing).
func ResolveAdtyOwnerTopupReadSiteID(userID, requestSiteID int) int {
	return resolveAdtyOwnerTopupSiteIDWithStatuses(userID, requestSiteID, []string{
		model.AdtySiteStatusActive,
		model.AdtySiteStatusClosing,
	})
}

func resolveAdtyOwnerTopupSiteIDWithStatuses(userID, requestSiteID int, statuses []string) int {
	if userID <= 0 || model.DB == nil || len(statuses) == 0 {
		return 0
	}
	var site model.AdtySite
	query := model.DB.Select("id").Where("owner_user_id = ? AND status IN ?", userID, statuses)
	if requestSiteID > 0 {
		query = query.Where("id = ?", requestSiteID)
	}
	res := query.Order("id ASC").Limit(1).Find(&site)
	if res.Error != nil || res.RowsAffected == 0 {
		return 0
	}
	return site.Id
}

func AdtyQuoteForPayment(userID, requestSiteID int, group, business string, face int64, method string) (*AdtyQuote, error) {
	quote, err := AdtyCheckoutQuote(userID, requestSiteID, group, business, face, method)
	if err == nil && quote.SiteID > 0 && quote.BonusUSD.IsPositive() {
		err = SiteBonusEarningCovers(quote.SiteID, quote.BonusUSD)
	}
	if err != nil {
		return nil, err
	}
	return quote, nil
}

// Checkout matches an existing reservation first. New orders reserve the gift in their create transaction.
func AdtyCheckoutQuote(userID, requestSiteID int, group, business string, face int64, method string) (*AdtyQuote, error) {
	user, _, err := adtyPaymentIdentity(model.DB, userID, false)
	if err != nil {
		return nil, err
	}
	if user.Role < common.RoleAdminUser && strings.TrimSpace(business) != model.AdtyBusinessOwnerMarginTopup {
		isOwner, ownerErr := AdtyIsSiteOwnerStrict(user.Id)
		if ownerErr != nil {
			return nil, ownerErr
		}
		if isOwner {
			return nil, common.NewMessage("Site owner accounts can only top up site margin")
		}
	}
	siteID, business, err := adtyPaymentScopeIdentity(model.DB, user, []AdtyPaymentScope{{Business: business, SiteID: requestSiteID}}, false)
	if err != nil {
		return nil, err
	}
	quote, err := adtyQuoteForSite(AdtyBillingSiteForUser(userID), group, face, method, isOwnerTopupBusiness(business))
	if err != nil {
		return nil, err
	}
	quote.Business, quote.SiteID = business, siteID
	return quote, nil
}

func adtyOwnerQuotaQuote(face int64) (*AdtyQuote, error) {
	usd := decimal.NewFromInt(face)
	quota, err := common.WalletQuotaFromDecimalStrict(usd.Mul(common.QuotaPerUnitDecimal()))
	if err != nil {
		return nil, err
	}
	return &AdtyQuote{FaceUSD: usd, CreditQuota: int64(quota), TopupGroupRatio: decimal.NewFromInt(1)}, nil
}
