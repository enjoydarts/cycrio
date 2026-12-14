import { ApiError } from './api.ts';
import { array, createDailyRequest, input, record, text } from './daily-api.ts';
import type { TokenProvider } from './api.ts';
import { normalizeSubscriptionLogoDomain } from './subscription-logo-domain.ts';

export type ServiceLogoCandidate = { name: string; domain: string };
export type ServiceLogoPreferences = { automatic_search: boolean };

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
    async getPreferences(
      token: TokenProvider,
      signal?: AbortSignal,
    ): Promise<ServiceLogoPreferences> {
      const preferences = record(
        await request('/v1/service-logos/preferences', token, signal),
      );
      if (typeof preferences.automatic_search !== 'boolean')
        throw new ApiError('dependency_unavailable');
      return { automatic_search: preferences.automatic_search };
    },
    async setAutomaticSearch(
      automaticSearch: boolean,
      token: TokenProvider,
      signal?: AbortSignal,
    ): Promise<ServiceLogoPreferences> {
      if (typeof automaticSearch !== 'boolean')
        throw new ApiError('invalid_request');
      const preferences = record(
        await request('/v1/service-logos/preferences', token, signal, 'PUT', {
          automatic_search: automaticSearch,
        }),
      );
      if (typeof preferences.automatic_search !== 'boolean')
        throw new ApiError('dependency_unavailable');
      return { automatic_search: preferences.automatic_search };
    },
    async search(
      name: string,
      token: TokenProvider,
      signal?: AbortSignal,
      automatic = false,
    ): Promise<ServiceLogoCandidate[]> {
      const query = input(() => text(name, 120).trim());
      if ([...query].length < 2) throw new ApiError('invalid_request');
      const response = record(
        await request('/v1/service-logos/search', token, signal, 'POST', {
          name: query,
          ...(automatic ? { automatic: true } : {}),
        }),
      );
      return array(response.candidates, parseServiceLogoCandidate, 5);
    },
  };
}
