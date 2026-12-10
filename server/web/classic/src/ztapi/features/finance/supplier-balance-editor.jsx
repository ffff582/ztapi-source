import React, { useEffect, useId, useRef, useState } from 'react';
import { Pencil } from 'lucide-react';
import { adminRequest } from '../../auth/admin-session.js';

const valid = (s) => /^[0-9]{1,10}(?:\.[0-9]{1,12})?$/.test(s) && Number(s) <= 1_000_000_000;

export default function SupplierBalanceEditor({ current, initialDraft, onSaved, saving, onSaving }) {
  const [draft, setDraft] = useState(null);
  const [error, setError] = useState('');
  const [conflict, setConflict] = useState(false);
  const opener = useRef(null);
  const modal = useRef(null);
  const title = useId();
  const isOpen = draft !== null;

  useEffect(() => {
    const el = modal.current;
    if (!el) return undefined;
    if (typeof el.showModal === 'function') el.showModal();
    else el.setAttribute('open', '');
    const button = opener.current;
    return () => {
      if (el.open && typeof el.close === 'function') el.close();
      button?.focus();
    };
  }, [isOpen]);

  const dismiss = () => {
    if (saving) return;
    setDraft(null);
    setError('');
    setConflict(false);
  };
  const save = async (event) => {
    event.preventDefault();
    if (!draft || saving || conflict || !valid(draft.points) || !valid(draft.nominal)) return;
    onSaving(true);
    setError('');
    try {
      await adminRequest({
        method: 'PUT',
        url: '/api/admin/operating-pnl/supplier-balances',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ yunxin_points: draft.points, xcloud_nominal_usd: draft.nominal, expected_revision: draft.revision }),
      });
      setDraft(null);
      onSaved();
    } catch (err) {
      const stale = err?.status === 409;
      setConflict(stale);
      setError(stale ? '快照已被更新。请关闭并刷新后重试。' : '保存失败，请核对登记金额后重试。');
    } finally {
      onSaving(false);
    }
  };

  return (
    <>
      <button ref={opener} type='button' className='ztapi-user-secondary-button' disabled={saving} onClick={() => setDraft({
        points: current?.yunxin_points ?? initialDraft?.yunxin_points ?? '',
        nominal: current?.xcloud_nominal_usd ?? initialDraft?.xcloud_nominal_usd ?? '',
        revision: current?.revision ?? '',
      })}>
        <Pencil size={14} aria-hidden='true' />登记余额快照
      </button>
      {draft ? (
        <dialog ref={modal} className='ztapi-pnl-dialog v3-dialog' aria-labelledby={title} onCancel={(event) => {
          event.preventDefault();
          dismiss();
        }}>
          <form className='ztapi-user-inline-form ztapi-pnl-supplier-form' onSubmit={save}>
            <h2 id={title}>登记供应商余额</h2>
            <p className='v3-sub'>手工登记的快照只用于估算可用天数，不会记账。</p>
            <div className='v3-field'>
              <label htmlFor={`${title}-points`}>云信剩余积分</label>
              <span className='v3-input'>
              <input id={`${title}-points`} inputMode='decimal' maxLength={23} required value={draft.points} disabled={saving || conflict}
                onChange={(event) => setDraft({ ...draft, points: event.target.value })} />
              <span className='v3-unit' aria-hidden='true'>积分</span></span>
            </div>
            <div className='v3-field'>
              <label htmlFor={`${title}-nominal`}>Xcloud 剩余名义美元</label>
              <span className='v3-input'>
              <input id={`${title}-nominal`} inputMode='decimal' maxLength={23} required value={draft.nominal} disabled={saving || conflict}
                onChange={(event) => setDraft({ ...draft, nominal: event.target.value })} />
              <span className='v3-unit' aria-hidden='true'>名义美元</span></span>
            </div>
            <p className='v3-hint'>按近 7 个完整日的报价成本估算，超过 24 小时的快照会标为过期。</p>
            {error ? <p role='alert'>{error}</p> : null}
            <div className='ztapi-ops-actions v3-dialog-actions'>
              <button type='button' className='ztapi-user-secondary-button v3-btn' disabled={saving} onClick={dismiss}>取消</button>
              <button type='submit' className='ztapi-user-primary-button v3-btn v3-primary' disabled={saving || conflict || !valid(draft.points) || !valid(draft.nominal)}>
                {saving ? '正在保存…' : '保存快照'}
              </button>
            </div>
          </form>
        </dialog>
      ) : null}
    </>
  );
}
