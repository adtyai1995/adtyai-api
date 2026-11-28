package model

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

// adtyExit 留给测试替换。生产环境直接退出，不能改用 FatalLog，否则测试挡不住。
var adtyExit = func(code int) {
	os.Exit(code)
}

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
	if logDSN := os.Getenv("LOG_SQL_DSN"); logDSN != "" && !adtyDSNIsPostgreSQL(logDSN) {
		problems = append(problems, "LOG_SQL_DSN")
	}
	if len(problems) == 0 {
		return
	}
	common.SysError("ADTY requires PostgreSQL; check " + strings.Join(problems, " and "))
	adtyExit(1)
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
	if err := db.AutoMigrate(&AdtyPaymentSceneConfig{}); err != nil {
		return err
	}
	if err := seedAdtyPaymentScenesOn(db); err != nil {
		return err
	}
	if err := db.AutoMigrate(&AdtySchemaMigration{}, &AdtyGroup{}, &AdtyTopupOrder{}, &AdtyOrderPaymentEvent{}, &PaymentOrphanEvent{}, &PaymentOrphanReview{}, &AdtyBalanceLedger{}, &AdtyFinancialAdjustment{}, &BillingOperation{}, &BillingOperationMovement{}, &AdtySiteEarningEvent{}, &AdtyEpayChannel{}, &AdtyEpayChannelMethod{}, &AdtyUserFingerprint{}, &AdtyUserLimit{}, &AdtyBillingHold{}, &AdtyFundBatch{}, &AdtyFundAllocation{}, &AdtyGiftFulfillment{}, &AdtyManualRefund{}, &AdtyStaffBalanceRequest{}, &AdtyNotificationHide{}, &AdtyGlossaryTerm{}, &AdtySiteReferralRate{}, &AdtySiteInvite{}, &AdtySiteInviteCommission{}, &AdtyCommissionRecovery{}, &AdtyCommissionCoverageCancellation{}, &AdtySiteInviteWithdrawal{}, &AdtySiteInviteWithdrawalItem{}, &AdtyAnomalyDisposition{}, &AdtyKeyLimits{}, &AdtyModelAlias{}); err != nil {
		return err
	}
	if err := db.AutoMigrate(&AdtyNotificationRead{}, &AdtyNotificationPublication{}, &AdtyBadgeSeen{}, &AdtyVoucher{}, &AdtyVoucherLiability{}, &AdtyVoucherCloseGrant{}, &AdtyTeam{}, &AdtyTeamMember{}, &AdtyTeamLedger{}, &AdtyTeamFundLot{}, &AdtyTeamFundAllocation{}, &AdtyTeamInvite{}, &AdtyTeamRegistrationLink{}, &AdtyTeamKey{}, &AdtyTodoItem{}, &AdtyTodoStateHistory{}, &AdtyBilingualNoticeTemplate{}, &AdtySystemEmailDelivery{}, &AdtyChannelWatcherNotice{}, &AdtyChannelWatcherOutbox{}); err != nil {
		return err
	}
	// S03-P2-01: One-time historical data backfills and repairs are gated by
	// adty_schema_migrations so subsequent restarts skip full-table scans.
	if err := runAdtyMigrationOnce(db, "v1_backfill_epay_order_channel_names", func(tx *gorm.DB) error {
		if tx.Migrator().HasTable(&AdtyTopupOrder{}) && tx.Migrator().HasTable(&AdtyEpayChannel{}) {
			return tx.Exec(`UPDATE adty_topup_orders SET channel_name = COALESCE((SELECT c.name FROM adty_epay_channels c WHERE c.id = adty_topup_orders.channel_id), '') WHERE channel_id > 0 AND channel_name = ''`).Error
		}
		return nil
	}); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_backfill_team_invites_and_revoke_legacy", func(tx *gorm.DB) error {
		if err := tx.Exec(`UPDATE adty_team_invites SET site_id=(SELECT site_id FROM adty_teams WHERE id=adty_team_invites.team_id), purpose=?
       WHERE purpose='' AND used_at=0 AND revoked_at=0 AND EXISTS
       (SELECT 1 FROM adty_teams t WHERE t.id=adty_team_invites.team_id AND t.site_id>0 AND t.status=?)`, AdtyTeamEmployeeInvitePurpose, AdtyTeamStatusActive).Error; err != nil {
			return err
		}
		return tx.Model(&AdtyTeamInvite{}).Where("purpose = '' AND used_at = 0 AND revoked_at = 0").Update("revoked_at", time.Now().Unix()).Error
	}); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_repair_team_anomaly_scope", func(tx *gorm.DB) error {
		return tx.Exec(`UPDATE adty_anomaly_dispositions SET
		site_id = o.site_id, team_id = o.team_id, order_ref = o.trade_no, account_id = o.user_id
		FROM adty_topup_orders o WHERE adty_anomaly_dispositions.ref = o.trade_no AND o.team_id > 0
		AND adty_anomaly_dispositions.team_id = 0 AND adty_anomaly_dispositions.kind IN ('closed_team_topup', 'team_principal_review')`).Error
	}); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_backfill_legacy_batch_register_anomalies", backfillAdtyLegacyBatchRegisterAnomalies); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_backfill_team_principal_review_anomalies", func(tx *gorm.DB) error {
		if !tx.Migrator().HasTable(&TopUp{}) {
			return nil
		}
		return tx.Exec(`INSERT INTO adty_anomaly_dispositions (kind,ref,order_ref,site_id,team_id,account_id,status,note,created_at)
          SELECT 'team_principal_review',o.trade_no,o.trade_no,o.site_id,o.team_id,o.user_id,'open','Historical team principal requires order-level review',?
          FROM adty_topup_orders o JOIN top_ups t ON t.trade_no=o.trade_no
          WHERE o.team_id>0 AND t.status=? AND NOT EXISTS (SELECT 1 FROM adty_team_fund_lots l WHERE l.team_id=o.team_id AND l.kind='topup' AND l.source=o.trade_no)
          AND NOT EXISTS (SELECT 1 FROM adty_anomaly_dispositions a WHERE a.kind='team_principal_review' AND a.ref=o.trade_no)`, time.Now().Unix(), common.TopUpStatusSuccess).Error
	}); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_backfill_terminated_team_refunds", backfillAdtyTerminatedTeamRefunds); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_backfill_team_fund_lots_effective_at", func(tx *gorm.DB) error {
		if !tx.Migrator().HasTable(&TopUp{}) {
			return nil
		}
		return tx.Exec(`UPDATE adty_team_fund_lots SET effective_at=COALESCE(NULLIF((SELECT t.complete_time FROM top_ups t WHERE t.trade_no=adty_team_fund_lots.source AND adty_team_fund_lots.kind='topup'),0),(SELECT MIN(l.created_at) FROM adty_team_ledgers l WHERE l.team_id=adty_team_fund_lots.team_id AND l.type=adty_team_fund_lots.kind AND l.ref_id=adty_team_fund_lots.source),0) WHERE effective_at=0`).Error
	}); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_alter_users_group_default", func(tx *gorm.DB) error {
		if tx.Migrator().HasTable(&User{}) && tx.Dialector.Name() == "postgres" {
			return tx.Exec(`ALTER TABLE users ALTER COLUMN "group" SET DEFAULT ''`).Error
		}
		return nil
	}); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_reset_exhausted_tokens", func(tx *gorm.DB) error {
		if tx.Migrator().HasTable(&Token{}) {
			return tx.Model(&Token{}).Where("status=?", common.TokenStatusExhausted).UpdateColumn("status", common.TokenStatusEnabled).Error
		}
		return nil
	}); err != nil {
		return err
	}
	voucherIndexErr := EnsureAdtyVoucherTradeNoUniqueIndex(db)
	teamMemberIndexErr := EnsureActiveTeamMembershipUniqueIndex(db)
	installAdtyUniqueConstraintWriteGates(db, voucherIndexErr, teamMemberIndexErr)
	if err := db.AutoMigrate(&AdtyTelegramBot{}, &AdtyTelegramChallenge{}, &AdtyTelegramBinding{}, &AdtyTelegramDelivery{}, &AdtyTicket{}, &AdtyTicketMessage{}, &AdtyTicketImage{}, &AdtyTicketEvent{}, &AdtyTicketNotice{}, &AdtyTicketPolicy{}, &AdtyTranslationConfig{}, &AdtyTranslationHead{}, &AdtyTranslationJob{}, &AdtyTranslationUsage{}, &AdtyModelProbe{}, &AdtyDataRetentionPolicy{}, &AdtyDataRetentionRun{}, &AdtyDataRetentionRunItem{}); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	if err := runAdtyMigrationOnce(db, "v1_backfill_ticket_legacy_statuses_and_images", func(tx *gorm.DB) error {
		if err := RemapAdtyTicketLegacyStatuses(tx); err != nil {
			return err
		}
		return BackfillAdtyTicketImageVisibility(tx)
	}); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	if err := migrateAdtyReferralTablesOn(db); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	if err := migrateAdtySiteTablesOnWithPreMigrated(db, true); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	if err := runAdtyMigrationOnce(db, "v1_transfer_closed_site_tickets_to_main", func(tx *gorm.DB) error {
		return TransferAdtyTicketsToMain(tx, tx.Model(&AdtySite{}).Select("id").Where("status = ?", AdtySiteStatusClosed))
	}); err != nil {
		return errors.Join(voucherIndexErr, teamMemberIndexErr, err)
	}
	return errors.Join(voucherIndexErr, teamMemberIndexErr, EnsureAdtyHotPathIndexes(db))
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

