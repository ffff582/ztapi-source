import type { ModelConnectivityStatus } from '../../api/contracts';
import { useLocale } from '../../i18n/locale';
import './model-connectivity.css';

const labels = {
  green: { label: '正常', title: '24 小时内本模型实测连通正常' },
  standby: { label: '就绪', title: '所属通道活跃正常，本模型已验真待命' },
  yellow: { label: '波动', title: '近期存在调用异常波动' },
  red: { label: '异常', title: '当前线路熔断或异常中断' },
  gray: { label: '按需就绪', title: '通道在线正常，近期无调用样本时静默就绪' },
} as const;

export function ModelConnectivityBadge({ status = 'gray' }: { status?: ModelConnectivityStatus }) {
  const { t } = useLocale();
  const detail = labels[status];
  return (
    <span className={`model-connectivity model-connectivity--${status}`} role="img"
      title={t(detail.title)} aria-label={`${t(detail.label)}：${t(detail.title)}`}>
      <span className="model-connectivity__dot" aria-hidden="true" />
      {t(detail.label)}
    </span>
  );
}
