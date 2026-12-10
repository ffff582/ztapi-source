import React, { useEffect, useRef, useState } from 'react';
import { ChevronDown, Menu, RefreshCw, X } from 'lucide-react';
import { Link, useLocation } from 'react-router-dom';
import { adminTitle } from '../applicationSelection.js';
import { AdminBrand, Aurora, ThemeToggle } from './AdminV3Chrome.jsx';
import { hasAdminPermission } from '../auth/admin-permission-policy';
import { activeAdminRoute, activeTab, adminNavigation } from './admin-navigation.js';

function Navigation({ role, label, onNavigate }) {
  const route = activeAdminRoute(useLocation());

  return (
    <nav className='ztapi-admin-navigation v3-nav' aria-label={label}>
      {adminNavigation.map((group) => {
        const items = group.items.filter((item) => hasAdminPermission(role, item.permission));
        if (!items.length) return null;
        return (
          <div className='ztapi-admin-nav-group' role='group' aria-label={group.label} key={group.label}>
            <span className='ztapi-admin-nav-group-label v3-nav-group-label' aria-hidden='true'>{group.label}</span>
            {items.map((item) => {
              const Icon = item.icon;
              const active = item.route === route || Boolean(activeTab(item, route));
              return (
                <Link
                  className={`ztapi-admin-nav-link v3-nav-link${active ? ' is-active v3-active' : ''}`}
                  key={item.route}
                  to={item.route}
                  aria-current={active ? 'page' : undefined}
                  onClick={onNavigate}
                >
                  <Icon aria-hidden='true' size={17} strokeWidth={1.9} />
                  <span>{item.label}</span>
                </Link>
              );
            })}
          </div>
        );
      })}
    </nav>
  );
}

function SectionNavigation({ role }) {
  const route = activeAdminRoute(useLocation());
  const allowed = (item) => hasAdminPermission(role, item.permission);
  const section = adminNavigation.flatMap((group) => group.items)
    .find((item) => allowed(item) && activeTab(item, route));
  if (!section) return null;
  const selected = activeTab(section, route);
  return (
    <>
      <nav className='ztapi-section-tabs v3-tabs' aria-label={section.tabLabel}>
        {section.tabs.filter(allowed).map((tab) => (
          <Link key={tab.route} to={tab.route} className={tab === selected ? 'v3-on' : undefined} aria-current={tab === selected ? 'page' : undefined}>
            {tab.label}
          </Link>
        ))}
      </nav>
      {selected.pages && allowed(selected) ? (
        <nav className='ztapi-section-subnav' aria-label={selected.label}>
          {selected.pages.filter(allowed).map((page) => (
            <Link key={page.route} to={page.route} aria-current={page.route === route ? 'page' : undefined}>
              {page.label}
            </Link>
          ))}
        </nav>
      ) : null}
    </>
  );
}

