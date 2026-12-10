import React from 'react';

const labels = {
  offline_paid: '线下实收',
  free_grant: '免费赠送',
  internal_test: '内部测试',
  unclassified: '待分类',
};

export function isFundingKind(kind) {
  return Object.hasOwn(labels, kind);
}

export function FundingBadge({ kind }) {
  const known = isFundingKind(kind);
  return (
    <span className={`ztapi-funding-badge is-${known ? kind : 'unknown'}`}>
      {known ? labels[kind] : '未核'}
    </span>
  );
}

export function FundingSelect({ emptyLabel, ...props }) {
  return (
    <select {...props}>
      <option value='' disabled={props.required}>{emptyLabel}</option>
      {Object.entries(labels).map(([value, label]) => (
        <option key={value} value={value}>{label}</option>
      ))}
    </select>
  );
}
