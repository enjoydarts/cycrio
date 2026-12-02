import assert from 'node:assert/strict';
import test from 'node:test';
import { createAPITokensAPI } from './api-tokens-api.ts';

const path = '/api/v1/api-tokens';
const metadata = {
  id: '10000000-0000-4000-8000-000000000001',
  name: '家計ダッシュボード',
  created_at: '2026-11-04T03:00:00Z',
};
const secret = 'cycrio_pat_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaA';
const clerk = async () => 'clerk-session';

test('API token management sends authenticated requests and returns only the fields for each operation', async () => {
  const methods: string[] = [];
  const api = createAPITokensAPI('/api/', async (url, options) => {
    const method = options?.method ?? 'GET';
    methods.push(method);
    assert.equal(
      new Headers(options?.headers).get('Authorization'),
      'Bearer clerk-session',
    );
    assert.equal(options?.credentials, 'omit');
    assert.equal(options?.cache, 'no-store');
    if (method === 'GET') {
      assert.equal(url, path);
      return Response.json({ tokens: [{ ...metadata, secret }] });
    }
    if (method === 'POST') {
      assert.equal(url, path);
      assert.deepEqual(JSON.parse(String(options?.body)), {
        name: metadata.name,
      });
      return Response.json({ token: metadata, secret }, { status: 201 });
    }
    assert.equal(url, `${path}/${metadata.id}`);
    assert.equal(options?.body, undefined);
    return new Response(null, { status: 204 });
  });
  assert.deepEqual(await api.list(clerk), [metadata]);
  assert.deepEqual(await api.create(` ${metadata.name} `, clerk), {
    token: metadata,
    secret,
  });
  await api.revoke(metadata.id, clerk);
  assert.deepEqual(methods, ['GET', 'POST', 'DELETE']);
});

test('overlength and empty names and invalid token IDs stay local', async () => {
  const api = createAPITokensAPI('', async () => {
    assert.fail('Invalid input was sent');
  });
  for (const name of ['　 ', '👋'.repeat(101)]) {
    await assert.rejects(api.create(name, clerk), { code: 'invalid_request' });
  }
  await assert.rejects(api.revoke('../other', clerk), {
    code: 'invalid_request',
  });
});

test('a 100-code-point name can be issued without truncation', async () => {
  const name = '👋'.repeat(100);
  const api = createAPITokensAPI('', async (_url, options) => {
    assert.deepEqual(JSON.parse(String(options?.body)), { name });
    return Response.json(
      { token: { ...metadata, name }, secret },
      {
        status: 201,
      },
    );
  });
  assert.equal((await api.create(name, clerk)).token.name, name);
});

test('name normalization follows the API Unicode whitespace rules', async () => {
  const name = `\uFEFF${metadata.name}`;
  const api = createAPITokensAPI('', async (_url, options) => {
    assert.deepEqual(JSON.parse(String(options?.body)), { name });
    return Response.json(
      { token: { ...metadata, name }, secret },
      { status: 201 },
    );
  });
  assert.equal(
    (await api.create(`\u0085${name}\u0085`, clerk)).token.name,
    name,
  );
});

test('unexpected statuses or malformed success data leave issuance uncertain', async () => {
  for (const [body, status] of [
    [{ token: metadata, secret }, 200],
    [{ token: metadata, secret: 'unexpected' }, 201],
    [{ token: { ...metadata, name: '別のトークン' }, secret }, 201],
  ] as const) {
    const api = createAPITokensAPI('', async () =>
      Response.json(body, { status }),
    );
    await assert.rejects(api.create(metadata.name, clerk), {
      code: 'dependency_unavailable',
    });
  }
});
