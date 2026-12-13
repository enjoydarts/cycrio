import type { TokenProvider } from './api.ts';
import { normalizeSubscriptionLogoDomain } from './subscription-logo-domain.ts';
import {
  normalizeDisplayName,
  parseDisplayName,
  type SubscriptionName,
} from './subscription-title.ts';
import {
  parseAdditionalSources,
  type CandidateSource,
} from './candidate-selection.ts';
import {
  parseProcessingEvent,
  type ProcessingEvent,
} from './mail-processing-api.ts';
import {
  array,
  choice,
  createDailyRequest,
  date,
  input,
  integer,
  invalid,
  nullable,
  pagination,
  record,
  text,
  timestamp,
  uuid,
} from './daily-api.ts';
export type SubscriptionValues = {
  contract_kind?: 'recurring' | 'fixed_term' | 'unknown';
  effective_date?: string | null;
  access_end_date?: string | null;
  trial_end_date?: string | null;
  auto_renew?: boolean | null;
  service: string;
  logo_domain?: string | null;
  plan: string | null;
  amount: string | null;
  currency: string | null;
  interval_unit: 'day' | 'week' | 'month' | 'year' | null;
  interval_count: number | null;
  next_billing_date: string | null;
  next_billing_mode?: 'automatic' | 'manual';
  status: 'active' | 'ended' | 'unknown';
};
export type Subscription = SubscriptionValues &
  SubscriptionName & {
    provenance?: 'automatic' | 'owner_confirmed';
    id: string;
    manual_next_billing_date?: string | null;
    version: number;
    created_at: string;
    updated_at: string;
    sources: {
      affects_billing_anchor?: boolean;
      received_at?: string | null;
      account_id?: string;
      account_label?: string;
      provider?: 'gmail' | 'outlook' | 'fastmail' | 'franklymail' | 'imap';
      provenance?: 'automatic' | 'owner_confirmed';
      result_id: string;
      event_index: number;
      original_event: ProcessingEvent;
    }[];
  };
