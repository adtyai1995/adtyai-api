package model

import (
	"strings"
	"time"

	"gorm.io/gorm"
)

// 大陆自建边缘节点的证书、ACME 账户和运行状态。
// 私钥统一用 SealAdtyPurposeSecret 加密后入库，所有字段不直接序列化私钥明文。

const (
	AdtyEdgeCertKindWildcard = "wildcard"
	AdtyEdgeCertKindMain     = "main"
	AdtyEdgeCertKindCustom   = "custom"

	AdtyEdgeACMEEnvProduction = "production"
	AdtyEdgeACMEEnvStaging    = "staging"

	AdtyEdgeStateKeyManifestPull = "last_manifest_pull"
	AdtyEdgeStateKeyDNSSync      = "dns_sync"
	AdtyEdgeStateKeyProbe        = "probe"
	AdtyEdgeStateKeyControlEpoch = "control_epoch"

	adtyStoreEdgeACMEPrefix  = AdtyStoreOptionPrefix + "edge_acme_account."
	adtyStoreEdgeStatePrefix = AdtyStoreOptionPrefix + "edge_state."
)

// AdtyEdgeCert 保存边缘节点用的一张 TLS 证书（平台泛域名、主站网站域名或站长网站域名）。
type AdtyEdgeCert struct {
	Id           int    `json:"id" gorm:"primaryKey"`
	CertName     string `json:"cert_name" gorm:"uniqueIndex:idx_adty_edge_cert_environment,priority:1;type:varchar(253);not null"`
	Kind         string `json:"kind" gorm:"type:varchar(16);not null;index"`
	DomainId     int    `json:"domain_id" gorm:"default:0;index"`
	AliasFQDN    string `json:"alias_fqdn" gorm:"type:varchar(253)"`
	Environment  string `json:"environment" gorm:"uniqueIndex:idx_adty_edge_cert_environment,priority:2;type:varchar(16);not null;default:'production'"`
	Status       string `json:"status" gorm:"type:varchar(24);not null;index"`
	CertPEM      string `json:"-" gorm:"type:text"`
	KeyEncrypted string `json:"-" gorm:"type:text"`
	NotBefore    int64  `json:"not_before" gorm:"default:0"`
	NotAfter     int64  `json:"not_after" gorm:"default:0;index"`
	LastError    string `json:"last_error" gorm:"type:text"`
	Attempts     int    `json:"attempts" gorm:"default:0"`
	NextRunAt    int64  `json:"next_run_at" gorm:"default:0;index"`
	LeaseToken   string `json:"-" gorm:"type:varchar(64)"`
	LeaseUntil   int64  `json:"-" gorm:"default:0;index"`
	LastIssuedAt int64  `json:"last_issued_at" gorm:"default:0"`
	CreatedAt    int64  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt    int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtyEdgeCert) TableName() string { return "adty_edge_certs" }

