package i18n

// 二开的后端提示键（执行层决定 13）：中转接口报错、邮件和通知用。
// 译文在 locales/adty.<语言>.yaml；上游的 keys.go 和三个 yaml 不动。
const (
	MsgAdtyAPIKeySiteMismatch     = "adty.api_key.site_mismatch"
	MsgAdtyRelayHostDisallowed    = "adty.relay.host_disallowed"
	MsgAdtyEpayMaintenanceSubject = "adty.epay.maintenance_subject"
	MsgAdtyEpayMaintenanceBody    = "adty.epay.maintenance_body"

	MsgAdtyLimitRPM         = "adty.limit.rpm"
	MsgAdtyLimitTPM         = "adty.limit.tpm"
	MsgAdtyLimitConcurrency = "adty.limit.concurrency"
	MsgAdtyLimitUnavailable = "adty.limit.unavailable"
)
