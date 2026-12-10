import React, { useEffect, useState } from 'react';
import { Pencil, RefreshCw } from 'lucide-react';
import { Link } from 'react-router-dom';
import { adminRequest } from '../../auth/admin-session.js';
import { formatMetric } from '../../format-metric.js';
import SupplierBalanceEditor from './supplier-balance-editor.jsx';

const metrics = {
  cash_in_u: '现金流入',
  online_cash_in_u: '线上实收',
  offline_cash_in_u: '线下实收',
  paid_earned_u: '已确认实收收入',
  paid_wallet_liability_u: '付费钱包负债',
  paid_reserved_u: '付费预扣',
  quoted_cost_u: '报价采购成本',
  quoted_contribution_u: '报价口径毛利',
  quoted_gross_margin_pct: '报价毛利率',
  supplier_sample_cost_u: '供应商实扣样本成本',
  supplier_actual_cost_u: '供应商实际成本',
  gross_u: '已核毛利',
  gross_cny: '已核毛利（人民币）',
  gross_margin_pct: '已核毛利率',
  internal_cost_u: '内部测试成本',
  identified_gift_cost_u: '已识别赠送成本',
  referral_cost_u: '返利成本',
  cny_per_u: '人民币折算汇率',
};

const summaryFields = ['paid_earned_u', 'quoted_cost_u', 'quoted_contribution_u', 'quoted_gross_margin_pct'];
const breakdownFields = summaryFields;
const detailFields = Object.keys(metrics).filter((key) => !summaryFields.includes(key));
const periods = [['today', '今日'], ['yesterday', '昨日'], ['7d', '近 7 天'], ['mtd', '本月至今'], ['all', '全历史']];
const coverageFields = {
  cost_basis: '成本证据口径',
  full_supplier_actual: '实扣完整覆盖',
  ledger_discontinuities: '账本断点',
  unrecognized_paid_basis_u: '未确认付费资金',
  excluded_internal_cash_u: '已排除内部资金',
  xcloud_cash_factor: 'Xcloud 现金折算系数',
  supplier_balance_fresh: '供应商余额已更新',
};
const measure = (value, field) => formatMetric(value,
  field.endsWith('_pct') ? '%' : field === 'cny_per_u' ? 'CNY/U' : field === 'gross_cny' ? 'CNY' : 'U',
);

const observedTime = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', dateStyle: 'short', timeStyle: 'short',
});
const supplierNames = { yunxin: '云信', xcloud: 'Xcloud' };
const currencyLabels = { CNY_POINT: '积分', USD_CREDIT: '名义美元' };
const beijingDate = new Intl.DateTimeFormat('en-CA', {
  timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
});

function operatingURL(period) {
  const url = '/api/admin/operating-pnl';
  if (period === 'all') return `${url}?period=all`;
  const p = Object.fromEntries(beijingDate.formatToParts(new Date()).map(({ type, value }) => [type, Number(value)]));
  const day = (d) => new Date(Date.UTC(p.year, p.month - 1, d)).toISOString().slice(0, 10);
  const from = day(period === 'mtd' ? 1 : p.day - (period === '7d' ? 6 : period === 'yesterday' ? 1 : 0));
  return `${url}?from=${from}&to=${day(p.day - (period === 'yesterday' ? 1 : 0))}`;
}