// AdtyEdgeACMEAccount 保存按环境隔离（production / staging）的 ACME 账户私钥（已加密）和 URI。
type AdtyEdgeACMEAccount struct {
	Id           int    `json:"id"`
	Environment  string `json:"environment"`
	AccountURI   string `json:"account_uri"`
	ContactEmail string `json:"contact_email,omitempty"`
	KeyEncrypted string `json:"-"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type adtyEdgeACMEAccountStored struct {
	Id           int    `json:"id"`
	Environment  string `json:"environment"`
	AccountURI   string `json:"account_uri"`
	ContactEmail string `json:"contact_email,omitempty"`
	KeyEncrypted string `json:"key_encrypted"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

func adtyEdgeACMEOptionKey(env string) string {
	return adtyStoreEdgeACMEPrefix + strings.TrimSpace(env)
}

func GetAdtyEdgeACMEAccount(db *gorm.DB, env string) (*AdtyEdgeACMEAccount, bool, error) {
	var stored adtyEdgeACMEAccountStored
	found, err := ReadOptionStoreJSON(db, adtyEdgeACMEOptionKey(env), &stored)
	if err != nil || !found {
		return nil, false, err
	}
	return &AdtyEdgeACMEAccount{
		Id:           stored.Id,
		Environment:  stored.Environment,
		AccountURI:   stored.AccountURI,
		ContactEmail: stored.ContactEmail,
		KeyEncrypted: stored.KeyEncrypted,
		CreatedAt:    stored.CreatedAt,
		UpdatedAt:    stored.UpdatedAt,
	}, true, nil
}

func InsertAdtyEdgeACMEAccountIfAbsent(db *gorm.DB, acct AdtyEdgeACMEAccount) (bool, error) {
	now := time.Now().Unix()
	if acct.CreatedAt == 0 {
		acct.CreatedAt = now
	}
	if acct.UpdatedAt == 0 {
		acct.UpdatedAt = now
	}
	if acct.Id == 0 {
		acct.Id = 1
	}
	return InsertOptionStoreJSONIfAbsent(db, adtyEdgeACMEOptionKey(acct.Environment), adtyEdgeACMEAccountStored{
		Id:           acct.Id,
		Environment:  acct.Environment,
		AccountURI:   acct.AccountURI,
		ContactEmail: strings.TrimSpace(acct.ContactEmail),
		KeyEncrypted: acct.KeyEncrypted,
		CreatedAt:    acct.CreatedAt,
		UpdatedAt:    acct.UpdatedAt,
	})
}

func UpdateAdtyEdgeACMEAccountURIIfEmpty(db *gorm.DB, env, accountURI string) error {
	conn := adtyStoreDB(db)
	return conn.Transaction(func(tx *gorm.DB) error {
		var stored adtyEdgeACMEAccountStored
		found, err := ReadOptionStoreJSONForUpdate(tx, adtyEdgeACMEOptionKey(env), &stored)
		if err != nil || !found {
			return err
		}
		if strings.TrimSpace(stored.AccountURI) != "" {
			return nil
		}
		stored.AccountURI = strings.TrimSpace(accountURI)
		stored.UpdatedAt = time.Now().Unix()
		return WriteOptionStoreJSON(tx, adtyEdgeACMEOptionKey(env), stored)
	})
}

func UpdateAdtyEdgeACMEAccountContact(db *gorm.DB, env, contactEmail string) error {
	conn := adtyStoreDB(db)
	return conn.Transaction(func(tx *gorm.DB) error {
		var stored adtyEdgeACMEAccountStored
		found, err := ReadOptionStoreJSONForUpdate(tx, adtyEdgeACMEOptionKey(env), &stored)
		if err != nil || !found {
			return err
		}
		stored.ContactEmail = strings.TrimSpace(contactEmail)
		stored.UpdatedAt = time.Now().Unix()
		return WriteOptionStoreJSON(tx, adtyEdgeACMEOptionKey(env), stored)
	})
}

// AdtyEdgeState 保存边缘节点的轻量运行状态（最近清单拉取、DNS 同步、源站探测结果）。
type AdtyEdgeState struct {
	StateKey  string `json:"state_key"`
	Value     string `json:"value"`
	UpdatedAt int64  `json:"updated_at"`
}

func AdtyEdgeStateOptionKey(stateKey string) string {
	return adtyStoreEdgeStatePrefix + strings.TrimSpace(stateKey)
}

func ReadAdtyEdgeStateRow(db *gorm.DB, stateKey string) (*AdtyEdgeState, bool, error) {
	var row AdtyEdgeState
	found, err := ReadOptionStoreJSON(db, AdtyEdgeStateOptionKey(stateKey), &row)
	if err != nil || !found {
		return nil, false, err
	}
	return &row, true, nil
}

func LockAdtyEdgeStateRow(tx *gorm.DB, stateKey string) (*AdtyEdgeState, bool, error) {
	var row AdtyEdgeState
	found, err := ReadOptionStoreJSONForUpdate(tx, AdtyEdgeStateOptionKey(stateKey), &row)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return &AdtyEdgeState{StateKey: strings.TrimSpace(stateKey)}, false, nil
	}
	return &row, true, nil
}

func WriteAdtyEdgeStateRow(db *gorm.DB, row AdtyEdgeState) error {
	row.StateKey = strings.TrimSpace(row.StateKey)
	return WriteOptionStoreJSON(db, AdtyEdgeStateOptionKey(row.StateKey), row)
}
