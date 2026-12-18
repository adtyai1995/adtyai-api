package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var errTeamReferral = common.NewMessage("Team accounts cannot participate in personal referral programs")

// Old identities and tasks may have only a seconds-based timestamp.
const teamReferralCutoffUS = "COALESCE(NULLIF(referral_clock_us,0), COALESCE(NULLIF(referral_cutoff_at,0), NULLIF(created_at,0), 1) * 1000000)"

// The leader record also covers old teams without a corresponding membership.
var referralTeamIdentities = []struct {
	table      any
	userColumn string
}{
	{&model.AdtyTeam{}, "leader_user_id"},
	{&model.AdtyTeamMember{}, "user_id"},
}

func teamReferralCutoff(tx *gorm.DB, userIDs ...int) (int64, error) {
	var cutoff int64
	for _, identity := range referralTeamIdentities {
		ready, err := adtyTeamTableReadyForStrict(tx, identity.table)
		if err != nil {
			return 0, err
		}
		if !ready {
			continue
		}
		var at int64
		if err := tx.Model(identity.table).Where(identity.userColumn+" IN ?", userIDs).
			Select("COALESCE(MIN(" + teamReferralCutoffUS + "),0)").Scan(&at).Error; err != nil {
			return 0, err
		}
		if at > 0 && (cutoff == 0 || at < cutoff) {
			cutoff = at
		}
	}
	return cutoff, nil
}

func rejectTeamReferralTx(tx *gorm.DB, userIDs ...int) error {
	cutoff, err := teamReferralCutoff(tx, userIDs...)
	if err != nil {
		return err
	}
	if cutoff > 0 {
		return errTeamReferral
	}
	return nil
}

func lockPersonalReferralUsers(tx *gorm.DB, userIDs ...int) error {
	var ids []int
	if err := model.AdtyLockForUpdate(tx).Model(&model.User{}).Where("id IN ?", userIDs).Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return err
	}
	return rejectTeamReferralTx(tx, userIDs...)
}

func beforeTeamReferralCutoff(tx *gorm.DB, inviter int) *gorm.DB {
	query := tx.Where("1 = 1")
	for _, identity := range referralTeamIdentities {
		ready, err := adtyTeamTableReadyForStrict(tx, identity.table)
		if err != nil {
			query.AddError(err)
			return query
		}
		if !ready {
			continue
		}
		blocked := tx.Model(identity.table).Select("1").
			Where(identity.userColumn+" IN (?, p.user_id)", inviter).
			Where(teamReferralCutoffUS + " <= p.delivery_at")
		query = query.Where("NOT EXISTS (?)", blocked)
	}
	return query
}

// TeamReferralHistory exposes accounting only when the user has a financial
// record. Registering an ordinary main-site user creates an empty affiliate
// account; that alone is not a reason to show a historical account.
func TeamReferralHistory(tx *gorm.DB, userID int) (excluded, main, site bool, err error) {
	if tx == nil || userID <= 0 {
		return
	}
	at, err := teamReferralCutoff(tx, userID)
	if err != nil || at == 0 {
		return
	}
	excluded = true
	var flags struct{ Main, Site bool }
	err = tx.Raw(`SELECT
		(EXISTS(SELECT 1 FROM adty_accounts WHERE domain = ? AND user_id = ? AND (pending_usd <> 0 OR balance <> 0 OR frozen_usd <> 0 OR withdrawn_usd <> 0))
		 OR EXISTS(SELECT 1 FROM referral_commissions WHERE site_id = 0 AND program_kind IN ('',?) AND (affiliate_user_id = ? OR affiliate_id IN (SELECT id FROM referral_affiliates WHERE site_id = 0 AND user_id = ?)))
		 OR EXISTS(SELECT 1 FROM adty_withdrawals WHERE domain = ? AND user_id = ?)) AS main,
		(EXISTS(SELECT 1 FROM referral_commissions WHERE program_kind = ? AND affiliate_user_id = ?)
		 OR EXISTS(SELECT 1 FROM adty_withdrawals WHERE domain = ? AND user_id = ?)) AS site`,
		model.AdtyAccountDomainMainReferral, userID, model.ReferralProgramMain, userID, userID, model.AdtyWithdrawalDomainMainReferral, userID,
		model.ReferralProgramSiteInvite, userID, model.AdtyWithdrawalDomainSiteInvite, userID).Scan(&flags).Error
	return excluded, flags.Main, flags.Site, err
}

