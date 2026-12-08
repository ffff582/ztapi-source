import { Check, ChevronDown, Copy, Cpu, Search, TriangleAlert } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { apiClient } from '../../api/client';
import {
  getPublicModelFamily,
  parsePricingEnvelope,
  parseRuntimeStatus,
  type PricingEnvelope,
  type PricingModel,
  type DisplayFXReference,
} from '../../api/contracts';
import { PublicHeader } from '../../components/layout/PublicHeader';
import { ResourceDisclosureNotice } from '../../components/ResourceDisclosureNotice';
import { useLocale } from '../../i18n/locale';
import { copyTextToClipboard } from '../../utils/clipboard';
import { usePublicPageMeta } from '../../utils/pageMeta';
import {
  groupCatalogByVendor,
  normalizeVendorGroupKey,
  vendorSearchTerms,
} from './catalog-order';
import { modelOfficialDiscount, modelPriceDetails, type ModelPriceDetail } from './pricing';
import { OfficialPriceComparison, OfficialPriceReference } from './OfficialPriceReference';
import { PriceCurrencyControl, usePriceDisplay } from './PriceCurrencyControl';
import { ImageSalePricing } from './ImageSalePricing';
import { OrderRoundingNote } from './OrderRoundingNote';
import { ModelConnectivityBadge } from './ModelConnectivityBadge';

type ModelModalityFilter = 'all' | 'text' | 'image' | 'video' | 'embedding';

const modalityFilters: { id: ModelModalityFilter; label: string }[] = [
  { id: 'all', label: '全部类型' },
  { id: 'text', label: '文本模型' },
  { id: 'image', label: '图片生成' },
  { id: 'video', label: '视频生成' },
  { id: 'embedding', label: '向量模型' },
];

function modelModality(model: PricingModel): Exclude<ModelModalityFilter, 'all'> {
  if (model.modality === 'image') return 'image';
  if (model.modality === 'video') return 'video';
  if (model.modality === 'embedding' || model.supported_endpoint_types?.includes('embeddings')) return 'embedding';
  return 'text';
}

function resolvePublicVendor(model: PricingModel, fallbackOther: string) {
  const legacyFamily = getPublicModelFamily(model.model_name, model.owner_by);
  const family = model.provider_family ?? legacyFamily ?? (model.owner_by || 'other');
  const label = model.vendor_name ?? legacyFamily ?? (model.owner_by || fallbackOther);
  return { family, label };
}

function matchesPublicSearch(model: PricingModel, needle: string, fallbackOther: string) {
  if (!needle) return true;
  const { family, label } = resolvePublicVendor(model, fallbackOther);
  const key = normalizeVendorGroupKey(family, label);
  return [
    model.model_name,
    model.vendor_name,
    model.provider_family,
    model.owner_by,
    model.description,
    ...(model.supported_endpoint_types ?? []),
    ...vendorSearchTerms(key, label),
  ].some((value) => value?.toLocaleLowerCase().includes(needle));
}

function primaryPrices(prices: ModelPriceDetail[]) {
  const input = prices.find((price) => price.dimension === 'input_tokens') ?? prices[0];
  const output = prices.find((price) => price.dimension === 'output_tokens' && price.key !== input?.key)
    ?? prices.find((price) => price.key !== input?.key);
  return [input, output].filter((price): price is ModelPriceDetail => Boolean(price));
}

const endpointBadges: Record<string, string> = {
  openai: 'OpenAI /v1',
  'openai-response': 'Responses',
  responses: 'Responses',
  anthropic: 'Anthropic',
  gemini: 'Gemini',
  embeddings: 'Embeddings',
  images: 'Images',
  'image-generation': 'Images',
  'video-tasks': 'Video',
};

function resolveProtocolBadges(model: PricingModel): string[] {
  const raw = model.supported_endpoint_types ?? [];
  const seen = new Set<string>();
  for (const item of raw) {
    const label = endpointBadges[item.toLowerCase()];
    if (label) seen.add(label);
  }
  return [...seen].slice(0, 3);
}

