import React, { useEffect, useRef, useState } from 'react';
import { ChevronLeft, ChevronRight, RefreshCw } from 'lucide-react';
import { adminRequest } from '../../auth/admin-session.js';
import { formatU, useQuotaPerUnit } from '../../quota.jsx';
import './pending-queue.css';

const endpoint = '/api/admin/pending-reconciliation';
const tiers = { A: '故障待释放', B: '凭证可确收', C: '保留待裁定' };
const actions = { release: '无责释放退回客户', bill: '按观测正式确收' };
const reasons = {
  evidence_missing: '缺少可核实回执', zero_delivery: '确认未写出响应内容',
  multiple_attempts: '多次上游尝试，须核对重复扣费', client_disconnected: '客户端中途断连',
  xcloud_bill_present: '已存在侧车账单，禁止免单', xcloud_zero_charge_unverified: '缺少逐笔零扣费证明',
  finalization_intent: '已有结算任务，等待入账', observed_usage: '原始用量可核算',
  ambiguous_usage: '用量分桶不完整或不一致', frozen_price_missing: '冻结价格无法核定',
};
const httpStatus = { 0: '未收到响应头', 408: '请求超时', 500: '上游错误', 502: '网关异常', 503: '服务不可用', 504: '网关超时', 524: '源站响应超时' };
const timeLabel = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium', timeZone: 'Asia/Shanghai', hour12: false });
const availableAction = (row) => row.tier === 'A' && row.can_release && !row.bill_count && !row.cash_micro_u
  ? 'release' : row.tier === 'B' && row.can_bill ? 'bill' : null;

