package types

const ZTAPISupplierAdmissionPricePolicy20261019 = "supplier_admission_20261019"
const ZTAPIXcloudPricePolicy20261114 = "xcloud_verified_20261114"
const ZTAPIXcloudPricePolicy20261128 = "xcloud_verified_20261128"
const ZTAPITokenQuotaGuardPolicyV1 = "xcloud_token_quota_guard_v1"
const ZTAPIOrderRoundingTokenQuotaGuardV1 = "token_quota_guard_v1"

func IsZTAPIXcloud20261128Policy(policy string) bool {
	return policy == ZTAPIXcloudPricePolicy20261128 || policy == ZTAPITokenQuotaGuardPolicyV1
}