func ExistingMainReferralAffiliate(userID int) (*model.ReferralAffiliate, error) {
	var affiliate model.ReferralAffiliate
	if err := model.DB.Where("site_id = 0 AND user_id = ?", userID).First(&affiliate).Error; err != nil {
		return nil, err
	}
	return &affiliate, nil
}

func checkSiteReferralAccounting(tx *gorm.DB, userID int) error {
	// Employee accounts have no personal wallet activity by default. A real
	// historical claim still belongs to its original account and tenant.
	emp, err := adtyIsIndependentTeamEmployeeTx(tx, userID)
	if err != nil || !emp {
		return err
	}
	_, _, site, err := TeamReferralHistory(tx, userID)
	if err != nil {
		return err
	}
	if !site {
		return common.NewMessage("This feature is only available to regular customer accounts")
	}
	return nil
}

// Dedicated employees spend from the team wallet. Converting their historical
// commission into personal quota would make the funds unusable.
func requirePersonalCommissionBalance(tx *gorm.DB, userID int) error {
	employee, err := adtyIsIndependentTeamEmployeeTx(tx, userID)
	if err != nil {
		return err
	}
	if employee {
		return common.NewMessage("This feature is only available to regular customer accounts")
	}
	return nil
}

// Main-site postings pay the affiliate's user, including for older bindings
// that only recorded the affiliate ID. Read the binding once for the whole
// settlement and lock both participant users before taking any event locks.
func mainReferralSettlementBinding(tx *gorm.DB, inviteeID int) (model.ReferralBinding, error) {
	var binding model.ReferralBinding
	err := tx.Table("referral_bindings AS b").
		Select("b.id, b.affiliate_id, b.invitee_user_id, b.risk_flag, a.user_id AS inviter_user_id").
		Joins("JOIN referral_affiliates AS a ON a.id = b.affiliate_id AND a.site_id = 0").
		Where("b.site_id = 0 AND b.invitee_user_id = ?", inviteeID).Limit(1).Scan(&binding).Error
	if err != nil {
		return binding, err
	}
	if binding.Id == 0 {
		// Always lock the invitee row even when unbound so main-site hourly
		// settlement serializes with concurrent external reversals before
		// acquiring any adty_operating_principal_events row locks.
		return binding, lockReferralSettlementUsers(tx, inviteeID, inviteeID)
	}
	return binding, lockReferralSettlementUsers(tx, binding.InviterUserId, inviteeID)
}

func lockReferralSettlementUsers(tx *gorm.DB, inviterID, inviteeID int) error {
	ids := make([]int, 0, 2)
	if inviterID > 0 {
		ids = append(ids, inviterID)
	}
	if inviteeID > 0 && inviteeID != inviterID {
		ids = append(ids, inviteeID)
	}
	if len(ids) == 0 {
		return nil
	}
	var locked []int
	return model.AdtyLockForShare(tx).Unscoped().Model(&model.User{}).
		Where("id IN ?", ids).Order("id ASC").Pluck("id", &locked).Error
}

func eligibleTeamReferralEvents(tx *gorm.DB, events []deliveredReferralEvent, slot string, inviterID int) ([]model.AdtyOperatingPrincipalEvent, error) {
	if len(events) == 0 {
		return nil, nil
	}
	first := events[0]
	cutoff, err := teamReferralCutoff(tx, inviterID, first.UserId)
	if err != nil {
		return nil, err
	}
	kept := make([]model.AdtyOperatingPrincipalEvent, 0, len(events))
	var excluded []int64
	for _, event := range events {
		if cutoff > 0 && event.Direction != "refund" && event.DeliveryAt >= cutoff {
			excluded = append(excluded, event.Id)
		} else {
			kept = append(kept, event.AdtyOperatingPrincipalEvent)
		}
	}
	for start := 0; start < len(excluded); start += 1000 {
		if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).Where("id IN ?", excluded[start:min(start+1000, len(excluded))]).
			Updates(map[string]any{"settled": true, "hour_slot": slot, "metadata": `{"gross":"0"}`}).Error; err != nil {
			return nil, err
		}
	}
	return kept, nil
}
