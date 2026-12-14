package model

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const (
	BillingPayerPersonal = "personal"
	BillingPayerOwner    = "owner_self_use"
	BillingPayerTeam     = "team"
)

// CaptureBillingPayer records the acceptance-time identity for a task that is
// persisted before its billing operation. The caller must persist both fields.
func CaptureBillingPayer(userId, tokenId int) (*BillingOperation, error) {
	row := BillingOperation{UserId: userId, TokenId: tokenId}
	err := DB.Transaction(func(tx *gorm.DB) error {
		return captureBillingPayerTx(tx, &row)
	})
	return &row, err
}

// A blank kind denotes an upgraded operation whose payer has not been proved.
// It never means "use this token's present binding".
func freezeBillingPayerTx(tx *gorm.DB, row *BillingOperation, newAcceptance bool) error {
	if row.PayerKind != "" {
		if row.PayerKind == BillingPayerPersonal && row.PayerTeamId == 0 || row.PayerKind == BillingPayerTeam && row.PayerTeamId > 0 || row.PayerKind == BillingPayerOwner && row.SiteId > 0 && row.PayerTeamId == 0 {
			return nil
		}
		return ErrBillingOperationConflict
	}
	if row.EarningRootKey != "" && row.EarningRootKey != row.OperationKey {
		var roots []BillingOperation
		if err := tx.Where("operation_key = ?", row.EarningRootKey).Limit(1).Find(&roots).Error; err != nil {
			return err
		}
		if len(roots) > 0 {
			root := &roots[0]
			if root.UserId != row.UserId || root.TokenId != row.TokenId {
				return ErrBillingOperationConflict
			}
			if root.PayerKind == "" {
				known, err := recoverBillingPayerTx(tx, root)
				if err != nil {
					return err
				}
				if !known {
					return fmt.Errorf("%w: original payer requires review", ErrBillingOperationConflict)
				}
				if err := tx.Model(root).Updates(map[string]any{"payer_kind": root.PayerKind, "payer_team_id": root.PayerTeamId}).Error; err != nil {
					return err
				}
			}
			row.PayerKind, row.PayerTeamId = root.PayerKind, root.PayerTeamId
			if root.TokenUnlimited {
				row.TokenUnlimited = true
			}
			if row.PayerKind == BillingPayerOwner {
				row.SiteId = root.SiteId
			}
			return freezeBillingPayerTx(tx, row, false)
		}
		// Legacy direct chunks may have no request row. Reuse the first
		// accepted sibling, rather than selecting a new payer for each chunk.
		if row.Kind == "direct" {
			var siblings []BillingOperation
			if err := tx.Where("earning_root_key = ? AND user_id = ? AND token_id = ? AND operation_key <> ?", row.EarningRootKey, row.UserId, row.TokenId, row.OperationKey).
				Order("created_at, operation_key").Limit(1).Find(&siblings).Error; err != nil {
				return err
			}
			if len(siblings) > 0 {
				if siblings[0].PayerKind == "" {
					known, err := recoverBillingPayerTx(tx, &siblings[0])
					if err != nil {
						return err
					}
					if !known {
						return fmt.Errorf("%w: original sibling payer requires review", ErrBillingOperationConflict)
					}
					if err := tx.Model(&siblings[0]).Updates(map[string]any{
						"payer_kind": siblings[0].PayerKind, "payer_team_id": siblings[0].PayerTeamId,
					}).Error; err != nil {
						return err
					}
				}
				row.PayerKind, row.PayerTeamId = siblings[0].PayerKind, siblings[0].PayerTeamId
				if siblings[0].TokenUnlimited {
					row.TokenUnlimited = true
				}
				if row.PayerKind == BillingPayerOwner {
					row.SiteId = siblings[0].SiteId
				}
				return freezeBillingPayerTx(tx, row, false)
			}
		}
	}
	if !newAcceptance {
		known, err := recoverBillingPayerTx(tx, row)
		if err != nil {
			return err
		}
		if !known {
			return fmt.Errorf("%w: payer snapshot missing; review original movements", ErrBillingOperationConflict)
		}
		return nil
	}
	return captureBillingPayerTx(tx, row)
}

// freezeBillingTokenUnlimitedTx propagates the immutable TokenUnlimited snapshot from the
// originating root (or direct sibling) BillingOperation to follow-up task/Midjourney
// settlement rows so unlimited API Keys are never falsely clamped to remain_quota == 0 on
// upward overage adjustments. When no root BillingOperation exists (legacy task/MJ fallback),
// it reads the token's unlimited_quota snapshot.
func freezeBillingTokenUnlimitedTx(tx *gorm.DB, row *BillingOperation) error {
	if row == nil || row.TokenUnlimited || row.TokenId <= 0 {
		return nil
	}
	if row.EarningRootKey != "" && row.EarningRootKey != row.OperationKey {
		var roots []BillingOperation
		if err := tx.Select("user_id", "token_id", "token_unlimited").
			Where("operation_key = ?", row.EarningRootKey).Limit(1).Find(&roots).Error; err != nil {
			return err
		}
		if len(roots) > 0 && roots[0].UserId == row.UserId && roots[0].TokenId == row.TokenId {
			row.TokenUnlimited = roots[0].TokenUnlimited
			return nil
		}
		if row.Kind == "direct" {
			var siblings []BillingOperation
			if err := tx.Select("token_unlimited").
				Where("earning_root_key = ? AND user_id = ? AND token_id = ? AND operation_key <> ?", row.EarningRootKey, row.UserId, row.TokenId, row.OperationKey).
				Order("created_at, operation_key").Limit(1).Find(&siblings).Error; err != nil {
				return err
			}
			if len(siblings) > 0 {
				row.TokenUnlimited = siblings[0].TokenUnlimited
				return nil
			}
		}
	}
	var tok Token
	if err := tx.Unscoped().Select("id", "user_id", "unlimited_quota").
		Where("id = ?", row.TokenId).Limit(1).Find(&tok).Error; err != nil {
		return err
	}
	if tok.Id > 0 && tok.UserId == row.UserId {
		row.TokenUnlimited = tok.UnlimitedQuota
	}
	return nil
}

