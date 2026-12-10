import { useCallback, useLayoutEffect, useRef, useState } from 'react';
import {
  PLAYGROUND_CHAT_MAX_BYTES,
  PLAYGROUND_VISION_MAX_IMAGES,
  PLAYGROUND_VISION_MIME_TYPES,
} from '../../api/playground';

type VisionAttachment = { id: number; name: string; dataUrl: string };

function readImageDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => typeof reader.result === 'string' ? resolve(reader.result) : reject();
    reader.onerror = reader.onabort = () => reject(reader.error);
    reader.readAsDataURL(file);
  });
}

export function useVisionAttachments(scope: string | null) {
  const [attachments, setAttachments] = useState<VisionAttachment[]>([]);
  const [reading, setReading] = useState(false);
  const [error, setError] = useState('');
  const revision = useRef(0);
  const busy = useRef(false);
  const nextId = useRef(0);

  const clear = useCallback(() => {
    revision.current += 1;
    busy.current = false;
    setReading(false);
    setAttachments([]);
    setError('');
  }, []);

  useLayoutEffect(() => {
    clear();
    return () => { revision.current += 1; };
  }, [clear, scope]);

  async function add(files: File[]) {
    if (files.length === 0) return;
    if (scope === null) {
      setError('当前模型未确认支持图片输入。');
      return;
    }
    if (busy.current) return;
    if (attachments.length + files.length > PLAYGROUND_VISION_MAX_IMAGES) {
      setError('最多添加 3 张图片。');
      return;
    }
    if (files.some((file) => !PLAYGROUND_VISION_MIME_TYPES.some((mime) => mime === file.type))) {
      setError('仅支持 PNG、JPEG 或 WebP 图片。');
      return;
    }
    if (files.some((file) => file.size === 0)) {
      setError('无法读取图片，未添加文件。');
      return;
    }
    // Reject impossible payloads before allocating base64. Exact JSON size is checked on send.
    const imageBytes = attachments.reduce((size, image) => size + image.dataUrl.length, 0) +
      files.reduce((size, file) => size + `data:${file.type};base64,`.length + 4 * Math.ceil(file.size / 3), 0);
    if (imageBytes >= PLAYGROUND_CHAT_MAX_BYTES) {
      setError('图片编码后超过 4 MiB 请求上限，未添加文件。');
      return;
    }
    const attempt = ++revision.current;
    busy.current = true;
    setReading(true);
    setError('');
    try {
      const urls = await Promise.all(files.map(readImageDataUrl));
      if (attempt !== revision.current) return;
      setAttachments([...attachments, ...files.map((file, index) => ({
        id: ++nextId.current,
        name: file.name,
        dataUrl: urls[index],
      }))]);
    } catch {
      if (attempt === revision.current) setError('无法读取图片，未添加文件。');
    } finally {
      if (attempt === revision.current) {
        busy.current = false;
        setReading(false);
      }
    }
  }

  function remove(id: number) {
    if (busy.current) return;
    revision.current += 1;
    setAttachments((current) => current.filter((image) => image.id !== id));
    setError('');
  }

  return { attachments, reading, error, clear, add, remove, version: () => revision.current };
}
