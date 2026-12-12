import type { PricingModel } from '../../api/contracts';
import { useLocale } from '../../i18n/locale';

export function OrderRoundingNote({ rule }: { rule: PricingModel['order_rounding'] }) {
  const { t } = useLocale();
  if (rule !== 'token_quota_guard_v1') return null;
  return <p>{t('每笔按用量汇总，以 0.000002 U 为一个结算单位。与四舍五入相比，最多多计一个单位；用量为零不收费。')}</p>;
}
