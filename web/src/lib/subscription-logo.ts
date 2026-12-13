import { ApiError } from './api.ts';
import type { TokenProvider } from './api.ts';

export function createSubscriptionLogoLoader(
  base: string,
  token: TokenProvider,
  fetcher: typeof fetch = fetch,
  createObjectURL = (blob: Blob) => URL.createObjectURL(blob),
  revokeObjectURL = (url: string) => URL.revokeObjectURL(url),
) {
  let activeURL: string | null = null;
  return {
    async load(
      subscriptionID: string,
      signal?: AbortSignal,
    ): Promise<string | null> {
      if (!/^[0-9a-f-]{36}$/i.test(subscriptionID))
        throw new ApiError('invalid_request');
      const bearer = await token();
      if (!bearer) throw new ApiError('authentication_required');
      let response: Response;
      try {
        response = await fetcher(
          `${base.replace(/\/$/, '')}/v1/subscriptions/${subscriptionID}/logo`,
          {
            method: 'GET',
            credentials: 'omit',
            cache: 'no-store',
            signal,
            headers: {
              Accept: 'image/webp,image/png',
              Authorization: `Bearer ${bearer}`,
            },
          },
        );
      } catch {
        if (signal?.aborted) throw new DOMException('Aborted', 'AbortError');
        throw new ApiError('dependency_unavailable');
      }
      if (response.status === 404) return null;
      if (!response.ok) throw new ApiError('dependency_unavailable');
      const contentType = response.headers
        .get('Content-Type')
        ?.split(';', 1)[0]
        .trim()
        .toLowerCase();
      if (!contentType || !['image/webp', 'image/png'].includes(contentType))
        return null;
      const blob = await response.blob();
      if (signal?.aborted) throw new DOMException('Aborted', 'AbortError');
      if (blob.size === 0 || blob.size > 256 * 1024) return null;
      if (activeURL) revokeObjectURL(activeURL);
      activeURL = createObjectURL(blob);
      return activeURL;
    },
    dispose() {
      if (activeURL) revokeObjectURL(activeURL);
      activeURL = null;
    },
  };
}
