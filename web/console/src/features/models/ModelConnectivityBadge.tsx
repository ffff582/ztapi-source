import type { ModelConnectivityStatus } from '../../api/contracts';
import { useLocale } from '../../i18n/locale';
import './model-connectivity.css';

const labels = {
  green: { label: '正常', title: '近期调用连通正常' },
  red: { label: '异常', title: '当前线路熔断或异常中断' },
  gray: { label: '暂无样本', title: '线路就绪，近期暂无调用样本' },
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
