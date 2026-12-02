const id = '10000000-0000-4000-8000-000000000001';
const prefix = '/synthetic/v1/api-tokens';
const secret = 'cycrio_pat_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaA';

export function apiTokensFixture(mode: string) {
  let saved = false;
  Object.defineProperty(navigator.clipboard, 'writeText', {
    configurable: true,
    value: async (value: string) => {
      if (value !== secret) throw new Error('Wrong copy value');
    },
  });
  return async (
    url: URL,
    method: string,
    body: Record<string, unknown> | null,
  ) => {
    const token = {
      id,
      name: '家計ダッシュボード',
      created_at: '2026-11-04T03:00:00Z',
    };
    if (method === 'GET' && url.pathname === prefix && body === null) {
      return Response.json({
        tokens: saved && !window.browserTest.ownerGeneration ? [token] : [],
      });
    }
    if (
      method === 'POST' &&
      url.pathname === prefix &&
      body?.name === token.name &&
      Object.keys(body).length === 1
    ) {
      saved = true;
      if (mode === 'api-tokens-uncertain')
        return new Response(null, { status: 503 });
      if (mode === 'api-tokens-late') {
        await new Promise<void>((resolve) => {
          window.browserTest.releaseAPIToken = resolve;
        });
      }
      return Response.json({ token, secret }, { status: 201 });
    }
    if (
      method === 'DELETE' &&
      url.pathname === `${prefix}/${id}` &&
      body === null &&
      saved
    ) {
      saved = false;
      return new Response(null, { status: 204 });
    }
    throw new Error(`Unexpected API token call: ${method} ${url.pathname}`);
  };
}
