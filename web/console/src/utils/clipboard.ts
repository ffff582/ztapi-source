function execCommandFallback(text: string): boolean {
  if (typeof document === 'undefined' || typeof document.execCommand !== 'function' || !document.body) {
    return false;
  }
  const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.readOnly = true;
  textarea.setAttribute('aria-hidden', 'true');
  textarea.style.position = 'fixed';
  textarea.style.top = '0';
  textarea.style.left = '-9999px';
  textarea.style.opacity = '0';
  textarea.style.pointerEvents = 'none';
  document.body.appendChild(textarea);
  try {
    textarea.focus({ preventScroll: true });
    textarea.select();
    textarea.setSelectionRange(0, textarea.value.length);
    return document.execCommand('copy') === true;
  } catch {
    return false;
  } finally {
    textarea.remove();
    try {
      active?.focus({ preventScroll: true });
    } catch {
      /* Ignore focus restoration failures in embedded WebViews. */
    }
  }
}

export async function copyTextToClipboard(text: string): Promise<void> {
  const writeText = typeof navigator !== 'undefined' ? navigator.clipboard?.writeText : undefined;
  if (typeof writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch (error) {
      if (execCommandFallback(text)) {
        return;
      }
      throw error;
    }
  }
  if (execCommandFallback(text)) {
    return;
  }
  throw new Error('Clipboard unavailable');
}
