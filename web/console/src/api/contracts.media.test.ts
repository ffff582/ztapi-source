import { describe, expect, it } from 'vitest';
import { parsePricingModels, parseUserModelCatalog } from './contracts';
import { fullTierNativeImageAccountCatalog, nativeImagePublicPricing } from '../features/models/native-image-pricing.fixture';

function mediaItem(modality: 'image' | 'video', overrides: Record<string, unknown> = {}) {
  const image = modality === 'image';
  return {
    modality,
    model_name: image ? 'zt-gp-image-2' : 'zt-seedance-2',
    provider_family: image ? 'openai' : 'seedance',
    provider_name: image ? 'OpenAI' : 'Seedance',
    protocol: 'openai_compatible',
    enable_groups: ['default'],
    supported_endpoint_types: [image ? 'images' : 'video-tasks'],
    input_price_per_million: '',
    output_price_per_million: '',
    billing_dimensions: [],
    sale_usd: {},
    billing_rule: 'multi_dimension',
    pricing_version: image ? 'ztapi-snapshot-101' : 'ztapi-snapshot-102',
    supported_options: image
      ? {
          sizes: ['1024x1024', '512x512'],
          qualities: ['standard'],
          render_options: [
            { aspect_ratio: '1:1', resolution: '1K', size: '1024x1024', quality: 'standard' },
          ],
          response_formats: ['url'],
          min_count: 1,
          max_count: 2,
        }
      : {
          resolutions: ['720p'],
          duration_seconds: [5],
          supports_video_input: false,
        },
    pricing_rules: image
      ? [
          {
            id: 'image_output',
            conditions: { token_bucket: 'image_output' },
            billing_unit: 'usd_per_million_tokens',
            sale_usd: { image_output: '39.00' },
          },
        ]
      : [
          {
            id: '720p_video_false',
            conditions: { resolution: '720p', contains_video_input: 'false' },
            billing_unit: 'usd_per_million_tokens',
            sale_usd: { input_tokens: '10.4192129630' },
          },
        ],
    billing_unit: 'usd_per_million_tokens',
    ...overrides,
  };
}

function envelope<T extends { model_name: string }>(item: T) {
  return { success: true, data: [item.model_name], catalog: [item] };
}