export default function PendingQueuePage({ canWrite = false }) {
  const perUnit = useQuotaPerUnit();
  const [tier, setTier] = useState('');
  const [page, setPage] = useState(1);
  const [revision, refresh] = useState(0);
  const [load, setLoad] = useState({ status: 'loading', data: null });
  const [selected, setSelected] = useState([]);
  const [decision, setDecision] = useState(null);
  const [result, setResult] = useState('');
  const [busy, setBusy] = useState(false);
  const dialog = useRef(null);

  useEffect(() => {
    let active = true;
    setLoad((last) => ({ ...last, status: 'loading' }));
    setSelected([]);
    adminRequest({ url: `${endpoint}?${new URLSearchParams({ page, tier })}` })
      .then((data) => { if (active) setLoad({ status: 'ready', data }); })
      .catch(() => { if (active) setLoad({ status: 'error', data: null }); });
    return () => { active = false; };
  }, [page, tier, revision]);

  useEffect(() => {
    if (decision && !dialog.current?.open) dialog.current?.showModal?.();
  }, [decision]);

  const data = load.data;
  const rows = load.status === 'ready' ? data?.items || [] : [];
  const selectedRows = rows.filter((row) => selected.includes(row.id) && availableAction(row));
  const selectionType = selectedRows.length ? availableAction(selectedRows[0]) : null;

  async function apply() {
    if (!canWrite || !decision || busy) return;
    setBusy(true);
    try {
      const value = await adminRequest({ method: 'POST', url: endpoint, data: decision });
      const entries = value?.items || [];
      const done = entries.filter(({ status }) => status === 'released' || status === 'settled').length;
      const cache = entries.filter(({ status }) => status === 'cache_pending').length;
      const review = decision.ids.length - done - cache;
      setResult(`完成 ${done} 笔；待同步缓存 ${cache} 笔；仍需复核 ${review} 笔。`);
    } catch {
      setResult('未取得操作回执。请刷新核对实际状态，不要重复提交。');
    } finally {
      setBusy(false);
      setDecision(null);
      refresh((n) => n + 1);
    }
  }

  return <section className='ztapi-admin-page ztapi-pending-queue' aria-labelledby='pending-title'>
    <header className='v3-panel-head'><h1 id='pending-title'>待核对挂单队列</h1>
      <button type='button' className='v3-btn' title='刷新' aria-label='刷新待核对账单' disabled={busy || load.status === 'loading'} onClick={() => refresh((n) => n + 1)}><RefreshCw size={16} /></button>
    </header>
    <dl className='v3-glass ztapi-pending-summary'>
      <div><dt>待核账单</dt><dd>{data?.total ?? '-'}</dd></div><div><dt>冻结总额</dt><dd>{data ? formatU(data.reserved_quota, perUnit) : '-'}</dd></div><div><dt>受影响客户</dt><dd>{data?.customers ?? '-'}</dd></div>
    </dl>
    <div className='ztapi-pending-filters' role='group' aria-label='核销档位'>
      {['', 'A', 'B', 'C'].map((value) => <button type='button' key={value} className={`v3-btn${value === tier ? ' v3-primary' : ''}`} aria-pressed={value === tier} disabled={busy} onClick={() => { setTier(value); setPage(1); }}>
        {value ? `${value} 档：${tiers[value]}` : '全部'}{value && data ? `（${data.tiers?.[value] ?? 0}）` : ''}
      </button>)}
      {canWrite && selectionType && <button type='button' className='v3-btn v3-primary' disabled={busy} onClick={() => setDecision({ action: selectionType, ids: selectedRows.map((row) => row.id) })}>{actions[selectionType]}（{selectedRows.length} 笔）</button>}
    </div>
    {load.status === 'loading' && <p role='status'>正在核对待处理账单…</p>}
    {load.status === 'error' && <p role='alert'>队列未能加载，请刷新重试。</p>}
    {result && <p role='status'>{result}</p>}
    {data?.classification_truncated && <p role='status'>待核总额为全站汇总；档位筛选仅覆盖最新 1,024 笔。</p>}
    <div className='ztapi-ops-table-wrap v3-glass'>
      <table className='ztapi-ops-table' aria-label='挂单明细'>
        <thead><tr>{canWrite && <th scope='col'>选择</th>}<th scope='col'>结算 / 北京时间</th><th scope='col'>客户</th><th scope='col'>模型 / 通道</th><th scope='col'>请求结果</th><th scope='col'>冻结（U）</th><th scope='col'>上游账单</th><th scope='col'>处理状态</th></tr></thead>
        <tbody>{rows.map((row) => {
          const action = availableAction(row);
          const paid = row.bill_count > 0 || row.cash_micro_u > 0;
          const id = `#${row.id}`;
          return <tr key={row.id}>
            {canWrite && <td><input type='checkbox' aria-label={`选择 ${id}`} checked={selected.includes(row.id)} disabled={busy || !action || (selectionType && selectionType !== action) || (selected.length >= 20 && !selected.includes(row.id))} onChange={(e) => setSelected((ids) => e.target.checked ? [...ids, row.id] : ids.filter((value) => value !== row.id))} /></td>}
            <td><strong>{id}</strong><small>{timeLabel.format(row.created_at * 1000)}</small></td>
            <td>{row.username || `账号 ${row.user_id}`}<small>{row.internal ? '内部测试' : '客户'}</small></td><td>{row.model}<small>{row.channels?.map((ch) => `#${ch}`).join(' / ') || '无已知通道'}</small></td>
            <td>{row.http_status?.map((code) => `${code || ''} ${httpStatus[code] || 'HTTP'}`.trim()).join(' / ') || '无状态'}<small>{row.write_state === 'disconnected' ? '客户端中途断连' : ['response.failed', 'error', 'failed'].includes(row.terminal) ? 'SSE 报错未完成' : row.write_state === 'complete' ? '写入完成' : ''}</small></td>
            <td>{formatU(row.reserved_quota, perUnit)}</td>
            <td>{paid ? <strong className='ztapi-pending-paid'>禁止免单<small>{row.bill_count} 笔 / {(row.cash_micro_u / 1e6).toFixed(6)} U</small></strong> : row.xcloud ? '未核实零扣费' : '不适用'}</td>
            <td><strong>{row.tier} 档</strong><small>{reasons[row.reason] || '需复核'}</small>
              {!action && row.tier === 'A' && row.ready_at > 0 && <small>观察至 {timeLabel.format(row.ready_at * 1000)}</small>}
              {canWrite && action && <button type='button' className='v3-btn' disabled={busy} onClick={() => setDecision({ action, ids: [row.id] })}>{actions[action]}</button>}
            </td>
          </tr>;
        })}</tbody>
      </table>
      {load.status === 'ready' && !rows.length && <p>当前没有符合筛选的挂单。</p>}
    </div>
    <nav className='ztapi-pending-filters' aria-label='挂单分页'>
      <button type='button' className='v3-btn' aria-label='上一页' disabled={page <= 1 || busy} onClick={() => setPage((n) => n - 1)}><ChevronLeft size={16} /></button>
      <span>第 {page} 页</span>
      <button type='button' className='v3-btn' aria-label='下一页' disabled={!data || page * data.page_size >= data.matching || busy} onClick={() => setPage((n) => n + 1)}><ChevronRight size={16} /></button>
    </nav>
    {decision && <dialog className='v3-glass ztapi-pending-dialog' ref={dialog} aria-labelledby='pending-confirm' onCancel={(e) => { e.preventDefault(); if (!busy) setDecision(null); }}>
      <h2 id='pending-confirm'>确认{actions[decision.action]}</h2><p>{decision.ids.length} 笔账单：{decision.ids.map((id) => `#${id}`).join('、')}</p>
      <div className='ztapi-pending-filters'><button type='button' className='v3-btn' disabled={busy} onClick={() => setDecision(null)}>取消</button><button type='button' className='v3-btn v3-primary' disabled={busy} onClick={apply}>{busy ? '正在提交…' : '确认执行'}</button></div>
    </dialog>}
  </section>;
}
