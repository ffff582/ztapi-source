import { Cpu } from 'lucide-react';
import { normalizeVendorGroupKey } from './catalog-order';

export function VendorIcon({
  family,
  label,
  size = 18,
}: {
  family?: string;
  label?: string;
  size?: number;
}) {
  const key = normalizeVendorGroupKey(family ?? '', label ?? '');

  if (key === 'openai') {
    return (
      <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="12" cy="12" r="8.5" />
        <polygon points="12 6.8 16.5 9.4 16.5 14.6 12 17.2 7.5 14.6 7.5 9.4" />
      </svg>
    );
  }

  if (key === 'claude') {
    return (
      <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round">
        <line x1="12" y1="4" x2="12" y2="20" />
        <line x1="4" y1="12" x2="20" y2="12" />
        <line x1="6.3" y1="6.3" x2="17.7" y2="17.7" />
        <line x1="17.7" y1="6.3" x2="6.3" y2="17.7" />
      </svg>
    );
  }

  if (key === 'gemini') {
    return (
      <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinejoin="round">
        <path d="M12 3.5C12.8 8.3 15.7 11.2 20.5 12C15.7 12.8 12.8 15.7 12 20.5C11.2 15.7 8.3 12.8 3.5 12C8.3 11.2 11.2 8.3 12 3.5Z" />
      </svg>
    );
  }

  if (key === 'deepseek') {
    return (
      <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
        <path d="M4 13.5C4 9.4 7.4 6.5 11.8 6.5C15.6 6.5 18.6 8.8 19.6 12.2L21 11V15.5L17.6 15.2C16.2 17.2 13.9 18.5 11.3 18.5C7.2 18.5 4 16.3 4 13.5Z" />
        <circle cx="14.5" cy="11.2" r="0.9" fill="currentColor" stroke="none" />
      </svg>
    );
  }

  if (key === 'glm') {
    return (
      <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
        <rect x="4.5" y="4.5" width="15" height="15" rx="4" />
        <path d="M9 9.5H15L9 14.5H15" />
      </svg>
    );
  }

  if (key === 'kimi') {
    return (
      <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
        <path d="M15.5 4.8A7.8 7.8 0 1 0 19.2 15.5A6.2 6.2 0 0 1 15.5 4.8Z" />
      </svg>
    );
  }

  if (key === 'qwen') {
    return (
      <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="11.5" cy="11.5" r="6.5" />
        <line x1="15.8" y1="15.8" x2="19.5" y2="19.5" />
      </svg>
    );
  }

  return <Cpu aria-hidden="true" size={size} />;
}
