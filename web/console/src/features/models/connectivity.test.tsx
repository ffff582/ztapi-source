import { render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearAuthSession } from '../../api/client';
import { parsePricingEnvelope, parseUserModelCatalog } from '../../api/contracts';
import { LocaleProvider } from '../../i18n/locale';
import { managedPublicPricing } from '../home/public-pricing.fixture';
import { ModelConnectivityBadge } from './ModelConnectivityBadge';
import { ModelsPage } from './ModelsPage';
import { SupportedModelsPage } from './SupportedModelsPage';

const statuses = ['green', 'standby', 'yellow', 'red', 'gray'] as const;
const chinese = ['正常', '就绪', '波动', '异常', '按需就绪'];
const english = ['Operational', 'Ready', 'Degraded', 'Unavailable', 'On-demand ready'];
const titles = [
  '24 小时内本模型实测连通正常',
  '所属通道活跃正常，本模型已验真待命',
  '近期存在调用异常波动',
  '当前线路熔断或异常中断',
  '通道在线正常，近期无调用样本时静默就绪',
];
const pricingItem = {
  model_name: 'zt-gpt-connectivity', owner_by: '', description: '', quota_type: 0,
  model_ratio: 1, model_price: 0, completion_ratio: 2, enable_groups: ['default'],
  provider_family: 'openai', vendor_name: 'OpenAI', supported_endpoint_types: ['openai'],
  input_price_per_million: '2', output_price_per_million: '4',
  billing_dimensions: ['input_tokens', 'output_tokens'], sale_usd: { input_tokens: '2', output_tokens: '4' },
  billing_rule: 'token', pricing_version: 'test',
};
const catalogItem = { ...pricingItem, modality: 'text', provider_name: 'OpenAI', protocol: 'openai_compatible' };
const pricingEnvelope = (data: unknown[]) => ({ success: true, data, pricing_version: 'test', group_ratio: { default: 1 }, usable_group: { default: 'Default' } });
const catalogEnvelope = (catalog: typeof catalogItem[]) => ({ success: true, data: catalog.map((item) => item.model_name), catalog });

function json(body: unknown) {
  return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
}

afterEach(() => {
  clearAuthSession();
  vi.unstubAllGlobals();
});

describe('connectivity contracts', () => {
  it.each(statuses)('parses %s in both API responses without changing prices', (status) => {
    const extra = { connectivity_status: status, connectivity_updated_at: 2_000_000_000 };
    const pricing = parsePricingEnvelope(pricingEnvelope([{ ...pricingItem, ...extra }])).models[0];
    const catalog = parseUserModelCatalog(catalogEnvelope([{ ...catalogItem, ...extra }])).catalog[0];
    for (const parsed of [pricing, catalog]) {
      expect(parsed).toMatchObject(extra);
      expect(parsed.sale_usd).toEqual(pricingItem.sale_usd);
      expect(parsed.input_price_per_million).toBe('2');
    }
  });

  it('defaults legacy managed and unmanaged fixtures to gray', () => {
    const managed = parsePricingEnvelope(managedPublicPricing);
    expect(managed.models.every((model) => model.connectivity_status === 'gray')).toBe(true);
    const legacy = Object.fromEntries(Object.entries(pricingItem).filter(([key]) =>
      !['provider_family', 'vendor_name', 'sale_usd', 'billing_dimensions'].includes(key)));
    expect(parsePricingEnvelope(pricingEnvelope([legacy])).models[0].connectivity_status).toBe('gray');
    const catalog = parseUserModelCatalog(catalogEnvelope([catalogItem])).catalog[0];
    expect(catalog.connectivity_status).toBe('gray');
    expect(catalog).not.toHaveProperty('connectivity_updated_at');
  });

  it.each([
    { connectivity_status: 'purple' },
    { connectivity_status: 1 },
    { connectivity_status: null },
    { connectivity_updated_at: -1 },
    { connectivity_updated_at: 1.5 },
    { connectivity_updated_at: '2000000000' },
    { connectivity_updated_at: Number.MAX_SAFE_INTEGER + 1 },
  ])('rejects malformed status or timestamps: %j', (extra) => {
    expect(() => parsePricingEnvelope(pricingEnvelope([{ ...pricingItem, ...extra }]))).toThrow();
    expect(() => parseUserModelCatalog(catalogEnvelope([{ ...catalogItem, ...extra }]))).toThrow();
  });
});

describe('ModelConnectivityBadge', () => {
  it.each(statuses)('renders %s with visible text and an accessible description', (status) => {
    const index = statuses.indexOf(status);
    render(<ModelConnectivityBadge status={status} />);
    const badge = screen.getByTitle(titles[index]);
    expect(badge).toHaveTextContent(chinese[index]);
    expect(badge).toHaveAttribute('aria-label', `${chinese[index]}：${titles[index]}`);
    expect(badge).toHaveClass(`model-connectivity--${status}`);
    expect(screen.getByRole('img', { name: `${chinese[index]}：${titles[index]}` })).toBe(badge);
    expect(badge.querySelector('.model-connectivity__dot')).toHaveAttribute('aria-hidden', 'true');
  });

  it('uses the shared English locale and defaults missing status to gray', () => {
    localStorage.setItem('ztapi.locale', 'en');
    render(<LocaleProvider>{statuses.map((status) => <ModelConnectivityBadge key={status} status={status} />)}<ModelConnectivityBadge /></LocaleProvider>);
    expect(screen.getByText(english[0])).toBeVisible();
    expect(screen.getByText(english[1])).toBeVisible();
    expect(screen.getByText(english[2])).toBeVisible();
    expect(screen.getByText(english[3])).toBeVisible();
    expect(screen.getAllByText(english[4])).toHaveLength(2);
    expect(screen.getByText(english[0])).toHaveAttribute('title', 'Direct calls to this model succeeded within the last 24 hours');
  });
});

describe('model list connectivity', () => {
  it('shows all five states in public model cards', async () => {
    const data = statuses.map((status) => ({ ...pricingItem, model_name: `zt-model-${status}`, connectivity_status: status }));
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/status')
      ? json({ success: true, data: { quota_per_unit: 500_000 } }) : json(pricingEnvelope(data))));
    render(<MemoryRouter><ModelsPage /></MemoryRouter>);
    for (const [index, status] of statuses.entries()) {
      const card = await screen.findByRole('article', { name: `zt-model-${status}` });
      expect(within(card).getByTitle(titles[index])).toHaveTextContent(chinese[index]);
    }
  });

  it('shows all five states in account catalog rows', async () => {
    const catalog = statuses.map((status) => ({ ...catalogItem, model_name: `zt-model-${status}`, connectivity_status: status }));
    vi.stubGlobal('fetch', vi.fn(async () => json(catalogEnvelope(catalog))));
    render(<SupportedModelsPage />);
    for (const [index, status] of statuses.entries()) {
      const name = await screen.findByText(`zt-model-${status}`);
      const row = name.closest('tr');
      expect(row).not.toBeNull();
      expect(within(row!).getByTitle(titles[index])).toHaveTextContent(chinese[index]);
    }
  });
});
