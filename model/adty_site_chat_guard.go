package model

import "gorm.io/gorm"

// Pre-provider binaries reserialize the entire brand without the new fields.
// Reject that transaction (including any accompanying edits and audit) rather
// than silently re-enable a retained Tawk pair. Legacy sites remain editable.
func ensureSiteChatBrandGuard(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`CREATE OR REPLACE FUNCTION adty_site_chat_brand_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
		BEGIN
			IF OLD.brand IS JSON OBJECT AND NEW.brand IS DISTINCT FROM OLD.brand THEN
				IF (COALESCE(OLD.brand::json->>'chat_provider', '') <> '' AND
					COALESCE(NEW.brand::json->>'chat_provider', '') = '') OR
					(COALESCE(OLD.brand::json->>'salesmartly_project', '') <> '' AND
					NEW.brand::json->>'salesmartly_project' IS NULL) THEN
					RAISE EXCEPTION 'Cannot remove live chat settings with a legacy brand writer' USING ERRCODE = '23514';
				END IF;
			END IF;
			RETURN NEW;
		END; $fn$`).Error; err != nil {
			return err
		}
		return tx.Exec(`CREATE OR REPLACE TRIGGER adty_site_chat_brand_guard BEFORE UPDATE OF brand ON adty_sites
			FOR EACH ROW EXECUTE FUNCTION adty_site_chat_brand_guard()`).Error
	})
}
