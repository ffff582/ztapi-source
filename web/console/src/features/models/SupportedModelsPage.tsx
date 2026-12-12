import { Copy, Search, TriangleAlert } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { apiClient } from '../../api/client';
import {
  groupCatalogByVendor,
  normalizeVendorGroupKey,
  sortCatalogByRecency,
  vendorSearchTerms,
} from './catalog-order';
import { formatUnitPrice, type PriceDisplay } from './pricing';
import { PriceCurrencyControl, usePriceDisplay } from './PriceCurrencyControl';
import { OfficialPriceReference } from './OfficialPriceReference';
import { UsageBillingNote } from '../../components/UsageBillingNote';
import { useLocale } from '../../i18n/locale';
import { ModelConnectivityBadge } from './ModelConnectivityBadge';
import { ImageSalePricing } from './ImageSalePricing';
import { OrderRoundingNote } from './OrderRoundingNote';
import {
  parseUserModelCatalog,
  type UserModelCatalogItem,
  type UserModelEndpointType,
  type DisplayFXReference,
} from '../../api/contracts';

const endpointDetails: Record<
  UserModelEndpointType,
  { label: string; endpoint: string }
> = {
  openai: {
    label: 'OpenAI 兼容',
    endpoint: '/v1/chat/completions',
  },
  'openai-response': {
    label: 'OpenAI Responses',
    endpoint: '/v1/responses',
  },
  embeddings: {
    label: '文本向量 Embeddings',
    endpoint: 'POST /v1/embeddings',
  },
  anthropic: {
    label: 'Anthropic Messages',
    endpoint: '/v1/messages',
  },
  gemini: {
    label: 'Gemini GenerateContent',
    endpoint: '/v1beta/models/{model}:generateContent',
  },
  images: {
    label: '图片生成',
    endpoint: '/v1/images/generations',
  },
  'video-tasks': {
    label: '异步视频任务',
    endpoint: '/v1/video/generations',
  },
};

const billingDimensionDetails: Record<string, { label: string; unit: string }> = {
  input_tokens: { label: '输入', unit: '1M tokens' },
  output_tokens: { label: '输出', unit: '1M tokens' },
  cache_read: { label: '缓存读取', unit: '1M tokens' },
  cache_write: { label: '缓存写入', unit: '1M tokens' },
  cache_write_5m: { label: '5 分钟缓存写入', unit: '1M tokens' },
  cache_write_1h: { label: '1 小时缓存写入', unit: '1M tokens' },
  image: { label: '图片', unit: '计费单位' },
  audio: { label: '音频', unit: '计费单位' },
  request: { label: '请求', unit: '次' },
};

const billingDimensionOrder = [
  'input_tokens',
  'output_tokens',
  'cache_read',
  'cache_write',
  'cache_write_5m',
  'cache_write_1h',
  'image',
  'audio',
  'request',
];

function orderedBillingDimensions(dimensions: string[]) {
  return [...dimensions].sort((left, right) => {
    const leftIndex = billingDimensionOrder.indexOf(left);
    const rightIndex = billingDimensionOrder.indexOf(right);
    const leftRank = leftIndex === -1 ? Number.MAX_SAFE_INTEGER : leftIndex;
    const rightRank = rightIndex === -1 ? Number.MAX_SAFE_INTEGER : rightIndex;
    return leftRank - rightRank || left.localeCompare(right);
  });
}

function billingDimensionDetail(dimension: string) {
  return (
    billingDimensionDetails[dimension] ?? {
      label: dimension,
      unit: '计费单位',
    }
  );
}

function formatPrice(value: string, unit: string, display?: PriceDisplay) {
  return formatUnitPrice(value, unit, display);
}

const conditionLabels: Record<string, Record<string, string>> = {
  token_bucket: {
    text_input: '文本输入', text_cached_input: '文本缓存输入', image_input: '图片输入',
    image_cached_input: '图片缓存输入', image_output: '图片输出',
  },
  contains_video_input: { true: '含视频输入', false: '无视频输入' },
};

function mediaBillingUnit(unit: string) {
  return unit === 'usd_per_million_tokens' ? '1M tokens' : unit;
}

function pricingRuleLabel(conditions: Record<string, string>, t: (key: string) => string) {
  return Object.entries(conditions)
    .map(([key, value]) => t(conditionLabels[key]?.[value] ?? (key === 'resolution' ? value : `${key}: ${value}`)))
    .join(' · ');
}

