export const IMAGE_SCENARIOS = [
  { ratio: '1:1', label: '1:1 方图 · 头像/主图', size: '1024x1024' },
  { ratio: '3:4', label: '3:4 竖版 · 小红书图文', size: '1024x1536', crop: [3, 4] },
  { ratio: '9:16', label: '9:16 竖屏 · 抖音/短视频', size: '1024x1536', crop: [9, 16] },
  { ratio: '2:3', label: '2:3 竖版 · 原生满幅 (1024×1536)', size: '1024x1536' },
  { ratio: '4:3', label: '4:3 横版 · 小红书/图文', size: '1536x1024', crop: [4, 3] },
  { ratio: '16:9', label: '16:9 横屏 · 视频封面/PPT', size: '1536x1024', crop: [16, 9] },
  { ratio: '3:2', label: '3:2 横版 · 原生满幅 (1536×1024)', size: '1536x1024' },
] as const;

export type ImageScenario = (typeof IMAGE_SCENARIOS)[number];
export const NATIVE_IMAGE_MAX_COUNT = 10;
export const NATIVE_IMAGE_CONCURRENCY = 3;
export const NATIVE_REFERENCE_MAX_SIDE = 4096;

export type ImageCrop =
  | { status: 'cropped'; url: string }
  | { status: 'direction-mismatch' | 'unavailable' };

export function cropNativeImage(img: HTMLImageElement, [xRatio, yRatio]: readonly [number, number]): ImageCrop {
  const { naturalWidth, naturalHeight } = img;
  if (naturalWidth <= 0 || naturalHeight <= 0) return { status: 'unavailable' };
  if (Math.sign(naturalWidth - naturalHeight) !== Math.sign(xRatio - yRatio)) return { status: 'direction-mismatch' };
  const units = Math.floor(Math.min(naturalWidth / xRatio, naturalHeight / yRatio));
  if (units === 0) return { status: 'unavailable' };
  const width = units * xRatio;
  const height = units * yRatio;
  try {
    const canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
    const context = canvas.getContext('2d');
    if (!context) return { status: 'unavailable' };
    // The source and destination rectangles are the same size: no resampling.
    context.drawImage(img, Math.floor((naturalWidth - width) / 2), Math.floor((naturalHeight - height) / 2),
      width, height, 0, 0, width, height);
    const url = canvas.toDataURL('image/png');
    return url.startsWith('data:image/png;base64,') ? { status: 'cropped', url } : { status: 'unavailable' };
  } catch {
    return { status: 'unavailable' };
  }
}

export async function readNativeReferenceDimensions(file: File): Promise<{ width: number; height: number }> {
  if (typeof createImageBitmap === 'function') {
    const bitmap = await createImageBitmap(file);
    try {
      return { width: bitmap.width, height: bitmap.height };
    } finally {
      bitmap.close();
    }
  }
  const url = URL.createObjectURL(file);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const image = new Image();
      image.onload = () => resolve(image);
      image.onerror = reject;
      image.src = url;
    });
    return { width: img.naturalWidth, height: img.naturalHeight };
  } finally {
    URL.revokeObjectURL(url);
  }
}