func captureBillingPayerTx(tx *gorm.DB, row *BillingOperation) error {
	row.PayerKind, row.PayerTeamId = BillingPayerPersonal, 0
	teamLeaderID := 0
	var beforeTok Token
	if row.TokenId > 0 {
		if err := tx.Unscoped().Select("id", "user_id", "team_id", "team_key_status").Where("id = ?", row.TokenId).Limit(1).Find(&beforeTok).Error; err != nil {
			return err
		}
		if beforeTok.Id != 0 && beforeTok.TeamId > 0 {
			// R4-007: Lock adty_teams before users and tokens to match canonical
			// team-lifecycle lock ordering (adty_teams -> users -> tokens).
			var team AdtyTeam
			if err := lockForUpdate(tx).First(&team, beforeTok.TeamId).Error; err != nil {
				return err
			}
			if team.Status != AdtyTeamStatusActive || beforeTok.TeamKeyStatus != AdtyTeamMemberActive || beforeTok.UserId != row.UserId {
				return ErrBillingOperationConflict
			}
			teamLeaderID = team.LeaderUserId
			if teamLeaderID <= 0 {
				return ErrBillingTeamUnavailable
			}
		}
	}
	var users []User
	if err := lockForUpdate(tx).Where("id IN ?", []int{row.UserId, teamLeaderID}).Order("id ASC").Find(&users).Error; err != nil {
		return err
	}
	userFound, leaderEnabled := false, teamLeaderID == 0
	for _, user := range users {
		userFound = userFound || user.Id == row.UserId
		if user.Id == teamLeaderID {
			leaderEnabled = user.Status == common.UserStatusEnabled
		}
	}
	if !leaderEnabled {
		return ErrBillingTeamUnavailable
	}
	if !userFound {
		return gorm.ErrRecordNotFound
	}
	if row.TokenId <= 0 {
		return validateUnboundTeamEmployeeTx(tx, row.UserId)
	}
	var token Token
	if err := lockForUpdate(tx).First(&token, row.TokenId).Error; err != nil {
		return err
	}
	if token.UserId != row.UserId {
		return ErrBillingOperationConflict
	}
	if err := ValidateAdtyTeamTokenTx(tx, &token); err != nil {
		return err
	}
	// Bind holds the token lock. A changed binding must be retried as a
	// new acceptance, not silently charged against the optimistic read.
	if token.TeamId != beforeTok.TeamId || token.TeamKeyStatus != beforeTok.TeamKeyStatus || token.UserId != beforeTok.UserId {
		return ErrBillingOperationConflict
	}
	if token.TeamId > 0 {
		row.PayerKind, row.PayerTeamId = BillingPayerTeam, token.TeamId
	}
	// Only new admissions reach this point. A binding can commit after the
	// quote but before the first token read in this transaction. Never charge
	// that quote to a different wallet or group. Older snapshots lack payer_kind.
	if quote := row.RequestPriceSnapshot(); quote != nil && quote.PayerKind != "" {
		if quote.PayerKind != row.PayerKind || quote.PayerTeamID != row.PayerTeamId || quote.BillingGroup != strings.TrimSpace(token.Group) {
			return ErrBillingOperationConflict
		}
	}
	return nil
}

// Historical movements identify the account that actually paid. Mutable key,
// membership and user/site state cannot establish a legacy financial owner.
func recoverBillingPayerTx(tx *gorm.DB, row *BillingOperation) (bool, error) {
	teamId := int64(0)
	hasLedgerTable, err := AdtyTableExists(tx, &AdtyBalanceLedger{})
	if err != nil {
		return false, err
	}
	if hasLedgerTable {
		var rawEntries []AdtyBalanceLedger
		if err := tx.Where("owner_type = ? AND ref_id = ? AND type IN ?", AdtyBalanceOwnerTeam, row.OperationKey, []string{"reserve", "settle", "refund"}).Find(&rawEntries).Error; err != nil {
			return false, err
		}
		for _, raw := range rawEntries {
			entry := raw.ToAdtyTeamLedger()
			if entry.TeamId <= 0 || entry.ActorUserId != row.UserId || teamId != 0 && teamId != entry.TeamId {
				return false, ErrBillingOperationConflict
			}
			teamId = entry.TeamId
		}
	}
	var personal int64
	for _, mv := range row.Movements {
		if mv.UserId == row.UserId && mv.WalletDelta != 0 {
			personal++
		}
	}
	if teamId > 0 && personal > 0 {
		return false, ErrBillingOperationConflict
	}
	if teamId > 0 {
		row.PayerKind, row.PayerTeamId = BillingPayerTeam, teamId
		return true, nil
	}
	if personal > 0 || row.TokenId <= 0 {
		row.PayerKind, row.PayerTeamId = BillingPayerPersonal, 0
		return true, nil
	}
	return false, nil
}
