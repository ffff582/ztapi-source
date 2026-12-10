import React, { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { Activity, Clock3, ClipboardList, Wallet } from 'lucide-react';
import { Link } from 'react-router-dom';
import { formatMetric, metricTitle } from '../../format-metric.js';
import { motionQuery, trackLight } from '../../layout/AdminV3Chrome.jsx';

export const chartNumber = (value) => formatMetric(value) === '未核' ? null : Number(value);

export function RollingNumber({ value, render }) {
  const node = useRef(null);
  const number = chartNumber(value);
  const label = render(value);
  useEffect(() => {
    if (!node.current || number === null || !window.matchMedia?.(motionQuery).matches) return undefined;
    const target = node.current;
    const started = performance.now();
    let frame;
    const tick = (now) => {
      const progress = Math.min(1, Math.max(0, (now - started) / 800));
      target.textContent = progress === 1 ? label : render(number * (1 - (1 - progress) ** 3));
      if (progress < 1) frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => { cancelAnimationFrame(frame); target.textContent = label; };
  }, [number, label, render]);
  return <span ref={node} aria-label={label} title={metricTitle(value, 'U')}>{label}</span>;
}

export function Periods({ children, value }) {
  const root = useRef(null);
  const indicator = useRef(null);
  useLayoutEffect(() => {
    const holder = root.current;
    if (!holder) return undefined;
    const measure = () => {
      const selected = holder.querySelector('[aria-pressed="true"]');
      if (!selected || !indicator.current) return;
      indicator.current.style.left = `${selected.offsetLeft}px`;
      indicator.current.style.width = `${selected.offsetWidth}px`;
    };
    measure();
    if (typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(measure);
    observer.observe(holder);
    return () => observer.disconnect();
  }, [value]);
  return <div ref={root} className='ztapi-pnl-periods v3-segmented' role='group' aria-label='经营时间窗口'>
    <i className='v3-indicator' ref={indicator} aria-hidden='true' />{children}
  </div>;
}

const inks = ['violet', 'blue', 'neutral', 'green'];
const ink = (name) => `var(--v3-chart-${name})`;

function line(values, w, h, floor, ceil, top = 0, left = 0, smooth = false) {
  let previous = null;
  return values.map((value, i) => {
    if (value === null) { previous = null; return ''; }
    const x = left + w * (values.length === 1 ? 0.5 : i / (values.length - 1));
    const y = top + h * (1 - (value - floor) / (ceil - floor || 1));
    const middle = previous ? ((previous.x + x) / 2).toFixed(2) : null;
    const segment = smooth && previous ? `C${middle} ${previous.y.toFixed(2)} ${middle} ${y.toFixed(2)} ${x.toFixed(2)} ${y.toFixed(2)}`
      : `${previous ? 'L' : 'M'}${x.toFixed(2)} ${y.toFixed(2)}`;
    previous = { x, y };
    return segment;
  }).join(' ');
}

export function Sparkline({ rows, field, index }) {
  const id = useId();
  const values = (Array.isArray(rows) ? rows : []).map((row) => chartNumber((row?.totals ?? row)?.[field]));
  const known = values.filter((v) => v !== null);
  if (known.length < 2) return null;
  const path = line(values, 400, 40, Math.min(...known), Math.max(...known), 8, 0, true);
  const color = ink(inks[index]);
  return <svg className='v3-spark' viewBox='0 0 400 56' preserveAspectRatio='none' aria-hidden='true'>
    <defs><linearGradient id={id} x2='0%' y2='100%'><stop stopColor={color} stopOpacity='.32' /><stop offset='100%' stopColor={color} stopOpacity='0' /></linearGradient></defs>
    {known.length === values.length ? <path className='v3-area' fill={`url(#${id})`} d={`${path} L400 56 L0 56 Z`} /> : null}
    <path className='v3-line' stroke={color} d={path} style={{ '--len': 900 }} vectorEffect='non-scaling-stroke' />
  </svg>;
}

export function BalanceRing({ days, index }) {
  const value = chartNumber(days);
  const color = ink(index === 0 ? 'green' : 'cyan');
  return <div className='v3-ring' aria-label='预计可用'>
    <svg viewBox='0 0 92 92' aria-hidden='true'>
      <circle cx='46' cy='46' r='39' fill='none' stroke='var(--surface-3)' strokeWidth='7' />
      {value !== null ? <circle className='v3-val' cx='46' cy='46' r='39' fill='none' stroke={color} strokeWidth='7'
        strokeLinecap='round' pathLength='30' strokeDasharray='30' strokeDashoffset={30 - Math.max(0, Math.min(30, value))}
        style={{ '--v3-runway-offset': 30 - Math.max(0, Math.min(30, value)) }} /> : null}
    </svg>
    <div className='v3-center'><div><strong>{formatMetric(days)}</strong><span>{value === null ? '预计可用' : '天可用'}</span></div></div>
  </div>;
}

export function MarginBar({ value }) {
  const rate = chartNumber(value);
  if (rate === null) return null;
  return <span className='v3-bar' aria-hidden='true'><i style={{ width: `${Math.min(100, Math.abs(rate))}%` }} /></span>;
}

function TrendChart({ rows }) {
  const areaID = useId();
  const grossID = useId();
  const byDay = Array.isArray(rows) ? rows.filter(Boolean) : [];
  const series = [
    { key: 'paid_earned_u', label: '已确认实收收入', color: ink('blue') },
    { key: 'quoted_cost_u', label: '报价采购成本', color: ink('neutral'), dashes: '4 4' },
    { key: 'quoted_contribution_u', label: '报价口径毛利', color: ink('violet'), gradient: grossID },
  ].map((item) => ({ ...item, values: byDay.map((row) => chartNumber((row?.totals ?? row)?.[item.key])) }));
  const values = series.flatMap((item) => item.values.filter((v) => v !== null));
  const lower = Math.min(0, ...values);
  const upper = Math.max(0, ...values);
  const [selection, setSelection] = useState(null);
  const selected = byDay[selection];
  const sales = series[0].values;
  const showArea = sales.length > 1 && sales.every((value) => value !== null);
  const choose = (event) => {
    const bounds = event.currentTarget.getBoundingClientRect();
    if (bounds.width > 0) setSelection(Math.min(byDay.length - 1, Math.max(0, Math.round((event.clientX - bounds.left) / bounds.width * (byDay.length - 1)))));
  };
  const grid = [0, 1, 2, 3, 4].map((tick) => ({ y: 18 + tick * 43, number: upper - (upper - lower) * tick / 4 }));
  return <section className='v3-glass v3-panel v3-trend' aria-label='营收与毛利走势' onPointerMove={trackLight}>
    <div className='v3-panel-head'><h2>营收与毛利走势</h2>
      <div className='v3-legend'>{series.map((item) => <span key={item.key}><i style={{ background: item.color }} />{item.label}</span>)}</div>
    </div>
    {values.length ? <div className='v3-chart'>
      <svg viewBox='0 0 620 218' preserveAspectRatio='none' role='img' aria-label='按日经营走势，单位 U'>
        <defs>
          <linearGradient id={areaID} x2='0%' y2='100%'><stop stopColor={ink('blue')} stopOpacity='.28' /><stop offset='100%' stopColor={ink('blue')} stopOpacity='0' /></linearGradient>
          <linearGradient id={grossID}><stop stopColor={ink('cyan')} /><stop offset='50%' stopColor={ink('blue')} /><stop offset='100%' stopColor={ink('violet')} /></linearGradient>
        </defs>
        <g className='v3-grid'>{grid.map(({ y }) => <line key={y} x1='48' x2='603' y1={y} y2={y} />)}</g>
        <g className='v3-axis'>{grid.map(({ y, number }) => <text key={y} x='0' y={y + 4}>{formatMetric(Number(number.toFixed(2)))}</text>)}</g>
        {showArea ? <path className='v3-fade' fill={`url(#${areaID})`} d={`${line(sales, 553, 172, lower, upper, 18, 49)} L602 ${18 + 172 * (1 - (0 - lower) / (upper - lower || 1))} L49 ${18 + 172 * (1 - (0 - lower) / (upper - lower || 1))} Z`} /> : null}
        <g>{series.map((item) => {
          const path = line(item.values, 553, 172, lower, upper, 18, 49);
          return <path key={item.key} className={item.dashes ? undefined : 'v3-draw'} d={path} style={{ '--len': 1400 }}
            stroke={item.gradient ? `url(#${item.gradient})` : item.color} strokeDasharray={item.dashes}
            fill='none' strokeWidth={item.dashes ? 1.6 : item.gradient ? 2.6 : 2} vectorEffect='non-scaling-stroke' />;
        })}</g>
        <g className='v3-axis'>{byDay.filter((_, i) => i === 0 || i === byDay.length - 1 || (i % Math.ceil(byDay.length / 5) === 0 && i < byDay.length - 1)).map((row) => {
          const day = row.date ?? row.day;
          const x = 49 + 553 * (byDay.length === 1 ? 0.5 : byDay.indexOf(row) / (byDay.length - 1));
          return <text key={day} x={x} y='209' textAnchor={x < 70 ? 'start' : x > 580 ? 'end' : 'middle'}>{String(day ?? '').slice(-5)}</text>;
        })}</g>
      </svg>
      <div className='v3-chart-hit' aria-hidden='true' onPointerMove={choose} onPointerLeave={() => setSelection(null)} />
      {selected ? <div className='v3-tooltip' aria-hidden='true'>
        <div className='v3-t'>{selected.date ?? selected.day}</div>
        {series.map((item) => {
          const value = (selected.totals ?? selected)?.[item.key];
          return <div className='v3-r' key={item.key}>{item.label}<b title={metricTitle(value, 'U')}>{formatMetric(value, 'U')}</b></div>;
        })}
      </div> : null}
    </div> : <p className='ztapi-pnl-muted'>暂无走势数据</p>}
  </section>;
}

export function OverviewPanels({ report, overview, balances, canViewChannels }) {
  const rows = Array.isArray(report.by_channel) ? report.by_channel.filter(Boolean) : [];
  return <>
    <div className='v3-row-2'>
      {balances}
      <section className='v3-glass v3-panel' aria-label='渠道健康' onPointerMove={trackLight}>
        <div className='v3-panel-head'><h2>渠道健康</h2>{canViewChannels ? <Link className='v3-link' to='/channels'>查看全部</Link> : null}</div>
        {rows.length ? <ul className='v3-channels'>{rows.slice(0, 5).map((row, index) => {
          const totals = row.totals ?? row;
          const knownStatus = overview?.recent_failures?.some((item) => item.channel_id != null && item.channel_id === row.channel_id);
          return <li className={`v3-channel${knownStatus ? ' v3-warn' : ''}`} key={row.channel_id ?? index}>
            <span className={`v3-pulse ${knownStatus ? 'v3-warn' : 'v3-neutral'}`} aria-label={knownStatus ? '近 7 天有失败记录' : '实时状态未核'} />
            <span className='v3-name'><strong>{row.channel_name || row.channel || (row.channel_id != null ? `#${row.channel_id}` : '未核')}</strong>
              <small>{knownStatus ? '近 7 天有失败记录' : '实时状态未核'}</small></span>
            <span className='v3-metric'><b>{formatMetric(totals.settled_count)}</b><small>已结算请求</small></span>
            <span className='v3-metric'><b title={metricTitle(totals.quoted_cost_u, 'U')}>{formatMetric(totals.quoted_cost_u, 'U')}</b><small>报价成本</small></span>
            <span className='v3-metric'><b title={metricTitle(totals.quoted_gross_margin_pct, '%')}>{formatMetric(totals.quoted_gross_margin_pct, '%')}</b><small>报价毛利率</small></span>
          </li>;
        })}</ul> : <p className='ztapi-pnl-muted'>暂无渠道记录</p>}
      </section>
    </div>
    <div className='v3-row-3'>
      <TrendChart rows={report.daily_series} />
      <section className='v3-glass v3-panel' aria-label='待办与关注' onPointerMove={trackLight}>
        <div className='v3-panel-head'><h2>待办与关注</h2></div>
        <div className='v3-todos'>
          <div className='v3-todo'><span className='v3-ico v3-amber'><Wallet aria-hidden='true' /></span><span className='v3-txt'><strong>待处理充值</strong><small>充值与收款</small></span><b className='v3-count'>{formatMetric(overview?.pending_top_ups)}</b></div>
          <div className='v3-todo'><span className='v3-ico v3-blue'><Clock3 aria-hidden='true' /></span><span className='v3-txt'><strong>付费预扣</strong><small>客户待核账预留</small></span><b className='v3-count' title={metricTitle(report.totals?.paid_reserved_u, 'U')}>{formatMetric(report.totals?.paid_reserved_u, 'U')}</b></div>
          <div className='v3-todo'><span className='v3-ico v3-red'><Activity aria-hidden='true' /></span><span className='v3-txt'><strong>请求失败</strong><small>概览 · 最近 7 天</small></span><b className='v3-count'>{formatMetric(overview?.requests?.failure)}</b></div>
          <div className='v3-todo'><span className='v3-ico v3-grey'><ClipboardList aria-hidden='true' /></span><span className='v3-txt'><strong>客服工单</strong><small>待回复</small></span><b className='v3-count'>未核</b></div>
        </div>
      </section>
    </div>
  </>;
}
