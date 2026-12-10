import React, { useEffect, useState } from 'react';
import { Moon, Sun } from 'lucide-react';

const themeKey = 'ztapi-admin-theme';
export const motionQuery = '(prefers-reduced-motion: no-preference)';

export function ThemeToggle() {
  const [light, setLight] = useState(() => {
    try { return localStorage.getItem(themeKey) === 'light'; } catch { return false; }
  });
  useEffect(() => {
    document.documentElement.dataset.ztapiAdminTheme = light ? 'light' : 'dark';
  }, [light]);
  const toggle = () => {
    const next = !light;
    try { localStorage.setItem(themeKey, next ? 'light' : 'dark'); } catch { /* Theme remains usable. */ }
    setLight(next);
  };
  const label = light ? '切换至深色主题' : '切换至浅色主题';
  return <button type='button' className='ztapi-admin-icon-button v3-icon-btn' aria-label={label} title={label} onClick={toggle}>
    {light ? <Sun aria-hidden='true' /> : <Moon aria-hidden='true' />}
  </button>;
}

export function Aurora() {
  return <><div className='v3-aurora' aria-hidden='true' /><div className='v3-grid-lines' aria-hidden='true' /></>;
}

export function AdminBrand({ children }) {
  return <div className='v3-brand'>
    <span className='v3-brand-mark' aria-hidden='true'>Z</span>
    <span className='v3-brand-text'>{children}</span>
  </div>;
}

export function trackLight(event) {
  if (!window.matchMedia?.(motionQuery).matches || event.pointerType === 'touch') return;
  const box = event.currentTarget.getBoundingClientRect();
  event.currentTarget.style.setProperty('--mx', `${event.clientX - box.left}px`);
  event.currentTarget.style.setProperty('--my', `${event.clientY - box.top}px`);
}
