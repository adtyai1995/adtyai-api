package model

const (
	AdtyStaffBalanceIncrease = "increase"
	AdtyStaffBalanceDecrease = "decrease"
	AdtyStaffBalancePending  = "pending"
	AdtyStaffBalanceApproved = "approved"
	AdtyStaffBalanceRejected = "rejected"

	AdtyStaffFundingSourceAuto     = "auto"
	AdtyStaffFundingSourceEarnings = "site_earnings"
	AdtyStaffFundingSourceMargin   = "site_margin"
	AdtyStaffFundingSourcePlatform = "platform"

	AdtyStaffRecoverySourcePrincipalBatch = "principal_batch"
	AdtyStaffRecoverySourceBonusBatch     = "bonus_batch"
	AdtyStaffRecoverySourceFIFO           = "fifo_batches"
)