describe('Media catalog contract', () => {
  it('keeps all nine native size/quality pairs in the account and pricing catalogs', () => {
    const { catalog } = fullTierNativeImageAccountCatalog;
    const publicModels = catalog.map((item) => ({ ...nativeImagePublicPricing.data[0], ...item }));
    expect(parseUserModelCatalog(fullTierNativeImageAccountCatalog).catalog.map((item) =>
      item.supported_options?.render_options?.length)).toEqual([9, 9, 9]);
    expect(parsePricingModels(publicModels).map((item) =>
      item.supported_options?.render_options?.length)).toEqual([9, 9, 9]);
  });

  it('rejects duplicate wire pairs for native images and ambiguous display pairs for other contracts', () => {
    const item = fullTierNativeImageAccountCatalog.catalog[0];
    const duplicate = {
      ...item, supported_options: {
        ...item.supported_options, render_options: [...item.supported_options.render_options, item.supported_options.render_options[0]],
      },
    };
    expect(() => parseUserModelCatalog(envelope(duplicate))).toThrow();
    const sharedPresentation = {
      ...item, supported_options: {
        ...item.supported_options, render_options: item.supported_options.render_options.map((option) => ({ ...option, resolution: '1K' })),
      },
    };
    expect(parseUserModelCatalog(envelope(sharedPresentation)).catalog[0].supported_options?.render_options).toHaveLength(9);
    expect(() => parseUserModelCatalog(envelope({ ...sharedPresentation, model_name: 'other-image-model' }))).toThrow();
  });

  it.each(['image', 'video'] as const)('accepts a complete %s catalog item', (modality) => {
    const parsed = parseUserModelCatalog(envelope(mediaItem(modality))).catalog[0];
    expect(parsed.modality).toBe(modality);
    expect(parsed.pricing_rules).toHaveLength(1);
    expect(parsed.billing_unit).toBe('usd_per_million_tokens');
    expect(parsed.supported_options).toBeDefined();
  });

  it('accepts a complete multi-reference image edit capability', () => {
    const parsed = parseUserModelCatalog(envelope(mediaItem('image', {
      supported_options: {
        sizes: ['1024x1024'],
        qualities: ['standard'],
        response_formats: ['url'],
        min_count: 1,
        max_count: 10,
        supports_edits: true,
        edit_input: {
          max_files: 15,
          max_bytes: 20 * 1024 * 1024,
          max_total_bytes: 256 * 1024 * 1024,
          mime_types: ['image/jpeg', 'image/png', 'image/webp'],
        },
      },
    }))).catalog[0];
    expect(parsed.supported_options).toMatchObject({
      supports_edits: true,
      edit_input: { max_files: 15, max_bytes: 20 * 1024 * 1024, max_total_bytes: 256 * 1024 * 1024 },
      max_count: 10,
    });
  });

  it('accepts render options that map display controls to upstream selectors', () => {
    const parsed = parseUserModelCatalog(envelope(mediaItem('image', {
      supported_options: {
        sizes: ['1024x1024', '1536x1024'],
        qualities: ['standard', 'hd'],
        render_options: [
          { aspect_ratio: '1:1', resolution: '1K', size: '1024x1024', quality: 'standard' },
          { aspect_ratio: '3:2', resolution: '2K', size: '1536x1024', quality: 'hd' },
        ],
        response_formats: ['url'],
        min_count: 1,
        max_count: 10,
      },
    }))).catalog[0];
    expect(parsed.supported_options?.render_options).toEqual([
      { aspect_ratio: '1:1', resolution: '1K', size: '1024x1024', quality: 'standard' },
      { aspect_ratio: '3:2', resolution: '2K', size: '1536x1024', quality: 'hd' },
    ]);
  });

  it('rejects ambiguous render options that map the same display choice twice', () => {
    expect(() => parseUserModelCatalog(envelope(mediaItem('image', {
      supported_options: {
        sizes: ['1024x1024'],
        qualities: ['standard'],
        render_options: [
          { aspect_ratio: '1:1', resolution: '1K', size: '1024x1024', quality: 'standard' },
          { aspect_ratio: '1:1', resolution: '1K', size: '1024x1024', quality: 'standard' },
        ],
        response_formats: ['url'],
        min_count: 1,
        max_count: 1,
      },
    })))).toThrow();
  });

  it('rejects image edit capabilities beyond the published limits', () => {
    expect(() => parseUserModelCatalog(envelope(mediaItem('image', {
      supported_options: {
        sizes: ['1024x1024'],
        qualities: ['standard'],
        response_formats: ['url'],
        min_count: 1,
        max_count: 11,
        supports_edits: true,
        edit_input: {
          max_files: 16,
          max_bytes: 20 * 1024 * 1024,
          max_total_bytes: 256 * 1024 * 1024,
          mime_types: ['image/png'],
        },
      },
    })))).toThrow();
  });

  it.each([
    ['video with chat endpoint', 'video', { supported_endpoint_types: ['openai'] }],
    ['image with video endpoint', 'image', { supported_endpoint_types: ['video-tasks'] }],
    ['conditional price without billing unit', 'video', { billing_unit: '' }],
    ['rule without conditions', 'video', { pricing_rules: [{ id: 'bad', conditions: {}, billing_unit: 'usd_per_million_tokens', sale_usd: { input_tokens: '1' } }] }],
    ['rule billing unit mismatch', 'image', { pricing_rules: [{ id: 'bad', conditions: { token_bucket: 'image_output' }, billing_unit: 'usd_per_image', sale_usd: { image_output: '1' } }] }],
    ['image without sizes', 'image', { supported_options: { qualities: ['standard'], response_formats: ['url'], min_count: 1, max_count: 2 } }],
    ['video without duration', 'video', { supported_options: { resolutions: ['720p'], supports_video_input: false } }],
    ['media with token prices', 'image', { input_price_per_million: '1', sale_usd: { input_tokens: '1' } }],
  ])('rejects %s', (_name, modality, overrides) => {
    expect(() => parseUserModelCatalog(envelope(mediaItem(modality as 'image' | 'video', overrides)))).toThrow();
  });
});
