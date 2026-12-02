import type { TokenProvider } from './api.ts';
import {
  createDailyRequest,
  input,
  invalid,
  record,
  timestamp,
  uuid,
} from './daily-api.ts';

export type APIToken = {
  id: string;
  name: string;
  created_at: string;
};

const path = '/v1/api-tokens';

function tokenName(value: unknown): string {
  if (typeof value !== 'string') return invalid();
  // Match Go's strings.TrimSpace for the issued name echoed by the server.
  const name = value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
  return name && [...name].length <= 100 ? name : invalid();
}

function parseToken(value: unknown): APIToken {
  const token = record(value);
  return {
    id: uuid(token.id),
    name: tokenName(token.name),
    created_at: timestamp(token.created_at),
  };
}

export function createAPITokensAPI(
  base: string,
  fetcher: typeof fetch = fetch,
) {
  const request = createDailyRequest(base, fetcher);
  return {
    async list(token: TokenProvider, signal?: AbortSignal) {
      const { tokens } = record(await request(path, token, signal));
      if (!Array.isArray(tokens)) return invalid();
      const entries = tokens.map(parseToken);
      return new Set(entries.map(({ id }) => id)).size === entries.length
        ? entries
        : invalid();
    },
    async create(name: string, token: TokenProvider, signal?: AbortSignal) {
      const body = { name: input(() => tokenName(name)) };
      const result = record(
        await request(path, token, signal, 'POST', body, 201),
      );
      const entry = parseToken(result.token);
      const secret = result.secret;
      if (
        entry.name !== body.name ||
        typeof secret !== 'string' ||
        !/^cycrio_pat_[A-Za-z0-9_-]{43}$/.test(secret)
      )
        return invalid();
      return { token: entry, secret };
    },
    async revoke(id: string, token: TokenProvider, signal?: AbortSignal) {
      const target = input(() => uuid(id));
      await request(
        `${path}/${target}`,
        token,
        signal,
        'DELETE',
        undefined,
        204,
      );
    },
  };
}

export type APITokensAPI = ReturnType<typeof createAPITokensAPI>;
