import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { clearAuthSession, getAuthSession, setAuthSession } from '../../api/client';
import { fullTierNativeImageAccountCatalog, nativeImageAccountCatalog } from '../models/native-image-pricing.fixture';
import { PlaygroundPage } from './PlaygroundPage';

function jsonResponse(body: unknown, status = 200, headers?: HeadersInit) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  });
}

function keyMetadata(overrides: Record<string, unknown> = {}) {
  return {
    id: 15, user_id: 9, status: 1, name: 'workbench', created_time: 1, accessed_time: 0,
    expired_time: -1, remain_quota: 100, unlimited_quota: true,
    model_limits_enabled: false, model_limits: '', allow_ips: '', key_prefix: 'sk-zt-safe...',
    ...overrides,
  };
}

function keyResponse(items: unknown[] = [keyMetadata()]) {
  return jsonResponse({ success: true, data: { page: 1, page_size: 100, total: items.length, items } });
}

function stubFetch(_name: 'fetch', handler: typeof fetch) {
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) =>
    input.toString().startsWith('/api/token/') ? Promise.resolve(keyResponse()) : handler(input, init));
}

function catalogItem(modelName: string, endpoints = ['openai'], modality = 'text') {
  return {
    modality,
    model_name: modelName,
    provider_family: 'openai',
    provider_name: 'OpenAI',
    protocol: 'openai_compatible',
    enable_groups: ['default'],
    supported_endpoint_types: endpoints,
    input_price_per_million: '1.0000000000',
    output_price_per_million: modality === 'embedding' ? '0.0000000000' : '4.0000000000',
    billing_dimensions: modality === 'embedding' ? ['input_tokens'] : ['input_tokens', 'output_tokens'],
    sale_usd: modality === 'embedding'
      ? { input_tokens: '1.0000000000' }
      : { input_tokens: '1.0000000000', output_tokens: '4.0000000000' },
    billing_rule: modality === 'embedding' ? 'input_only' : 'token',
    pricing_version: 'pricing-test-v1',
  };
}

function catalogResponse() {
  const catalog = [
    catalogItem('zt-gpt-5.6-sol'),
    catalogItem('zt-gpt-responses-only', ['openai-response']),
    catalogItem('zt-text-embedding', ['embeddings'], 'embedding'),
  ];
  return {
    success: true,
    data: catalog.map((item) => item.model_name),
    catalog,
  };
}

