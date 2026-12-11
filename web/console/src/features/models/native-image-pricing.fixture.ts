const billingUnit = 'usd_per_million_tokens';

const nativeImage = {
  model_name: 'zt-gp-image-2',
  modality: 'image' as const,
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

const fullTierSizes = [
  ['1024x1024', '1:1'],
  ['1024x1536', '2:3'],
  ['1536x1024', '3:2'],
];
// The sealed catalog orders resolution and quality lexicographically, not by default priority.
const fullTierQualities = ['high', 'low', 'medium'];
const fullTierCatalog = [
  'zt-gp-image-2', 'zt-gpt-image-2.5-flare', 'zt-gpt-image-2.5-sunburst',
].map((model_name) => ({
  ...nativeImageAccountCatalog.catalog[0],
  model_name,
  pricing_version: 'fixture-native-image-v3',
  supported_options: {
    ...nativeImage.supported_options,
    sizes: fullTierSizes.map(([size]) => size),
    qualities: fullTierQualities,
    render_options: fullTierSizes.flatMap(([size, aspect_ratio]) =>
      fullTierQualities.map((quality) => ({ size, aspect_ratio, resolution: quality, quality }))),
    supports_edits: true,
    edit_input: {
      max_files: 1, max_bytes: 20 * 1024 * 1024, max_total_bytes: 20 * 1024 * 1024, mime_types: ['image/png'],
    },
  },
  pricing_rules: [
    ...nativeImage.pricing_rules,
    ...nativeImage.pricing_rules.map((rule) => ({
      ...rule, id: rule.id.replace('generation_', 'edit_'), conditions: { ...rule.conditions, image_operation: 'edit' },
    })),
  ],
}));

export const fullTierNativeImageAccountCatalog = {
  success: true,
  data: fullTierCatalog.map((model) => model.model_name),
  catalog: fullTierCatalog,
};
