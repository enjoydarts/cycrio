import assert from 'node:assert/strict';
import test from 'node:test';
import { createServiceLogoSearchAPI } from './service-logo-search.ts';

test('service logo search sends the submitted name only after an explicit request', async () => {
  let request: {
    url: string;
    authorization: string | null;
    body: unknown;
  } | null = null;
  const api = createServiceLogoSearchAPI(
    'https://api.example.test',
    async (input, init) => {
      request = {
        url: String(input),
        authorization: new Headers(init?.headers).get('Authorization'),
        body: JSON.parse(String(init?.body)),
      };
      return Response.json({
        candidates: [
          { name: 'Example Company', domain: 'example.com' },
          { name: 'Example Japan', domain: 'example.co.jp' },
        ],
      });
    },
  );

  assert.deepEqual(await api.search(' Example ', async () => 'session-token'), [
    { name: 'Example Company', domain: 'example.com' },
    { name: 'Example Japan', domain: 'example.co.jp' },
  ]);
  assert.deepEqual(request, {
    url: 'https://api.example.test/v1/service-logos/search',
    authorization: 'Bearer session-token',
    body: { name: 'Example' },
  });
});

test('automatic logo searches mark requests and preferences persist per user', async () => {
  const requests: Array<{ url: string; method: string; body: unknown }> = [];
  const api = createServiceLogoSearchAPI(
    'https://api.example.test',
    async (input, init) => {
      requests.push({
        url: String(input),
        method: init?.method ?? 'GET',
        body: init?.body ? JSON.parse(String(init.body)) : null,
      });
      if (String(input).endsWith('/preferences'))
        return Response.json({ automatic_search: true });
      return Response.json({ candidates: [] });
    },
  );

  assert.deepEqual(await api.getPreferences(async () => 'session-token'), {
    automatic_search: true,
  });
  await api.setAutomaticSearch(true, async () => 'session-token');
  await api.search('Acme', async () => 'session-token', undefined, true);

  assert.deepEqual(requests, [
    {
      url: 'https://api.example.test/v1/service-logos/preferences',
      method: 'GET',
      body: null,
    },
    {
      url: 'https://api.example.test/v1/service-logos/preferences',
      method: 'PUT',
      body: { automatic_search: true },
    },
    {
      url: 'https://api.example.test/v1/service-logos/search',
      method: 'POST',
      body: { name: 'Acme', automatic: true },
    },
  ]);
});

test('service logo search rejects malformed candidate domains', async () => {
  const api = createServiceLogoSearchAPI('', async () =>
    Response.json({
      candidates: [{ name: 'Unsafe', domain: 'https://127.0.0.1/admin' }],
    }),
  );
  await assert.rejects(api.search('Unsafe', async () => 'session-token'));
});

test('service logo search limits candidate count and service name length', async () => {
  const api = createServiceLogoSearchAPI('', async () =>
    Response.json({
      candidates: Array.from({ length: 6 }, (_, index) => ({
        name: `Example ${index}`,
        domain: `example${index}.com`,
      })),
    }),
  );
  await assert.rejects(api.search('Example', async () => 'session-token'));
  await assert.rejects(
    api.search('a'.repeat(121), async () => 'session-token'),
  );
  await assert.rejects(api.search('a', async () => 'session-token'));
});