function mediaCatalogResponse() {
  const image = {
    ...catalogItem('zt-image-2', ['images'], 'image'),
    provider_family: 'openai',
    supported_options: {
      sizes: ['1024x1024', '1536x1024'],
      qualities: ['standard', 'hd'],
      render_options: [
        { aspect_ratio: '1:1', resolution: '1K', size: '1024x1024', quality: 'standard' },
        { aspect_ratio: '3:2', resolution: '2K', size: '1536x1024', quality: 'hd' },
      ],
      response_formats: ['url', 'b64_json'],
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
    input_price_per_million: '',
    output_price_per_million: '',
    billing_dimensions: [],
    sale_usd: {},
    billing_rule: 'multi_dimension',
    billing_unit: 'per_image',
    pricing_rules: [{
      id: 'image-standard',
      conditions: { quality: 'standard' },
      billing_unit: 'per_image',
      sale_usd: { image: '0.0400000000' },
    }],
  };
  const video = {
    ...catalogItem('zt-video-2', ['video-tasks'], 'video'),
    provider_family: 'openai',
    supported_options: {
      resolutions: ['1280x720', '1920x1080'],
      duration_seconds: [5, 10],
      supports_video_input: false,
    },
    input_price_per_million: '',
    output_price_per_million: '',
    billing_dimensions: [],
    sale_usd: {},
    billing_rule: 'multi_dimension',
    billing_unit: 'per_second',
    pricing_rules: [{
      id: 'video-hd',
      conditions: { resolution: '1280x720' },
      billing_unit: 'per_second',
      sale_usd: { second: '0.1000000000' },
    }],
  };
  const catalog = [catalogItem('zt-gpt-5.6-sol'), image, video];
  return {
    success: true,
    data: catalog.map((item) => item.model_name),
    catalog,
  };
}

function mediaCatalogWithoutEditsResponse() {
  const response = mediaCatalogResponse();
  return {
    ...response,
    catalog: response.catalog.map((item) => {
      if (item.model_name !== 'zt-image-2' || !('supported_options' in item)) return item;
      return { ...item, supported_options: { ...item.supported_options, supports_edits: false, edit_input: undefined } };
    }),
  };
}

function nativeMultirefCatalog() {
  return {
    ...fullTierNativeImageAccountCatalog,
    catalog: fullTierNativeImageAccountCatalog.catalog.map((item) => ({
      ...item,
      supported_options: { ...item.supported_options, edit_input: {
        ...item.supported_options.edit_input, max_files: 10, max_total_bytes: 100 * 1024 * 1024,
        mime_types: ['image/jpeg', 'image/png', 'image/webp'],
      } },
    })),
  };
}

function offlineImage(index: number) {
  return jsonResponse({ data: [{ b64_json: btoa('offline-image-' + index) }] }, 200, { 'X-Request-ID': 'image-job-' + index });
}

function mockImageDimensions(image: HTMLElement, width: number, height: number) {
  Object.defineProperties(image, {
    naturalWidth: { value: width, configurable: true },
    naturalHeight: { value: height, configurable: true },
  });
  fireEvent.load(image);
}

describe('PlaygroundPage', () => {
  beforeEach(() => {
    setAuthSession({
      access_token: 'playground-session',
      expires_in: 900,
      user: { id: 9, username: 'alice', role: 1, group: 'default' },
    });
  });

  afterEach(() => {
    cleanup();
    clearAuthSession();
    window.localStorage.clear();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  function stubVisionChat() {
    const catalog = [
      { ...catalogItem('verified-chat'), supports_vision: true },
      catalogItem('unverified-chat'),
      { ...catalogItem('other-verified-chat'), supports_vision: true },
    ];
    const sent = vi.fn();
    stubFetch('fetch', async (input, init) => {
      if (input.toString() === '/api/user/models') return jsonResponse({
        success: true, data: catalog.map((item) => item.model_name), catalog,
      });
      if (input.toString() === '/pg/chat/completions') {
        sent(JSON.parse(String(init?.body)));
        return jsonResponse({ choices: [{ message: { content: '收到' } }] });
      }
      throw new Error('unexpected route');
    });
    return sent;
  }

  it.each([false, true])('uploads and pastes vision images without changing text; removes only the selected image (workbench=%s)', async (workbench) => {
    const sent = stubVisionChat();
    render(<MemoryRouter><PlaygroundPage workbench={workbench} /></MemoryRouter>);
    const prompt = await screen.findByLabelText(workbench ? '输入消息' : '测试问题');
    fireEvent.change(prompt, { target: { value: '  请看图片😀\n  ' } });
    const upload = await screen.findByLabelText('上传图片附件');
    fireEvent.change(upload, { target: { files: [new File(['png'], 'first.png', { type: 'image/png' })] } });
    expect(await screen.findByRole('img', { name: '图片附件 1' })).toBeVisible();
    const pasted = new File(['webp'], 'paste.webp', { type: 'image/webp' });
    fireEvent.paste(prompt, { clipboardData: {
      items: [{ kind: 'file', type: 'image/webp', getAsFile: () => pasted }], files: [], getData: () => '',
    } });
    expect(await screen.findByRole('img', { name: '图片附件 2' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '移除图片附件 1' }));
    expect(prompt).toHaveValue('  请看图片😀\n  ');
    const send = screen.getByRole('button', { name: workbench ? '发送' : '发送测试请求' });
    await waitFor(() => expect(send).toBeEnabled());
    fireEvent.click(send);
    await waitFor(() => expect(sent).toHaveBeenCalledTimes(1));
    expect(sent.mock.calls[0][0].messages.at(-1).content).toEqual([
      { type: 'text', text: '  请看图片😀\n  ' },
      { type: 'image_url', image_url: { url: 'data:image/webp;base64,d2VicA==' } },
    ]);
    await waitFor(() => expect(screen.queryByRole('img', { name: /图片附件/ })).toBeNull());
    expect(Object.values(window.localStorage).join(' ')).not.toContain('data:image');
  });

  it('clears stale images on model switch, rejects unsupported paste and preserves the text draft', async () => {
    const sent = stubVisionChat();
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    const prompt = screen.getByLabelText('输入消息');
    const model = screen.getByLabelText('文本模型');
    const png = new File(['png'], 'private.png', { type: 'image/png' });
    fireEvent.change(prompt, { target: { value: 'do not erase' } });
    fireEvent.change(await screen.findByLabelText('上传图片附件'), { target: { files: [png] } });
    await screen.findByRole('img', { name: '图片附件 1' });
    fireEvent.change(model, { target: { value: 'unverified-chat' } });
    expect(screen.queryByRole('img', { name: /图片附件/ })).toBeNull();
    expect(screen.queryByLabelText('上传图片附件')).toBeNull();
    fireEvent.paste(prompt, { clipboardData: { files: [png], getData: () => '' } });
    expect(await screen.findByText('当前模型未确认支持图片输入。')).toBeVisible();
    expect(prompt).toHaveValue('do not erase');
    await waitFor(() => expect(screen.getByRole('button', { name: '发送' })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await waitFor(() => expect(sent).toHaveBeenCalledTimes(1));
    expect(sent.mock.calls[0][0].messages.at(-1)).toEqual({ role: 'user', content: 'do not erase' });
    fireEvent.change(model, { target: { value: 'other-verified-chat' } });
    expect(await screen.findByLabelText('上传图片附件')).toBeInTheDocument();
    expect(screen.queryByRole('img', { name: /图片附件/ })).toBeNull();
  });

  it('discards a late file read when the selected vision model changes', async () => {
    stubVisionChat();
    let finish!: () => void;
    const reader = vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (this: FileReader) {
      finish = () => {
        Object.defineProperty(this, 'result', { value: 'data:image/png;base64,YQ==' });
        this.dispatchEvent(new ProgressEvent('load'));
      };
    });
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('上传图片附件'), {
      target: { files: [new File(['a'], 'private.png', { type: 'image/png' })] },
    });
    expect(reader).toHaveBeenCalledTimes(1);
    fireEvent.change(screen.getByLabelText('文本模型'), { target: { value: 'other-verified-chat' } });
    await act(async () => { finish(); });
    expect(screen.queryByRole('img', { name: /图片附件/ })).toBeNull();
    expect(screen.getByRole('button', { name: '添加图片附件' })).toBeEnabled();
  });

  it('rejects invalid or excess images and retains an oversize multimodal draft without dispatch', async () => {
    const sent = stubVisionChat();
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    const prompt = screen.getByLabelText('输入消息');
    const upload = await screen.findByLabelText('上传图片附件');
    fireEvent.change(upload, { target: { files: [new File(['gif'], 'bad.gif', { type: 'image/gif' })] } });
    expect(await screen.findByText('仅支持 PNG、JPEG 或 WebP 图片。')).toBeVisible();
    const png = new File(['a'.repeat(2_900_000)], 'large.png', { type: 'image/png' });
    fireEvent.change(upload, { target: { files: [png, png, png, png] } });
    expect(await screen.findByText('最多添加 3 张图片。')).toBeVisible();
    fireEvent.change(upload, { target: { files: [png] } });
    await screen.findByRole('img', { name: '图片附件 1' });
    fireEvent.change(prompt, { target: { value: '中'.repeat(130_000) } });
    await waitFor(() => expect(screen.getByRole('button', { name: '发送' })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    expect(await screen.findByText(/超过 4 MiB/)).toBeVisible();
    expect(screen.getByRole('img', { name: '图片附件 1' })).toBeVisible();
    expect(prompt).toHaveValue('中'.repeat(130_000));
    expect(sent).not.toHaveBeenCalled();
  });

  it('maps seven creator ratios without modifying the prompt and crops only matching directions without scaling', async () => {
    const generated = vi.fn();
    const drawImage = vi.fn();
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage } as unknown as CanvasRenderingContext2D);
    const cropped = 'data:image/png;base64,Y3JvcHBlZA==';
    vi.spyOn(HTMLCanvasElement.prototype, 'toDataURL').mockImplementation(function (this: HTMLCanvasElement, type) {
      expect(type).toBe('image/png');
      expect([this.width, this.height]).toEqual([864, 1536]);
      return cropped;
    });
    stubFetch('fetch', async (input, init) => {
      const path = String(input);
      if (path === '/api/user/models') return jsonResponse(nativeMultirefCatalog());
      if (path === '/pg/images/generations') {
        generated(JSON.parse(String(init?.body)));
        return offlineImage(generated.mock.calls.length);
      }
      throw new Error('Unexpected offline request: ' + path);
    });
    render(<MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);
    const ratio = await screen.findByLabelText('图片比例');
    const quality = screen.getByLabelText('图片画质');
    expect(within(ratio).getAllByRole('option').map((option) => (option as HTMLOptionElement).value))
      .toEqual(['1:1', '3:4', '9:16', '2:3', '4:3', '16:9', '3:2']);
    expect(ratio).toHaveValue('1:1');
    expect(quality).toHaveValue('low');
    expect(screen.queryByLabelText('返回格式')).not.toBeInTheDocument();
    expect(within(quality).getByRole('option', { name: '精绘 · 超清 (high)' })).toBeVisible();
    fireEvent.change(ratio, { target: { value: '9:16' } });
    expect(quality).toHaveValue('high');
    fireEvent.change(quality, { target: { value: 'medium' } });
    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: '  宽屏不修改提示词\n' } });
    const run = screen.getByRole('button', { name: '生成图片' });
    await waitFor(() => expect(run).toBeEnabled());
    fireEvent.click(run);
    const first = await screen.findByRole('img', { name: '生成结果 1' });
    expect(generated).toHaveBeenCalledWith(expect.objectContaining({
      prompt: '  宽屏不修改提示词\n', size: '1024x1536', quality: 'medium', n: 1, response_format: 'b64_json',
    }));
    mockImageDimensions(first, 1024, 1536);
    expect(drawImage).toHaveBeenCalledExactlyOnceWith(first, 80, 0, 864, 1536, 0, 0, 864, 1536);
    const card = within(first.closest('figure')!);
    expect(card.getByRole('link', { name: '下载 9:16 图' })).toHaveAttribute('href', cropped);
    fireEvent.click(card.getByRole('button', { name: '查看原图' }));
    expect(first).toHaveAttribute('src', 'data:image/png;base64,' + btoa('offline-image-1'));
    expect(card.getByRole('link', { name: '下载原图' })).toHaveAttribute('href', first.getAttribute('src'));
    fireEvent.click(card.getByRole('button', { name: '查看裁切图' }));
    expect(first).toHaveAttribute('src', cropped);

    await waitFor(() => expect(run).toBeEnabled());
    fireEvent.click(run);
    await waitFor(() => expect(screen.getAllByRole('img', { name: '生成结果 1' })).toHaveLength(2));
    const second = screen.getAllByRole('img', { name: '生成结果 1' })[0];
    mockImageDimensions(second, 1536, 1024);
    expect(second).toHaveAttribute('src', 'data:image/png;base64,' + btoa('offline-image-2'));
    expect(screen.getByText(/方向与所选比例不符，已保留原图/)).toBeVisible();
    expect(drawImage).toHaveBeenCalledTimes(1);
  });

  it('uploads, drops and pastes ordered native references; checks dimensions and count before sending repeated image fields', async () => {
    const edited = vi.fn();
    const close = vi.fn();
    vi.stubGlobal('createImageBitmap', vi.fn(async (file: File) => ({ width: file.name === 'wide.png' ? 4097 : 256, height: 256, close })));
    stubFetch('fetch', async (input, init) => {
      const path = String(input);
      if (path === '/api/user/models') return jsonResponse(nativeMultirefCatalog());
      if (path === '/pg/images/edits') {
        edited(init?.body);
        return offlineImage(1);
      }
      throw new Error('Unexpected offline request: ' + path);
    });
    render(<MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);
    const upload = await screen.findByLabelText('上传参考图');
    expect(upload).toHaveAttribute('multiple');
    expect(upload).toHaveAttribute('accept', 'image/jpeg,image/png,image/webp');
    const png = new File(['png'], 'first.png', { type: 'image/png' });
    const jpeg = new File(['jpeg'], 'second.jpg', { type: 'image/jpeg' });
    const webp = new File(['webp'], 'third.webp', { type: 'image/webp' });
    fireEvent.drop(screen.getByRole('button', { name: /拖入参考图/ }), { dataTransfer: { files: [png] } });
    expect(await screen.findByText('first.png')).toBeVisible();
    const prompt = screen.getByLabelText('图片提示词');
    fireEvent.change(prompt, { target: { value: 'draft remains' } });
    fireEvent.paste(prompt, { clipboardData: { files: [jpeg], getData: () => '' } });
    expect(await screen.findByText('second.jpg')).toBeVisible();
    expect(prompt).toHaveValue('draft remains');
    fireEvent.change(upload, { target: { files: [new File(['wide'], 'wide.png', { type: 'image/png' })] } });
    expect(await screen.findByText(/宽高均不得超过 4096/)).toBeVisible();
    fireEvent.change(upload, { target: { files: Array.from({ length: 9 }, () => webp) } });
    expect(screen.getByText('最多上传 10 张参考图。')).toBeVisible();
    fireEvent.change(upload, { target: { files: [webp] } });
    expect(await screen.findByText('third.webp')).toBeVisible();
    expect(close).toHaveBeenCalledTimes(4);
    const run = screen.getByRole('button', { name: '编辑图片' });
    await waitFor(() => expect(run).toBeEnabled());
    fireEvent.click(run);
    await waitFor(() => expect(edited).toHaveBeenCalledTimes(1));
    const body = edited.mock.calls[0][0] as FormData;
    expect(body.getAll('image')).toEqual([png, jpeg, webp]);
    expect(body.get('n')).toBe('1');
    expect(body.has('response_format')).toBe(false);
  });

  it.each(['manual', 'balance', 'identity', 'expired', 'unmount'] as const)('does not send queued images after %s', async (stop) => {
    const jobs: ((response: Response) => void)[] = [];
    stubFetch('fetch', async (input, init) => {
      const path = String(input);
      if (path === '/api/user/models') return jsonResponse(nativeMultirefCatalog());
      if (path === '/pg/images/generations') {
        expect(JSON.parse(String(init?.body))).toMatchObject({ n: 1, prompt: 'queued offline' });
        return new Promise<Response>((resolve) => jobs.push(resolve));
      }
      throw new Error('Unexpected offline request: ' + path);
    });
    const view = render(<MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);
    const count = await screen.findByLabelText('图片数量');
    expect(within(count).getAllByRole('option')).toHaveLength(10);
    fireEvent.change(count, { target: { value: '10' } });
    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: 'queued offline' } });
    const run = screen.getByRole('button', { name: '生成图片' });
    await waitFor(() => expect(run).toBeEnabled());
    fireEvent.click(run);
    await waitFor(() => expect(jobs).toHaveLength(3));
    if (stop === 'manual') fireEvent.click(screen.getByRole('button', { name: '停止剩余生成' }));
    if (stop === 'identity') act(() => setAuthSession({ ...getAuthSession()!, access_token: 'new-login-same-user' }));
    if (stop === 'expired') vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 901_000);
    if (stop === 'unmount') view.unmount();
    if (stop === 'balance') {
      await act(async () => jobs[0](jsonResponse({ error: { code: 'insufficient_user_quota' } }, 403)));
    } else {
      await act(async () => jobs[0](offlineImage(1)));
    }
    await act(async () => { jobs[1](offlineImage(2)); jobs[2](offlineImage(3)); });
    expect(jobs).toHaveLength(3);
    if (stop === 'manual' || stop === 'balance') {
      expect(screen.getByText(/未派发 7 张/)).toBeVisible();
      expect(screen.getByRole('img', { name: '生成结果 2' })).toBeVisible();
    }
    if (stop === 'identity') expect(screen.queryByRole('img', { name: /生成结果/ })).not.toBeInTheDocument();
  });

  it('shows successful images and confirmed charges progressively while retaining submission order through failures', async () => {
    const jobs: ((response: Response) => void)[] = [];
    stubFetch('fetch', async (input, init) => {
      const path = String(input);
      if (path === '/api/user/models') return jsonResponse(nativeMultirefCatalog());
      if (path === '/pg/images/generations') {
        expect(JSON.parse(String(init?.body)).n).toBe(1);
        return new Promise<Response>((resolve) => jobs.push(resolve));
      }
      if (path.startsWith('/api/log/self?')) {
        const id = new URLSearchParams(path.split('?')[1]).get('request_id');
        const items = id === 'image-job-3' ? [] : [{
          request_id: id, timestamp: 1, model: 'zt-gp-image-2', status: 'success',
          latency: 100, prompt_tokens: 1, completion_tokens: 1, total_tokens: 2, billed_amount: 0.012345,
        }];
        return jsonResponse({ success: true, data: { page: 1, page_size: 1, total: items.length, items } });
      }
      throw new Error('Unexpected offline request: ' + path);
    });
    render(<MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('图片数量'), { target: { value: '4' } });
    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: 'offline ordered batch' } });
    const run = screen.getByRole('button', { name: '生成图片' });
    await waitFor(() => expect(run).toBeEnabled());
    fireEvent.click(run);
    await waitFor(() => expect(jobs).toHaveLength(3));
    await act(async () => { jobs[1](offlineImage(2)); });
    await waitFor(() => expect(jobs).toHaveLength(4));
    expect(screen.getByRole('img', { name: '生成结果 2' })).toBeVisible();
    expect(await screen.findByText(/0\.012345 U/)).toBeVisible();
    await act(async () => { jobs[3](jsonResponse({ error: { code: 'fixture_failure' } }, 500)); jobs[2](offlineImage(3)); jobs[0](offlineImage(1)); });
    expect(screen.getAllByRole('img', { name: /生成结果/ }).map((node) => node.getAttribute('alt')))
      .toEqual(['生成结果 1', '生成结果 2', '生成结果 3']);
    expect(await screen.findByText(/0\.024690 U/)).toBeVisible();
    expect(screen.getByText(/失败 1 张/)).toBeVisible();
    expect(screen.getByText(/1 笔待确认/)).toBeVisible();
  });

  it.each([
    ['none', [], /没有可用 Key/],
    ['expired', [keyMetadata({ expired_time: 1 })], /Key 已过期/],
    ['expired status', [keyMetadata({ status: 3 })], /Key 已过期/],
    ['disabled', [keyMetadata({ status: 2 })], /Key 已停用/],
    ['exhausted', [keyMetadata({ unlimited_quota: false, remain_quota: 0 })], /Key 额度已用尽/],
  ])('blocks all paid workbench submissions with %s metadata', async (_name, items, message) => {
    const paid = vi.fn();
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = input.toString();
      if (url === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      if (url === '/api/token/?p=1&page_size=100') return keyResponse(items);
      paid(url, init);
      throw new Error('No paid requests allowed');
    }));
    const page = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await waitFor(() => expect(screen.getByLabelText('Key 状态')).toHaveTextContent(message));
    expect(screen.getByRole('link', { name: '管理 Keys' })).toHaveAttribute('href', '/console/keys');
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'synthetic prompt' } });
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled();
    fireEvent.submit(screen.getByLabelText('输入消息').closest('form')!);
    for (const mode of ['image', 'video'] as const) {
      page.rerender(<MemoryRouter><PlaygroundPage initialMode={mode} workbench /></MemoryRouter>);
      const prompt = await screen.findByLabelText(mode === 'image' ? '图片提示词' : '视频提示词');
      fireEvent.change(prompt, { target: { value: 'synthetic prompt' } });
      expect(screen.getByRole('button', { name: mode === 'image' ? '生成图片' : '生成视频' })).toBeDisabled();
      fireEvent.submit(prompt.closest('form')!);
    }
    expect(paid).not.toHaveBeenCalled();
  });

  it('keeps paid actions blocked while Key metadata is loading or failed, with a GET retry', async () => {
    let finish!: (response: Response) => void;
    let requests = 0;
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      expect(init?.method).toBe('GET');
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      if (input.toString().startsWith('/api/token/')) {
        requests += 1;
        return requests === 1 ? new Promise<Response>((resolve) => { finish = resolve; }) : keyResponse();
      }
      throw new Error('Unexpected request');
    });
    vi.stubGlobal('fetch', fetchMock);
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    expect(await screen.findByLabelText('Key 状态')).toHaveTextContent('正在检查 Key');
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'synthetic prompt' } });
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled();
    await act(async () => { finish(jsonResponse({ success: false, message: 'sensitive error' }, 503)); });
    expect(screen.getByLabelText('Key 状态')).toHaveTextContent('Key 状态检查失败');
    expect(screen.queryByText('sensitive error')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '刷新 Key 状态' }));
    await waitFor(() => expect(screen.getByRole('button', { name: '发送' })).toBeEnabled());
    expect(screen.getByLabelText('Key 状态')).toHaveTextContent('可用 Key');
    expect(fetchMock.mock.calls.every(([, init]) => init?.method === 'GET')).toBe(true);
  });

  it('revalidates Key metadata before sending and never dispatches after revocation', async () => {
    let revoked = false;
    const paid = vi.fn();
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      if (input.toString().startsWith('/api/token/')) return keyResponse([keyMetadata({ status: revoked ? 2 : 1 })]);
      paid();
      return jsonResponse({ choices: [{ message: { content: 'must not send' } }] });
    }));
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByLabelText('输入消息');
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'synthetic prompt' } });
    await waitFor(() => expect(screen.getByRole('button', { name: '发送' })).toBeEnabled());
    revoked = true;
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await waitFor(() => expect(screen.getByLabelText('Key 状态')).toHaveTextContent('Key 已停用'));
    expect(paid).not.toHaveBeenCalled();
    expect(screen.getByLabelText('输入消息')).toHaveValue('synthetic prompt');
  });

  it('reports unavailable requested models instead of silently sending to a different model', async () => {
    stubFetch('fetch', vi.fn(async () => jsonResponse(catalogResponse())));
    render(<MemoryRouter initialEntries={['/console/workbench/text?model=zt-gpt-responses-only']}><PlaygroundPage workbench /></MemoryRouter>);
    expect(await screen.findByText('所选模型不支持当前工作台或已不可用。')).toBeVisible();
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'synthetic prompt' } });
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled();
    expect(screen.getByLabelText('文本模型')).toHaveValue('zt-gpt-responses-only');
  });

  it('renders text catalog failures visibly instead of leaving an unexplained empty selector', async () => {
    stubFetch('fetch', vi.fn(async () => jsonResponse({ success: false }, 503)));
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    expect(await screen.findByRole('alert')).toHaveTextContent('可测试模型加载失败');
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled();
  });

  it('persists only an account-owned video reference and resumes with GET after refresh', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      if (url.startsWith('/api/token/')) return keyResponse();
      if (url === '/pg/video/generations') return jsonResponse({ id: 'resume-task', status: 'queued' });
      if (url === '/pg/video/generations/resume-task') return jsonResponse({ code: 'success', data: { task_id: 'resume-task', user_id: 9, status: 'SUCCESS', result_url: 'https://example.test/resumed.mp4' } });
      throw new Error(`Unexpected request: ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);
    const page = render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    const prompt = await screen.findByLabelText('视频提示词');
    await waitFor(() => expect(screen.getByLabelText('Key 状态')).toHaveTextContent('可用 Key'));
    fireEvent.change(prompt, { target: { value: 'private synthetic video prompt' } });
    fireEvent.click(screen.getByRole('button', { name: '生成视频' }));
    await screen.findByText('resume-task');
    expect(JSON.parse(localStorage.getItem('ztapi:workbench:video-task:v1:9')!)).toEqual({ task_id: 'resume-task', model: 'zt-video-2' });
    page.unmount();
    fetchMock.mockClear();
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    expect(await screen.findByLabelText('生成的视频')).toHaveAttribute('src', 'https://example.test/resumed.mp4');
    expect(fetchMock.mock.calls.some(([input]) => input.toString() === '/pg/video/generations')).toBe(false);
    expect(screen.getByLabelText('视频提示词')).toHaveValue('');
  });

  it('retains the last confirmed video status on fetch failure and retries GET without another paid POST', async () => {
    localStorage.setItem('ztapi:workbench:video-task:v1:9', JSON.stringify({ task_id: 'pending-task', model: 'retired-video' }));
    let failed = true;
    const paid = vi.fn();
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = input.toString();
      if (url === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      if (url.startsWith('/api/token/')) return keyResponse([keyMetadata({ unlimited_quota: false, remain_quota: 0 })]);
      if (url.endsWith('/pending-task') && init?.method === 'GET') {
        if (failed) throw new Error('upstream secret');
        return jsonResponse({ code: 'success', data: { task_id: 'pending-task', user_id: 9, status: 'FAILURE', fail_reason: 'upstream secret' } });
      }
      paid();
      throw new Error('No POST allowed');
    }));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    expect(await screen.findByText('视频状态查询失败，任务未重新提交。')).toBeVisible();
    expect(screen.queryByText('upstream secret')).not.toBeInTheDocument();
    expect(screen.queryByText('视频生成失败')).not.toBeInTheDocument();
    expect(screen.getByText('retired-video')).toBeVisible();
    expect(screen.getByText('任务状态未知，请手动查询。')).toBeVisible();
    failed = false;
    fireEvent.click(screen.getByRole('button', { name: '重试查询状态' }));
    expect(await screen.findByText('视频生成失败')).toBeVisible();
    expect(paid).not.toHaveBeenCalled();
    expect(screen.queryByText('upstream secret')).not.toBeInTheDocument();
  });

  it('never fetches or renders another account video reference or late result', async () => {
    localStorage.setItem('ztapi:workbench:video-task:v1:9', JSON.stringify({ task_id: 'alice-task', model: 'zt-video-2' }));
    let finish!: (response: Response) => void;
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      if (url.startsWith('/api/token/')) return keyResponse([keyMetadata({ user_id: getAuthSession()?.user.id })]);
      if (url.endsWith('/alice-task')) return new Promise<Response>((resolve) => { finish = resolve; });
      throw new Error('Unexpected request');
    });
    vi.stubGlobal('fetch', fetchMock);
    const page = render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    await waitFor(() => expect(finish).toBeTypeOf('function'));
    act(() => setAuthSession({ access_token: 'bob', expires_in: 900, user: { id: 10, username: 'bob', role: 1, group: 'default' } }));
    await act(async () => { finish(jsonResponse({ data: { task_id: 'alice-task', user_id: 9, status: 'SUCCESS', result_url: 'https://example.test/alice.mp4' } })); });
    expect(screen.queryByText('alice-task')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('生成的视频')).not.toBeInTheDocument();
    expect(localStorage.getItem('ztapi:workbench:video-task:v1:10')).toBeNull();
    page.unmount();
    fetchMock.mockClear();
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    await screen.findByLabelText('视频提示词');
    expect(fetchMock.mock.calls.some(([input]) => input.toString().includes('/alice-task'))).toBe(false);
  });

  it('keeps a successful video submission visible when persistence fails', async () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked storage'); });
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      if (url.startsWith('/api/token/')) return keyResponse();
      return jsonResponse({ task_id: 'memory-task', status: 'succeeded', result_url: 'https://example.test/video.mp4' });
    }));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('视频提示词'), { target: { value: 'synthetic prompt' } });
    fireEvent.click(screen.getByRole('button', { name: '生成视频' }));
    expect(await screen.findByLabelText('生成的视频')).toHaveAttribute('src', 'https://example.test/video.mp4');
    expect(screen.getByText('视频任务引用未能保存，刷新后可能无法续查。')).toBeVisible();
  });

  it('does not offer unimplemented video input modes as clickable features', async () => {
    const response = mediaCatalogResponse();
    const video = response.catalog.find((item) => item.modality === 'video')!;
    if ('supported_options' in video && video.supported_options && 'supports_video_input' in video.supported_options) video.supported_options.supports_video_input = true;
    stubFetch('fetch', vi.fn(async () => jsonResponse(response)));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    await screen.findByLabelText('视频模型');
    expect(screen.queryByRole('button', { name: '关键帧' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '视频续写' })).not.toBeInTheDocument();
    expect(screen.getByText('当前工作台仅支持文生视频，参考视频输入暂未接入。')).toBeVisible();
  });

  it('treats an interrupted video POST as unconfirmed rather than inviting a blind paid retry', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString() === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      throw new Error('connection lost after submit');
    }));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('视频提示词'), { target: { value: 'synthetic prompt' } });
    fireEvent.click(screen.getByRole('button', { name: '生成视频' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('视频提交结果未确认，请先查看使用日志，避免重复提交。');
    expect(screen.getByRole('link', { name: '查看使用日志' })).toHaveAttribute('href', '/console/logs');
  });

  it('keeps video task lookup available when the model catalog fails', async () => {
    localStorage.setItem('ztapi:workbench:video-task:v1:9', JSON.stringify({ task_id: 'catalog-independent', model: 'old-model' }));
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString() === '/api/user/models') return jsonResponse({ success: false }, 503);
      return jsonResponse({ code: 'success', data: { task_id: 'catalog-independent', status: 'SUCCESS' } });
    }));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    expect(await screen.findByText('任务已完成，暂未返回可用视频链接。')).toBeVisible();
    expect(screen.getByText('old-model')).toBeVisible();
    expect(screen.getByRole('button', { name: '重试查询状态' })).toBeEnabled();
  });

  it('pauses unknown video states rather than automatically polling forever', async () => {
    localStorage.setItem('ztapi:workbench:video-task:v1:9', JSON.stringify({ task_id: 'unknown-task', model: 'zt-video-2' }));
    let lookups = 0;
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString() === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      lookups += 1;
      return jsonResponse({ code: 'success', data: { task_id: 'unknown-task', status: 'FUTURE_STATUS' } });
    }));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    await waitFor(() => expect(lookups).toBe(1));
    expect(screen.getByText('任务状态未知，请手动查询。')).toBeVisible();
    vi.useFakeTimers();
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(lookups).toBe(1);
    expect(screen.getByRole('button', { name: '重试查询状态' })).toBeEnabled();
  });

  it('retains queued video state after polling fails and does not create another task', async () => {
    let lookups = 0;
    let submissions = 0;
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString() === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      if (input.toString() === '/pg/video/generations') {
        submissions += 1;
        return jsonResponse({ id: 'queued-task', status: 'queued' });
      }
      lookups += 1;
      throw new Error('temporary query failure');
    }));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('视频提示词'), { target: { value: 'synthetic prompt' } });
    vi.useFakeTimers();
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: '生成视频' })); });
    await act(async () => { await vi.advanceTimersByTimeAsync(1200); });
    expect(screen.getByText('视频状态查询失败，任务未重新提交。')).toBeVisible();
    expect(screen.getByText('视频任务已提交，正在等待上游处理。')).toBeVisible();
    expect(screen.getByRole('button', { name: '生成视频' })).toBeDisabled();
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(lookups).toBe(1);
    expect(submissions).toBe(1);
  });

  it('does not display unsafe video URLs or raw provider errors from a create response', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString() === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      return jsonResponse({ id: 'unsafe-task', status: 'failed', fail_reason: 'private upstream credential', progress: 'private upstream credential', result_url: 'javascript:alert(1)' });
    }));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('视频提示词'), { target: { value: 'synthetic prompt' } });
    fireEvent.click(screen.getByRole('button', { name: '生成视频' }));
    await screen.findByText('unsafe-task');
    expect(screen.queryByText('private upstream credential')).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: '下载视频' })).not.toBeInTheDocument();
  });

  it('blocks video creation when the catalog does not provide supported parameters', async () => {
    const response = mediaCatalogResponse();
    response.catalog = response.catalog.map((item) => item.modality === 'video' ? { ...item, supported_options: undefined } : item) as typeof response.catalog;
    stubFetch('fetch', vi.fn(async () => jsonResponse(response)));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    expect(await screen.findByRole('alert')).toHaveTextContent('可测试模型加载失败');
    expect(screen.queryByRole('button', { name: '生成视频' })).not.toBeInTheDocument();
  });

  it('keeps unavailable media model selection visible and lets the user choose a supported model', async () => {
    stubFetch('fetch', vi.fn(async () => jsonResponse(mediaCatalogResponse())));
    render(<MemoryRouter initialEntries={['/console/workbench/video?model=retired-video']}><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    expect(await screen.findByText('所选模型不支持当前工作台或已不可用。')).toBeVisible();
    expect(screen.getByLabelText('视频模型')).toHaveValue('retired-video');
    fireEvent.change(screen.getByLabelText('视频模型'), { target: { value: 'zt-video-2' } });
    fireEvent.change(screen.getByLabelText('视频提示词'), { target: { value: 'synthetic prompt' } });
    expect(screen.getByRole('button', { name: '生成视频' })).toBeEnabled();
  });

  it('expires a loaded Key locally without enabling another paid action or automatic requests', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-10-31T00:00:00Z'));
    const now = Math.floor(Date.now() / 1000);
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => input.toString() === '/api/user/models' ? jsonResponse(catalogResponse()) : keyResponse([keyMetadata({ expired_time: now })]));
    vi.stubGlobal('fetch', fetchMock);
    await act(async () => { render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>); });
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'synthetic prompt' } });
    expect(screen.getByRole('button', { name: '发送' })).toBeEnabled();
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(screen.getByLabelText('Key 状态')).toHaveTextContent('Key 已过期');
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled();
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('does not load an old video billing result into another modality after clearing its result', async () => {
    let logs = 0;
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url === '/api/user/models') return jsonResponse(mediaCatalogResponse());
      if (url.includes('/api/log/self?')) {
        logs += 1;
        return jsonResponse({ success: true, data: { page: 1, page_size: 1, total: 0, items: [] } });
      }
      return jsonResponse({ task_id: 'completed-task', status: 'succeeded', result_url: 'https://example.test/video.mp4' }, 200, { 'X-Request-ID': 'video-request' });
    }));
    render(<MemoryRouter><PlaygroundPage /></MemoryRouter>);
    fireEvent.click(await screen.findByRole('button', { name: '视频' }));
    fireEvent.change(screen.getByLabelText('视频提示词'), { target: { value: 'synthetic prompt' } });
    fireEvent.click(screen.getByRole('button', { name: '生成视频' }));
    await screen.findByLabelText('生成的视频');
    await act(async () => { await Promise.resolve(); });
    logs = 0;
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: '文本' })); });
    expect(logs).toBe(0);
  });

  it('uses the selected catalog video parameters in its example instead of inventing defaults', async () => {
    const response = mediaCatalogResponse();
    for (const item of response.catalog) {
      if ('supported_options' in item && item.supported_options && 'duration_seconds' in item.supported_options) {
        item.supported_options.duration_seconds = [10];
        item.supported_options.resolutions = ['1920x1080'];
      }
    }
    stubFetch('fetch', vi.fn(async () => jsonResponse(response)));
    render(<MemoryRouter><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);
    await screen.findByLabelText('视频提示词');
    expect(screen.getByTestId('playground-code')).toHaveTextContent('"duration": 10');
    expect(screen.getByTestId('playground-code')).toHaveTextContent('"size": "1920x1080"');
  });

  it('does not offer runnable code for an unsupported selected model', async () => {
    stubFetch('fetch', vi.fn(async () => jsonResponse(catalogResponse())));
    render(<MemoryRouter initialEntries={['/?model=zt-gpt-responses-only']}><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByText('所选模型不支持当前工作台或已不可用。');
    expect(screen.getByRole('button', { name: '复制代码' })).toBeDisabled();
    expect(screen.getByTestId('playground-code')).not.toHaveTextContent('curl');
  });

  it('renders an APIMart-style text workspace instead of the generic test form', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(catalogResponse());
      throw new Error(`Unexpected request: ${url}`);
    }));

    render(<MemoryRouter initialEntries={['/console/workbench/text']}><PlaygroundPage initialMode="text" workbench /></MemoryRouter>);

    expect(await screen.findByRole('button', { name: '新对话' })).toBeVisible();
    expect(screen.getByText('询问 ZTAPI')).toBeVisible();
    expect(screen.getByLabelText('文本模型')).toHaveValue('zt-gpt-5.6-sol');
    expect(screen.getByLabelText('输入消息')).toHaveValue('');
    expect(screen.getByRole('button', { name: '添加附件' })).toBeVisible();
    expect(screen.getByRole('button', { name: '发送' })).toBeVisible();
    expect(screen.queryByText('发送测试请求')).not.toBeInTheDocument();
  });

  it('creates a text conversation only after sending and restores it after refresh', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(catalogResponse());
      if (url.endsWith('/pg/chat/completions')) {
        return jsonResponse({
          id: 'chatcmpl-history',
          choices: [{ message: { content: '已保存的回复' }, finish_reason: 'stop' }],
        }, 200, { 'X-Request-ID': 'req-history-1' });
      }
      if (url.includes('/api/log/self?')) {
        return jsonResponse({ success: true, data: { page: 1, page_size: 1, total: 0, items: [] } });
      }
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    const firstRender = render(<MemoryRouter initialEntries={['/console/workbench/text']}><PlaygroundPage initialMode="text" workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('输入消息'), { target: { value: '第一次提问' } });
    expect(screen.queryByRole('button', { name: '第一次提问' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    expect(await screen.findByText('已保存的回复')).toBeVisible();
    expect(screen.getByRole('button', { name: '第一次提问' })).toBeVisible();
    expect(screen.getByLabelText('输入消息')).toHaveValue('');

    firstRender.unmount();
    render(<MemoryRouter initialEntries={['/console/workbench/text']}><PlaygroundPage initialMode="text" workbench /></MemoryRouter>);
    expect(await screen.findByRole('button', { name: '第一次提问' })).toBeVisible();
    expect(screen.getByText('已保存的回复')).toBeVisible();
  });

  it.each([true, false])('sends text over 4000 characters without a cap or whitespace loss: workbench=%s', async (workbench) => {
    const submitted: Array<{ messages: Array<{ role: string; content: string }>; max_tokens: number }> = [];
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      submitted.push(JSON.parse(String(init?.body)));
      return jsonResponse({ choices: [{ message: { content: 'Long text accepted' } }] });
    }));
    render(<MemoryRouter><PlaygroundPage workbench={workbench} /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    const input = screen.getByLabelText(workbench ? '输入消息' : '测试问题');
    const prompt = ` \n${'中文😀'.repeat(1800)}TYPED_TAIL\n `;
    expect(input).not.toHaveAttribute('maxlength');
    expect(screen.queryByText(/\/\s*4000/)).not.toBeInTheDocument();
    fireEvent.change(input, { target: { value: prompt } });
    fireEvent.click(screen.getByRole('button', { name: workbench ? '发送' : '发送测试请求' }));
    await screen.findByText('Long text accepted');

    expect(submitted).toHaveLength(1);
    expect(submitted[0].messages.at(-1)).toEqual({ role: 'user', content: prompt });
    expect(submitted[0].max_tokens).toBe(256);
    if (workbench) {
      await waitFor(() => {
        const saved = JSON.parse(localStorage.getItem('ztapi:workbench:text-conversations:v1:9') ?? '[]');
        expect(saved[0]?.messages[0]?.content).toBe(prompt);
      });
    }
  });

  it('appends complete long attachments and accepts a file exactly 1 MiB', async () => {
    const submitted: Array<{ messages: Array<{ content: string }> }> = [];
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      submitted.push(JSON.parse(String(init?.body)));
      return jsonResponse({ choices: [{ message: { content: 'Attachments accepted' } }] });
    }));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    const prompt = `${'原文'.repeat(2500)}DRAFT_TAIL`;
    const content = `${'附件😀'.repeat(2500)}ATTACHMENT_TAIL\n `;
    const boundaryContent = `${'x'.repeat(1_048_576 - 13)}BOUNDARY_TAIL`;
    const first = new File([content], 'long.md', { type: 'text/markdown' });
    const second = new File([boundaryContent], 'boundary.txt', { type: 'text/plain' });
    Object.defineProperty(first, 'text', { value: vi.fn().mockResolvedValue(content) });
    Object.defineProperty(second, 'text', { value: vi.fn().mockResolvedValue(boundaryContent) });
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: prompt } });
    const attachmentInput = view.container.querySelector('input[accept=".txt,.md,.json,.csv"]')!;
    fireEvent.change(attachmentInput, { target: { files: [first] } });
    await screen.findByText('long.md');
    fireEvent.change(attachmentInput, { target: { files: [second] } });
    await screen.findByText('boundary.txt');
    const full = `${prompt}\n\n[附件：long.md]\n${content}\n\n[附件：boundary.txt]\n${boundaryContent}`;
    expect((screen.getByLabelText('输入消息') as HTMLTextAreaElement).value === full).toBe(true);
    expect(second.size).toBe(1_048_576);
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await screen.findByText('Attachments accepted');
    expect(submitted[0].messages.at(-1)?.content === full).toBe(true);
  });

  it('rejects a file over 1 MiB before reading and preserves the existing draft and history', async () => {
    const key = 'ztapi:workbench:text-conversations:v1:9';
    const stored = JSON.stringify([{ id: 'saved', title: 'Saved', model: 'zt-gpt-5.6-sol', updatedAt: 1,
      messages: [{ role: 'user', content: 'Saved question' }, { role: 'assistant', content: 'Saved answer' }] }]);
    localStorage.setItem(key, stored);
    const fetchMock = vi.fn(async () => jsonResponse(catalogResponse()));
    stubFetch('fetch', fetchMock);
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'Keep my draft' } });
    const file = new File([new Uint8Array(1_048_577)], 'oversize.txt', { type: 'text/plain' });
    const read = vi.fn().mockResolvedValue('Must never be read');
    Object.defineProperty(file, 'text', { value: read });
    const callsBefore = fetchMock.mock.calls.length;
    fireEvent.change(view.container.querySelector('input[accept=".txt,.md,.json,.csv"]')!, { target: { files: [file] } });

    expect(await screen.findByRole('alert')).toHaveTextContent('1 MiB');
    expect(read).not.toHaveBeenCalled();
    expect(fetchMock).toHaveBeenCalledTimes(callsBefore);
    expect(screen.getByLabelText('输入消息')).toHaveValue('Keep my draft');
    expect(screen.getByText('Saved answer')).toBeVisible();
    expect(localStorage.getItem(key)).toBe(stored);
    expect(screen.queryByText('oversize.txt')).not.toBeInTheDocument();
  });

  it('rejects cumulative history plus draft over 4 MiB without any dispatch or loss', async () => {
    const key = 'ztapi:workbench:text-conversations:v1:9';
    const stored = JSON.stringify([{ id: 'saved', title: 'Saved long history', model: 'zt-gpt-5.6-sol', updatedAt: 1,
      messages: [{ role: 'user', content: `${'h'.repeat(2_100_000)}HISTORY_TAIL` }, { role: 'assistant', content: 'Saved answer' }] }]);
    localStorage.setItem(key, stored);
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      if (input.toString().startsWith('/api/token/')) return keyResponse();
      return jsonResponse({ choices: [{ message: { content: 'Must not dispatch' } }] });
    });
    vi.stubGlobal('fetch', fetchMock);
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    const prompt = `${'中'.repeat(700_000)}DRAFT_TAIL`;
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: prompt } });
    await waitFor(() => expect(screen.getByRole('button', { name: '发送' })).toBeEnabled());
    const callsBefore = fetchMock.mock.calls.length;
    fireEvent.click(screen.getByRole('button', { name: '发送' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('4 MiB');
    expect(fetchMock).toHaveBeenCalledTimes(callsBefore);
    expect((screen.getByLabelText('输入消息') as HTMLTextAreaElement).value === prompt).toBe(true);
    expect(screen.getByText('Saved answer')).toBeVisible();
    expect(localStorage.getItem(key) === stored).toBe(true);
    expect(screen.queryByText('Must not dispatch')).not.toBeInTheDocument();
  });

  it.each(['image', 'video'] as const)('keeps the existing %s prompt limit in both layouts', async (mode) => {
    stubFetch('fetch', vi.fn(async () => jsonResponse(mediaCatalogResponse())));
    const view = render(<MemoryRouter><PlaygroundPage initialMode={mode} workbench /></MemoryRouter>);
    expect(await screen.findByLabelText(mode === 'image' ? '图片提示词' : '视频提示词')).toHaveAttribute('maxlength', '4000');
    expect(screen.getByText(/4000 字符/)).toBeVisible();
    view.rerender(<MemoryRouter><PlaygroundPage initialMode={mode} /></MemoryRouter>);
    expect(await screen.findByLabelText(mode === 'image' ? '图片提示词' : '视频提示词')).toHaveAttribute('maxlength', '4000');
    expect(screen.getByText(/4000 字符/)).toBeVisible();
  });

  it.each(['user', 'assistant'] as const)('bounds extreme %s message display while retaining expandable full history and payload', async (role) => {
    const storageKey = 'ztapi:workbench:text-conversations:v1:9';
    const content = `${'p'.repeat(1999)}🚀${'h'.repeat(2_100_000)}EXTREME_HISTORY_TAIL`;
    const messages = [
      { role: 'user', content: role === 'user' ? content : 'Saved question' },
      { role: 'assistant', content: role === 'assistant' ? content : 'Saved answer' },
    ];
    const stored = JSON.stringify([{ id: 'extreme', title: 'Extreme history', model: 'zt-gpt-5.6-sol', updatedAt: 1, messages }]);
    localStorage.setItem(storageKey, stored);
    const submitted: Array<{ messages: Array<{ role: string; content: string }> }> = [];
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      submitted.push(JSON.parse(String(init?.body)));
      return jsonResponse({ choices: [{ message: { content: 'Full history retained' } }] });
    }));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    const thread = view.container.querySelector('.zt-workbench__thread')!;
    expect(thread.textContent!.length).toBeLessThan(5_000);
    expect(thread.textContent).not.toContain('EXTREME_HISTORY_TAIL');
    expect(thread.textContent).not.toContain('\uD83D');
    expect(screen.getByText('长消息预览')).toBeVisible();
    const expand = screen.getByRole('button', { name: '展开完整消息' });
    expect(expand).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByLabelText('完整消息')).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'Keep this follow-up draft' } });
    fireEvent.click(expand);
    const full = screen.getByLabelText('完整消息') as HTMLTextAreaElement;
    expect(full.value === content).toBe(true);
    expect(full).toHaveAttribute('readonly');
    expect(full).toHaveAttribute('wrap', 'off');
    expect(screen.getByRole('button', { name: '收起完整消息' })).toHaveAttribute('aria-expanded', 'true');
    fireEvent.click(screen.getByRole('button', { name: '收起完整消息' }));
    expect(screen.queryByLabelText('完整消息')).not.toBeInTheDocument();
    expect(thread.textContent!.length).toBeLessThan(5_000);
    expect(screen.getByLabelText('输入消息')).toHaveValue('Keep this follow-up draft');
    expect(localStorage.getItem(storageKey) === stored).toBe(true);
    expect(submitted).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await screen.findByText('Full history retained');
    expect(submitted[0].messages.slice(1)).toEqual([...messages, { role: 'user', content: 'Keep this follow-up draft' }]);
    const saved = JSON.parse(localStorage.getItem(storageKey)!);
    expect(saved[0].messages[role === 'user' ? 0 : 1].content === content).toBe(true);
  });

  it.each([true, false])('keeps extreme editable text complete without expensive soft wrapping: workbench=%s', async (workbench) => {
    const submitted: Array<{ messages: Array<{ content: string }> }> = [];
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      submitted.push(JSON.parse(String(init?.body)));
      return jsonResponse({ choices: [{ message: { content: 'Extreme draft accepted' } }] });
    }));
    render(<MemoryRouter><PlaygroundPage workbench={workbench} /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    const input = screen.getByLabelText(workbench ? '输入消息' : '测试问题') as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: 'Short draft' } });
    expect(input).not.toHaveAttribute('wrap', 'off');
    const draft = `${'h'.repeat(2_100_000)}EXTREME_DRAFT_TAIL`;
    fireEvent.change(input, { target: { value: draft } });
    expect(input).toHaveAttribute('wrap', 'off');
    expect(input.value === draft).toBe(true);
    expect(input).not.toHaveAttribute('maxlength');
    fireEvent.click(screen.getByRole('button', { name: workbench ? '发送' : '发送测试请求' }));
    await screen.findByText('Extreme draft accepted');
    expect(submitted[0].messages.at(-1)?.content === draft).toBe(true);
  });

  it('keeps long histories account-owned and submits only the current account context', async () => {
    const key = (id: number) => `ztapi:workbench:text-conversations:v1:${id}`;
    const aliceQuestion = `${'Alice中文🚀'.repeat(1000)}ALICE_HISTORY_TAIL`;
    const bobQuestion = `${'Bob中文😀'.repeat(1000)}BOB_HISTORY_TAIL`;
    const history = (id: string, content: string) => JSON.stringify([{ id, title: id, model: 'zt-gpt-5.6-sol', updatedAt: 1,
      messages: [{ role: 'user', content }, { role: 'assistant', content: `${id} saved answer` }] }]);
    const aliceStored = history('Alice', aliceQuestion);
    localStorage.setItem(key(9), aliceStored);
    localStorage.setItem(key(10), history('Bob', bobQuestion));
    const submitted: Array<{ messages: Array<{ role: string; content: string }> }> = [];
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (input.toString() === '/api/user/models') return jsonResponse(catalogResponse());
      if (input.toString().startsWith('/api/token/')) return keyResponse([keyMetadata({ user_id: getAuthSession()?.user.id })]);
      submitted.push(JSON.parse(String(init?.body)));
      return jsonResponse({ choices: [{ message: { content: 'Bob current answer' } }] });
    }));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByText('Alice saved answer');
    act(() => setAuthSession({ access_token: 'bob', expires_in: 900, user: { id: 10, username: 'bob', role: 1, group: 'default' } }));
    view.rerender(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByText('Bob saved answer');
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    const prompt = `${'新问题😀'.repeat(1500)}BOB_DRAFT_TAIL`;
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: prompt } });
    await waitFor(() => expect(screen.getByRole('button', { name: '发送' })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await screen.findByText('Bob current answer');
    expect(submitted[0].messages).toEqual([
      { role: 'system', content: '你是一个简洁、可靠的助手。' },
      { role: 'user', content: bobQuestion },
      { role: 'assistant', content: 'Bob saved answer' },
      { role: 'user', content: prompt },
    ]);
    expect(localStorage.getItem(key(9))).toBe(aliceStored);
    expect(localStorage.getItem(key(10))).not.toContain('ALICE_HISTORY_TAIL');
  });

  it('keeps billing metrics and request ids out of the text conversation', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(catalogResponse());
      if (url.endsWith('/pg/chat/completions')) {
        return jsonResponse({
          id: 'chatcmpl-workbench',
          choices: [{ message: { content: '工作台回复' }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 12, completion_tokens: 3, total_tokens: 15 },
        }, 200, { 'X-Request-ID': 'req-workbench-1' });
      }
      if (url.includes('/api/log/self?')) {
        return jsonResponse({
          success: true,
          data: {
            page: 1,
            page_size: 1,
            total: 1,
            items: [{
              request_id: 'req-workbench-1',
              total_tokens: 15,
              billed_amount: 0.000024,
            }],
          },
        });
      }
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    render(<MemoryRouter initialEntries={['/console/workbench/text']}><PlaygroundPage initialMode="text" workbench /></MemoryRouter>);
    fireEvent.change(await screen.findByLabelText('输入消息'), { target: { value: '你好' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));

    expect(await screen.findByText('工作台回复')).toBeVisible();
    expect(screen.queryByText('15 tokens')).not.toBeInTheDocument();
    expect(screen.queryByText('0.000024 U')).not.toBeInTheDocument();
    expect(screen.queryByText('req-workbench-1')).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: '在使用日志中查看' })).not.toBeInTheDocument();
  });

  it('sends restored context and starts a new conversation without carrying old turns', async () => {
    const submitted: Array<{ messages: Array<{ role: string; content: string }> }> = [];
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(catalogResponse());
      if (url.endsWith('/pg/chat/completions')) {
        submitted.push(JSON.parse(String(init?.body)));
        return jsonResponse({ choices: [{ message: { content: `Answer ${submitted.length}` }, finish_reason: 'stop' }] });
      }
      throw new Error(`Unexpected request: ${url}`);
    }));
    const first = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'Remember Atlas' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await screen.findByText('Answer 1');
    first.unmount();

    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    expect(screen.getByText('Answer 1')).toBeVisible();
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'What did I say?' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await screen.findByText('Answer 2');
    expect(submitted[1].messages).toEqual([
      { role: 'system', content: '你是一个简洁、可靠的助手。' },
      { role: 'user', content: 'Remember Atlas' },
      { role: 'assistant', content: 'Answer 1' },
      { role: 'user', content: 'What did I say?' },
    ]);

    fireEvent.click(screen.getByRole('button', { name: '新对话' }));
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'Fresh topic' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await screen.findByText('Answer 3');
    expect(submitted[2].messages).toEqual([
      { role: 'system', content: '你是一个简洁、可靠的助手。' },
      { role: 'user', content: 'Fresh topic' },
    ]);
  });

  it('never writes another account history during a mounted account change', async () => {
    const key = (id: number) => `ztapi:workbench:text-conversations:v1:${id}`;
    const conversation = (name: string) => [{
      id: name, title: name, model: 'zt-gpt-5.6-sol', updatedAt: 1,
      messages: [{ role: 'user', content: `${name} private question` }, { role: 'assistant', content: `${name} private answer` }],
    }];
    window.localStorage.setItem(key(9), JSON.stringify(conversation('Alice')));
    window.localStorage.setItem(key(10), JSON.stringify(conversation('Bob')));
    const writes: Array<{ key: string; value: string }> = [];
    const setItem = Storage.prototype.setItem;
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, key, value) {
      writes.push({ key, value });
      setItem.call(this, key, value);
    });
    stubFetch('fetch', vi.fn(async () => jsonResponse(catalogResponse())));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    expect(await screen.findByText('Alice private answer')).toBeVisible();
    act(() => setAuthSession({ access_token: 'bob', expires_in: 900, user: { id: 10, username: 'bob', role: 1, group: 'default' } }));
    view.rerender(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    expect(await screen.findByText('Bob private answer')).toBeVisible();
    expect(screen.queryByText('Alice private answer')).not.toBeInTheDocument();
    expect(writes.filter((write) => write.key === key(10)).every((write) => !write.value.includes('Alice'))).toBe(true);
    expect(JSON.parse(window.localStorage.getItem(key(10))!)).toEqual(conversation('Bob'));
  });

  it('discards a response arriving after the signed-in account has changed', async () => {
    let resolveReply!: (value: Response) => void;
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (input.toString().endsWith('/api/user/models')) return jsonResponse(catalogResponse());
      return new Promise<Response>((resolve) => { resolveReply = resolve; });
    }));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'Alice private question' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await waitFor(() => expect(resolveReply).toBeTypeOf('function'));
    act(() => setAuthSession({ access_token: 'bob', expires_in: 900, user: { id: 10, username: 'bob', role: 1, group: 'default' } }));
    view.rerender(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await act(async () => resolveReply(jsonResponse({ choices: [{ message: { content: 'Alice private answer' }, finish_reason: 'stop' }] })));
    expect(screen.queryByText('Alice private answer')).not.toBeInTheDocument();
    expect(window.localStorage.getItem('ztapi:workbench:text-conversations:v1:10')).not.toContain('Alice');
    expect(screen.getByLabelText('输入消息')).toHaveValue('');
    expect(screen.queryByText('发送中')).not.toBeInTheDocument();
  });

  it('keeps a successful reply visible and warns when browser history cannot be saved', async () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Full', 'QuotaExceededError'); });
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/user/models')
      ? jsonResponse(catalogResponse())
      : jsonResponse({ choices: [{ message: { content: 'Unsaved answer' }, finish_reason: 'stop' }] })));
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'Save this' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    expect(await screen.findByText('Unsaved answer')).toBeVisible();
    expect(screen.getByRole('status', { name: '聊天记录保存状态' })).toHaveTextContent('聊天记录未能保存到此浏览器，刷新后可能丢失。');
    expect(screen.getByLabelText('输入消息')).toHaveValue('');
  });

  it.each(['corrupt JSON', 'read denied'])('preserves unreadable history without overwriting it: %s', async (failure) => {
    const key = 'ztapi:workbench:text-conversations:v1:9';
    window.localStorage.setItem(key, 'original unreadable data');
    const getItem = Storage.prototype.getItem;
    if (failure === 'read denied') {
      vi.spyOn(Storage.prototype, 'getItem').mockImplementation(function (this: Storage, name) {
        if (name === key) throw new DOMException('Denied', 'SecurityError');
        return getItem.call(this, name);
      });
    }
    stubFetch('fetch', vi.fn(async () => jsonResponse(catalogResponse())));
    render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    expect(getItem.call(window.localStorage, key)).toBe('original unreadable data');
    expect(screen.getByRole('status', { name: '聊天记录保存状态' })).toHaveTextContent('此浏览器的聊天记录暂时无法读取，原记录未覆盖。');
  });

  it.each(['account', 'new conversation'])('does not append a late attachment after changing %s', async (change) => {
    stubFetch('fetch', vi.fn(async () => jsonResponse(catalogResponse())));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    let resolveText!: (value: string) => void;
    const file = new File(['private'], 'alice.txt', { type: 'text/plain' });
    Object.defineProperty(file, 'text', { value: () => new Promise<string>((resolve) => { resolveText = resolve; }) });
    fireEvent.change(view.container.querySelector('input[accept=".txt,.md,.json,.csv"]')!, { target: { files: [file] } });
    if (change === 'account') {
      act(() => setAuthSession({ access_token: 'bob', expires_in: 900, user: { id: 10, username: 'bob', role: 1, group: 'default' } }));
    } else {
      fireEvent.click(screen.getByRole('button', { name: '新对话' }));
    }
    await act(async () => resolveText('Alice private attachment'));
    expect(screen.getByLabelText('输入消息')).toHaveValue('');
    expect(screen.queryByText('alice.txt')).not.toBeInTheDocument();
  });

  it('preserves an unsaved in-memory reply when changing workbench modes', async () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Full', 'QuotaExceededError'); });
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => input.toString().endsWith('/api/user/models')
      ? jsonResponse(mediaCatalogResponse())
      : jsonResponse({ choices: [{ message: { content: 'Unsaved mode answer' }, finish_reason: 'stop' }] })));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'Keep in memory' } });
    fireEvent.click(screen.getByRole('button', { name: '发送' }));
    await screen.findByText('Unsaved mode answer');
    await act(async () => view.rerender(<MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter>));
    await screen.findByLabelText('图片提示词');
    await act(async () => view.rerender(<MemoryRouter><PlaygroundPage initialMode="text" workbench /></MemoryRouter>));
    await screen.findByLabelText('输入消息');
    expect(screen.getByText('Unsaved mode answer')).toBeVisible();
  });

  it('does not rewrite externally unreadable storage on a mode round trip', async () => {
    const key = 'ztapi:workbench:text-conversations:v1:9';
    window.localStorage.setItem(key, JSON.stringify([{ id: 'saved', title: 'Saved', model: 'zt-gpt-5.6-sol', updatedAt: 1,
      messages: [{ role: 'user', content: 'Saved question' }, { role: 'assistant', content: 'Saved answer' }] }]));
    stubFetch('fetch', vi.fn(async () => jsonResponse(mediaCatalogResponse())));
    const view = render(<MemoryRouter><PlaygroundPage workbench /></MemoryRouter>);
    await screen.findByText('Saved answer');
    await act(async () => view.rerender(<MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter>));
    await screen.findByLabelText('图片提示词');
    window.localStorage.setItem(key, 'externally unreadable record');
    await act(async () => view.rerender(<MemoryRouter><PlaygroundPage initialMode="text" workbench /></MemoryRouter>));
    await screen.findByLabelText('输入消息');
    expect(window.localStorage.getItem(key)).toBe('externally unreadable record');
    expect(screen.getByText('Saved answer')).toBeVisible();
  });

  it('clears an image prompt when the reused workbench instance switches to text', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      throw new Error(`Unexpected request: ${url}`);
    }));

    const { rerender } = render(
      <MemoryRouter initialEntries={['/console/workbench/image']}>
        <PlaygroundPage initialMode="image" workbench />
      </MemoryRouter>,
    );
    fireEvent.change(await screen.findByLabelText('图片提示词'), { target: { value: '只用于图片生成的提示词' } });

    rerender(
      <MemoryRouter initialEntries={['/console/workbench/text']}>
        <PlaygroundPage initialMode="text" workbench />
      </MemoryRouter>,
    );

    expect(await screen.findByLabelText('输入消息')).toHaveValue('');
  });

  it('renders an image generation workspace with a model panel and recent gallery', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      throw new Error(`Unexpected request: ${url}`);
    }));

    render(<MemoryRouter initialEntries={['/console/workbench/image']}><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);

    expect(await screen.findByRole('heading', { name: '创建一张图片' })).toBeVisible();
    expect(screen.getByRole('heading', { level: 1, name: '图像工作台' })).toHaveClass('sr-only');
    expect(document.querySelector('.console-page__header')).not.toBeInTheDocument();
    expect(screen.getByLabelText('图片模型')).toHaveValue('zt-image-2');
    expect(screen.getByLabelText('图片提示词')).toBeVisible();
    expect(screen.getByLabelText('图片比例')).toBeVisible();
    expect(screen.getByLabelText('图片分辨率')).toBeVisible();
    expect(screen.getByText('模型 ID')).toBeVisible();
    expect(screen.getByText('最近生成')).toBeVisible();
    expect(screen.getByRole('button', { name: '生成图片' })).toBeVisible();
    expect(screen.getByRole('button', { name: '重置图像参数' })).toBeVisible();
    expect(screen.getByLabelText('上传参考图')).toBeInTheDocument();
    expect(within(screen.getByLabelText('图片数量')).getAllByRole('option')).toHaveLength(10);
    expect(screen.getByText('RUN')).toBeVisible();
    expect(screen.getByText('按实际 API 计费')).toBeVisible();
    expect(screen.getByLabelText('Key 状态')).toHaveTextContent('可用 Key（后端自动选择）');
    expect(screen.getByRole('link', { name: '管理 Keys' })).toHaveAttribute('href', '/console/keys');

    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: '临时提示词' } });
    fireEvent.click(screen.getByRole('button', { name: '重置图像参数' }));
    expect(screen.getByLabelText('图片提示词')).toHaveValue('');
    expect(screen.queryByText('发送测试请求')).not.toBeInTheDocument();
  });

  it('uses the generation-only native image options in the workbench request and example', async () => {
    const generated = vi.fn();
    stubFetch('fetch', async (input, init) => {
      const path = String(input);
      if (path === '/api/user/models') return jsonResponse(nativeImageAccountCatalog);
      if (path === '/pg/images/generations' && init?.method === 'POST') {
        generated(JSON.parse(String(init.body)));
        return jsonResponse({ created: 1, data: [{ b64_json: 'aW1hZ2U=' }] });
      }
      if (path.startsWith('/api/log/self?')) {
        return jsonResponse({ success: true, data: { page: 1, page_size: 1, total: 0, items: [] } });
      }
      throw new Error(`Unexpected offline request: ${path}`);
    });
    render(<MemoryRouter><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);

    expect(await screen.findByLabelText('图片模型')).toHaveValue('zt-gp-image-2');
    for (const [label, name] of [
      ['图片比例', '1:1'], ['图片分辨率', '1K'], ['图片数量', '1'],
    ]) {
      const options = within(screen.getByLabelText(label));
      expect(options.getAllByRole('option')).toEqual([options.getByRole('option', { name })]);
    }
    expect(screen.getByText('参考图编辑未开放')).toBeVisible();
    expect(screen.queryByLabelText('返回格式')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('上传参考图')).not.toBeInTheDocument();
    const example = screen.getByTestId('playground-code');
    expect(example).toHaveTextContent('https://ztapi.vip/v1/images/generations');
    expect(example).toHaveTextContent('"size": "1024x1024"');
    expect(example).toHaveTextContent('"quality": "low"');
    expect(example).toHaveTextContent('"n": 1');
    expect(example).toHaveTextContent('"response_format": "b64_json"');

    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: 'offline prompt' } });
    const run = screen.getByRole('button', { name: '生成图片' });
    await waitFor(() => expect(run).toBeEnabled());
    fireEvent.click(run);
    expect(await screen.findByRole('img', { name: '生成结果 1' })).toBeVisible();
    expect(generated).toHaveBeenCalledExactlyOnceWith({
      model: 'zt-gp-image-2', prompt: 'offline prompt', size: '1024x1024', quality: 'low', n: 1, response_format: 'b64_json',
    });
  });

  it.each([
    ...fullTierNativeImageAccountCatalog.data.map((model) => ({ model, workbench: true })),
    { model: 'zt-gp-image-2', workbench: false },
  ])('uses advertised full tiers and switches to single-PNG multipart for $model (workbench=$workbench)', async ({ model, workbench }) => {
    vi.stubGlobal('createImageBitmap', vi.fn(async () => ({ width: 256, height: 256, close: vi.fn() })));
    const generated = vi.fn();
    const edited = vi.fn();
    stubFetch('fetch', async (input, init) => {
      const path = String(input);
      if (path === '/api/user/models') return jsonResponse(fullTierNativeImageAccountCatalog);
      if (path === '/pg/images/generations' && init?.method === 'POST') {
        generated(JSON.parse(String(init.body)));
        return jsonResponse({ data: [{ b64_json: 'c3ludGhldGlj' }] });
      }
      if (path === '/pg/images/edits' && init?.method === 'POST') {
        edited(init.body);
        return jsonResponse({ data: [{ b64_json: 'c3ludGhldGljLWVkaXQ=' }] });
      }
      throw new Error(`Unexpected offline request: ${path}`);
    });
    render(<MemoryRouter initialEntries={[`/?model=${model}`]}>
      <PlaygroundPage initialMode="image" workbench={workbench} />
    </MemoryRouter>);
    expect(await screen.findByLabelText('图片模型')).toHaveValue(model);
    expect(screen.getByText('实返像素可能与请求尺寸不同。')).toBeVisible();
    const ratio = screen.getByLabelText('图片比例');
    const quality = screen.getByLabelText('图片画质');
    expect(ratio).toHaveValue('1:1');
    expect(quality).toHaveValue('low');
    expect(screen.getByTestId('playground-code')).toHaveTextContent('"quality": "low"');
    if (workbench) {
      fireEvent.change(ratio, { target: { value: '3:2' } });
      fireEvent.change(quality, { target: { value: 'high' } });
      fireEvent.click(screen.getByRole('button', { name: '重置图像参数' }));
      expect(ratio).toHaveValue('1:1');
      expect(quality).toHaveValue('low');
    }
    for (const [value, dimension] of [['1:1', '1024x1024'], ['2:3', '1024x1536'], ['3:2', '1536x1024']]) {
      fireEvent.change(ratio, { target: { value } });
      expect(within(quality).getAllByRole('option').map((option) => (option as HTMLOptionElement).value)).toEqual(['high', 'low', 'medium']);
      for (const value of ['low', 'medium', 'high']) {
        fireEvent.change(quality, { target: { value } });
        expect(screen.getByTestId('playground-code')).toHaveTextContent(`"size": "${dimension}"`);
        expect(screen.getByTestId('playground-code')).toHaveTextContent(`"quality": "${value}"`);
      }
    }
    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: 'offline reference fixture' } });
    const generate = screen.getByRole('button', { name: '生成图片' });
    await waitFor(() => expect(generate).toBeEnabled());
    fireEvent.click(generate);
    await waitFor(() => expect(generated).toHaveBeenCalledExactlyOnceWith({
      model, prompt: 'offline reference fixture', size: '1536x1024', quality: 'high', n: 1, response_format: 'b64_json',
    }));
    await screen.findByRole('img', { name: '生成结果 1' });

    const upload = screen.getByLabelText('上传参考图');
    const png = new File(['offline fixture'], 'reference.png', { type: 'image/png' });
    expect(upload).toHaveAttribute('accept', 'image/png');
    expect(upload).not.toHaveAttribute('multiple');
    fireEvent.change(upload, { target: { files: [new File(['webp'], 'invalid.webp', { type: 'image/webp' })] } });
    expect(screen.getByText(/请上传 PNG。/)).toBeVisible();
    fireEvent.change(upload, { target: { files: [png, png] } });
    expect(screen.getByText('最多上传 1 张参考图。')).toBeVisible();
    const oversized = new File([], 'oversized.png', { type: 'image/png' });
    Object.defineProperty(oversized, 'size', { value: 20 * 1024 * 1024 + 1 });
    fireEvent.change(upload, { target: { files: [oversized] } });
    expect(screen.getByText(/超过单张 20\.0 MiB/)).toBeVisible();
    expect(edited).not.toHaveBeenCalled();
    fireEvent.change(upload, { target: { files: [png] } });
    expect(await screen.findByAltText('参考图 1')).toBeVisible();
    expect(screen.getByLabelText('图片比例')).toHaveValue('3:2');
    expect(screen.getByLabelText('图片画质')).toHaveValue('high');
    expect(screen.queryByLabelText(workbench ? '返回格式' : '图片格式')).toBeNull();
    const editCode = screen.getByTestId('playground-code');
    expect(editCode).toHaveTextContent('/v1/images/edits');
    expect(editCode).toHaveTextContent('-F "size=1536x1024"');
    expect(editCode).toHaveTextContent('-F "quality=high"');
    expect(editCode).not.toHaveTextContent('response_format');
    const editButton = screen.getByRole('button', { name: '编辑图片' });
    await waitFor(() => expect(editButton).toBeEnabled());
    fireEvent.click(editButton);
    await waitFor(() => expect(edited).toHaveBeenCalledTimes(1));
    const body = edited.mock.calls[0][0] as FormData;
    expect(body.getAll('image')).toEqual([png]);
    expect(body.get('model')).toBe(model);
    expect(body.get('prompt')).toBe('offline reference fixture');
    expect(body.get('size')).toBe('1536x1024');
    expect(body.get('quality')).toBe('high');
    expect(body.get('n')).toBe('1');
    expect(body.has('response_format')).toBe(false);
    expect(body.has('mask')).toBe(false);
    expect(generated).toHaveBeenCalledTimes(1);
  });

  it('accepts ordered reference images, supports ten outputs, and removes previews safely', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    render(<MemoryRouter initialEntries={['/console/workbench/image']}><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);
    expect(await screen.findByRole('heading', { name: '创建一张图片' })).toBeVisible();
    const referenceInput = screen.getByLabelText('上传参考图');
    const first = new File([new Uint8Array([1, 2])], 'first.png', { type: 'image/png' });
    const second = new File([new Uint8Array([3, 4])], 'second.webp', { type: 'image/webp' });
    fireEvent.change(referenceInput, { target: { files: [first, second] } });

    expect(await screen.findByAltText('参考图 1')).toHaveAttribute('alt', '参考图 1');
    expect(screen.getByAltText('参考图 2')).toHaveAttribute('alt', '参考图 2');
    expect(screen.getByText('first.png')).toBeVisible();
    expect(screen.getByText('second.webp')).toBeVisible();
    expect(screen.getByRole('button', { name: '编辑图片' })).toBeVisible();

    fireEvent.click(screen.getByRole('button', { name: '删除参考图 1' }));
    expect(screen.getByAltText('参考图 1')).toBeVisible();
    expect(screen.queryByAltText('参考图 2')).not.toBeInTheDocument();
    expect(screen.getByText('second.webp')).toBeVisible();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('rejects a sixteenth reference image before any billable request', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    render(<MemoryRouter initialEntries={['/console/workbench/image']}><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);
    await screen.findByRole('heading', { name: '创建一张图片' });
    const files = Array.from({ length: 16 }, (_, index) => new File([new Uint8Array([index])], `image-${index + 1}.png`, { type: 'image/png' }));
    fireEvent.change(screen.getByLabelText('上传参考图'), { target: { files } });

    expect(await screen.findByRole('alert')).toHaveTextContent('最多上传 15 张参考图');
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('routes a multi-reference submission to the image edit endpoint with ten outputs', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      if (url.endsWith('/pg/images/edits')) {
        const body = init?.body as FormData;
        expect(body.getAll('image')).toHaveLength(2);
        expect(body.get('n')).toBe('10');
        expect(body.get('prompt')).toBe('合成两张参考图');
        expect(body.has('response_format')).toBe(false);
        return jsonResponse({ created: 1, data: [{ url: 'https://cdn.example/edited.png' }] }, 200, { 'X-Request-ID': 'req-edit-1' });
      }
      if (url.includes('/api/log/self?')) return jsonResponse({ success: true, data: { page: 1, page_size: 1, total: 0, items: [] } });
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    render(<MemoryRouter initialEntries={['/console/workbench/image']}><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);
    await screen.findByRole('heading', { name: '创建一张图片' });
    fireEvent.change(screen.getByLabelText('上传参考图'), {
      target: {
        files: [
          new File([new Uint8Array([1])], 'first.png', { type: 'image/png' }),
          new File([new Uint8Array([2])], 'second.png', { type: 'image/png' }),
        ],
      },
    });
    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: '合成两张参考图' } });
    fireEvent.change(screen.getByLabelText('图片数量'), { target: { value: '10' } });
    fireEvent.click(await screen.findByRole('button', { name: '编辑图片' }));

    expect(await screen.findByRole('img', { name: '生成结果 1' })).toHaveAttribute('src', 'https://cdn.example/edited.png');
    expect(screen.getByText('req-edit-1')).toBeVisible();
    expect(fetchMock.mock.calls.some(([input]) => input.toString().endsWith('/pg/images/generations'))).toBe(false);
  });

  it('renders a video task workspace with capability-driven controls and a result area', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      throw new Error(`Unexpected request: ${url}`);
    }));

    render(<MemoryRouter initialEntries={['/console/workbench/video']}><PlaygroundPage initialMode="video" workbench /></MemoryRouter>);

    expect(await screen.findByRole('heading', { name: '创建一段视频' })).toBeVisible();
    expect(screen.getByLabelText('视频模型')).toHaveValue('zt-video-2');
    expect(screen.getByText('生成模式')).toBeVisible();
    expect(screen.getByRole('button', { name: '文生视频' })).toBeVisible();
    expect(screen.getByLabelText('视频提示词')).toBeVisible();
    expect(screen.getByLabelText('视频时长')).toBeVisible();
    expect(screen.getByText('生成结果')).toBeVisible();
    expect(screen.getByRole('button', { name: '生成视频' })).toBeVisible();
    expect(screen.queryByText('发送测试请求')).not.toBeInTheDocument();
  });

  it('shows a visible disabled reference-image state when the selected model is generation-only', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogWithoutEditsResponse());
      throw new Error(`Unexpected request: ${url}`);
    }));

    render(<MemoryRouter initialEntries={['/console/workbench/image']}><PlaygroundPage initialMode="image" workbench /></MemoryRouter>);

    await screen.findByRole('heading', { name: '创建一张图片' });
    expect(screen.getByText('参考图编辑未开放')).toBeVisible();
    expect(screen.getByText('当前模型仅支持文本生成图片，请切换到支持图像编辑的模型。')).toBeVisible();
    expect(screen.queryByLabelText('上传参考图')).not.toBeInTheDocument();
  });

  it('loads only compatible text models and runs a normally billed request', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      void init;
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(catalogResponse());
      if (url.endsWith('/pg/chat/completions')) {
        return jsonResponse({
          id: 'chatcmpl-test',
          choices: [{ message: { content: '测试成功' }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 12, completion_tokens: 3, total_tokens: 15 },
        }, 200, { 'X-Request-ID': 'req-playground-1' });
      }
      if (url.includes('/api/log/self?')) {
        return jsonResponse({
          success: true,
          data: {
            page: 1,
            page_size: 1,
            total: 1,
            items: [{
              timestamp: 1_700_000_000,
              request_id: 'req-playground-1',
              model: 'zt-gpt-5.6-sol',
              status: 'success',
              latency: 1,
              prompt_tokens: 12,
              completion_tokens: 3,
              total_tokens: 15,
              billed_amount: 0.000024,
            }],
          },
        });
      }
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    render(<MemoryRouter initialEntries={['/console/test?model=zt-gpt-5.6-sol']}><PlaygroundPage /></MemoryRouter>);

    const modelSelect = await screen.findByLabelText('测试模型');
    expect(within(modelSelect).getAllByRole('option').map((option) => option.textContent)).toEqual([
      'zt-gpt-5.6-sol',
    ]);
    expect(modelSelect).toHaveValue('zt-gpt-5.6-sol');
    expect(screen.getByRole('note', { name: '计费提醒' })).toHaveTextContent('本次测试会按正常 API 请求扣费');

    fireEvent.change(screen.getByLabelText('测试问题'), { target: { value: '请回答 35+42。' } });
    fireEvent.click(screen.getByRole('button', { name: '发送测试请求' }));

    expect(await screen.findByText('测试成功')).toBeVisible();
    expect(screen.getByText('15 tokens')).toBeVisible();
    expect(screen.getByText('0.000024 U')).toBeVisible();
    expect(screen.getByText('req-playground-1')).toBeVisible();
    expect(screen.getByRole('link', { name: '在使用日志中查看' })).toHaveAttribute(
      'href',
      '/console/logs?request_id=req-playground-1',
    );

    const relayCall = fetchMock.mock.calls.find(([input]) => input.toString().endsWith('/pg/chat/completions'));
    expect(relayCall).toBeDefined();
    const body = JSON.parse(String(relayCall?.[1]?.body));
    expect(body).toMatchObject({ model: 'zt-gpt-5.6-sol', stream: false, max_tokens: 256 });
    expect(body.messages[1]).toEqual({ role: 'user', content: '请回答 35+42。' });
  });

  it('shows safe actionable errors without exposing upstream details', async () => {
    stubFetch('fetch', vi.fn(async (input: RequestInfo | URL) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(catalogResponse());
      if (url.endsWith('/pg/chat/completions')) {
        return jsonResponse({ error: { code: 'insufficient_quota', message: 'secret upstream detail' } }, 403);
      }
      throw new Error(`Unexpected request: ${url}`);
    }));

    render(<MemoryRouter initialEntries={['/console/test']}><PlaygroundPage /></MemoryRouter>);
    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    fireEvent.change(screen.getByLabelText('测试问题'), { target: { value: '你好' } });
    fireEvent.click(screen.getByRole('button', { name: '发送测试请求' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('余额不足，请先充值后再测试。');
    expect(alert).not.toHaveTextContent('secret upstream detail');
  });

  it('renders integration examples with placeholders instead of real credentials', async () => {
    stubFetch('fetch', vi.fn().mockResolvedValue(jsonResponse(catalogResponse())));
    render(<MemoryRouter initialEntries={['/console/test']}><PlaygroundPage /></MemoryRouter>);

    await screen.findByRole('option', { name: 'zt-gpt-5.6-sol' });
    const example = screen.getByTestId('playground-code');
    expect(example).toHaveTextContent('https://ztapi.vip/v1/chat/completions');
    expect(example).toHaveTextContent('$ZTAPI_API_KEY');
    expect(example).not.toHaveTextContent('playground-session');
  });

  it('runs image generation with the catalog options and renders a downloadable result', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      if (url.endsWith('/pg/images/generations')) {
        expect(JSON.parse(String(init?.body))).toMatchObject({
          model: 'zt-image-2',
          prompt: '一只在雨中的橘猫',
          size: '1536x1024',
          quality: 'hd',
          n: 1,
          response_format: 'url',
        });
        return jsonResponse({
          created: 1,
          data: [{ url: 'https://cdn.example/image-1.png', revised_prompt: '雨中的橘猫' }],
        }, 200, { 'X-Request-ID': 'req-image-1' });
      }
      if (url.includes('/api/log/self?')) return jsonResponse({ success: true, data: { page: 1, page_size: 1, total: 0, items: [] } });
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    render(<MemoryRouter initialEntries={['/console/test']}><PlaygroundPage /></MemoryRouter>);
    await screen.findByRole('button', { name: '图片' });
    fireEvent.click(screen.getByRole('button', { name: '图片' }));
    expect(await screen.findByLabelText('图片模型')).toHaveValue('zt-image-2');
    fireEvent.change(screen.getByLabelText('图片提示词'), { target: { value: '一只在雨中的橘猫' } });
    fireEvent.change(screen.getByLabelText('图片比例'), { target: { value: '3:2' } });
    fireEvent.change(screen.getByLabelText('图片分辨率'), { target: { value: '2K' } });
    fireEvent.click(screen.getByRole('button', { name: '生成图片' }));

    const image = await screen.findByRole('img', { name: '生成结果 1' });
    expect(image).toHaveAttribute('src', 'https://cdn.example/image-1.png');
    expect(screen.getByRole('link', { name: '下载图片 1' })).toHaveAttribute('href', 'https://cdn.example/image-1.png');
    expect(screen.getByText('req-image-1')).toBeVisible();
  });

  it('creates a video task, polls its status, and renders the completed video', async () => {
    let pollCount = 0;
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = input.toString();
      if (url.endsWith('/api/user/models')) return jsonResponse(mediaCatalogResponse());
      if (url.endsWith('/pg/video/generations')) {
        expect(JSON.parse(String(init?.body))).toMatchObject({
          model: 'zt-video-2',
          prompt: '镜头缓慢推进一片森林',
          size: '1280x720',
          duration: 5,
        });
        return jsonResponse({ id: 'task-1', status: 'queued' }, 200, { 'X-Request-ID': 'req-video-1' });
      }
      if (url.endsWith('/pg/video/generations/task-1')) {
        pollCount += 1;
        if (pollCount === 1) return jsonResponse({ data: { task_id: 'task-1', status: 'processing', progress: '处理中' } });
        return jsonResponse({ data: { task_id: 'task-1', status: 'succeeded', result_url: 'https://cdn.example/video-1.mp4' } });
      }
      if (url.includes('/api/log/self?')) return jsonResponse({ success: true, data: { page: 1, page_size: 1, total: 0, items: [] } });
      throw new Error(`Unexpected request: ${url}`);
    });
    stubFetch('fetch', fetchMock);

    render(<MemoryRouter initialEntries={['/console/test']}><PlaygroundPage /></MemoryRouter>);
    await screen.findByRole('button', { name: '视频' });
    fireEvent.click(screen.getByRole('button', { name: '视频' }));
    expect(await screen.findByLabelText('视频模型')).toHaveValue('zt-video-2');
    fireEvent.change(screen.getByLabelText('视频提示词'), { target: { value: '镜头缓慢推进一片森林' } });
    fireEvent.click(screen.getByRole('button', { name: '生成视频' }));

    expect(await screen.findByText('视频任务已提交，正在等待上游处理。')).toBeVisible();
    expect(await screen.findByText('视频已生成', {}, { timeout: 4500 })).toBeVisible();
    expect(screen.getByLabelText('生成的视频')).toHaveAttribute('src', 'https://cdn.example/video-1.mp4');
    expect(screen.getByRole('link', { name: '下载视频' })).toHaveAttribute('href', 'https://cdn.example/video-1.mp4');
    expect(pollCount).toBeGreaterThanOrEqual(2);
  }, 5000);
});
