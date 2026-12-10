const decimal = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 10 });
const compact = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 });
const smallMoney = new Intl.NumberFormat('zh-CN', { maximumSignificantDigits: 4 });

const validMetric = (value) => (typeof value === 'number' ||
  (typeof value === 'string' && /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(value.trim()))) &&
  Number.isFinite(Number(value));

const withUnit = (text, unit) => unit === '%' ? `${text}%` : [text, unit].filter(Boolean).join(' ');

export function formatMetric(value, unit = '', showUnit = true) {
  if (!validMetric(value)) return '未核';
  const number = Number(value);
  const absolute = Math.abs(number);
  const monetary = unit === 'U' || unit === 'CNY';
  const display = unit === '%' ? compact.format(number)
    : monetary ? (absolute > 0 && absolute < 1 ? smallMoney : compact).format(number)
    : absolute > 0 && absolute < 1e-10 ? number.toExponential() : decimal.format(number);
  return withUnit(display === '-0' ? '0' : display, showUnit ? unit : '');
}

export function metricTitle(value, unit = '') {
  return validMetric(value) ? withUnit(String(value).trim(), unit) : undefined;
}
