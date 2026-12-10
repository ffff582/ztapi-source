import React from 'react';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import AdminApp from '../../AdminApp.jsx';
import { adminRequest, clearAdminSession, setAdminSession } from '../../auth/admin-session.js';

vi.mock('../../auth/admin-session.js', async (importOriginal) => ({
  ...await importOriginal(),
  adminRequest: vi.fn(),
}));

function useRole(role, path = '/finance/overview') {
  window.history.pushState({}, '', path);
  setAdminSession({ access_token: 'fixture', expires_in: 3600, user: { id: 1, username: 'operator', role } });
}

beforeEach(() => {
  vi.resetAllMocks();
  useRole(100);
});

afterEach(() => {
  cleanup();
  clearAdminSession();
});

it('reads all-period operating figures and distinguishes unverified from zero', async () => {
  adminRequest.mockImplementation(async ({ url }) => {
    if (url !== '/api/admin/operating-pnl?period=all') return null;
    return {
      currency: 'U',
      totals: { cash_in_u: 25, paid_earned_u: 18, supplier_actual_cost_u: null,
        quoted_cost_u: 0, gross_u: null, gross_margin_pct: null, cny_per_u: '7.25' },
      daily_series: [{ date: '2026-12-09', paid_earned_u: 18 }],
      by_model: [{ model: 'example-model', gross_u: null }],
      by_channel: null,
      coverage: null,
    };
  });
  render(<AdminApp />);
  const totals = await screen.findByRole('region', { name: '经营总表' });
  expect(within(totals).getByText('25 U')).toBeVisible();
  expect(within(totals).getByText('0 U')).toBeVisible();
  expect(within(totals).getAllByText('未核').length).toBeGreaterThan(1);
  expect(within(totals).getByText('7.25 CNY/U')).toBeVisible();
  expect(screen.getByText('2026-12-09')).toBeVisible();
  expect(screen.getByText('example-model')).toBeVisible();
  expect(screen.getByRole('region', { name: '按渠道' })).toHaveTextContent('未核');
});

it('reports a failed read without falling back to a financial snapshot or zero', async () => {
  adminRequest.mockImplementation(async ({ url }) => {
    if (url === '/api/admin/operating-pnl?period=all') throw new Error('unavailable');
    return null;
  });
  render(<AdminApp />);
  expect(await screen.findByRole('alert')).toHaveTextContent('经营盈亏加载失败');
  expect(screen.queryByRole('region', { name: '经营总表' })).toBeNull();
  expect(adminRequest.mock.calls.some(([request]) => request.url.includes('/finance-reporting/'))).toBe(false);
  fireEvent.click(screen.getByRole('button', { name: '刷新经营盈亏' }));
  expect(adminRequest.mock.calls.filter(([request]) => request.url.includes('/operating-pnl'))).toHaveLength(2);
});

it('separates supplier balance, cash conversion, runway and quote-only totals without showing finance write controls', async () => {
  useRole(3);
  adminRequest.mockImplementation(async ({ url }) => url.includes('/operating-pnl') ? {
    currency: 'U',
    totals: { quoted_contribution_u: '3.1', supplier_sample_cost_u: '1.1', gross_cny: null },
    supplier_balances: [
      { supplier: 'yunxin', currency: 'CNY', balance: '720', observed_at: '2026-12-10T03:00:00Z',
        cash_balance_u: '100', estimated_days: '2.5' },
      { supplier: 'xcloud', currency: 'credits', balance: '135', cash_balance_u: null, estimated_days: null },
    ],
    coverage: { xcloud_cash_factor: null, supplier_balance_fresh: false },
  } : undefined);
  render(<AdminApp />);
  const table = within(await screen.findByRole('region', { name: '供应商余额水位' }));
  expect(table.getByText('720 CNY')).toBeVisible();
  expect(table.getByText('100 U')).toBeVisible();
  expect(table.getByText('2.5 天')).toBeVisible();
  expect(table.getAllByText('未核')).toHaveLength(3);
  expect(screen.getByText('3.1 U')).toBeVisible();
  expect(screen.getByText('1.1 U')).toBeVisible();
  expect(screen.queryByRole('button', { name: '编辑 Xcloud 折算系数' })).toBeNull();
});

it.each([['0.35', '0.35'], [null, '']])('sends the authoritative expected factor %s and re-reads the report', async (before, expected) => {
  let factor = before;
  adminRequest.mockImplementation(async ({ url, method }) => {
    if (method === 'PUT') {
      factor = '0.46';
      return { xcloud_cash_factor: factor };
    }
    if (url.includes('/operating-pnl')) return { currency: 'U', totals: {}, coverage: { xcloud_cash_factor: factor } };
  });
  render(<AdminApp />);
  fireEvent.click(await screen.findByRole('button', { name: '编辑 Xcloud 折算系数' }));
  fireEvent.change(screen.getByLabelText('Xcloud 现金折算系数'), { target: { value: '0.46' } });
  fireEvent.click(screen.getByRole('button', { name: '保存折算系数' }));
  expect(await screen.findByText('0.46')).toBeVisible();
  expect(adminRequest).toHaveBeenCalledWith(expect.objectContaining({
    method: 'PUT', url: '/api/admin/operating-pnl/xcloud-factor',
    body: JSON.stringify({ value: '0.46', expected_value: expected }),
  }));
});

it('fails closed after a concurrent factor change and does not auto-retry the write', async () => {
  adminRequest.mockImplementation(async ({ url, method }) => {
    if (method === 'PUT') throw Object.assign(new Error('conflict'), { status: 409 });
    if (url.includes('/operating-pnl')) return { currency: 'U', totals: {}, coverage: { xcloud_cash_factor: '0.35' } };
  });
  render(<AdminApp />);
  fireEvent.click(await screen.findByRole('button', { name: '编辑 Xcloud 折算系数' }));
  fireEvent.change(screen.getByLabelText('Xcloud 现金折算系数'), { target: { value: '0.46' } });
  fireEvent.click(screen.getByRole('button', { name: '保存折算系数' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('系数已变更');
  expect(screen.getByRole('button', { name: '保存折算系数' })).toBeDisabled();
  expect(adminRequest.mock.calls.filter(([request]) => request.method === 'PUT')).toHaveLength(1);
});

it('does not fetch financial evidence or link support into finance from overview', async () => {
  useRole(2, '/overview');
  adminRequest.mockImplementation(async ({ url }) => url.startsWith('/api/admin/overview?')
    ? { requests: { total: 0, success: 0, failure: 0 } } : null);
  render(<AdminApp />);
  await screen.findByText('所选范围内暂无运营记录。');
  expect(screen.queryByRole('link', { name: '查看经营总表' })).toBeNull();
  expect(screen.queryByRole('link', { name: '财务与毛利' })).toBeNull();
  expect(adminRequest.mock.calls.some(([request]) => request.url.includes('/operating-pnl'))).toBe(false);
});
