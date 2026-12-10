import { ScanEye } from 'lucide-react';
import { useLocale } from '../../i18n/locale';

export function ModelVisionBadge() {
  const { t } = useLocale();
  return <span className="market-chip market-chip--vision" title={t('支持图片输入')}>
    <ScanEye aria-hidden="true" size={13} />
    {t('视觉理解')}
  </span>;
}
