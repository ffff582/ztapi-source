import { readFile, writeFile } from 'node:fs/promises';
import { URL } from 'node:url';

const manifest = JSON.parse(await readFile(new URL('../src/features/docs/docs-manifest.json', import.meta.url), 'utf8'));
const text = [
  '# ZTAPI',
  '',
  '> Public documentation for the ZTAPI multi-protocol AI model gateway (OpenAI /v1, Anthropic /v1/messages, Responses, Gemini /v1beta).',
  '',
  `Base URL (OpenAI compatible): ${manifest.baseUrl}`,
  `Anthropic Native Base URL (Claude Code): ${manifest.origin}`,
  'Authentication: Authorization: Bearer YOUR_ZTAPI_API_KEY (or ANTHROPIC_AUTH_TOKEN for Claude Code)',
  '',
  '## Documentation',
  ...manifest.sections.map((section) => `- [${section.english}](${manifest.origin}${section.path})`),
  `- [Live models and pricing](${manifest.origin}/models)`,
  '',
  '## Mainstream clients',
  `- Claude Code: set ANTHROPIC_BASE_URL="${manifest.origin}" and ANTHROPIC_AUTH_TOKEN, then run claude --model <public_model_id>.`,
  `- Cursor / Cline / Roo Code / Cherry Studio: set OpenAI Base URL to ${manifest.baseUrl} and copy exact public model IDs from ${manifest.origin}/models.`,
  '',
  '## Public endpoints',
  ...manifest.endpoints.map(([method, path]) => `- ${method} ${path}`),
  '',
  '## Model selection',
  'Copy the exact public model ID and use its supported endpoint from the live catalog.',
  'Not every model supports Chat Completions. Responses-only models require /v1/responses.',
  'Image and video models use their dedicated endpoints. Poll video tasks using the task ID.',
  'Never silently substitute a different model. Do not publish or share API keys.',
  'Prices, availability and capabilities come from the live catalog, not this index.',
  '',
  '## Codex',
  `Complete setup: ${manifest.origin}/docs/codex`,
  'Use Responses, the ZTAPI_API_KEY environment variable, and the exact verified model zt-claude-opus-5.',
  'env_key is the variable NAME, not the API key: keep env_key="ZTAPI_API_KEY". Set and export the real key in the same terminal that starts Codex.',
  'Missing environment variable is a local credential lookup failure before a model request. auth.json does not replace the explicitly named provider environment variable.',
  'Optional CLI launchers (hidden key entry, process-only environment; no auth.json, config.toml or sandbox changes):',
  'https://ztapi.vip/assets/ztapi-codex-20261104.sh',
  'https://ztapi.vip/assets/ztapi-codex-20261104.ps1',
  'Do not request customer API keys in support chats, paste keys into env_key, or promise unverified old-client search support.',
  'Set web_search="live" at TOML root and model_catalog_url="https://ztapi.vip/codex/models" inside the provider table.',
  'Search and page reading use gateway-hosted tools; no client-side DeepSeek key is required.',
  'Each successful nonempty search or page read costs CNY 0.01; model tokens are billed separately.',
  'Explicit failures, empty results and find over cached page text have no tool fee.',
  `In-site ticket support (no VPN required): ${manifest.origin}/console/support`,
  'For support, provide the request ID, model and time without credentials: https://t.me/gan66',
  '',
].join('\n');
await writeFile(new URL('../public/llms.txt', import.meta.url), text, 'utf8');

const robots = [
  'User-agent: *',
  'Allow: /',
  'Allow: /models',
  'Allow: /docs/',
  'Allow: /llms.txt',
  'Disallow: /console/',
  'Disallow: /api/admin/',
  'Disallow: /api/auth/',
  'Disallow: /api/user/',
  '',
  `Sitemap: ${manifest.origin}/sitemap.xml`,
  '',
].join('\n');
await writeFile(new URL('../public/robots.txt', import.meta.url), robots, 'utf8');

const sitemapPaths = [
  { path: '/', priority: '1.0', changefreq: 'daily' },
  { path: '/models', priority: '0.9', changefreq: 'hourly' },
  ...manifest.sections.map((section) => ({
    path: section.path,
    priority: section.id === 'integration' || section.id === 'codex' ? '0.9' : '0.7',
    changefreq: 'weekly',
  })),
  { path: '/llms.txt', priority: '0.6', changefreq: 'weekly' },
];

const sitemap = [
  '<?xml version="1.0" encoding="UTF-8"?>',
  '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">',
  ...sitemapPaths.map(
    (entry) =>
      `  <url><loc>${manifest.origin}${entry.path}</loc><changefreq>${entry.changefreq}</changefreq><priority>${entry.priority}</priority></url>`,
  ),
  '</urlset>',
  '',
].join('\n');
await writeFile(new URL('../public/sitemap.xml', import.meta.url), sitemap, 'utf8');
