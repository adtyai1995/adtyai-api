package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 分站的自定义域名（任务 11.8）。只由 service/adty_cloudflare_saas.go 写。

// 自定义域名的状态。
const (
	AdtySiteDomainPending = "pending" // 已在 Cloudflare 建好，等站长加 CNAME、等证书
	AdtySiteDomainActive  = "active"  // status 和 ssl.status 都是 active，参与站点识别
	AdtySiteDomainFailed  = "failed"  // 72 小时还没通，站长可以重试
	AdtySiteDomainRemoved = "removed" // 已从 Cloudflare 和 Turnstile 删除，保留存档
)

// 大陆边缘证书状态（adty_site_domains.edge_cert_status 和 adty_edge_certs.status 共用）。
const (
	AdtyEdgeCertStatusWaitingDNS = "waiting_dns"
	AdtyEdgeCertStatusIssuing    = "issuing"
	AdtyEdgeCertStatusReady      = "ready"
	AdtyEdgeCertStatusFailed     = "failed"
)

// 自定义域名的用途。站长一个站绑两个域名：站点域名放页面，API 地址只放 /v1 这类调用。
const (
	// AdtySiteDomainRoleSite 是站点域名：放行所有页面和账号接口，客户在它上面浏览、登录、充值。
	AdtySiteDomainRoleSite = "site"
	// AdtySiteDomainRoleBaseURL 是 API 地址（页面上叫「API 地址」，和 Base URL 一个意思）：
	// 只放行受允许的 API 调用与探活路径，其余一律拒绝。
	AdtySiteDomainRoleBaseURL = "base_url"
)