function supportedOptionsLabel(item: UserModelCatalogItem, t: (key: string, values?: Record<string, string | number>) => string) {
  const options = item.supported_options;
  if (!options) return '';
  if (item.modality === 'image') {
    return [
      options.sizes?.join(' / '), options.qualities?.join(' / '),
      options.response_formats?.join(' / '),
      options.min_count && options.max_count ? t('{{min}}-{{max}} 张', { min: options.min_count, max: options.max_count }) : '',
    ].filter(Boolean).join(' · ');
  }
  return [
    options.resolutions?.join(' / '),
    options.duration_seconds?.map((duration) => t('{{count}} 秒', { count: duration })).join(' / '),
    options.supports_video_input ? t('支持视频输入') : t('无视频输入'),
  ].filter(Boolean).join(' · ');
}

function matchesSearch(item: UserModelCatalogItem, normalized: string, t: (key: string) => string) {
  if (normalized.length === 0) {
    return true;
  }
  const vendorKey = normalizeVendorGroupKey(item.provider_family, item.provider_name);
  return [
    item.model_name,
    item.provider_name,
    item.provider_family,
    item.modality ?? 'text',
    ...vendorSearchTerms(vendorKey, item.provider_name),
    ...item.supported_endpoint_types.flatMap((endpoint) => [
      endpoint,
      endpointDetails[endpoint].endpoint,
      endpointDetails[endpoint].label,
      t(endpointDetails[endpoint].label),
    ]),
  ].some((value) => value.toLocaleLowerCase().includes(normalized));
}

