import { formatMetric, metricTitle } from './format-metric.js';

it.each([
  [0, 'U', '0 U'], [3, 'U', '3 U'], ['3.1', 'U', '3.1 U'],
  ['21.75', 'CNY', '21.75 CNY'], ['25', '%', '25%'], ['50', '%', '50%'],
  ['934.2276887972', 'U', '934.23 U'], ['-934.2276887972', 'CNY', '-934.23 CNY'],
  ['27.061124', '%', '27.06%'], ['53.158196', '%', '53.16%'],
  ['0.12345678', 'U', '0.1235 U'], ['-0.00001234567', 'U', '-0.00001235 U'],
  [23510, '', '23,510'], [null, 'U', '未核'], ['1,25', 'U', '未核'],
])('formats %s %s without changing the underlying value', (value, unit, expected) => {
  expect(formatMetric(value, unit)).toBe(expected);
});

it('keeps the API decimal string intact for hover, and omits unverified values', () => {
  expect(metricTitle('9007199254740993.123456789012', 'U')).toBe('9007199254740993.123456789012 U');
  expect(metricTitle('53.158196000000', '%')).toBe('53.158196000000%');
  expect(metricTitle(0, 'U')).toBe('0 U');
  expect(metricTitle(null, 'U')).toBeUndefined();
});
