package model

import "gorm.io/gorm"

// All three kinds of writes use the primary database clock, including writes
// from an older API node whose model has none of the referral clock fields.
func ensureReferralClockSource(tx *gorm.DB) error {
	return tx.Exec(`CREATE OR REPLACE FUNCTION adty_referral_clock_us() RETURNS bigint
		LANGUAGE sql VOLATILE AS $$ SELECT (EXTRACT(EPOCH FROM clock_timestamp()) * 1000000)::bigint $$`).Error
}

func installReferralInsertClocks(tx *gorm.DB) error {
	if err := ensureReferralClockSource(tx); err != nil {
		return err
	}
	if err := tx.Exec(`CREATE OR REPLACE FUNCTION adty_stamp_referral_insert() RETURNS trigger
		LANGUAGE plpgsql AS $fn$
		BEGIN
			NEW.referral_clock_us := adty_referral_clock_us();
			IF TG_TABLE_NAME IN ('adty_teams', 'adty_team_members') THEN
				NEW.referral_cutoff_at := NEW.referral_clock_us / 1000000;
			END IF;
			RETURN NEW;
		END;
		$fn$`).Error; err != nil {
		return err
	}
	for _, table := range []string{"adty_teams", "adty_team_members"} {
		if err := tx.Exec("CREATE OR REPLACE TRIGGER adty_stamp_referral_insert BEFORE INSERT ON " + table +
			" FOR EACH ROW EXECUTE FUNCTION adty_stamp_referral_insert()").Error; err != nil {
			return err
		}
	}
	return tx.Exec(`CREATE OR REPLACE TRIGGER adty_stamp_referral_insert BEFORE INSERT ON adty_operating_principal_events
		FOR EACH ROW WHEN (NEW.event_type = 'consume') EXECUTE FUNCTION adty_stamp_referral_insert()`).Error
}

// EnsureTaskReferralFinalizationClock covers task polling, billing recovery and
// Midjourney, including mixed-version writers during a rolling upgrade.
func EnsureTaskReferralFinalizationClock(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := ensureReferralClockSource(tx); err != nil {
			return err
		}
		if err := tx.Exec(`CREATE OR REPLACE FUNCTION adty_task_referral_finalized() RETURNS trigger
			LANGUAGE plpgsql AS $fn$
			BEGIN
				IF NEW.status IS NULL OR NEW.status NOT IN ('SUCCESS','FAILURE') OR NEW.billing_pending OR NEW.billing_initial_pending
				   OR COALESCE(NEW.private_data->>'billing_review_reason','') <> '' THEN
					NEW.referral_finalized_at := 0;
					NEW.referral_clock_us := 0;
					RETURN NEW;
				END IF;
				IF TG_OP = 'UPDATE' AND OLD.status = NEW.status AND NOT OLD.billing_pending AND NOT OLD.billing_initial_pending
				   AND COALESCE(OLD.private_data->>'billing_review_reason','') = '' THEN
					-- Retain the previous accounting timestamp for pre-upgrade
					-- rows, even when this write also changes updated_at.
					NEW.referral_finalized_at := COALESCE(NULLIF(OLD.referral_finalized_at,0), OLD.updated_at);
					NEW.referral_clock_us := OLD.referral_clock_us;
					RETURN NEW;
				END IF;
				NEW.referral_clock_us := adty_referral_clock_us();
				NEW.referral_finalized_at := NEW.referral_clock_us / 1000000;
				RETURN NEW;
			END;
			$fn$`).Error; err != nil {
			return err
		}
		return tx.Exec(`CREATE OR REPLACE TRIGGER adty_task_referral_finalized
			BEFORE INSERT OR UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION adty_task_referral_finalized()`).Error
	})
}
