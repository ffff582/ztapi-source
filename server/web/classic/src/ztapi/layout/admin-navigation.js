import {
  Activity,
  BadgeDollarSign,
  Boxes,
  FileSearch,
  LayoutDashboard,
  LifeBuoy,
  Users,
} from 'lucide-react';
import { AdminPermission as P } from '../auth/admin-permission-policy';

const page = (label, route, permission) => ({ label, route, permission });
const finance = (label, route) => page(label, route, P.financeRead);
const referral = (label, route) => page(label, route, P.referralsRead);

export const financeOverviewRoute = '/finance/overview';
export const legalOverviewRoute = '/finance/overview?view=legal';

const financeTabs = [
  finance('盈亏与毛利总表', financeOverviewRoute),
  {
    ...finance('USDT 充值与收款', '/finance/orders'),
    pages: [
      finance('充值记录', '/finance/orders'),
      finance('收款地址监听', '/finance/watched-addresses'),
    ],
  },
  {
    ...referral('返利与提现', '/finance/referrals'),
    pages: [
      referral('推广返利', '/finance/referrals'),
      referral('提现审核', '/finance/referrals/withdrawals'),
    ],
  },
  finance('客户资金流水', '/finance/ledger'),
  {
    ...finance('法定审计与底层排障', legalOverviewRoute),
    pages: [
      finance('月度法定报表', legalOverviewRoute),
      finance('人民币订单', '/finance/cny-orders'),
      finance('财务对账', '/finance/reconciliation'),
    ],
  },
];

export const adminNavigation = [
  {
    label: '日常经营',
    items: [
      { ...page('经营大盘', '/overview', P.overviewRead), icon: LayoutDashboard },
      {
        ...finance('财务与毛利', financeOverviewRoute),
        icon: BadgeDollarSign,
        tabLabel: '财务分栏',
        tabs: financeTabs,
      },
    ],
  },
  {
    label: '业务与客户',
    items: [
      {
        ...page('模型与定价', '/models', P.modelRead),
        icon: Activity,
        tabLabel: '模型分栏',
        tabs: [
          page('模型目录', '/models', P.modelRead),
          page('汇率与定价', '/pricing', P.modelRead),
        ],
      },
      { ...page('上游渠道', '/channels', P.channelRead), icon: Boxes },
      { ...page('客户管理', '/users', P.userRead), icon: Users },
      { ...page('客服工单', '/support/tickets', P.userRead), icon: LifeBuoy },
    ],
  },
  {
    label: '日志与系统',
    items: [
      {
        ...page('日志与系统', '/logs', P.logRead),
        icon: FileSearch,
        tabLabel: '日志与系统分栏',
        tabs: [
          page('请求日志', '/logs', P.logRead),
          page('审计日志', '/audit', P.auditRead),
          page('员工管理', '/staff', P.roleWrite),
          page('系统设置', '/settings', P.systemWrite),
        ],
      },
    ],
  },
];

export function activeAdminRoute(location) {
  const pathname = location.pathname.replace(/\/+$/, '') || '/';
  return pathname === financeOverviewRoute &&
    new URLSearchParams(location.search).get('view') === 'legal'
    ? legalOverviewRoute
    : pathname;
}

export function activeTab(item, route) {
  return item.tabs?.find((tab) =>
    tab.route === route || tab.pages?.some((page) => page.route === route),
  );
}
