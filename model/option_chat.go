package model

import (
	"context"
	"maps"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"gorm.io/gorm"
)

const SiteChatOptionKey = "adty_site_setting.chat"

var siteChatOptionKeys = []string{
	"adty_site_setting.chat_provider",
	"adty_site_setting.salesmartly_project",
	"adty_site_setting.tawk_property_id",
	"adty_site_setting.tawk_widget_id",
}

var siteChatOptionMutex sync.Mutex

// Read the same four effective values used under the write lock. A version
// conflict must be recoverable even before another API node reloads its cache.
func ReadSiteChatOptions() (map[string]string, error) {
	return readSiteChatOptions(DB, siteChatOptionKeys)
}

// ReadPublicSiteChatOptions reads the main hosts and chat fields in one SQL
// snapshot. Host keys are absent until saved and never enter SiteChatVersion.
func ReadPublicSiteChatOptions(ctx context.Context) (map[string]string, error) {
	keys := append([]string{
		"ServerAddress", "adty_site_setting.api_base_url",
		"adty_site_setting.support_email", "adty_site_setting.telegram_url", "adty_site_setting.support_hours",
	}, siteChatOptionKeys...)
	return readSiteChatOptions(DB.WithContext(ctx), keys)
}

func readSiteChatOptions(db *gorm.DB, keys []string) (map[string]string, error) {
	var rows []Option
	if err := db.Where(map[string]any{"key": keys}).Find(&rows).Error; err != nil {
		return nil, err
	}
	return siteChatFields(rows), nil
}

func siteChatFields(rows []Option) map[string]string {
	defaults := adty_setting.DefaultSiteSetting()
	before := map[string]string{
		"chat_provider": "", "salesmartly_project": "",
		"tawk_property_id": defaults.TawkPropertyID, "tawk_widget_id": defaults.TawkWidgetID,
	}
	for _, row := range rows {
		before[strings.TrimPrefix(row.Key, "adty_site_setting.")] = row.Value
	}
	return before
}

// UpdateSiteChatOptions serializes legacy Tawk edits with provider switches.
// The audit callback validates the merged SQL snapshot before anything commits.
func UpdateSiteChatOptions(changes map[string]string, prepare func(tx *gorm.DB, before, after map[string]string) (AuditLog, error)) error {
	siteChatOptionMutex.Lock()
	defer siteChatOptionMutex.Unlock()

	var after map[string]string
	err := DB.Transaction(func(tx *gorm.DB) error {
		// All writers lock the same provider row, even on a pre-provider site.
		if err := preLockOptionKeysTx(tx, []string{"adty_site_setting.chat_provider"}); err != nil {
			return err
		}
		rows, err := lockOptionRowsTx(tx, siteChatOptionKeys)
		if err != nil {
			return err
		}
		before := siteChatFields(rows)
		after = maps.Clone(before)
		values := make(map[string]string, len(changes))
		for field, value := range changes {
			if _, ok := before[field]; !ok {
				return common.NewMessage("Invalid parameters")
			}
			after[field] = value
			values["adty_site_setting."+field] = value
		}
		event, err := prepare(tx, before, after)
		if err != nil {
			return err
		}
		if err := SaveOptionsTx(tx, values); err != nil {
			return err
		}
		return AppendAuditIntentTx(tx, event)
	})
	if err != nil {
		return err
	}
	if err := applySiteChatOptions(after); err != nil {
		return err
	}
	publishOptionsReload()
	return nil
}

// Publish the entire provider switch to the local configuration in one step.
func applySiteChatOptions(fields map[string]string) error {
	if len(fields) == 0 {
		return nil
	}
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	if err := config.UpdateConfigFromMapLocked(config.GlobalConfig.Get("adty_site_setting"), fields); err != nil {
		return err
	}
	for field, value := range fields {
		common.OptionMap["adty_site_setting."+field] = value
	}
	return nil
}