export type SubscriptionFilter = {
  account_id?: string;
  q: string;
  status: 'all' | 'active' | 'ended' | 'unknown';
  sort:
    | 'next_billing'
    | 'next_billing_desc'
    | 'service'
    | 'service_desc'
    | 'updated'
    | 'updated_asc';
  limit: number;
  offset: number;
};
export type SubscriptionPage = {
  subscriptions: Subscription[];
  total: number;
  limit: number;
  offset: number;
};
export type SubscriptionCreate = SubscriptionValues & {
  additional_sources?: CandidateSource[];
  request_id: string;
  source_result_id: string | null;
  source_event_index: number | null;
  confirmed: boolean;
};
export type SubscriptionUpdate = SubscriptionValues & {
  next_billing_date_explicit?: boolean;
  expected_version: number;
  confirmed: boolean;
};
export type SourceInput = {
  additional_sources?: CandidateSource[];
  expected_version: number;
  source_result_id: string;
  source_event_index: number;
  confirmed: boolean;
};
export function parseValues(value: unknown): SubscriptionValues {
  const v = record(value);
  const label = (x: unknown) =>
    typeof x === 'string' &&
    x.trim().length > 0 &&
    [...x.trim()].length <= 200 &&
    !/[\u0000\p{Cs}]/u.test(x)
      ? x.trim()
      : invalid();
  const amount = nullable(v.amount, (x) =>
    typeof x === 'string' && /^\d{1,24}(\.\d{1,12})?$/.test(x) ? x : invalid(),
  );
  const currency = nullable(v.currency, (x) =>
    typeof x === 'string' && /^[A-Z]{3}$/.test(x) ? x : invalid(),
  );
  const interval_unit = nullable(v.interval_unit, (x) =>
    choice(x, ['day', 'week', 'month', 'year'] as const),
  );
  const interval_count = nullable(v.interval_count, (x) =>
    integer(x, 1, 10000),
  );
  const contract_kind =
    v.contract_kind === undefined
      ? 'unknown'
      : choice(v.contract_kind, [
          'recurring',
          'fixed_term',
          'unknown',
        ] as const);
  const next_billing_date = nullable(v.next_billing_date, date);
  if (
    (amount === null) !== (currency === null) ||
    (interval_unit === null) !== (interval_count === null) ||
    (contract_kind === 'fixed_term' &&
      [amount, currency, interval_unit, interval_count, next_billing_date].some(
        (x) => x !== null,
      ))
  )
    return invalid();
  return {
    contract_kind,
    effective_date: nullable(v.effective_date ?? null, date),
    access_end_date: nullable(v.access_end_date ?? null, date),
    ...(v.trial_end_date === undefined
      ? {}
      : { trial_end_date: nullable(v.trial_end_date, date) }),
    ...(v.auto_renew === undefined
      ? {}
      : {
          auto_renew: nullable(v.auto_renew, (x) =>
            typeof x === 'boolean' ? x : invalid(),
          ),
        }),
    service: label(v.service),
    ...(v.logo_domain === undefined
      ? {}
      : {
          logo_domain: nullable(v.logo_domain, (x) =>
            normalizeSubscriptionLogoDomain(text(x, 253)),
          ),
        }),
    plan: nullable(v.plan, label),
    amount,
    currency,
    interval_unit,
    interval_count,
    next_billing_date,
    ...(v.next_billing_mode === undefined
      ? {}
      : {
          next_billing_mode: choice(v.next_billing_mode, [
            'automatic',
            'manual',
          ] as const),
        }),
    status: choice(v.status, ['active', 'ended', 'unknown']),
  };
}
export function parseSubscription(value: unknown): Subscription {
  const v = record(value);
  const sources = array(
    v.sources,
    (x) => {
      const s = record(x);
      const account =
        s.account_id === undefined &&
        s.account_label === undefined &&
        s.provider === undefined
          ? {}
          : {
              account_id: uuid(s.account_id),
              account_label: text(s.account_label, 200),
              provider: choice(s.provider, [
                'gmail',
                'outlook',
                'fastmail',
                'franklymail',
                'imap',
              ] as const),
            };
      return {
        ...account,
        affects_billing_anchor:
          s.affects_billing_anchor === undefined
            ? true
            : typeof s.affects_billing_anchor === 'boolean'
              ? s.affects_billing_anchor
              : invalid(),
        received_at: nullable(s.received_at ?? null, timestamp),
        provenance:
          s.provenance === undefined
            ? ('owner_confirmed' as const)
            : choice(s.provenance, ['automatic', 'owner_confirmed']),
        result_id: uuid(s.result_id),
        event_index: integer(s.event_index, 0, 31),
        original_event: parseProcessingEvent(s.original_event),
      };
    },
    Number.MAX_SAFE_INTEGER,
  );
  if (
    new Set(sources.map((s) => `${s.result_id}/${s.event_index}`)).size !==
    sources.length
  )
    return invalid();
  return {
    ...parseValues(v),
    ...parseDisplayName(v.display_name),
    provenance:
      v.provenance === undefined
        ? 'owner_confirmed'
        : choice(v.provenance, ['automatic', 'owner_confirmed'] as const),
    id: uuid(v.id),
    ...(v.manual_next_billing_date === undefined
      ? {}
      : {
          manual_next_billing_date: nullable(v.manual_next_billing_date, date),
        }),
    version: integer(v.version, 1),
    created_at: timestamp(v.created_at),
    updated_at: timestamp(v.updated_at),
    sources,
  };
}
export function createSubscriptionsAPI(
  base: string,
  fetcher: typeof fetch = fetch,
) {
  const request = createDailyRequest(base, fetcher),
    path = (id: string) => `/v1/subscriptions/${input(() => uuid(id))}`;
  const confirm = (v: boolean) => (v === true ? true : invalid());
  return {
    async rename(
      id: string,
      v: {
        display_name: string | null;
        expected_version: number;
        confirmed: boolean;
      },
      token: TokenProvider,
      signal?: AbortSignal,
    ) {
      const body = input(() => ({
        display_name: normalizeDisplayName(v.display_name),
        expected_version: integer(v.expected_version, 1),
        confirmed: confirm(v.confirmed),
      }));
      const result = parseSubscription(
        await request(`${path(id)}/name`, token, signal, 'PUT', body),
      );
      return result.id === id ? result : invalid();
    },
    async delete(
      id: string,
      v: { expected_version: number; confirmed: boolean },
      token: TokenProvider,
      signal?: AbortSignal,
    ): Promise<{ deleted: true }> {
      const body = input(() => ({
        expected_version: integer(v.expected_version, 1),
        confirmed: confirm(v.confirmed),
      }));
      const result = record(
        await request(`${path(id)}/delete`, token, signal, 'POST', body),
      );
      if (result.deleted !== true) return invalid();
      return { deleted: true };
    },
    async list(
      filter: SubscriptionFilter,
      token: TokenProvider,
      signal?: AbortSignal,
    ): Promise<SubscriptionPage> {
      const query = input(
        () =>
          new URLSearchParams({
            q: text(filter.q.trim(), 200, true),
            status: choice(filter.status, [
              'all',
              'active',
              'ended',
              'unknown',
            ]),
            sort: choice(filter.sort, [
              'next_billing',
              'next_billing_desc',
              'service',
              'service_desc',
              'updated',
              'updated_asc',
            ]),
            limit: String(integer(filter.limit, 1, 100)),
            offset: String(integer(filter.offset)),
          }),
      );
      if (filter.account_id)
        query.set(
          'account_id',
          input(() => uuid(filter.account_id)),
        );
      const v = record(
        await request(`/v1/subscriptions?${query}`, token, signal),
      );
      return {
        subscriptions: array(v.subscriptions, parseSubscription),
        ...pagination(v),
      };
    },
    async get(id: string, token: TokenProvider, signal?: AbortSignal) {
      const result = parseSubscription(await request(path(id), token, signal));
      return result.id === id ? result : invalid();
    },
    async create(
      v: SubscriptionCreate,
      token: TokenProvider,
      signal?: AbortSignal,
    ) {
      const body = input(() => {
        const source_result_id = nullable(v.source_result_id, uuid),
          source_event_index = nullable(v.source_event_index, (x) =>
            integer(x, 0, 31),
          );
        if ((source_result_id === null) !== (source_event_index === null))
          return invalid();
        return {
          ...parseValues(v),
          request_id: uuid(v.request_id),
          source_result_id,
          source_event_index,
          ...parseAdditionalSources(
            source_result_id === null
              ? null
              : {
                  result_id: source_result_id,
                  event_index: source_event_index!,
                },
            v.additional_sources,
          ),
          confirmed: confirm(v.confirmed),
        };
      });
      return parseSubscription(
        await request('/v1/subscriptions', token, signal, 'POST', body),
      );
    },
    async update(
      id: string,
      v: SubscriptionUpdate,
      token: TokenProvider,
      signal?: AbortSignal,
    ) {
      const body = input(() => ({
        ...parseValues(v),
        ...(v.next_billing_date_explicit === undefined
          ? {}
          : {
              next_billing_date_explicit:
                v.next_billing_date_explicit === true ? true : invalid(),
            }),
        expected_version: integer(v.expected_version, 1),
        confirmed: confirm(v.confirmed),
      }));
      const result = parseSubscription(
        await request(path(id), token, signal, 'PUT', body),
      );
      return result.id === id ? result : invalid();
    },
    async attach(
      id: string,
      v: SourceInput,
      token: TokenProvider,
      signal?: AbortSignal,
    ) {
      const body = input(() => ({
        expected_version: integer(v.expected_version, 1),
        source_result_id: uuid(v.source_result_id),
        source_event_index: integer(v.source_event_index, 0, 31),
        ...parseAdditionalSources(
          { result_id: v.source_result_id, event_index: v.source_event_index },
          v.additional_sources,
        ),
        confirmed: confirm(v.confirmed),
      }));
      const result = parseSubscription(
        await request(`${path(id)}/sources`, token, signal, 'POST', body),
      );
      return result.id === id ? result : invalid();
    },
  };
}
export type SubscriptionsAPI = ReturnType<typeof createSubscriptionsAPI>;
