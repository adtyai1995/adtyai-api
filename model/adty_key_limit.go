package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// AdtyKeyLimit is the legacy per-minute cap projection for one API key.
type AdtyKeyLimit struct {
	TokenId   int `json:"token_id"`
	PerMinute int `json:"per_minute"`
}

// AdtyKeyLimits stores per-key RPM, TPM, and concurrency caps inline in tokens.limits_json.
type AdtyKeyLimits struct {
	TokenId     int   `json:"token_id"`
	PerMinute   int   `json:"per_minute"`
	TPM         int   `json:"tpm"`
	Concurrency int   `json:"concurrency"`
	UpdatedAt   int64 `json:"updated_at"`
}

type AdtyKeyLimitPatch struct {
	PerMinute   *int
	TPM         *int
	Concurrency *int
}

func (p AdtyKeyLimitPatch) HasChanges() bool {
	return p.PerMinute != nil || p.TPM != nil || p.Concurrency != nil
}

// EnsureAdtyKeyLimitSchema is a no-op now that key limits are stored inline on tokens.
func EnsureAdtyKeyLimitSchema(db *gorm.DB) error {
	if db == nil {
		return common.NewMessage("Invalid database connection")
	}
	return nil
}

func GetAdtyKeyLimitsTx(tx *gorm.DB, tokenID int) (AdtyKeyLimits, error) {
	var row AdtyKeyLimits
	if tokenID <= 0 {
		return row, common.NewMessage("Invalid parameters")
	}
	if tx == nil {
		return row, common.NewMessage("Invalid database connection")
	}
	var tok Token
	res := tx.Unscoped().Select("id", "limits_json").Where("id = ?", tokenID).Limit(1).Find(&tok)
	if res.Error != nil {
		return row, res.Error
	}
	if res.RowsAffected == 0 || tok.Limits.Data == nil {
		return row, nil
	}
	row = *tok.Limits.Data
	row.TokenId = tokenID
	return row, nil
}

// GetAdtyKeyLimits returns all stored per-key rate limits (RPM, TPM, Concurrency).
// A missing row means no extra cap on that key.
func GetAdtyKeyLimits(tokenID int) (AdtyKeyLimits, error) {
	return GetAdtyKeyLimitsTx(DB, tokenID)
}

// GetAdtyKeyLimitsBatch fetches per-key rate limits for a batch of token IDs in one query.
func GetAdtyKeyLimitsBatch(tokenIDs []int) (map[int]AdtyKeyLimits, error) {
	result := make(map[int]AdtyKeyLimits, len(tokenIDs))
	if len(tokenIDs) == 0 || DB == nil {
		return result, nil
	}
	var rows []Token
	if err := DB.Unscoped().Select("id", "limits_json").Where("id IN ?", tokenIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Limits.Data == nil {
			continue
		}
		lim := *row.Limits.Data
		lim.TokenId = row.Id
		if lim.PerMinute > 0 || lim.TPM > 0 || lim.Concurrency > 0 {
			result[row.Id] = lim
		}
	}
	return result, nil
}

// GetAdtyKeyLimit returns the stored per-minute cap. A missing row means no extra cap.
func GetAdtyKeyLimit(tokenID int) (AdtyKeyLimit, error) {
	limits, err := GetAdtyKeyLimits(tokenID)
	return AdtyKeyLimit{
		TokenId:   limits.TokenId,
		PerMinute: limits.PerMinute,
	}, err
}

// SaveAdtyKeyLimits stores positive per-key caps (RPM, TPM, Concurrency) for one key.
func SaveAdtyKeyLimits(tokenID, perMinute, tpm, concurrency int) error {
	if tokenID <= 0 || (perMinute <= 0 && tpm <= 0 && concurrency <= 0) {
		return common.NewMessage("Invalid parameters")
	}
	_, _, err := ApplyAdtyKeyLimitPatchTx(DB, tokenID, AdtyKeyLimitPatch{
		PerMinute:   &perMinute,
		TPM:         &tpm,
		Concurrency: &concurrency,
	})
	return err
}

// SaveAdtyKeyLimit stores a positive per-minute cap for one key.
func SaveAdtyKeyLimit(tokenID, perMinute int) error {
	if tokenID <= 0 || perMinute <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	_, _, err := ApplyAdtyKeyLimitPatchTx(DB, tokenID, AdtyKeyLimitPatch{
		PerMinute: &perMinute,
	})
	return err
}

func ClearAdtyKeyLimitTx(tx *gorm.DB, tokenID int) error {
	if tokenID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	if tx == nil {
		return common.NewMessage("Invalid database connection")
	}
	return tx.Unscoped().Model(&Token{}).Where("id = ?", tokenID).
		Update("limits_json", AdtyJSONObject[AdtyKeyLimits]{Data: nil}).Error
}

// ClearAdtyKeyLimit removes a key cap. Later requests are not extra-limited.
func ClearAdtyKeyLimit(tokenID int) error {
	return ClearAdtyKeyLimitTx(DB, tokenID)
}

// ApplyAdtyKeyLimitPatchTx reads the current per-key limits inside tx, applies
// any non-nil fields from patch, and writes or clears tokens.limits_json within tx
// so key metadata and rate-limit policies commit or roll back atomically.
func ApplyAdtyKeyLimitPatchTx(tx *gorm.DB, tokenID int, patch AdtyKeyLimitPatch) (previous AdtyKeyLimits, updated AdtyKeyLimits, err error) {
	if tokenID <= 0 {
		return previous, updated, common.NewMessage("Invalid parameters")
	}
	if tx == nil {
		return previous, updated, common.NewMessage("Invalid database connection")
	}
	if !patch.HasChanges() {
		return previous, updated, nil
	}
	previous, err = GetAdtyKeyLimitsTx(tx, tokenID)
	if err != nil {
		return previous, updated, err
	}
	updated = previous
	updated.TokenId = tokenID
	if patch.PerMinute != nil {
		updated.PerMinute = max(*patch.PerMinute, 0)
	}
	if patch.TPM != nil {
		updated.TPM = max(*patch.TPM, 0)
	}
	if patch.Concurrency != nil {
		updated.Concurrency = max(*patch.Concurrency, 0)
	}
	if updated.PerMinute <= 0 && updated.TPM <= 0 && updated.Concurrency <= 0 {
		if previous.TokenId > 0 || previous.PerMinute > 0 || previous.TPM > 0 || previous.Concurrency > 0 {
			if err := ClearAdtyKeyLimitTx(tx, tokenID); err != nil {
				return previous, updated, err
			}
		}
		return previous, AdtyKeyLimits{TokenId: tokenID}, nil
	}
	updated.UpdatedAt = common.GetTimestamp()
	val := updated
	if err := tx.Unscoped().Model(&Token{}).Where("id = ?", tokenID).
		Update("limits_json", AdtyJSONObject[AdtyKeyLimits]{Data: &val}).Error; err != nil {
		return previous, updated, err
	}
	return previous, updated, nil
}
