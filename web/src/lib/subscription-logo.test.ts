import assert from 'node:assert/strict';
import test from 'node:test';
import { createSubscriptionLogoLoader } from './subscription-logo.ts';
import { normalizeSubscriptionLogoDomain } from './subscription-logo-domain.ts';
import { parseValues } from './subscriptions-api.ts';
import { values } from './subscriptions-fixtures.ts';

const subscriptionID = '11111111-1111-4111-8111-111111111111';

test('subscription logo request is owner-authenticated and returns an image object URL', async () => {
  let request: { url: string; authorization: string | null } | null = null;
  const loader = createSubscriptionLogoLoader(
    'https://api.example.test',
    async () => 'session-token',
    async (input, init) => {
      request = {
        url: String(input),
        authorization: new Headers(init?.headers).get('Authorization'),
      };
      return new Response(new Blob(['image']), {
        status: 200,
        headers: { 'Content-Type': 'image/webp' },
      });
    },
    () => 'blob:test-logo',
    () => {},
  );

  assert.equal(await loader.load(subscriptionID), 'blob:test-logo');
  assert.deepEqual(request, {
    url: `https://api.example.test/v1/subscriptions/${subscriptionID}/logo`,
    authorization: 'Bearer session-token',
  });
});

test('subscription logo request ignores non-image and unavailable responses', async () => {
  for (const response of [
    new Response('missing', { status: 404 }),
    new Response('{"error":"not an image"}', {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    }),
    new Response(new Blob(['image']), {
      status: 200,
      headers: { 'Content-Type': 'image/jpeg' },
    }),
    new Response(new Blob([new Uint8Array(256 * 1024 + 1)]), {
      status: 200,
      headers: { 'Content-Type': 'image/webp' },
    }),
  ]) {
    const loader = createSubscriptionLogoLoader(
      '',
      async () => 'session-token',
      async () => response,
      () => 'blob:unused',
      () => {},
    );
    assert.equal(await loader.load(subscriptionID), null);
  }
});

test('subscription logo loader revokes the previous image URL when the subscription changes', async () => {
  const revoked: string[] = [];
  const loader = createSubscriptionLogoLoader(
    '',
    async () => 'session-token',
    async () =>
      new Response(new Blob(['image']), {
        status: 200,
        headers: { 'Content-Type': 'image/png' },
      }),
    (() => {
      let next = 0;
      return () => `blob:logo-${++next}`;
    })(),
    (url) => revoked.push(url),
  );

  assert.equal(await loader.load(subscriptionID), 'blob:logo-1');
  assert.equal(await loader.load(subscriptionID), 'blob:logo-2');
  loader.dispose();
  assert.deepEqual(revoked, ['blob:logo-1', 'blob:logo-2']);
});

test('subscription logo domains normalize hostnames and reject URL components or local hosts', () => {
  assert.equal(
    normalizeSubscriptionLogoDomain('  EXAMPLE.COM. '),
    'example.com',
  );
  assert.equal(
    normalizeSubscriptionLogoDomain('サービス.jp'),
    'xn--vcki1fxh.jp',
  );
  for (const domain of [
    'https://example.com',
    'example.com/path',
    'example.com:443',
    '127.0.0.1',
    'localhost',
    'example..com',
  ])
    assert.throws(() => normalizeSubscriptionLogoDomain(domain));
});

test('subscription API values normalize an optional logo domain and preserve an explicit clear', () => {
  assert.equal(
    parseValues({ ...values, logo_domain: ' EXAMPLE.COM. ' }).logo_domain,
    'example.com',
  );
  assert.equal(parseValues({ ...values, logo_domain: null }).logo_domain, null);
  assert.throws(() => parseValues({ ...values, logo_domain: 'localhost' }));
});