export function SupportedModelsPage() {
  const { t } = useLocale();
  const [catalog, setCatalog] = useState<UserModelCatalogItem[]>([]);
  const [displayRate, setDisplayRate] = useState<number | undefined>();
  const [displayReference, setDisplayReference] = useState<DisplayFXReference>();
  const { display, setCurrency } = usePriceDisplay(displayRate, displayReference);
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading');
  const [query, setQuery] = useState('');
  const [selectedVendor, setSelectedVendor] = useState('');
  const [copyStatus, setCopyStatus] = useState<{
    modelName: string;
    state: 'success' | 'error';
  } | null>(null);
  const copyAttempt = useRef(0);

  useEffect(() => {
    let active = true;
    void apiClient
      .getResponse<unknown>('/user/models')
      .then(parseUserModelCatalog)
      .then((response) => {
        if (active) {
          setCatalog(sortCatalogByRecency(response.catalog));
          setDisplayRate(response.display_cny_per_unit);
          setDisplayReference(response.display_fx);
          setStatus('ready');
        }
      })
      .catch(() => {
        if (active) {
          setStatus('error');
        }
      });

    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    copyAttempt.current += 1;
    setCopyStatus(null);
  }, [selectedVendor, query]);

  const vendorGroups = useMemo(
    () =>
      groupCatalogByVendor(catalog, (item) => ({
        family: item.provider_family,
        label: item.provider_name || t('其他'),
      })),
    [catalog, t],
  );

  const activeVendor = useMemo(
    () => (vendorGroups.some((group) => group.key === selectedVendor) ? selectedVendor : (vendorGroups[0]?.key ?? '')),
    [vendorGroups, selectedVendor],
  );

  const normalizedQuery = query.trim().toLocaleLowerCase();
  const isSearching = normalizedQuery.length > 0;

  const visibleModels = useMemo(() => {
    if (isSearching) {
      return catalog.filter((item) => matchesSearch(item, normalizedQuery, t));
    }
    return vendorGroups.find((group) => group.key === activeVendor)?.models ?? [];
  }, [catalog, vendorGroups, activeVendor, isSearching, normalizedQuery, t]);

  async function copyModelID(modelName: string) {
    const attempt = ++copyAttempt.current;
    setCopyStatus(null);
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error('Clipboard unavailable');
      }
      await navigator.clipboard.writeText(modelName);
      if (attempt === copyAttempt.current) {
        setCopyStatus({ modelName, state: 'success' });
      }
    } catch {
      if (attempt === copyAttempt.current) {
        setCopyStatus({ modelName, state: 'error' });
      }
    }
  }

  return (
    <div className="console-page">
      <header className="console-page__header">
        <div>
          <p className="console-eyebrow">{t('服务目录')}</p>
          <h1>{t('模型支持')}</h1>
        </div>
        <p>{t('仅展示当前账户分组实际可调用的公开模型与实时售价。')}</p>
      </header>

      <section className="console-section" aria-labelledby="supported-models-heading">
        <div className="console-section__heading">
          <div>
            <p className="console-eyebrow">{t('当前账户')}</p>
            <h2 id="supported-models-heading">{t('可调用模型')}</h2>
          </div>
          {status === 'ready' && <span>{t('{{count}} 个可用模型', { count: catalog.length })}</span>}
        </div>

        <div className="model-support-billing-note">
          <UsageBillingNote />
        </div>

        <aside className="model-support-offer" aria-label={t('价格说明')}>
          <strong>{t('逐项查看实际售价与官网参考')}</strong>
          <span>{t('售价以当前公开目录为准；不同规格、阶梯和缓存分别计价，不承诺全站统一折扣。')}</span>
        </aside>
        <PriceCurrencyControl display={display} onChange={setCurrency} />

        {status === 'loading' && (
          <div className="console-state" aria-live="polite" aria-busy="true">
            {t('正在加载模型目录...')}
          </div>
        )}
        {status === 'error' && (
          <div className="console-state console-state--error" role="alert">
            <TriangleAlert aria-hidden="true" size={19} />
            {t('模型目录加载失败，请刷新后重试。')}
          </div>
        )}
        {status === 'ready' && catalog.length === 0 && (
          <div className="console-state">{t('当前账户暂无可调用模型。')}</div>
        )}
        {status === 'ready' && catalog.length > 0 && (
          <>
            <div className="model-support-toolbar">
              <div aria-label={t('厂商分类')} className="model-support-categories" role="tablist">
                {vendorGroups.map((group) => {
                  const selected = !isSearching && activeVendor === group.key;
                  return (
                    <button
                      aria-selected={selected}
                      className={selected ? 'is-active' : undefined}
                      key={group.key}
                      role="tab"
                      type="button"
                      onClick={() => {
                        setSelectedVendor(group.key);
                        setQuery('');
                      }}
                    >
                      {group.label}
                      <span className="model-support-categories__count" aria-hidden="true">{group.models.length}</span>
                    </button>
                  );
                })}
              </div>
              <label className="model-support-search">
                <Search aria-hidden="true" size={17} />
                <input
                  aria-label={t('搜索模型')}
                  placeholder={t('搜索厂商、模型 ID 或协议')}
                  type="search"
                  value={query}
                  onChange={(event) => setQuery(event.target.value)}
                />
              </label>
              <span className="model-support-result-count">
                {isSearching
                  ? t('跨厂商搜索：显示 {{visible}} / {{total}}', { visible: visibleModels.length, total: catalog.length })
                  : t('显示 {{visible}} / {{total}}', { visible: visibleModels.length, total: catalog.length })}
              </span>
              <span className="model-support-copy-status" role="status" aria-live="polite">
                {copyStatus?.state === 'success' && t('{{name}} 已复制', { name: copyStatus.modelName })}
                {copyStatus?.state === 'error' &&
                  t('{{name}} 复制失败，请手动复制', { name: copyStatus.modelName })}
              </span>
            </div>

            {visibleModels.length === 0 ? (
              <div className="console-state">{t('没有符合筛选条件的模型。')}</div>
            ) : (
              <div className="console-table-wrap model-support-table-wrap">
                <table className="console-table model-support-table" role="table">
                  <thead role="rowgroup">
                    <tr role="row">
                      <th role="columnheader" scope="col">{t('模型 ID')}</th>
                      <th role="columnheader" scope="col">{t('厂商')}</th>
                      <th role="columnheader" scope="col">{t('接口协议')}</th>
                      <th role="columnheader" scope="col">{t('调用地址')}</th>
                      <th role="columnheader" scope="col">{t('售价明细')}</th>
                      <th role="columnheader" scope="col">{t('操作')}</th>
                    </tr>
                  </thead>
                  <tbody role="rowgroup">
                    {visibleModels.map((item) => {
                      const details = item.supported_endpoint_types.map((endpoint) => endpointDetails[endpoint]);
                      const media = item.modality === 'image' || item.modality === 'video';
                      return (
                        <tr key={item.model_name} role="row">
                          <td role="cell">
                            <span aria-hidden="true" className="model-cell-label">{t('模型 ID')}</span>
                            <code>{item.model_name}</code>
                            <ModelConnectivityBadge status={item.connectivity_status} />
                          </td>
                          <td role="cell">
                            <span aria-hidden="true" className="model-cell-label">{t('厂商')}</span>
                            <span className="model-provider">{item.provider_name}</span>
                          </td>
                          <td role="cell">
                            <span aria-hidden="true" className="model-cell-label">{t('接口协议')}</span>
                            <span>{details.map((detail) => t(detail.label)).join(' / ')}</span>
                          </td>
                          <td role="cell">
                            <span aria-hidden="true" className="model-cell-label">{t('调用地址')}</span>
                            <div>
                              {details.map((detail) => (
                                <div key={detail.endpoint}><code>{detail.endpoint}</code></div>
                              ))}
                            </div>
                          </td>
                          <td className="model-price-cell" role="cell">
                            <span aria-hidden="true" className="model-cell-label">{t('售价明细')}</span>
                            {item.image_sale ? (
                              <ImageSalePricing name={item.model_name} sale={item.image_sale} display={display} />
                            ) : media ? (
                              <div className="model-media-pricing">
                                <small>{supportedOptionsLabel(item, t)}</small>
                                <ul aria-label={t('{{name}} 条件售价', { name: item.model_name })} className="model-price-list">
                                  {item.pricing_rules?.map((rule) => (
                                    <li key={rule.id}>
                                      <span>{pricingRuleLabel(rule.conditions, t)}</span>
                                      <strong>
                                        {Object.values(rule.sale_usd).map((value) =>
                                          formatPrice(value, mediaBillingUnit(rule.billing_unit), display),
                                        ).join(' / ')}
                                      </strong>
                                    </li>
                                  ))}
                                </ul>
                              </div>
                            ) : item.token_price_rules ? (
                              <ul aria-label={t('{{name}} 分档售价', { name: item.model_name })} className="model-price-list model-token-tier-list">
                                {item.token_price_rules.map((rule, index) => (
                                  <li key={`${item.model_name}-tier-${index}`}>
                                    <span className="model-token-tier-condition">
                                      {rule.conditions.length === 0 ? t('默认价格') : rule.conditions.map((condition) => t(condition)).join(' · ')}
                                    </span>
                                    {orderedBillingDimensions(item.billing_dimensions).map((dimension) => {
                                      const price = billingDimensionDetail(dimension);
                                      return (
                                        <div className="model-token-tier-price" key={dimension}>
                                          <span>{t(price.label)}</span>
                                          <strong>{formatPrice(rule.sale_usd[dimension], t(price.unit), display)}</strong>
                                        </div>
                                      );
                                    })}
                                  </li>
                                ))}
                              </ul>
                            ) : (
                              <ul aria-label={t('{{name}} 售价', { name: item.model_name })} className="model-price-list">
                                {orderedBillingDimensions(item.billing_dimensions).map((dimension) => {
                                  const price = billingDimensionDetail(dimension);
                                  return (
                                    <li key={dimension}>
                                      <span>{t(price.label)}</span>
                                      <strong>{formatPrice(item.sale_usd[dimension], t(price.unit), display)}</strong>
                                    </li>
                                  );
                                })}
                              </ul>
                            )}
                            {item.order_rounding && <OrderRoundingNote rule={item.order_rounding} />}
                            {!item.image_sale && <OfficialPriceReference reference={item.official_reference} />}
                          </td>
                          <td className="model-support-actions" role="cell">
                            <span aria-hidden="true" className="model-cell-label">{t('操作')}</span>
                            {item.modality === 'text' && item.supported_endpoint_types.includes('openai') && (
                              <a
                                aria-label={t('测试 {{name}}', { name: item.model_name })}
                                className="console-icon-action model-test"
                                href={`/console/test?model=${encodeURIComponent(item.model_name)}`}
                                title={t('立即测试')}
                              >
                                {t('测试')}
                              </a>
                            )}
                            <button
                              aria-label={t('复制 {{name}}', { name: item.model_name })}
                              className="console-icon-action model-copy"
                              title={t('复制模型 ID')}
                              type="button"
                              onClick={() => void copyModelID(item.model_name)}
                            >
                              <Copy aria-hidden="true" size={16} />
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </>
        )}
      </section>
    </div>
  );
}
