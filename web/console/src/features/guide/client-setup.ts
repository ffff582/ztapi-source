import type { UserModelCatalogItem, UserModelEndpointType } from '../../api/contracts';
import { codexConfig, codexQualifiedModel } from './codex-setup';

export type GuideClient = 'openai' | 'codex' | 'claude-code';

export const guideClients: ReadonlyArray<{ id: GuideClient; label: string }> = [
  { id: 'openai', label: 'OpenAI 兼容 Chat / SDK' },
  { id: 'codex', label: 'Codex CLI / Responses' },
  { id: 'claude-code', label: 'Claude Code / Messages' },
];

const clientDetails: Record<GuideClient, {
  endpoint: UserModelEndpointType;
  path: string;
  baseURL: string;
  auth: string;
  format: string;
  snippet: string;
}> = {
  openai: {
    endpoint: 'openai', path: '/v1/chat/completions', baseURL: 'https://ztapi.vip/v1',
    auth: 'Authorization: Bearer YOUR_ZTAPI_API_KEY', format: 'Python / OpenAI SDK',
    snippet: [
      '# PowerShell: $env:ZTAPI_API_KEY = "YOUR_ZTAPI_API_KEY"',
      'import os',
      'from openai import OpenAI',
      '',
      'client = OpenAI(',
      '    api_key=os.environ["ZTAPI_API_KEY"],',
      '    base_url="https://ztapi.vip/v1",',
      ')',
      'response = client.chat.completions.create(',
      '    model="YOUR_MODEL_ID",',
      '    messages=[{"role": "user", "content": "YOUR_PROMPT"}],',
      ')',
      'print(response.choices[0].message.content)',
    ].join('\n'),
  },
  codex: {
    endpoint: 'openai-response', path: '/v1/responses', baseURL: 'https://ztapi.vip/v1',
    auth: 'Authorization: Bearer YOUR_ZTAPI_API_KEY', format: '~/.codex/config.toml',
    snippet: codexConfig('YOUR_MODEL_ID'),
  },
  'claude-code': {
    endpoint: 'anthropic', path: '/v1/messages', baseURL: 'https://ztapi.vip',
    auth: 'x-api-key: YOUR_ZTAPI_API_KEY', format: 'PowerShell / Claude Code',
    snippet: [
      '$env:ANTHROPIC_BASE_URL = "https://ztapi.vip"',
      '$env:ANTHROPIC_API_KEY = "YOUR_ZTAPI_API_KEY"',
      'Remove-Item Env:ANTHROPIC_AUTH_TOKEN -ErrorAction SilentlyContinue',
      'claude --model "YOUR_MODEL_ID"',
    ].join('\n'),
  },
};

const imageDetails = {
  ...clientDetails.openai,
  endpoint: 'images' as const,
  path: '/v1/images/generations',
};

const nativeImageModelIDs = new Set([
  'zt-gp-image-2', 'zt-gpt-image-2.5-flare', 'zt-gpt-image-2.5-sunburst',
]);

type SetupModel = Pick<UserModelCatalogItem,
  'model_name' | 'modality' | 'supported_endpoint_types' | 'billing_unit' | 'supported_options'>;

function imageSnippet(modelName: string, responseFormat: 'b64_json' | 'url', requestOptions: string[] = []) {
  const base64 = responseFormat === 'b64_json';
  return [
    '# Install: python -m pip install -U openai',
    '# PowerShell: $env:ZTAPI_API_KEY = "YOUR_ZTAPI_API_KEY"',
    'import os',
    ...(base64 ? ['from base64 import b64decode', 'from pathlib import Path'] : []),
    'from openai import OpenAI',
    '',
    'client = OpenAI(',
    '    api_key=os.environ["ZTAPI_API_KEY"],',
    '    base_url="https://ztapi.vip/v1",',
    ')',
    'response = client.images.generate(',
    `    model=${JSON.stringify(modelName)},`,
    '    prompt="A studio photograph of a white ceramic cup",',
    ...requestOptions,
    ')',
    ...(base64 ? [
      'image = response.data[0].b64_json if response.data else None',
      'if not image:',
      '    raise RuntimeError("Expected b64_json image data")',
      'data = b64decode(image)',
      'if not data.startswith(b"\\x89PNG\\r\\n\\x1a\\n"):',
      '    raise RuntimeError("Expected PNG image data")',
      'Path("image.png").write_bytes(data)',
    ] : [
      'url = response.data[0].url if response.data else None',
      'if not url:',
      '    raise RuntimeError("Expected an image URL")',
      'print(url)',
    ]),
  ].join('\n');
}

