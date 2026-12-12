import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import PendingQueuePage from './PendingQueuePage.jsx';
import { adminRequest } from '../../auth/admin-session.js';

vi.mock('../../auth/admin-session.js', () => ({ adminRequest: vi.fn() }));

const row = { id: 10, created_at: 1797097200, username: 'qa-owner', internal: true, model: 'zt-model', channels: [2], http_status: [504], reserved_quota: 50000, tier: 'A', reason: 'zero_delivery', can_release: true, bill_count: 0, cash_micro_u: 0 };
const paid = { ...row, id: 11, xcloud: true, bill_count: 1, cash_micro_u: 14966, reason: 'xcloud_bill_present' };
const billable = { ...row, id: 12, tier: 'B', can_bill: true, can_release: false, reason: 'observed_usage' };
const queue = { total: 3, customers: 1, reserved_quota: 150000, tiers: { A: 2, B: 1, C: 0 }, matching: 3, page_size: 30, items: [row, paid, billable] };

beforeEach(() => {
  adminRequest.mockReset().mockResolvedValue(queue);
  if (!HTMLDialogElement.prototype.showModal) HTMLDialogElement.prototype.showModal = function showModal() { this.setAttribute('open', ''); };
});

it('uses the finance read projection, shows positive Xcloud debits, and hides actions for read-only staff', async () => {
  render(<PendingQueuePage />);
  expect(await screen.findByText('禁止免单')).toBeVisible();
  expect(screen.getAllByText('0.1 U')).toHaveLength(3);
  expect(screen.getAllByText('504 网关超时')).toHaveLength(3);
  expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
});

it('requires confirmation, never selects paid Xcloud release, and forbids mixed-tier batches', async () => {
  render(<PendingQueuePage canWrite />);
  expect(await screen.findByRole('checkbox', { name: '选择 #11' })).toBeDisabled();
  fireEvent.click(screen.getByRole('checkbox', { name: '选择 #10' }));
  expect(screen.getByRole('checkbox', { name: '选择 #12' })).toBeDisabled();
  fireEvent.click(screen.getByRole('button', { name: '无责释放退回客户（1 笔）' }));
  expect(adminRequest.mock.calls.filter(([req]) => req.method === 'POST')).toHaveLength(0);
  adminRequest.mockResolvedValueOnce({ items: [{ id: 10, status: 'released' }] });
  fireEvent.click(screen.getByRole('button', { name: '确认执行' }));
  await waitFor(() => expect(adminRequest).toHaveBeenCalledWith({ method: 'POST', url: '/api/admin/pending-reconciliation', data: { action: 'release', ids: [10] } }));
  expect(await screen.findByText('完成 1 笔；待同步缓存 0 笔；仍需复核 0 笔。')).toBeVisible();
});
