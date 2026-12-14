package service

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// previousReceiptDuplicate is the payout-reference check as it was before the
// candidate prefilter: it loaded every earlier receipt-bearing or paid withdrawal
// and hashed each one. The new check must give the same answer for every input.
func previousReceiptDuplicate(tx *gorm.DB, method, network, reference string, excludeID int64) (bool, error) {
	receiptKey := adtyWithdrawalReceiptKey(method, network, reference)
	var dupCount int64
	if err := tx.Model(&model.AdtyWithdrawal{}).
		Where("receipt_key = ? AND id <> ?", receiptKey, excludeID).
		Count(&dupCount).Error; err != nil {
		return false, err
	}
	if dupCount > 0 {
		return true, nil
	}
	var prior []model.AdtyWithdrawal
	if err := tx.Select("method", "network", "tx_id", "proof_note").
		Where("id<>? AND (receipt_key IS NOT NULL OR status=?)", excludeID, model.AdtyWithdrawalStatusPaid).
		Find(&prior).Error; err != nil {
		return false, err
	}
	for _, row := range prior {
		ref := row.TxID
		if ref == "" {
			ref = row.ProofNote
		}
		if ref != "" && adtyWithdrawalReceiptKey(row.Method, row.Network, ref) == receiptKey {
			return true, nil
		}
	}
	return false, nil
}

// The text match that narrows the candidates is case-sensitive on PostgreSQL but
// not on SQLite, so the same cases run on both: SQLite alone cannot tell a
// case-folding prefilter from a broken one.
func TestWithdrawalReceiptUniquenessMatchesFullScanAndLoadsOnlyCandidates(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sqlDB.Close() })
		require.NoError(t, db.AutoMigrate(&model.AdtyWithdrawal{}))
		assertReceiptUniquenessMatchesFullScan(t, db)
	})
	t.Run("postgres18", func(t *testing.T) {
		assertReceiptUniquenessMatchesFullScan(t, openIsolatedServicePG18DB(t))
	})
}

func assertReceiptUniquenessMatchesFullScan(t *testing.T, db *gorm.DB) {
	t.Helper()
	legacyDigest := func(method, network, reference string) *string {
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(method+"|"+network+"|"+reference)))
		return &sum
	}
	hexA := strings.Repeat("ab", 32)
	hexB := strings.Repeat("cd", 32)
	paid := model.AdtyWithdrawalStatusPaid

	// Rows written before references were compared canonically keep the digest of
	// the text as typed, so only the stored reference can still identify them.
	insert := func(row model.AdtyWithdrawal) int64 {
		row.Domain = model.AdtyWithdrawalDomainSiteOwner
		require.NoError(t, db.Create(&row).Error)
		return row.Id
	}
	upperHexRow := insert(model.AdtyWithdrawal{Method: "usdt", Network: "BEP20", TxID: "0X" + strings.ToUpper(hexA), ReceiptKey: legacyDigest("usdt", "BEP20", "0X"+strings.ToUpper(hexA)), Status: paid})
	insert(model.AdtyWithdrawal{Method: "usdt", Network: "TRC20", TxID: hexB, ReceiptKey: legacyDigest("usdt", "TRC20", hexB), Status: paid})
	insert(model.AdtyWithdrawal{Method: "usdt", Network: "ERC20", TxID: "  " + strings.Repeat("ef", 32) + " ", ReceiptKey: legacyDigest("usdt", "ERC20", "  "+strings.Repeat("ef", 32)+" "), Status: paid})
	insert(model.AdtyWithdrawal{Method: "alipay", TxID: "ABC", ReceiptKey: legacyDigest("alipay", "", "ABC"), Status: paid})
	// A paid row with no stored key and the reference only in the proof note.
	insert(model.AdtyWithdrawal{Method: "alipay", ProofNote: "pay_100%done", Status: paid})
	// Neither a receipt key nor paid: never part of the comparison.
	insert(model.AdtyWithdrawal{Method: "usdt", Network: "BEP20", TxID: strings.Repeat("12", 32), Status: model.ReferralWithdrawalStatusApproved})
	for i := 0; i < 60; i++ {
		ref := fmt.Sprintf("%064x", i+1000)
		insert(model.AdtyWithdrawal{Method: "usdt", Network: "BEP20", TxID: ref, ReceiptKey: legacyDigest("usdt", "BEP20", ref), Status: paid})
	}

	cases := []struct {
		name, method, network, reference string
		excludeID                        int64
		duplicate                        bool
	}{
		{"same hash typed in lower case", "usdt", "BEP20", hexA, 0, true},
		{"same hash with 0x prefix and upper case", "usdt", "BEP20", "0x" + strings.ToUpper(hexA), 0, true},
		{"same hash on another network", "usdt", "TRC20", hexA, 0, false},
		{"hash stored with surrounding spaces", "usdt", "ERC20", strings.Repeat("ef", 32), 0, true},
		{"the row being paid is excluded", "usdt", "BEP20", hexA, upperHexRow, false},
		{"alipay reference is case sensitive: same case", "alipay", "", "ABC", 0, true},
		{"alipay reference is case sensitive: other case", "alipay", "", "abc", 0, false},
		{"wildcard characters are taken literally", "alipay", "", "pay_100%done", 0, true},
		{"underscore is not a wildcard", "alipay", "", "payX100%done", 0, false},
		{"percent is not a wildcard", "alipay", "", "pay_100", 0, false},
		{"unseen hash", "usdt", "BEP20", strings.Repeat("99", 32), 0, false},
		{"unseen alipay reference", "alipay", "", "never-used", 0, false},
		{"approved row without a key never counts", "usdt", "BEP20", strings.Repeat("12", 32), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, err := previousReceiptDuplicate(db, tc.method, tc.network, tc.reference, tc.excludeID)
			require.NoError(t, err)
			require.Equal(t, tc.duplicate, want, "the fixture must agree with the previous check")

			err = checkAdtyWithdrawalReceiptUniqueTx(db, tc.method, tc.network, tc.reference, tc.excludeID)
			if tc.duplicate {
				assert.ErrorContains(t, err, "already used")
			} else {
				assert.NoError(t, err)
			}
		})
	}

	t.Run("only rows whose reference can match are loaded", func(t *testing.T) {
		rows, err := legacyReceiptCandidates(db, "usdt", hexA, 0)
		require.NoError(t, err)
		assert.Len(t, rows, 1, "60 unrelated paid withdrawals must not be loaded and hashed")
		rows, err = legacyReceiptCandidates(db, "alipay", "never-used", 0)
		require.NoError(t, err)
		assert.Empty(t, rows)
	})
}
