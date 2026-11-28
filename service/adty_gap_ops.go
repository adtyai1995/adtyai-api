package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// WalletUSDParts splits a wallet into principal and permanent bonus for display.
type WalletUSDParts struct {
	Principal decimal.Decimal
	Bonus     decimal.Decimal
	Total     decimal.Decimal
}

func WalletUSDPartsFromQuota(principalQuota, bonusQuota int64) WalletUSDParts {
	principal := QuotaToUSD(principalQuota)
	bonus := QuotaToUSD(bonusQuota)
	return WalletUSDParts{Principal: principal, Bonus: bonus, Total: principal.Add(bonus)}
}

func deliverStaffBalanceOfficialAudit(entry *model.AuditLog, hasIntent bool) {
	if entry == nil {
		return
	}
	if hasIntent {
		if err := model.DeliverAuditIntent(context.Background(), entry.EventId); err != nil {
			common.SysLog(common.LogText("official staff balance audit delivery deferred action=%s id=%s: %s", entry.Action, entry.ObjectId, err.Error()))
		}
		return
	}
	if err := model.WriteOfficialAuditLog(nil, model.OfficialAuditWrite{
		UserId:      entry.UserId,
		Username:    entry.Username,
		ActorRole:   entry.ActorRole,
		SiteID:      entry.SiteId,
		ObjectType:  entry.ObjectType,
		ObjectID:    entry.ObjectId,
		Action:      entry.Action,
		Category:    entry.Category,
		Content:     entry.Content,
		Before:      jsonRawString(entry.BeforeValue),
		After:       jsonRawString(entry.AfterValue),
		Reason:      entry.Reason,
		ApprovalRef: entry.ApprovalRef,
		Result:      entry.Result,
		Success:     entry.Success,
	}); err != nil {
		common.SysLog(common.LogText("official staff balance audit write failed action=%s id=%s: %s", entry.Action, entry.ObjectId, err.Error()))
	}
}

type jsonRawString string

func (s jsonRawString) MarshalJSON() ([]byte, error) {
	if strings.TrimSpace(string(s)) == "" {
		return []byte("null"), nil
	}
	return []byte(s), nil
}

func fundAdtyFinancialAdjustmentTx(tx *gorm.DB, row model.AdtyFinancialAdjustment) error {
	kind := ""
	marginExcessOnly := false
	operatorID := 0
	switch row.FundingSource {
	case model.AdtyStaffFundingSourceEarnings:
		kind = model.AdtySiteWalletEarnings
		var site model.AdtySite
		if err := tx.Select("id", "owner_user_id").First(&site, row.SiteId).Error; err != nil {
			return err
		}
		operatorID = site.OwnerUserId
	case model.AdtyStaffFundingSourceMargin:
		kind = model.AdtySiteWalletMargin
		marginExcessOnly = true
	default:
		return common.NewMessage("Select an authorized funding source")
	}
	key := fmt.Sprintf("financial-adjustment:%d", row.Id)
	ref := strconv.FormatInt(row.Id, 10)
	amount := decimal.NewFromInt(row.DeltaQuota).Div(common.QuotaPerUnitDecimal())
	if _, err := applyAdtySiteWalletChangeTx(tx, row.SiteId, kind, amount.Neg(), AdtySiteWalletChange{
		Type: "financial_adjustment", RefType: "financial_adjustment", RefID: ref,
		OperatorID: operatorID, Reason: row.Reason, IdempotencyKey: key + ":fund",
		MarginExcessOnly: marginExcessOnly,
	}); err != nil {
		return err
	}
	return adtyMoveOperatingPrincipalTx(tx, row.SiteId, row.DeltaQuota, "principal_credit", "financial_adjustment", ref, key+":operating", false)
}

// RecordAdtyStaffReadAudit persists both the site audit row and durable official
// AuditIntent atomically before returning customer data, then delivers best-effort.
func RecordAdtyStaffReadAudit(c *gin.Context, staff *model.AdtySiteStaff, action string, target int) error {
	if staff == nil || model.DB == nil {
		return nil
	}
	after := map[string]any{"staff_id": staff.Id, "customer_id": target}
	username := ""
	actorRole := 0
	if c != nil {
		username = c.GetString("username")
		actorRole = c.GetInt("role")
	}
	var auditEntry *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&model.AdtySiteAudit{
			SiteId:     staff.SiteId,
			OperatorId: staff.UserId,
			Action:     action,
			NewValue:   common.GetJsonString(after),
		}).Error; err != nil {
			return err
		}
		entry, auditErr := model.PrepareOfficialAuditLog(c, model.OfficialAuditWrite{
			UserId: staff.UserId, Username: username, ActorRole: actorRole,
			SiteID: model.OfficialAuditSiteIDPointer(staff.SiteId), ObjectType: "site.staff",
			ObjectID: strconv.Itoa(staff.Id), Action: "adty." + action, Category: model.AuditCategoryOperation,
			Content: action, After: after, Result: model.AuditResultSuccess, Success: true,
		})
		if auditErr != nil {
			return auditErr
		}
		if err := model.AppendAuditIntentTx(tx, entry); err != nil {
			return err
		}
		auditEntry = &entry
		return nil
	})
	if err != nil {
		return err
	}
	if auditEntry != nil {
		deliverAdtyCommittedAudit(*auditEntry)
	}
	return nil
}

// ReconcileOperatingWallet returns operating balance minus customer principal.
// A non-zero result is a fund gap and must not be hidden.
func ReconcileOperatingWallet(customerPrincipal, operatingBalance decimal.Decimal) decimal.Decimal {
	return operatingBalance.Sub(customerPrincipal)
}

// AdtyFundAnomalies lists open fund exceptions. Empty means this check found none.
func AdtyFundAnomalies(balanceGap int64, openHolds int, marginGap decimal.Decimal) []string {
	var out []string
	if balanceGap != 0 {
		out = append(out, "balance_ledger_gap")
	}
	if openHolds > 0 {
		out = append(out, "open_shortfall_hold")
	}
	if !marginGap.IsZero() {
		out = append(out, "margin_anomaly")
	}
	return out
}

// QuotaToUSD converts internal quota to USD at the fixed integer scale.
func QuotaToUSD(quota int64) decimal.Decimal {
	return decimal.NewFromInt(quota).Div(common.QuotaPerUnitDecimal())
}

// MigrateAdtyOpsClusterTables keeps compatibility with startup callers after
// the ops-cluster tables were migrated into model.MigrateAdtyTablesOn.
func MigrateAdtyOpsClusterTables(db *gorm.DB) error {
	if db == nil {
		return common.NewMessage("Database is not initialized")
	}
	for _, tbl := range []any{
		&AdtyTodoItem{},
		&AdtyTodoStateHistory{},
		&AdtyBilingualNoticeTemplate{},
		&AdtySystemEmailDelivery{},
		&AdtyChannelWatcherNotice{},
		&AdtyChannelWatcherOutbox{},
	} {
		exists, err := model.AdtyTableExists(db, tbl)
		if err != nil {
			return err
		}
		if !exists {
			return model.MigrateAdtyTablesOn(db)
		}
	}
	return nil
}
