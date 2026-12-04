package model

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

// adtyDSNIsPostgreSQL 和 chooseDB 用同一个判断。关键字形式也是 PostgreSQL。
func adtyDSNIsPostgreSQL(dsn string) bool {
	return IsPostgresDSN(dsn)
}

// CheckAdtyPostgreSQL 在连库之前检查 SQL_DSN 和 LOG_SQL_DSN：不是 PostgreSQL 就写明是哪一个并退出。
// LOG_SQL_DSN 为空时日志和主库同库，不单独检查。
func CheckAdtyPostgreSQL() {
	var problems []string
	if !adtyDSNIsPostgreSQL(os.Getenv("SQL_DSN")) {
		problems = append(problems, "SQL_DSN")
	}
	if logDSN := strings.TrimSpace(os.Getenv("LOG_SQL_DSN")); logDSN != "" && !adtyDSNIsPostgreSQL(logDSN) {
		problems = append(problems, "LOG_SQL_DSN")
	}
	if len(problems) == 0 {
		return
	}
	common.SysError("ADTY requires PostgreSQL; check " + strings.Join(problems, " and "))
	os.Exit(1)
}

// MigrateAdtyTables 用包级 DB 建二开的表。上游的 migrateDB 只把它挂在主节点上；
// 上游的 SQLite 测试也会走到这里，那里同样只用 AutoMigrate。
func MigrateAdtyTables() error {
	return MigrateAdtyTablesOn(DB)
}

// MigrateAdtyTablesOn 在指定连接上建二开的表。
//
// 测试必须用这个：`migrateAdtyTestSchema` 的调用方传进来的是它们自己的库，
// 不一定是包级 DB。只写全局版本时函数会「成功」地迁移了另一套表，调用方随后
// 撞「表不存在」，现象和没修一模一样。
func MigrateAdtyTablesOn(db *gorm.DB) error {
	return migrateAdtyTablesOn(db, false)
}

