const billingUnit = 'usd_per_million_tokens';

const nativeImage = {
  model_name: 'zt-gp-image-2',
  modality: 'image',
  provider_family: 'openai',
  enable_groups: ['default'],
  supported_endpoint_types: ['images'],
  input_price_per_million: '',
  output_price_per_million: '',
  billing_dimensions: [],
  sale_usd: {},
  billing_rule: 'multi_dimension',
  billing_unit: billingUnit,
  pricing_version: 'fixture-native-image-v1',
  official_reference: {
    kind: 'official_snapshot',
    url: 'https://developers.openai.com/api/docs/pricing',
    checked_at: '2026-12-11',
  },
  supported_options: {
    sizes: ['1024x1024'],
    qualities: ['low'],
    response_formats: ['b64_json'],
    min_count: 1,
    max_count: 1,
    supports_edits: false,
  },
  pricing_rules: [
    ['text_input', '3.9', '5'],
    ['text_cached_input', '0.975', '1.25'],
    ['image_input', '6.24', '8'],
    ['image_cached_input', '1.56', '2'],
    ['image_output', '23.4', '30'],
  ].map(([bucket, sale, official]) => ({
    id: `generation_${bucket}`,
    conditions: { image_operation: 'generation', token_bucket: bucket },
    billing_unit: billingUnit,
    sale_usd: { [bucket]: sale },
    official_usd: { [bucket]: official },
  })),
};

export const nativeImagePublicPricing = {
  success: true,
  data: [{
    ...nativeImage,
    vendor_name: 'OpenAI',
    quota_type: 0,
    model_ratio: 0,
    model_price: 0,
    owner_by: '',
    completion_ratio: 0,
  }],
  group_ratio: { default: 1 },
  usable_group: { default: 'Default' },
  pricing_version: nativeImage.pricing_version,
};

export const nativeImageAccountCatalog = {
  success: true,
  data: [nativeImage.model_name],
  catalog: [{ ...nativeImage, provider_name: 'OpenAI', protocol: 'openai_compatible' }],
};
