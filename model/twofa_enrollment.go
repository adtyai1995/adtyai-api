package model

import (
	"crypto/hmac"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrTwoFASetupInvalid = errors.New("The two-factor setup has expired or changed. Start setup again.")
var ErrTwoFACodeInvalid = errors.New("The authenticator code is incorrect.")

type twoFAEnrollmentPayload struct {
	TwoFAID        int                    `json:"twofa_id"`
	SecretHash     string                 `json:"secret_hash"`
	Authorization  *AuthFlowAuthorization `json:"authorization"`
	FailedAttempts int                    `json:"failed_attempts,omitempty"`
}

// CreateTwoFAEnrollment stores the pending credential, recovery codes and
// session-bound flow atomically. Reinitialization invalidates the previous setup.
func CreateTwoFAEnrollment(identity AuthSessionIdentity, authorization *AuthFlowAuthorization, secret string, backupCodes []string, expiresAt time.Time) (string, error) {
	if authorization == nil || authorization.ProofID <= 0 || authorization.AuthSessionIdentity != identity {
		return "", ErrTwoFASetupInvalid
	}
	var token string
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		var existing TwoFA
		err := lockForUpdate(tx).Where("user_id = ?", identity.UserID).First(&existing).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if existing.IsEnabled {
				return ErrTwoFAAlreadyEnabled
			}
			if err := tx.Unscoped().Delete(&existing).Error; err != nil {
				return err
			}
		}
		sealedSecret, err := SealAdtyPurposeSecret(twoFASecretPurpose(identity.UserID), secret)
		if err != nil {
			return err
		}
		pending := &TwoFA{UserId: identity.UserID, Secret: sealedSecret}
		if err := tx.Create(pending).Error; err != nil {
			return err
		}
		if err := replaceBackupCodesWithTx(tx, identity.UserID, backupCodes); err != nil {
			return err
		}
		payload, err := common.Marshal(twoFAEnrollmentPayload{
			TwoFAID: pending.Id, SecretHash: common.GenerateHMACWithKey([]byte("twofa-enrollment:"+common.SessionSecret), secret),
			Authorization: authorization,
		})
		if err != nil {
			return err
		}
		token, _, err = createAuthFlowWithTx(tx, AuthFlowCreate{
			Purpose: AuthFlowPurposeTwoFASetup, UserId: identity.UserID, SessionId: identity.SessionID,
			Payload: string(payload), ExpiresAt: expiresAt,
		})
		return err
	})
	return token, err
}

// EnableTwoFAEnrollment validates and consumes one setup in the same transaction
// as factor activation and auth_version advancement. Failed code attempts are
// tracked atomically on the enrollment flow; reaching MaxFailAttempts invalidates
// the setup flow to prevent brute-force guessing against the 6-digit TOTP seed.
func EnableTwoFAEnrollment(identity AuthSessionIdentity, token, code string) error {
	cleanCode, err := common.ValidateNumericCode(code)
	if err != nil {
		return ErrTwoFACodeInvalid
	}
	if token == "" {
		return ErrTwoFASetupInvalid
	}
	match := AuthFlowMatch{
		Purpose:   AuthFlowPurposeTwoFASetup,
		UserId:    identity.UserID,
		SessionId: identity.SessionID,
	}
	var outcomeErr error
	txErr := DB.Transaction(func(tx *gorm.DB) error {
		var flow AuthFlow
		if err := applyAuthFlowMatch(lockForUpdate(tx), token, match).First(&flow).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTwoFASetupInvalid
			}
			return err
		}
		now := time.Now()
		if flow.ConsumedAt != nil || !flow.ExpiresAt.After(now) {
			return ErrTwoFASetupInvalid
		}
		var payload twoFAEnrollmentPayload
		if err := common.UnmarshalJsonStr(flow.Payload, &payload); err != nil {
			return ErrTwoFASetupInvalid
		}
		if payload.Authorization == nil || payload.Authorization.ProofID <= 0 || payload.Authorization.AuthSessionIdentity != identity {
			return ErrTwoFASetupInvalid
		}
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		var pending TwoFA
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND is_enabled = ?", payload.TwoFAID, identity.UserID, false).First(&pending).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTwoFASetupInvalid
			}
			return err
		}
		plainSecret, err := pending.OpenSecret(tx)
		if err != nil {
			return err
		}
		secretHash := common.GenerateHMACWithKey([]byte("twofa-enrollment:"+common.SessionSecret), plainSecret)
		if !hmac.Equal([]byte(payload.SecretHash), []byte(secretHash)) {
			return ErrTwoFASetupInvalid
		}
		step, ok := common.MatchTOTPStep(plainSecret, cleanCode, now)
		if !ok {
			payload.FailedAttempts++
			maxAttempts := common.MaxFailAttempts
			if maxAttempts <= 0 {
				maxAttempts = 5
			}
			if payload.FailedAttempts >= maxAttempts {
				if err := tx.Model(&AuthFlow{}).Where("id = ? AND consumed_at IS NULL", flow.Id).Updates(map[string]any{
					"consumed_at": now,
					"payload":     "",
				}).Error; err != nil {
					return err
				}
				outcomeErr = ErrTwoFASetupInvalid
				return nil
			}
			updatedPayload, marshalErr := common.Marshal(payload)
			if marshalErr != nil {
				return marshalErr
			}
			if err := tx.Model(&AuthFlow{}).Where("id = ? AND consumed_at IS NULL", flow.Id).Update("payload", string(updatedPayload)).Error; err != nil {
				return err
			}
			outcomeErr = ErrTwoFACodeInvalid
			return nil
		}
		if _, err := IncrementUserAuthVersionWithTx(tx, identity.UserID); err != nil {
			return err
		}
		if err := tx.Model(&pending).Updates(map[string]any{
			"is_enabled":      true,
			"failed_attempts": 0,
			"locked_until":    nil,
			"last_totp_step":  step,
			"last_used_at":    now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id = ?", identity.UserID).Update("twofa_rebind_required", false).Error; err != nil {
			return err
		}
		res := tx.Model(&AuthFlow{}).Where("id = ? AND consumed_at IS NULL", flow.Id).Updates(map[string]any{
			"consumed_at": now,
			"payload":     "",
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrTwoFASetupInvalid
		}
		return nil
	})
	if txErr != nil {
		return txErr
	}
	if outcomeErr != nil {
		return outcomeErr
	}
	return PublishUserAuthCache(identity.UserID)
}