export default function AdminShell({ user, onLogout, children }) {
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [accountOpen, setAccountOpen] = useState(false);
  const [online, setOnline] = useState(() => navigator.onLine);
  const route = activeAdminRoute(useLocation());
  const visibleItem = adminNavigation.flatMap((group) => group.items)
    .find((item) => hasAdminPermission(user.role, item.permission) && (item.route === route || activeTab(item, route)));
  const tab = visibleItem && activeTab(visibleItem, route);
  const crumb = tab && hasAdminPermission(user.role, tab.permission) ? tab.label : null;
  const title = visibleItem?.route === route ? visibleItem.label : crumb ?? visibleItem?.label;
  const hasPageRefresh = route === '/overview' || route === '/finance/overview';
  const drawerRef = useRef(null);
  const menuTriggerRef = useRef(null);
  const closeButtonRef = useRef(null);
  const restoreMenuFocusRef = useRef(false);
  const environment =
    import.meta.env.MODE === 'production' ? '生产环境' : '开发环境';
  const sourceUrl =
    import.meta.env.VITE_ZTAPI_SOURCE_URL || '/.well-known/source';

  const closeDrawer = () => setDrawerOpen(false);

  useEffect(() => {
    document.title = title ? `${title} · ${adminTitle}` : adminTitle;
    return () => { document.title = adminTitle; };
  }, [title]);

  useEffect(() => {
    const update = () => setOnline(navigator.onLine);
    window.addEventListener('online', update);
    window.addEventListener('offline', update);
    return () => {
      window.removeEventListener('online', update);
      window.removeEventListener('offline', update);
    };
  }, []);

  const openDrawer = () => {
    restoreMenuFocusRef.current = true;
    setDrawerOpen(true);
  };

  useEffect(() => {
    if (!drawerOpen) {
      if (restoreMenuFocusRef.current) {
        menuTriggerRef.current?.focus();
        restoreMenuFocusRef.current = false;
      }
      return undefined;
    }

    closeButtonRef.current?.focus();
    const trapFocus = (event) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        closeDrawer();
        return;
      }

      if (event.key !== 'Tab') {
        return;
      }

      const focusable = Array.from(
        drawerRef.current?.querySelectorAll(
          'a[href], button:not([disabled])',
        ) || [],
      );
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (!first || !last) {
        return;
      }

      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };

    document.addEventListener('keydown', trapFocus);
    return () => document.removeEventListener('keydown', trapFocus);
  }, [drawerOpen]);

  const logout = async () => {
    setAccountOpen(false);
    await onLogout();
  };

  return (
    <div className='ztapi-admin-app'>
      <aside className='ztapi-admin-sidebar v3-sidebar'>
        <AdminBrand><strong>ZTAPI</strong><span>管理后台</span></AdminBrand>
        <Navigation role={user.role} label='主导航' />
      </aside>
      <header className='ztapi-admin-header v3-topbar'>
        <button
          className='ztapi-admin-icon-button ztapi-admin-menu-toggle'
          ref={menuTriggerRef}
          type='button'
          aria-label='打开导航'
          title='打开导航'
          onClick={openDrawer}
        >
          <Menu aria-hidden='true' size={20} />
        </button>
        <span className='v3-crumbs'>管理后台{visibleItem ? <> / <b>{visibleItem.label}</b></> : null}{crumb && crumb !== visibleItem.label ? <> / <b>{crumb}</b></> : null}</span>
        <div className='ztapi-admin-header-actions v3-topbar-actions'>
          <span className='ztapi-admin-environment v3-env-tag'>{environment}</span>
          <ThemeToggle />
          {hasPageRefresh ? <button type='button' className='ztapi-admin-icon-button v3-icon-btn' title='刷新' aria-label='刷新当前页面'
            onClick={() => document.querySelector('[data-ztapi-page-refresh]')?.click()}><RefreshCw aria-hidden='true' /></button> : null}
          <div className='ztapi-admin-control v3-shell-account'>
            <div className='v3-status-chip' title='当前浏览器网络状态'>
              <span className={`v3-pulse${online ? '' : ' v3-warn'}`} aria-hidden='true' />
              <strong>{online ? '系统在线' : '网络离线'}</strong>
            </div>
            <button
              className='ztapi-admin-account-button v3-account'
              type='button'
              aria-label={`${user.username} 账户菜单`}
              aria-expanded={accountOpen}
              onClick={() => setAccountOpen((open) => !open)}
            >
              <span className='v3-avatar' aria-hidden='true'>{user.username?.slice(0, 1).toUpperCase()}</span>
              <span className='ztapi-admin-account-name'>{user.username}</span>
              <ChevronDown aria-hidden='true' size={16} />
            </button>
            {accountOpen ? (
              <div className='ztapi-admin-account-menu'>
                <a
                  href={sourceUrl}
                  target='_blank'
                  rel='noreferrer'
                >
                  查看 ZTAPI 对应源码
                </a>
                <a
                  href='https://github.com/QuantumNous/new-api'
                  target='_blank'
                  rel='noreferrer'
                >
                  查看 AGPL-3.0 许可与上游归属
                </a>
                <button type='button' onClick={logout}>
                  退出登录
                </button>
              </div>
            ) : null}
          </div>
        </div>
      </header>
      {drawerOpen ? (
        <div className='ztapi-admin-drawer-layer'>
          <div
            className='ztapi-admin-drawer-backdrop'
            aria-hidden='true'
            onClick={closeDrawer}
          />
          <aside
            className='ztapi-admin-drawer'
            ref={drawerRef}
            role='dialog'
            aria-label='管理导航'
            aria-modal='true'
          >
            <div className='ztapi-admin-drawer-header'>
              <AdminBrand><strong>ZTAPI</strong><span>管理后台</span></AdminBrand>
              <button
                className='ztapi-admin-icon-button'
                ref={closeButtonRef}
                type='button'
                aria-label='关闭导航'
                title='关闭导航'
                onClick={closeDrawer}
              >
                <X aria-hidden='true' size={20} />
              </button>
            </div>
            <Navigation
              role={user.role}
              label='移动导航'
              onNavigate={closeDrawer}
            />
          </aside>
        </div>
      ) : null}
      <main className='ztapi-admin-content'>
        <Aurora />
        <SectionNavigation role={user.role} />
        {children}
      </main>
    </div>
  );
}
