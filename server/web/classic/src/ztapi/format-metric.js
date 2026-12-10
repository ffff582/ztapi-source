const decimal = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 10 });

export function formatMetric(value, unit = '') {
  if (
    (typeof value !== 'number' &&
      (typeof value !== 'string' || !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(value.trim()))) ||
    !Number.isFinite(Number(value))
  ) return '未核';

  const number = Number(value);
  const display = number !== 0 && Math.abs(number) < 1e-10
    ? number.toExponential()
    : decimal.format(number);
  return unit === '%' ? `${display}%` : [display, unit].filter(Boolean).join(' ');
}