function getImageClientSetup(model: SetupModel) {
  if (nativeImageModelIDs.has(model.model_name) && model.billing_unit === 'usd_per_million_tokens') {
    return {
      ...imageDetails, status: 'declared' as const,
      message: '目录已声明 Images 端点；示例使用网关默认值（size=1024x1024、quality=low、n=1），从 b64_json 保存 PNG。所选模型与客户端版本的完整兼容性仍未验证。',
      snippet: imageSnippet(model.model_name, 'b64_json'),
    };
  }

  const options = model.supported_options;
  const render = options?.render_options;
  const size = render === undefined ? options?.sizes?.[0] : render[0]?.size;
  const quality = render === undefined ? options?.qualities?.[0] : render[0]?.quality;
  const n = options?.min_count;
  const formats = options?.response_formats;
  const format = formats?.includes('b64_json') ? 'b64_json' : formats?.includes('url') ? 'url' : null;
  if (!size || !quality || n === undefined || !Number.isInteger(n) || n < 1 || !format) {
    return {
      ...imageDetails, status: 'unverified' as const, snippet: null,
      message: '目录已声明 Images 端点，但缺少可用于示例的请求参数或返回格式；未提供 SDK 示例。',
    };
  }

  return {
    ...imageDetails, status: 'declared' as const,
    message: '目录已声明 Images 端点；示例显式传入账户目录声明的尺寸、质量、数量和返回格式。所选模型与客户端版本的完整兼容性仍未验证。',
    snippet: imageSnippet(model.model_name, format, [
      `    size=${JSON.stringify(size)},`, `    quality=${JSON.stringify(quality)},`,
      `    n=${n},`, `    response_format=${JSON.stringify(format)},`,
    ]),
  };
}

export function getClientSetup(model: SetupModel | undefined, client: GuideClient) {
  if (client === 'openai' && model?.modality === 'image' && model.supported_endpoint_types.includes('images')) {
    return getImageClientSetup(model);
  }
  const details = clientDetails[client];
  let status: 'verified' | 'declared' | 'unsupported' | 'unverified';
  let message: string;
  if (!model) {
    status = 'unverified';
    message = '未验证：请选择当前账户目录中的模型。';
  } else if (model.modality !== 'text') {
    status = 'unsupported';
    message = '不支持此文本客户端配置：向量、图片和视频模型需使用各自专用端点，不能作为聊天或编码模型。';
  } else if (client === 'codex' && model.model_name === codexQualifiedModel
    && model.supported_endpoint_types.includes('openai')) {
    status = 'verified';
    message = '2026-11-01 已验收：Codex 0.165.0-alpha.1.2，Opus 5 完成默认工具声明下的搜索、网页读取、页内查找、引用和最终回复；仅覆盖此型号与验收版本。';
  } else if (client === 'codex' && model.model_name.toLowerCase().includes('opus')) {
    status = 'unverified';
    message = '未验证：该 Opus 型号没有对应的完整 Codex 验收记录，不能沿用其他型号的结论。';
  } else if (client === 'codex' && model.model_name === 'zt-kimi-k2.6'
    && model.supported_endpoint_types.includes('openai')) {
    status = 'verified';
    message = '2026-10-31 已验收：Codex 0.165.0-alpha.1.2，Kimi K2.6 经 Responses 转换完成工具往返、补丁写入和命令执行；不代表所有客户端版本或扩展能力。';
  } else if (client === 'claude-code' && model.model_name === 'zt-claude-sonnet-5'
    && model.supported_endpoint_types.includes('anthropic')) {
    status = 'verified';
    message = '已验收：Claude Code 2.1.312，Sonnet 5 经 Messages 完成读取、写入和工具往返；沿用 R3 验收证据，未宣称所有扩展能力。';
  } else if (model.supported_endpoint_types.includes(details.endpoint)) {
    status = 'declared';
    message = '目录已声明所需端点；所选模型与客户端版本的完整兼容性仍未验证。';
  } else if (client === 'codex' && model.supported_endpoint_types.includes('openai')) {
    status = 'unverified';
    message = '未验证：目录未声明 Responses；部分路由存在 Responses → Chat 转换，但不能据此推断所选模型支持 Codex。';
  } else {
    status = 'unsupported';
    message = '不支持此配置：当前模型目录未声明该客户端所需端点，请换用匹配的客户端；这不是对所有后端能力的判定。';
  }
  const snippet = model && (status === 'verified' || status === 'declared')
    ? client === 'codex' ? codexConfig(model.model_name) : details.snippet.replace('"YOUR_MODEL_ID"', () => client === 'claude-code'
      ? `'${model.model_name.replaceAll("'", "''")}'`
      : JSON.stringify(model.model_name))
    : null;
  return { ...details, status, message, snippet };
}