export function ModelsPage() {
  const { t } = useLocale();
  const [pricing, setPricing] = useState<PricingEnvelope | null>(null);
  const [quotaPerUnit, setQuotaPerUnit] = useState<number | null>(null);
  const [displayRate, setDisplayRate] = useState<number | undefined>();
  const [displayReference, setDisplayReference] = useState<DisplayFXReference>();
  const { display, setCurrency } = usePriceDisplay(displayRate, displayReference);
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading');
  const [query, setQuery] = useState('');
  const [selectedVendor, setSelectedVendor] = useState('');
  const [modality, setModality] = useState<ModelModalityFilter>('all');
  const [copiedModel, setCopiedModel] = useState<string | null>(null);
  const copyResetRef = useRef<number | null>(null);

  usePublicPageMeta({
    title: t('模型与价格 — 实时公开目录、输入输出与缓存单价对比 | ZTAPI'),
    description: t('按厂商与模型类型查询 ZTAPI 实时公开模型目录，对比输入、输出、缓存单价与官网参考价，支持人民币参考换算与一键复制模型 ID。'),
    canonicalPath: '/models',
  });

  useEffect(() => {
    return () => {
      if (copyResetRef.current !== null) {
        window.clearTimeout(copyResetRef.current);
      }
    };
  }, []);

  async function handleCopyModel(modelName: string) {
    if (copyResetRef.current !== null) {
      window.clearTimeout(copyResetRef.current);
    }
    try {
      await copyTextToClipboard(modelName);
      setCopiedModel(modelName);
      copyResetRef.current = window.setTimeout(() => setCopiedModel(null), 2000);
    } catch {
      setCopiedModel(null);
    }
  }

  useEffect(() => {
    let active = true;
    void Promise.all([
      apiClient.getResponse<unknown>('/pricing').then(parsePricingEnvelope),
      apiClient.get<unknown>('/status').then(parseRuntimeStatus),
    ])
      .then(([pricingValue, statusValue]) => {
        if (active) {
          setPricing(pricingValue);
          setQuotaPerUnit(statusValue.quota_per_unit);
          setDisplayRate(statusValue.usd_exchange_rate);
          setDisplayReference(statusValue.display_fx);
          setStatus('ready');
        }
      })
      .catch(() => {
        if (active) setStatus('error');
      });
    return () => { active = false; };
  }, []);

  const otherLabel = t('其他');
  const vendorGroups = useMemo(
    () => groupCatalogByVendor(pricing?.models ?? [], (model) => resolvePublicVendor(model, otherLabel)),
    [pricing, otherLabel],
  );

  const activeVendor = useMemo(
    () => (vendorGroups.some((group) => group.key === selectedVendor) ? selectedVendor : (vendorGroups[0]?.key ?? '')),
    [vendorGroups, selectedVendor],
  );

  const needle = query.trim().toLocaleLowerCase();
  const isSearching = needle.length > 0;

  const baseGroups = useMemo(() => {
    if (isSearching) {
      return vendorGroups
        .map((group) => ({
          ...group,
          models: group.models.filter((model) => matchesPublicSearch(model, needle, otherLabel)),
        }))
        .filter((group) => group.models.length > 0);
    }
    return vendorGroups.filter((group) => group.key === activeVendor);
  }, [vendorGroups, isSearching, needle, activeVendor, otherLabel]);

  const availableModalities = useMemo(() => {
    const counts: Record<ModelModalityFilter, number> = { all: 0, text: 0, image: 0, video: 0, embedding: 0 };
    for (const group of baseGroups) {
      for (const model of group.models) {
        counts.all += 1;
        counts[modelModality(model)] += 1;
      }
    }
    const distinctCount = (['text', 'image', 'video', 'embedding'] as const).filter((id) => counts[id] > 0).length;
    return { counts, showFilter: distinctCount > 1 };
  }, [baseGroups]);

  const effectiveModality = availableModalities.showFilter && availableModalities.counts[modality] > 0 ? modality : 'all';

  const grouped = useMemo(
    () =>
      baseGroups
        .map((group) => ({
          ...group,
          models:
            effectiveModality === 'all'
              ? group.models
              : group.models.filter((model) => modelModality(model) === effectiveModality),
        }))
        .filter((group) => group.models.length > 0),
    [baseGroups, effectiveModality],
  );

  const visibleModelCount = useMemo(
    () => grouped.reduce((sum, group) => sum + group.models.length, 0),
    [grouped],
  );
  const publicModelCount = pricing?.models.length ?? 0;

  return (
    <div className="models-page">
      <PublicHeader />
      <main>
        <section className="models-masthead">
          <div className="public-shell models-masthead__inner">
            <p className="console-eyebrow">{t('实时公开目录')}</p>
            <h1>{t('模型与价格')}</h1>
            <p>{t('按模型查价格，按规格看明细，一键复制标准公开模型 ID 即可接入。')}</p>
          </div>
        </section>

        <ResourceDisclosureNotice />

        <section className="models-catalog public-shell" aria-label={t('公开模型目录')}>
          <aside className="catalog-offer" aria-label={t('价格说明')}>
            <strong>{t('逐项查看实际售价与官网参考')}</strong>
            <span>{t('售价以当前公开目录为准；不同规格、阶梯和缓存分别计价，不承诺全站统一折扣。')}</span>
          </aside>
          <PriceCurrencyControl display={display} onChange={setCurrency} />

          <div className="catalog-tools">
            <div className="catalog-tools__heading">
              <div>
                <span className="console-eyebrow">{t('实时售价')}</span>
                <h2>{t('选模型，查价格')}</h2>
              </div>
              {status === 'ready' && (
                <span>
                  {isSearching
                    ? t('跨厂商搜索：显示 {{visible}} / {{total}}', { visible: visibleModelCount, total: publicModelCount })
                    : t('显示 {{visible}} / {{total}}', { visible: visibleModelCount, total: publicModelCount })}
                </span>
              )}
            </div>
            <div className="catalog-tools__controls">
              {status === 'ready' && vendorGroups.length > 0 && (
                <div className="catalog-categories" role="tablist" aria-label={t('厂商分类')}>
                  {vendorGroups.map((group) => {
                    const selected = !isSearching && activeVendor === group.key;
                    return (
                      <button
                        key={group.key}
                        type="button"
                        role="tab"
                        aria-selected={selected}
                        className={selected ? 'is-active' : undefined}
                        onClick={() => {
                          setSelectedVendor(group.key);
                          setQuery('');
                          setModality('all');
                        }}
                      >
                        {group.label}
                        <span className="catalog-categories__count" aria-hidden="true">{group.models.length}</span>
                      </button>
                    );
                  })}
                </div>
              )}
              <label className="catalog-search">
                <Search aria-hidden="true" size={17} />
                <input
                  type="search"
                  aria-label={t('搜索模型')}
                  placeholder={t('搜索厂商、模型 ID 或协议')}
                  value={query}
                  onChange={(event) => setQuery(event.target.value)}
                />
              </label>
            </div>
            {status === 'ready' && availableModalities.showFilter && (
              <div className="catalog-categories" aria-label={t('模型类型')}>
                {modalityFilters
                  .filter((item) => item.id === 'all' || availableModalities.counts[item.id] > 0)
                  .map((item) => (
                    <button
                      key={item.id}
                      type="button"
                      className={effectiveModality === item.id ? 'is-active' : undefined}
                      aria-pressed={effectiveModality === item.id}
                      onClick={() => setModality(item.id)}
                    >
                      {t(item.label)}
                      <span className="catalog-categories__count" aria-hidden="true">{availableModalities.counts[item.id]}</span>
                    </button>
                  ))}
              </div>
            )}
          </div>

          {status === 'loading' && (
            <div className="catalog-state" aria-live="polite" aria-busy="true">
              <Cpu aria-hidden="true" size={22} />{t('正在加载模型价格...')}
            </div>
          )}
          {status === 'error' && (
            <div className="catalog-state catalog-state--error" role="alert">
              <TriangleAlert aria-hidden="true" size={22} />{t('模型价格加载失败，请稍后重试。')}
            </div>
          )}
          {status === 'ready' && publicModelCount === 0 && <div className="catalog-state">{t('当前没有可展示的公开模型。')}</div>}
          {status === 'ready' && publicModelCount > 0 && visibleModelCount === 0 && (
            <div className="catalog-state">{t('没有符合筛选条件的模型。')}</div>
          )}

          {status === 'ready' && pricing !== null && quotaPerUnit !== null && grouped.map((group) => (
            <section className="catalog-family" key={group.key}>
              <div className="catalog-family__heading">
                <h2>{group.label}</h2>
                <span>{t('{{count}} 个模型', { count: group.models.length })}</span>
              </div>
              <div className="catalog-models">
                {group.models.map((model) => {
                  const prices = modelPriceDetails(model, pricing, quotaPerUnit, display);
                  const headlinePrices = model.image_sale ? (model.image_sale.version === 2 ? prices : [prices[0], prices[2]]) : primaryPrices(prices);
                  const quoted = model.official_reference?.kind === 'supplier_quoted_official';
                  const discount = quoted ? null : modelOfficialDiscount(prices);
                  const referenceLabel = quoted ? '报价表官网基准' : '官网参考价';
                  const protocols = resolveProtocolBadges(model);
                  const isCopied = copiedModel === model.model_name;
                  return (
                    <article className={`catalog-model${model.image_sale ? ' catalog-model--image-sale' : ''}`} key={model.model_name} aria-label={model.model_name}>
                      <details>
                        <summary>
                          <span className="catalog-model__identity">
                            <span className="catalog-model__title-row">
                              <code>{model.model_name}</code>
                              <button
                                type="button"
                                className="catalog-model__copy-btn"
                                onClick={(event) => {
                                  event.preventDefault();
                                  event.stopPropagation();
                                  void handleCopyModel(model.model_name);
                                }}
                                aria-label={t('复制 {{name}}', { name: model.model_name })}
                                title={t('复制 {{name}}', { name: model.model_name })}
                              >
                                {isCopied ? <Check aria-hidden="true" size={14} /> : <Copy aria-hidden="true" size={14} />}
                              </button>
                            </span>
                            <span className="catalog-model__meta-row">
                              <ModelConnectivityBadge status={model.connectivity_status} />
                              <span>{t(modalityFilters.find((item) => item.id === modelModality(model))?.label ?? '文本模型')}</span>
                              {protocols.map((protocol) => (
                                <span className="catalog-model__protocol" key={protocol}>{protocol}</span>
                              ))}
                            </span>
                          </span>
                          <span className="catalog-model__preview">
                            {headlinePrices.map((price) => (
                              <span className="catalog-model__metric" key={price.key}>
                                <small>{t(price.label)}</small><strong>{t(price.price)}</strong>
                              </span>
                            ))}
                          </span>
                          <span className="catalog-model__end">
                            {discount && <span className="catalog-model__discount">{t('官方 {{discount}} 折', { discount })}</span>}
                            <span className="catalog-model__more">{t('查看完整价格')}<ChevronDown aria-hidden="true" size={16} /></span>
                          </span>
                        </summary>
                        <div className="catalog-model__detail">
                          <div className="catalog-model__detail-actions">
                            <button
                              type="button"
                              className="catalog-model__detail-copy"
                              onClick={() => void handleCopyModel(model.model_name)}
                            >
                              {isCopied ? <Check aria-hidden="true" size={14} /> : <Copy aria-hidden="true" size={14} />}
                              <span>{isCopied ? t('{{name}} 已复制', { name: model.model_name }) : t('复制模型 ID')}</span>
                            </button>
                            <Link className="catalog-model__detail-guide" to="/docs/integration#clients">
                              {t('客户端接入配置')}
                            </Link>
                          </div>
                          {model.description && <p>{model.description}</p>}
                          {model.image_sale ? (
                            <ImageSalePricing name={model.model_name} sale={model.image_sale} display={display} />
                          ) : <>
                          <div className="catalog-model__price-head"><span>{t('规格')}</span><span>{t('我们的价格')}</span><span>{t(referenceLabel)}</span></div>
                          <ul className="catalog-model__price-list" aria-label={t('{{name}} 售价', { name: model.model_name })}>
                            {prices.map((price) => (
                              <li key={price.key}>
                                <span>{t(price.label)}</span>
                                <span className="catalog-model__sale"><small>{t('我们的价格')}</small><strong>{t(price.price)}</strong></span>
                                <span className="catalog-model__official">
                                  <small>{t(referenceLabel)}</small>{price.officialPrice ? t(price.officialPrice) : t('暂无官网参考')}
                                  <OfficialPriceComparison price={price} quoted={quoted} />
                                </span>
                              </li>
                            ))}
                          </ul>
                          {model.order_rounding && <OrderRoundingNote rule={model.order_rounding} />}
                          <OfficialPriceReference reference={model.official_reference} />
                          <small>{t('仅比较同模型、同规格的已提供参考价；参考价不是来源认证，也不保证为官网现价。')}</small>
                          </>}
                        </div>
                      </details>
                    </article>
                  );
                })}
              </div>
            </section>
          ))}
        </section>
      </main>
    </div>
  );
}
