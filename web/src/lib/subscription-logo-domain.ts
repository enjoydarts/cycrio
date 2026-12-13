import { ApiError } from './api.ts';

export function normalizeSubscriptionLogoDomain(value: string): string {
  const candidate = value.trim().replace(/\.$/, '');
  if (!candidate || candidate.length > 253 || /[/:?#@\\%\s]/.test(candidate))
    throw new ApiError('invalid_request');
  let hostname: string;
  try {
    hostname = new URL(`https://${candidate}`).hostname.toLowerCase();
  } catch {
    throw new ApiError('invalid_request');
  }
  if (
    hostname.length > 253 ||
    !hostname.includes('.') ||
    /^\d+(?:\.\d+){3}$/.test(hostname) ||
    !hostname
      .split('.')
      .every(
        (label) =>
          label.length <= 63 && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(label),
      ) ||
    !/[a-z]/.test(hostname.split('.').at(-1) ?? '') ||
    [
      'example',
      'invalid',
      'localhost',
      'local',
      'test',
      'internal',
      'home',
      'lan',
      'onion',
    ].includes(hostname.split('.').at(-1) ?? '')
  )
    throw new ApiError('invalid_request');
  return hostname;
}