func migrateAdtyTablesOn(db *gorm.DB, coreTablesMigrated bool) error {
	if !coreTablesMigrated {
		if err := db.AutoMigrate(&Option{}, &AuditIntent{}, &SystemTask{}); err != nil {
			return err
		}
	}
	if err := seedAdtyPaymentScenesOn(db); err != nil {
		return err
	}
	if err := db.AutoMigrate(&AdtyGroup{}, &PaymentOrphanEvent{}, &AdtyBalanceLedger{}, &AdtyFinancialAdjustment{}, &BillingOperation{}, &AdtySiteEarningEvent{}, &AdtyEpayChannel{}, &AdtyUserFingerprint{}, &AdtyFundBatch{}, &AdtyFundAllocation{}, &AdtyGiftFulfillment{}, &AdtyManualRefund{}, &AdtyAnomalyDisposition{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&AdtyUserInboxState{}, &AdtyNotificationPublication{}, &AdtyVoucher{}, &AdtyTeam{}, &AdtyTeamMember{}, &AdtyTeamInvite{}, &AdtyTodoItem{}, &AdtyOutboxDelivery{}); err != nil {
		return err
	}
	voucherIndexErr := EnsureAdtyVoucherTradeNoUniqueIndex(db)
	teamMemberIndexErr := EnsureActiveTeamMembershipUniqueIndex(db)
	installAdtyUniqueConstraintWriteGates(db, voucherIndexErr, teamMemberIndexErr)
	if err := db.AutoMigrate(&AdtyTelegramBinding{}, &AdtyTicket{}, &AdtyTicketMessage{}, &AdtyTicketImage{}, &AdtyTranslationHead{}); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	if err := migrateAdtyReferralTablesOn(db); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	if err := migrateAdtySiteTablesOnWithPreMigrated(db, true); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	if err := backfillTeamReferralCutoffs(db, time.Now().Unix()); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	return errors.Join(voucherIndexErr, teamMemberIndexErr, EnsureAdtyHotPathIndexes(db), EnsureAdtyPartnerAndWithdrawalExprIndexes(db))
}

const (
	adtyUniqueConstraintCreateGateCallback = "adty:unique_constraint_write_gate_create"
	adtyUniqueConstraintUpdateGateCallback = "adty:unique_constraint_write_gate_update"
)

func installAdtyUniqueConstraintWriteGates(db *gorm.DB, voucherErr, teamMemberErr error) {
	if db == nil {
		return
	}
	gate := func(tx *gorm.DB) {
		if tx == nil || tx.Statement == nil {
			return
		}
		table := tx.Statement.Table
		if table == "" && tx.Statement.Schema != nil {
			table = tx.Statement.Schema.Table
		}
		switch table {
		case (AdtyVoucher{}).TableName():
			if voucherErr != nil {
				_ = tx.AddError(voucherErr)
			}
		case (AdtyTeamMember{}).TableName():
			if teamMemberErr != nil {
				_ = tx.AddError(teamMemberErr)
			}
		}
	}
	if db.Callback().Create().Get(adtyUniqueConstraintCreateGateCallback) == nil {
		_ = db.Callback().Create().Before("gorm:create").Register(adtyUniqueConstraintCreateGateCallback, gate)
	} else {
		_ = db.Callback().Create().Replace(adtyUniqueConstraintCreateGateCallback, gate)
	}
	if db.Callback().Update().Get(adtyUniqueConstraintUpdateGateCallback) == nil {
		_ = db.Callback().Update().Before("gorm:update").Register(adtyUniqueConstraintUpdateGateCallback, gate)
	} else {
		_ = db.Callback().Update().Replace(adtyUniqueConstraintUpdateGateCallback, gate)
	}
}

func migrateAdtySiteTablesOnWithPreMigrated(db *gorm.DB, _ bool) error {
	// AutoMigrate creates the new owner-aware unique index before we remove
	// the old constraint. A failed migration therefore never loses uniqueness.
	if err := db.AutoMigrate(AdtySiteTables()...); err != nil {
		return err
	}
	if err := migrateSiteInviteNetworkFees(db); err != nil {
		return err
	}
	if err := db.Model(&AdtySiteStaff{}).Where("role = ?", "manager").Update("role", "finance").Error; err != nil {
		return err
	}
	if err := EnsureAdtySitePriceUniqueIndex(db); err != nil {
		return err
	}
	if db.Migrator().HasIndex(&AdtySiteEarningDaily{}, "idx_site_earning") {
		return db.Migrator().DropIndex(&AdtySiteEarningDaily{}, "idx_site_earning")
	}
	return nil
}

func migrateAdtyReferralTablesOn(db *gorm.DB) error {
	return db.AutoMigrate(ReferralTables()...)
}

// SeedAdtyGroups 只在表里还没有任何行（含已软删除）时插入，要在设置载入之后调用。
// 已有名字不覆盖，设置里后加的键也不补。
func SeedAdtyGroups() error {
	var count int64
	if err := DB.Unscoped().Model(&AdtyGroup{}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	groups, err := adtyGroupSeedSources()
	if err != nil {
		return err
	}
	if _, ok := groups[AdtyDefaultGroupID]; !ok {
		groups[AdtyDefaultGroupID] = ""
	}
	rows := make([]AdtyGroup, 0, len(groups))
	for id, desc := range groups {
		rows = append(rows, AdtyGroup{
			ID:    id,
			Names: adtyFillLangs(id),
			Descs: adtyFillLangs(desc),
		})
	}
	return DB.Create(&rows).Error
}

// ClearAdtyPlaceholderGroupRatio 去掉上游默认 GroupGroupRatio 里的 edit_this。
// 它不是分组，留着的话分组校验上线后这个配置一保存就会被拒。
func ClearAdtyPlaceholderGroupRatio() error {
	nested := map[string]map[string]float64{}
	if err := adtyUnmarshalObject(ratio_setting.GroupGroupRatio2JSONString(), &nested); err != nil {
		return err
	}
	changed := false
	for outer, inner := range nested {
		if _, ok := inner["edit_this"]; !ok {
			continue
		}
		delete(inner, "edit_this")
		changed = true
		if len(inner) == 0 {
			delete(nested, outer)
		}
	}
	if !changed {
		return nil
	}
	raw, err := common.Marshal(nested)
	if err != nil {
		return err
	}
	return UpdateOption("GroupGroupRatio", string(raw))
}

func adtyUnmarshalObject(raw string, dest any) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return common.Unmarshal([]byte(raw), dest)
}

func adtyGroupSeedSources() (map[string]string, error) {
	groups := map[string]string{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !adtySeedableGroupID(id) {
			return
		}
		if _, ok := groups[id]; !ok {
			groups[id] = ""
		}
	}
	for id := range ratio_setting.GetGroupRatioCopy() {
		add(id)
	}
	for id, desc := range setting.GetUserUsableGroupsCopy() {
		add(id)
		if !adtySeedableGroupID(id) {
			continue
		}
		desc = strings.TrimSpace(desc)
		if desc != "" {
			groups[id] = desc
		}
	}
	topup := map[string]float64{}
	if err := adtyUnmarshalObject(common.TopupGroupRatio2JSONString(), &topup); err != nil {
		return nil, err
	}
	for id := range topup {
		add(id)
	}
	nested := map[string]map[string]float64{}
	if err := adtyUnmarshalObject(ratio_setting.GroupGroupRatio2JSONString(), &nested); err != nil {
		return nil, err
	}
	for outer, inner := range nested {
		add(outer)
		for id := range inner {
			add(id)
		}
	}
	special := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	if special != nil {
		for owner, inner := range special.ReadAll() {
			add(owner)
			for key := range inner {
				add(adtyStripGroupPrefix(key))
			}
		}
	}
	return groups, nil
}