// AdtySiteDomain 是站长绑定的一个自定义域名。主机名全局唯一（删除后行保留为 removed，
// 同一个主机名再加时复用这一行）。
type AdtySiteDomain struct {
	BoundBy             int                                    `json:"-" gorm:"default:0"`
	CloseAction         string                                 `json:"close_action,omitempty" gorm:"-"`
	CFCreateStartedAt   int64                                  `json:"-"`
	ManagedBy           string                                 `json:"managed_by" gorm:"type:varchar(16);default:owner;index"`
	DesiredState        string                                 `json:"desired_state" gorm:"type:varchar(20);default:serve;index"`
	AutomationState     string                                 `json:"automation_state" gorm:"type:varchar(32);default:'';index"`
	ProviderZone        string                                 `json:"-" gorm:"type:varchar(64)"`
	DNSRoot             string                                 `json:"-" gorm:"type:varchar(253)"`
	DNSTarget           string                                 `json:"-" gorm:"type:varchar(253)"`
	MainlandTarget      string                                 `json:"-" gorm:"type:varchar(253)"`
	DNSRecords          string                                 `json:"-" gorm:"type:text"`
	Generation          int64                                  `json:"-" gorm:"default:1"`
	LeaseToken          string                                 `json:"-" gorm:"type:varchar(64)"`
	LeaseUntil          int64                                  `json:"-" gorm:"default:0;index"`
	NextRunAt           int64                                  `json:"next_run_at" gorm:"default:0;index"`
	Attempts            int                                    `json:"attempts"`
	Id                  int                                    `json:"id"`
	SiteId              int                                    `json:"site_id" gorm:"index"`
	Hostname            string                                 `json:"hostname" gorm:"uniqueIndex;type:varchar(253)"`
	Role                string                                 `json:"role" gorm:"type:varchar(16);default:site;index"` // site=站点域名，base_url=API 地址
	OwnershipToken      string                                 `json:"-" gorm:"type:varchar(64)"`                       // TXT 归属令牌，跨站重用或孤立历史域名须验证通过后才在 Cloudflare 建主机名
	VerifiedSiteId      int                                    `json:"-" gorm:"default:0;index"`                        // 最近一次完成归属验证并激活的站点 ID，防悬挂 CNAME 跨站劫持
	RequireOwnershipTXT bool                                   `json:"-"`                                               // 本次绑定是否必须通过 TXT 归属验证（激活前不可靠删后重加绕过）
	CFHostnameId        string                                 `json:"cf_hostname_id" gorm:"type:varchar(64)"`
	Status              string                                 `json:"status" gorm:"type:varchar(16);index"`
	SSLStatus           string                                 `json:"ssl_status" gorm:"type:varchar(32)"`
	VerifyRecords       string                                 `json:"verify_records" gorm:"type:text"` // 给站长看的 DNS 记录（JSON 数组）
	TurnstileWidget     string                                 `json:"turnstile_widget" gorm:"type:varchar(64)"`
	LastError           string                                 `json:"last_error" gorm:"type:text"` // 最近一次 Cloudflare 报错，给站长和后台看
	EdgeACMEAlias       string                                 `json:"edge_acme_alias" gorm:"type:varchar(64);index"`
	EdgeCertStatus      string                                 `json:"edge_cert_status" gorm:"type:varchar(24);default:'';index"`
	EdgeCertError       string                                 `json:"edge_cert_error" gorm:"type:text"`
	EdgeCertNotAfter    int64                                  `json:"edge_cert_not_after" gorm:"default:0"`
	LastCheckedAt       int64                                  `json:"last_checked_at"`
	PendingSince        int64                                  `json:"pending_since" gorm:"default:0"` // 最近一次进入 pending 状态的起始时间，72 小时超时从这里算
	CloudResources      AdtyJSONSlice[AdtyDomainCloudResource] `json:"-" gorm:"column:cloud_resources"`
	CreatedAt           int64                                  `json:"created_at"`
	UpdatedAt           int64                                  `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtySiteDomain) TableName() string { return "adty_site_domains" }

// AdtyDomainCloudResource persists a successful create independently of the
// caller transaction, so rollback cannot erase the resource needed for cleanup.
// Stored inline inside adty_site_domains.cloud_resources.
type AdtyDomainCloudResource struct {
	Id         int    `json:"id"`
	DomainId   int    `json:"domain_id"`
	Generation string `json:"generation"`
	Zone       string `json:"zone"`
	Hostname   string `json:"hostname"`
	ResourceID string `json:"resource_id"`
	CreatedAt  int64  `json:"created_at"`
}

// AppendAdtyDomainCloudResource appends a cloud resource journal entry onto
// adty_site_domains.cloud_resources, deduplicating by ResourceID.
func AppendAdtyDomainCloudResource(db *gorm.DB, domainID int, res AdtyDomainCloudResource) error {
	if db == nil || domainID <= 0 || res.ResourceID == "" {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var dom AdtySiteDomain
		q := AdtyLockForUpdate(tx).Select("id", "cloud_resources").Where("id = ?", domainID).Limit(1).Find(&dom)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		for _, existing := range dom.CloudResources {
			if existing.ResourceID == res.ResourceID {
				return nil
			}
		}
		res.DomainId = domainID
		res.Id = len(dom.CloudResources) + 1
		if res.CreatedAt <= 0 {
			res.CreatedAt = common.GetTimestamp()
		}
		updated := append(AdtyJSONSlice[AdtyDomainCloudResource](nil), dom.CloudResources...)
		updated = append(updated, res)
		return tx.Model(&AdtySiteDomain{}).Where("id = ?", domainID).Update("cloud_resources", updated).Error
	})
}

// ClearAdtyDomainCloudResourcesTx clears all cloud resource journal entries on a domain.
func ClearAdtyDomainCloudResourcesTx(tx *gorm.DB, domainID int) error {
	if tx == nil || domainID <= 0 {
		return nil
	}
	return tx.Model(&AdtySiteDomain{}).Where("id = ?", domainID).
		Update("cloud_resources", AdtyJSONSlice[AdtyDomainCloudResource]{}).Error
}

// DeleteAdtyDomainCloudResourcesMatching removes journal entries matching generation and zone.
func DeleteAdtyDomainCloudResourcesMatching(db *gorm.DB, domainID int, generation, zone string) error {
	if db == nil || domainID <= 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var dom AdtySiteDomain
		q := AdtyLockForUpdate(tx).Select("id", "cloud_resources").Where("id = ?", domainID).Limit(1).Find(&dom)
		if q.Error != nil || q.RowsAffected == 0 || len(dom.CloudResources) == 0 {
			return q.Error
		}
		kept := make(AdtyJSONSlice[AdtyDomainCloudResource], 0, len(dom.CloudResources))
		for _, r := range dom.CloudResources {
			if r.Generation == generation && r.Zone == zone {
				continue
			}
			kept = append(kept, r)
		}
		return tx.Model(&AdtySiteDomain{}).Where("id = ?", domainID).Update("cloud_resources", kept).Error
	})
}
