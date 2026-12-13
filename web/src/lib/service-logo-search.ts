import { ApiError } from './api.ts';
import { array, createDailyRequest, input, record, text } from './daily-api.ts';
import type { TokenProvider } from './api.ts';
import { normalizeSubscriptionLogoDomain } from './subscription-logo-domain.ts';

export type ServiceLogoCandidate = { name: string; domain: string };

function parseServiceLogoCandidate(value: unknown): ServiceLogoCandidate {
  const candidate = record(value);
  const name = text(candidate.name, 120).trim();
  if ([...name].length < 2) throw new ApiError('dependency_unavailable');
  return {
    name,
    domain: normalizeSubscriptionLogoDomain(text(candidate.domain, 253)),
  };
}

export function createServiceLogoSearchAPI(
  base: string,
  fetcher: typeof fetch = fetch,
) {
  const request = createDailyRequest(base, fetcher);
  return {
    async search(
      name: string,
      token: TokenProvider,
      signal?: AbortSignal,
    ): Promise<ServiceLogoCandidate[]> {
      const query = input(() => text(name, 120).trim());
      if ([...query].length < 2) throw new ApiError('invalid_request');
      const response = record(
        await request('/v1/service-logos/search', token, signal, 'POST', {
          name: query,
        }),
      );
      return array(response.candidates, parseServiceLogoCandidate, 5);
    },
  };
}