func migrateAdtySiteTablesOnWithPreMigrated(db *gorm.DB, preMigrated bool) error {
	// AutoMigrate creates the new owner-aware unique index before we remove
	// the old constraint. A failed migration therefore never loses uniqueness.
	if err := db.AutoMigrate(AdtySiteTables()...); err != nil {
		return err
	}
	// The replacement unique index includes the notice revision. Historical rows
	// are revision one and retain their original batch and provider keys.
	if db.Migrator().HasIndex(&AdtySiteCloseMailBatch{}, "idx_adty_site_close_mail_batches_site_id") {
		if err := db.Migrator().DropIndex(&AdtySiteCloseMailBatch{}, "idx_adty_site_close_mail_batches_site_id"); err != nil {
			return err
		}
	}
	if err := runAdtyMigrationOnce(db, "v1_site_legacy_backfills", func(tx *gorm.DB) error {
		if tx.Migrator().HasTable(&Option{}) {
			if err := tx.Model(&Option{}).Where(&Option{Key: "adty_reseller_setting.unknown_host_mode"}).Where("value <> ?", "reject").Update("value", "reject").Error; err != nil {
				return err
			}
		}
		// Bind reused legacy host rows to their latest recorded domain-create actor.
		if err := tx.Exec(`UPDATE adty_site_domains SET bound_by = (SELECT a.operator_id FROM adty_site_audits a WHERE a.site_id = adty_site_domains.site_id AND a.action = 'domain_create' AND a.new_value = adty_site_domains.hostname AND a.created_at = adty_site_domains.created_at ORDER BY a.id DESC LIMIT 1) WHERE COALESCE(bound_by,0) = 0 AND managed_by <> 'platform' AND EXISTS (SELECT 1 FROM adty_site_audits a WHERE a.site_id = adty_site_domains.site_id AND a.action = 'domain_create' AND a.new_value = adty_site_domains.hostname AND a.created_at = adty_site_domains.created_at)`).Error; err != nil {
			return err
		}
		if err := tx.Model(&AdtySiteDomain{}).
			Where("verified_site_id = 0 AND site_id > 0 AND status = ?", AdtySiteDomainActive).
			Update("verified_site_id", gorm.Expr("site_id")).Error; err != nil {
			return err
		}
		if err := tx.Model(&AdtySiteDomain{}).
			Where("require_ownership_txt = ? AND status = ? AND verify_records LIKE ?", false, AdtySiteDomainPending, `%"type":"TXT"%`).
			Update("require_ownership_txt", true).Error; err != nil {
			return err
		}
		if err := BackfillAdtyCloseMailDeadline(tx, 0); err != nil {
			return err
		}
		if err := backfillAdtySitePartnerCodes(tx); err != nil {
			return err
		}
		if err := tx.Model(&AdtySiteWithdrawal{}).Where("attempt_number = 0 AND attempt_open = ? AND (status = ? OR (status = ? AND reviewed_at > 0 AND proof_note <> ''))", false, AdtySiteWithdrawPaying, AdtySiteWithdrawPending).Where("NOT EXISTS (?)", tx.Model(&AdtySitePayoutAttempt{}).Select("1").Where("withdrawal_id = adty_site_withdrawals.id")).Update("attempt_open", true).Error; err != nil {
			return err
		}
		if err := backfillSiteInviteWithdrawalsOn(tx, !preMigrated); err != nil {
			return err
		}
		if err := backfillCommissionCoverageCancellationsOn(tx, time.Now().Unix(), !preMigrated); err != nil {
			return err
		}
		return backfillAdtySiteMarketingPolicies(tx)
	}); err != nil {
		return err
	}
	if err := EnsureAdtySitePriceUniqueIndex(db); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(db, "v1_site_price_scope_and_migration_backfills", func(tx *gorm.DB) error {
		if err := BackfillAdtySitePriceScopes(tx); err != nil {
			return err
		}
		if err := BackfillAdtyUserSiteMigrationsFromInheritedSiteID(tx, time.Now().Unix()); err != nil {
			return err
		}
		return BackfillAdtyTeamSourceSiteID(tx)
	}); err != nil {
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
	for _, id := range setting.GetAutoGroups() {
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
	limits := map[string][2]int{}
	if err := adtyUnmarshalObject(setting.ModelRequestRateLimitGroup2JSONString(), &limits); err != nil {
		return nil, err
	}
	for id := range limits {
		add(id)
	}
	return groups, nil
}

func backfillAdtyLegacyBatchRegisterAnomalies(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(&AdtyAnomalyDisposition{}) {
		return nil
	}
	var legacy []AdtyAnomalyDisposition
	if err := db.Where("kind = ? AND site_id = 0 AND account_id = 0 AND team_id = 0", "batch_register").Find(&legacy).Error; err != nil {
		return err
	}
	for _, row := range legacy {
		siteID, siteErr := strconv.Atoi(strings.TrimSpace(row.Ref))
		if siteErr != nil || siteID <= 0 {
			continue
		}
		note := strings.TrimSpace(row.Note)
		if len(note) <= len("inviter ") || !strings.EqualFold(note[:len("inviter ")], "inviter ") {
			continue
		}
		inviterID, invErr := strconv.Atoi(strings.TrimSpace(note[len("inviter "):]))
		if invErr != nil || inviterID <= 0 {
			continue
		}
		updates := map[string]any{
			"site_id":    siteID,
			"account_id": inviterID,
			"ref":        fmt.Sprintf("site:%d:inviter:%d", siteID, inviterID),
		}
		if strings.TrimSpace(row.Evidence) == "" {
			updates["evidence"] = common.GetJsonString(map[string]any{
				"site_id":    siteID,
				"inviter_id": inviterID,
			})
		}
		if err := db.Model(&AdtyAnomalyDisposition{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}