function SupplierWatermarks({ rows, fresh, editor }) {
  return (
    <section className='ztapi-pnl-section' aria-label='供应商余额水位'>
      <div className='ztapi-pnl-section-heading'>
        <h2>供应商余额水位</h2>
        {editor}
      </div>
      {Array.isArray(rows) && rows.length ? (
        <div className='ztapi-ops-table-wrap ztapi-pnl-table' tabIndex={0} role='group' aria-label='供应商余额明细'>
          <table className='ztapi-ops-table'>
            <thead>
              <tr>
                <th scope='col'>供应商</th>
                <th scope='col'>原币余额</th>
                <th scope='col'>折算现金</th>
                <th scope='col'>预计可用</th>
                <th scope='col'>观测时间（北京时间）</th>
              </tr>
            </thead>
            <tbody>
              {rows.filter(Boolean).map((row, index) => {
                const observedAt = typeof row.observed_at === 'number'
                  ? new Date(row.observed_at * 1000)
                  : new Date(row.observed_at || '');
                return (
                  <tr key={`${row.supplier}:${index}`}>
                    <th scope='row'>{supplierNames[row.supplier] ?? row.supplier ?? '未核'}</th>
                    <td>{row.currency ? formatMetric(row.balance, currencyLabels[row.currency] ?? row.currency) : '未核'}</td>
                    <td>{formatMetric(row.cash_balance_u, 'U')}</td>
                    <td><span>{formatMetric(row.estimated_days, '天')}</span>
                      {row.runway_basis === 'quote_7_closed_days' ? <small className='ztapi-pnl-subvalue'>
                        近 7 完整日 · {row.daily_quote_u == null ? '缺报价成本' : `${formatMetric(row.daily_quote_u, 'U')}/天`}
                        {row.settled_count > 0 ? ` · 覆盖 ${row.quoted_count ?? 0}/${row.settled_count}` : ''}
                      </small> : null}
                    </td>
                    <td>{Number.isFinite(observedAt.getTime()) ? observedTime.format(observedAt) : '未核'}
                      {row.source === 'manual' ? <small className='ztapi-pnl-subvalue'>人工登记{row.stale ? ' · 已超过 24 小时' : ''}</small> : null}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : <p className='ztapi-pnl-muted'>暂无余额快照</p>}
      {fresh === false && rows?.length ? <p className='ztapi-pnl-muted'>部分余额缺失或已过期</p> : null}
    </section>
  );
}

const validFactor = (value) => /^\d*(?:\.\d{1,12})?$/.test(value) &&
  value.length <= 24 && Number(value) > 0 && Number(value) <= 2;

function XcloudFactorEditor({ current, onSaved, onSaving, saving }) {
  const [draft, setDraft] = useState(null);
  const [error, setError] = useState('');
  const [conflict, setConflict] = useState(false);
  const expected = current === null ? '' : String(current);
  const value = draft?.trim() ?? '';
  const submittable = validFactor(value) && value !== expected && !conflict && !saving;

  if (current !== null && !validFactor(expected)) return null;

  const save = async (event) => {
    event.preventDefault();
    if (!submittable) return;
    onSaving(true);
    setError('');
    try {
      await adminRequest({
        method: 'PUT',
        url: '/api/admin/operating-pnl/xcloud-factor',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ value, expected_value: expected }),
      });
      onSaved();
    } catch (error) {
      const stale = error?.status === 409;
      setConflict(stale);
      setError(stale ? '系数已变更，请刷新经营盈亏后重新编辑。' : '折算系数保存失败，请刷新后核对当前值。');
    } finally {
      onSaving(false);
    }
  };

  if (draft === null) {
    return <button type='button' className='ztapi-user-secondary-button' onClick={() => setDraft(expected)}>
      <Pencil size={14} aria-hidden='true' />编辑 Xcloud 折算系数
    </button>;
  }
  return (
    <form className='ztapi-pnl-factor ztapi-user-inline-form' onSubmit={save}>
      <label>
        <span>Xcloud 现金折算系数</span>
        <input inputMode='decimal' required maxLength={24} value={draft} disabled={saving || conflict}
          onChange={(event) => setDraft(event.target.value)} />
      </label>
      <p className='ztapi-pnl-muted'>现金 U / 原币单位，范围大于 0 且不超过 2，最多 12 位小数。</p>
      {error ? <p role='alert'>{error}</p> : null}
      <div>
        <button type='button' className='ztapi-user-secondary-button' disabled={saving || conflict} onClick={() => {
          setDraft(null);
          setError('');
        }}>取消</button>
        <button type='submit' className='ztapi-user-primary-button' disabled={!submittable}>
          {saving ? '正在保存...' : '保存折算系数'}
        </button>
      </div>
    </form>
  );
}

function MetricValue({ row, field }) {
  if (field === 'quoted_contribution_u') return <>
    <span>{row?.[field] == null ? '无可用报价' : measure(row[field], field)}</span>
    {row?.quoted_contribution_cny != null ? (
      <small className='ztapi-pnl-subvalue'>≈ ¥{formatMetric(row.quoted_contribution_cny)}</small>
    ) : null}
  </>;
  if (field === 'quoted_gross_margin_pct') return <>
    <span>{row?.[field] == null ? '不适用' : measure(row[field], field)}</span>
    {row?.settled_count > 0 && row.quoted_coverage_pct != null ? (
      <small className='ztapi-pnl-subvalue'>报价覆盖 {row.quoted_count}/{row.settled_count}（{formatMetric(row.quoted_coverage_pct, '%')}）</small>
    ) : null}
  </>;
  if (field === 'quoted_cost_u' && row?.[field] == null) return '无可用报价';
  return measure(row?.[field], field);
}

function MetricGrid({ totals, fields }) {
  return (
    <dl className='ztapi-pnl-metrics'>
      {fields.map((field) => (
        <div key={field}>
          <dt>{metrics[field]}</dt>
          <dd><MetricValue row={totals} field={field} /></dd>
        </div>
      ))}
    </dl>
  );
}

function Breakdown({ title, dimension, rows, label, fields = breakdownFields }) {
  return (
    <section className='ztapi-pnl-section' aria-label={title}>
      <h2>{title}</h2>
      {!Array.isArray(rows) ? <p className='ztapi-pnl-muted'>未核</p> : !rows.length ? (
        <p className='ztapi-pnl-muted'>暂无记录</p>
      ) : (
        <div className='ztapi-ops-table-wrap ztapi-pnl-table' tabIndex={0} role='group' aria-label={`${title}明细`}>
          <table className='ztapi-ops-table'>
            <thead>
              <tr>
                <th scope='col'>{dimension}</th>
                {fields.map((field) => <th scope='col' key={field}>{metrics[field]}</th>)}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, index) => {
                const heading = row && label(row);
                return (
                  <tr key={`${heading}:${index}`}>
                    <th scope='row'>{heading ?? '未核'}</th>
                    {fields.map((field) => (
                      <td key={field}><MetricValue row={row?.totals ?? row} field={field} /></td>
                    ))}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function Coverage({ value }) {
  const entries = Object.entries(coverageFields).filter(([key]) => value && Object.hasOwn(value, key));
  const show = (key) => {
    const item = value[key];
    if (key === 'cost_basis') {
      return item === 'partial_quote_and_independent_supplier_sample' ? '部分报价及独立实扣样本' : item || '未核';
    }
    if (typeof item === 'boolean') return item ? '是' : '否';
    return formatMetric(item, key.endsWith('_u') ? 'U' : '');
  };
  return (
    <section className='ztapi-pnl-section' aria-label='核验覆盖'>
      <h2>核验覆盖</h2>
      {entries.length ? (
        <dl className='ztapi-pnl-coverage'>
          {entries.map(([key, label]) => (
            <div key={key}>
              <dt>{label}</dt>
              <dd>{show(key)}</dd>
            </div>
          ))}
        </dl>
      ) : <p className='ztapi-pnl-muted'>{typeof value === 'string' && value ? value : '未核'}</p>}
    </section>
  );
}

export default function OperatingPnlPage({ summary = false, canEditFactor = false }) {
  const [revision, setRevision] = useState(0);
  const [period, setPeriod] = useState('all');
  const [data, setData] = useState(undefined);
  const [failed, setFailed] = useState(false);
  const [savingFactor, setSavingFactor] = useState(false);
  const [factorSaved, setFactorSaved] = useState(false);
  const [savingSupplier, setSavingSupplier] = useState(false);
  const [supplierSaved, setSupplierSaved] = useState(false);
  const saving = savingFactor || savingSupplier;

  useEffect(() => {
    const controller = new AbortController();
    let retry;
    const load = (canRetry) => adminRequest({ method: 'GET', url: operatingURL(period), signal: controller.signal })
      .then((result) => {
        if (controller.signal.aborted) return;
        if (result?.currency !== 'U' || !Object.hasOwn(result, 'totals') ||
          (result.totals !== null && (typeof result.totals !== 'object' || Array.isArray(result.totals)))) setFailed(true);
        else setData(result);
      })
      .catch((error) => {
        if (controller.signal.aborted) return;
        if (canRetry && error?.status === 429) retry = setTimeout(() => load(false), 1200);
        else setFailed(true);
      });
    load(true);
    return () => { clearTimeout(retry); controller.abort(); };
  }, [revision, period]);

  const refresh = () => {
    setData(undefined);
    setFailed(false);
    setRevision((current) => current + 1);
  };
  const title = summary ? '经营盈亏' : '盈亏与毛利总表';
  const Heading = summary ? 'h2' : 'h1';

  return (
    <section className='ztapi-pnl ztapi-ops-page' aria-label={title}>
      <header className='ztapi-ops-heading'>
        <div>
          <Heading>{title}</Heading>
        </div>
        <div className='ztapi-ops-actions'>
          {summary ? <Link to='/finance/overview'>查看经营总表</Link> : null}
          <button type='button' disabled={saving} onClick={() => {
            setFactorSaved(false);
            setSupplierSaved(false);
            refresh();
          }} aria-label='刷新经营盈亏'>
            <RefreshCw size={15} aria-hidden='true' />
            刷新
          </button>
        </div>
      </header>
      <div className='ztapi-pnl-periods' role='group' aria-label='经营时间窗口'>
        {periods.map(([value, label]) => (
          <button key={value} type='button' aria-pressed={value === period} disabled={saving}
            onClick={() => {
              if (value === period) return;
              setData(undefined);
              setFailed(false);
              setPeriod(value);
            }}>{label}</button>
        ))}
      </div>
      {factorSaved ? <p role='status'>折算系数已保存，已请求刷新经营数据。</p> : null}
      {supplierSaved ? <p role='status'>供应商余额快照已保存。</p> : null}
      {failed ? <p role='alert'>经营盈亏加载失败。</p> : !data ? (
        <p role='status'>正在加载经营盈亏...</p>
      ) : (
        <>
          <section aria-label='经营总表'>
            <MetricGrid totals={data.totals} fields={summaryFields} />
            <p className='ztapi-pnl-muted'>报价毛利仅按已覆盖请求计算，未扣返利，不等于供应商实扣毛利。</p>
          </section>
          {!summary || Array.isArray(data.supplier_balances) ? (
            <SupplierWatermarks rows={data.supplier_balances} fresh={data.coverage?.supplier_balance_fresh}
              editor={!summary && canEditFactor ? <SupplierBalanceEditor current={data.manual_supplier_snapshot} initialDraft={data.manual_supplier_draft}
                saving={savingSupplier} onSaving={setSavingSupplier} onSaved={() => {
                  setSupplierSaved(true);
                  refresh();
                }} /> : null} />
          ) : null}
          {!summary ? (
            <>
              <details className='ztapi-pnl-section ztapi-pnl-evidence'>
                <summary>实扣、返利与核验口径</summary>
                <MetricGrid totals={data.totals} fields={detailFields} />
                <Coverage value={data.coverage} />
              </details>
              {canEditFactor ? (
                <XcloudFactorEditor current={data.coverage?.xcloud_cash_factor} saving={savingFactor}
                onSaving={setSavingFactor} onSaved={() => {
                    setFactorSaved(true);
                    refresh();
                  }} />
              ) : null}
              <Breakdown title='每日经营明细' dimension='日期' rows={data.daily_series}
                label={(row) => row.date ?? row.day} />
              <Breakdown title='按模型' dimension='模型' rows={data.by_model}
                label={(row) => row.model ?? row.model_name ?? row.public_model} />
              <Breakdown title='按渠道' dimension='渠道' rows={data.by_channel}
                label={(row) => row.channel_name || row.channel || (row.channel_id != null ? `#${row.channel_id}` : null)} />
            </>
          ) : null}
        </>
      )}
    </section>
  );
}
