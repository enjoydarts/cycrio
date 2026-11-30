import assert from 'node:assert/strict';
import test from 'node:test';
import { ApiError } from './api.ts';
import {
  createMailController,
  mailFolderLabel,
  filterMailFolders,
} from './mail-controller.ts';
import type { MailAPI } from './mail-api.ts';
import { account, probe, ids } from './mail-test-fixtures.ts';
function setup(overrides: Partial<MailAPI> = {}) {
  const api: MailAPI = {
    list: async () => [account()],
    save: async () => account({ version: 2 }),
    disconnect: async () => account({ state: 'disconnected', version: 2 }),
    remove: async () => {},
    requestProbe: async () => probe(),
    probe: async () => probe(),
    saveFolders: async () => account({ version: 2 }),
    ...overrides,
  };
  let denied = 0;
  const controller = createMailController(
    api,
    async () => 'session',
    () => {},
    () => denied++,
    () => ids.request,
  );
  return { controller, api, denied: () => denied };
}

test('FranklyMail saves mailbox credentials without an IMAP endpoint and clears the secret after saving', async () => {
  let sent: any;
  const { controller: c } = setup({
    list: async () => [],
    save: async (id, input) => {
      sent = input;
      return account({ id, provider: 'franklymail' });
    },
  });
  await c.refresh();
  c.newAccount();
  c.chooseService('franklymail');
  assert.equal(c.state().form?.provider, 'franklymail');
  c.edit({
    label: 'JMAP',
    login: 'owner@example.com',
    app_password: 'app-secret',
  });
  await c.save();
  assert.equal(sent.provider, 'franklymail');
  assert.equal(sent.login, 'owner@example.com');
  assert.equal(sent.app_password, 'app-secret');
  assert.equal(sent.host, undefined);
  assert.equal(sent.port, undefined);
  assert.equal(c.state().form?.app_password, '');
  c.chooseService('imap');
  assert.equal(c.state().form?.provider, 'franklymail');
});

test('preset selection fills IMAP endpoint, clears credentials on service changes and saves through the existing API', async () => {
  let sent: any;
  const { controller: c } = setup({
    list: async () => [],
    save: async (_id, input) => {
      sent = input;
      return account({ provider: 'imap', host: input.host, port: input.port });
    },
  });
  await c.refresh();
  c.newAccount();
  c.edit({
    label: '自分用',
    login: 'old@example.com',
    app_password: 'old-secret',
  });
  c.chooseService('yahoojp');
  assert.equal(c.state().form?.provider, 'imap');
  assert.equal(c.state().form?.host, 'imap.mail.yahoo.co.jp');
  assert.equal(c.state().form?.port, 993);
  assert.equal(c.state().form?.label, '自分用');
  assert.equal(c.state().form?.login, '');
  assert.equal(c.state().form?.app_password, '');
  c.edit({ login: 'owner@yahoo.co.jp', app_password: 'new-secret' });
  c.chooseService('yahoojp');
  assert.equal(c.state().form?.app_password, 'new-secret');
  await c.save();
  assert.equal(sent.provider, 'imap');
  assert.equal(sent.host, 'imap.mail.yahoo.co.jp');
  assert.equal(sent.port, 993);
  assert.equal(sent.login, 'owner@yahoo.co.jp');
});

test('preset selection leaves existing accounts and unknown choices untouched', async () => {
  const { controller: c } = setup({
    list: async () => [
      account({ provider: 'imap', host: 'imap.mail.yahoo.co.jp', port: 993 }),
    ],
  });
  await c.refresh();
  c.select(ids.account);
  const existing = c.state().form;
  c.chooseService('yahoo');
  assert.equal(c.state().form, existing);
  c.newAccount();
  const draft = c.state().form;
  c.chooseService('__proto__');
  assert.equal(c.state().form, draft);
  c.chooseService('yahoojp');
  c.edit({ login: 'owner', app_password: 'secret' });
  c.chooseService('gmail');
  assert.equal(c.state().form?.provider, 'gmail');
  assert.equal(c.state().form?.host, '');
  assert.equal(c.state().form?.login, '');
  assert.equal(c.state().form?.app_password, '');
});

for (const [id, host] of [
  ['ocn', 'imap.ocn.ne.jp'],
  ['biglobe', 'mail.biglobe.ne.jp'],
  ['sonet', 'imap.so-net.ne.jp'],
  ['nifty', 'imap.nifty.com'],
]) {
  test(`domestic ${id} preset saves through generic IMAP without carrying old credentials`, async () => {
    let sent: any;
    const { controller: c } = setup({
      list: async () => [],
      save: async (_id, input) => {
        sent = input;
        return account({
          provider: 'imap',
          host: input.host,
          port: input.port,
        });
      },
    });
    await c.refresh();
    c.newAccount();
    c.edit({
      label: '個人メール',
      login: 'old-user',
      app_password: 'old-password',
    });
    c.chooseService(id);
    assert.equal(c.state().form?.host, host);
    assert.equal(c.state().form?.login, '');
    assert.equal(c.state().form?.app_password, '');
    c.edit({
      login: 'synthetic-mail-login',
      app_password: 'synthetic-password',
    });
    await c.save();
    assert.equal(sent.provider, 'imap');
    assert.equal(sent.host, host);
    assert.equal(sent.port, 993);
    assert.equal(sent.login, 'synthetic-mail-login');
    assert.equal(sent.app_password, 'synthetic-password');
  });
}

test('folder display and search use Japanese labels while fallback names remain searchable', () => {
  const folders = [
    {
      id: ids.folder,
      name: 'Label_123456',
      display_name: '請求メール',
      delimiter: '',
      selectable: true,
      available: true,
      selected: false,
    },
    {
      id: ids.other,
      name: 'INBOX',
      display_name: '',
      delimiter: '/',
      selectable: true,
      available: true,
      selected: false,
    },
  ];
  assert.equal(mailFolderLabel(folders[0]), '請求メール');
  assert.equal(mailFolderLabel(folders[1]), 'INBOX');
  assert.deepEqual(
    filterMailFolders(folders, '請求').map((folder) => folder.id),
    [ids.folder],
  );
  assert.deepEqual(
    filterMailFolders(folders, 'inbox').map((folder) => folder.id),
    [ids.other],
  );
  assert.deepEqual(filterMailFolders(folders, 'Label_123456'), []);
  assert.equal(folders[0].name, 'Label_123456');
});

test('IMAP drafts retain endpoint and input on save failure and cannot change existing providers', async () => {
  let sent: unknown;
  const { controller: c } = setup({
    list: async () => [
      account({ provider: 'imap', host: 'imap.example.com', port: 143 }),
    ],
    save: async (_id, input) => {
      sent = input;
      throw new ApiError('dependency_unavailable');
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.edit({
    provider: 'gmail',
    login: 'owner@example.com',
    app_password: 'password',
  });
  assert.equal(c.state().form?.provider, 'imap');
  await c.save();
  assert.equal(c.state().form?.host, 'imap.example.com');
  assert.equal(c.state().form?.app_password, 'password');
  assert.equal((sent as { port: number }).port, 143);
});

test('generic IMAP accepts server login names and passwords without Fastmail email restrictions', async () => {
  let sent: unknown;
  const { controller: c } = setup({
    list: async () => [
      account({ provider: 'imap', host: 'imap.example.com', port: 993 }),
    ],
    save: async (_id, input) => {
      sent = input;
      return account({ provider: 'imap' });
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.edit({ login: 'mail-user', app_password: 'abc 123' });
  await c.save();
  assert.equal((sent as { login: string } | undefined)?.login, 'mail-user');
  assert.equal(
    (sent as { app_password: string } | undefined)?.app_password,
    'abc 123',
  );
});

test('OAuth readiness blocks start, start errors retain label and a successful retry navigates once', async () => {
  const navigation: string[] = [];
  let starts = 0,
    ready = false,
    fail = true;
  const { api } = setup({
    oauthProviders: async () => [
      { provider: 'gmail', ready },
      { provider: 'outlook', ready: false },
    ],
    startOAuth: async () => {
      starts++;
      if (fail) throw new ApiError('dependency_unavailable');
      return 'https://accounts.google.com/o/oauth2/v2/auth?state=one';
    },
  });
  const c = createMailController(
    api,
    async () => 's',
    () => {},
    () => {},
    () => ids.request,
    (url) => navigation.push(url),
  );
  await c.refresh();
  c.newAccount();
  c.edit({ provider: 'gmail', label: 'OAuth draft' });
  await c.connectOAuth();
  assert.equal(starts, 0);
  ready = true;
  await c.refresh();
  await c.connectOAuth();
  assert.equal(c.state().form?.label, 'OAuth draft');
  assert.equal(c.state().error, 'dependency_unavailable');
  fail = false;
  await c.connectOAuth();
  assert.deepEqual(navigation, [
    'https://accounts.google.com/o/oauth2/v2/auth?state=one',
  ]);
  assert.equal(starts, 2);
});

test('OAuth navigation observes readiness, rejects password save and ignores disposed late responses', async () => {
  let finish!: (url: string) => void;
  let saves = 0;
  const navigation: string[] = [];
  const { api } = setup({
    oauthProviders: async () => [
      { provider: 'gmail', ready: true },
      { provider: 'outlook', ready: false },
    ],
    startOAuth: async () =>
      await new Promise((resolve) => {
        finish = resolve;
      }),
    save: async () => {
      saves++;
      return account();
    },
  });
  const c = createMailController(
    api,
    async () => 's',
    () => {},
    () => {},
    () => ids.request,
    (url) => navigation.push(url),
  );
  await c.refresh();
  c.newAccount();
  c.edit({ provider: 'gmail', label: 'Google' });
  await c.save();
  assert.equal(saves, 0);
  const running = c.connectOAuth();
  assert.equal(c.state().status, 'saving');
  c.dispose();
  finish('https://accounts.google.com/o/oauth2/v2/auth');
  await running;
  assert.deepEqual(navigation, []);
});
test('closing connection details clears credentials, selection and confirmation; late reads cannot restore them', async () => {
  const { controller: c } = setup();
  await c.refresh();
  c.select(ids.account);
  c.edit({ login: 'owner@example.com', app_password: 'password' });
  c.confirmDisconnect(true);
  c.close();
  assert.equal(c.state().selected, null);
  assert.equal(c.state().form, null);
  assert.equal(c.state().disconnectConfirmation, null);
  assert.equal(c.state().accounts.length, 1);
  c.select(ids.account);
  assert.equal(c.state().form?.app_password, '');
});
test('load and poll never POST; ordinary refresh preserves dirty credentials and baseline', async () => {
  let posts = 0,
    version = 1;
  const { controller: c } = setup({
    list: async () => [account({ version })],
    requestProbe: async () => {
      posts++;
      return probe();
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.edit({
    label: '編集中',
    login: 'me@example.com',
    app_password: 'password',
  });
  version = 2;
  await c.refresh();
  await c.poll();
  assert.equal(posts, 0);
  assert.equal(c.state().form?.baseline, 1);
  assert.equal(c.state().form?.login, 'me@example.com');
  c.discard();
  assert.equal(c.state().form?.baseline, 2);
  assert.equal(c.state().form?.login, '');
});
test('folder edits and baseline survive refresh; invalid/unavailable folders cannot be selected', async () => {
  const folder = {
    id: ids.folder,
    name: '受信箱',
    delimiter: '/',
    available: true,
    selectable: true,
    selected: false,
  };
  const { controller: c } = setup({
    list: async () => [
      account({
        state: 'ready',
        folders: [folder, { ...folder, id: ids.other, available: false }],
      }),
    ],
  });
  await c.refresh();
  c.select(ids.account);
  c.toggleFolder(ids.folder, true);
  c.toggleFolder(ids.other, true);
  await c.refresh();
  assert.deepEqual(c.state().form?.folder_ids, [ids.folder]);
  assert.equal(c.state().form?.foldersDirty, true);
});
test('uncertain probe acceptance reuses the UUID; new probe after terminal uses a new request', async () => {
  const requests: string[] = [];
  let fails = true;
  const { controller: c } = setup({
    requestProbe: async (_id, input) => {
      requests.push(input.request_id);
      if (fails) {
        fails = false;
        throw new ApiError('dependency_unavailable');
      }
      return probe();
    },
    probe: async () => probe({ state: 'succeeded' }),
    list: async () => [
      account({
        latest_probe: requests.length ? probe({ state: 'succeeded' }) : null,
      }),
    ],
  });
  await c.refresh();
  c.select(ids.account);
  await c.requestProbe();
  assert.equal(c.state().uncertain, true);
  await c.requestProbe();
  await c.poll();
  assert.deepEqual(requests, [ids.request, ids.request]);
});
test('double click saves once and clears secret values after success', async () => {
  let finish!: (value: ReturnType<typeof account>) => void,
    saves = 0;
  const { controller: c } = setup({
    save: async () => {
      saves++;
      return await new Promise((resolve) => {
        finish = resolve;
      });
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.edit({ login: 'me@example.com', app_password: 'password' });
  const first = c.save();
  await c.save();
  assert.equal(saves, 1);
  finish(account({ version: 2 }));
  await first;
  assert.equal(c.state().form?.login, '');
  assert.equal(c.state().form?.app_password, '');
});
test('stale account responses cannot replace another account private state', async () => {
  let finish!: (value: ReturnType<typeof account>) => void;
  const { controller: c } = setup({
    list: async () => [account(), account({ id: ids.other })],
    save: async () =>
      await new Promise((resolve) => {
        finish = resolve;
      }),
  });
  await c.refresh();
  c.select(ids.account);
  c.edit({ login: 'me@example.com', app_password: 'password' });
  const pending = c.save();
  c.select(ids.other);
  finish(account({ version: 2 }));
  await pending;
  assert.equal(c.state().selected, ids.other);
  assert.equal(c.state().form?.login, '');
});
test('403/401 erase all private state, notify parent, and prevent subsequent reads', async () => {
  for (const code of ['access_denied', 'authentication_required'] as const) {
    let calls = 0;
    const f = setup({
      list: async () => {
        calls++;
        if (calls > 1) throw new ApiError(code);
        return [account()];
      },
    });
    await f.controller.refresh();
    f.controller.select(ids.account);
    f.controller.edit({ login: 'secret' });
    await f.controller.refresh();
    assert.equal(f.controller.state().status, 'denied');
    assert.deepEqual(f.controller.state().accounts, []);
    assert.equal(f.controller.state().form, null);
    assert.equal(f.denied(), 1);
    await f.controller.refresh();
    assert.equal(calls, 2);
  }
});
test('disconnect requires explicit confirmation for exact account version', async () => {
  let calls = 0;
  const { controller: c } = setup({
    disconnect: async () => {
      calls++;
      return account({ state: 'disconnected', version: 2 });
    },
  });
  await c.refresh();
  c.select(ids.account);
  await c.disconnect();
  assert.equal(calls, 0);
  c.confirmDisconnect(true);
  await c.disconnect();
  assert.equal(calls, 1);
});

test('only a confirmed disconnected account can be removed and is cleared from selection', async () => {
  const writes: [string, number][] = [];
  const { controller: c } = setup({
    list: async () => [
      account({ state: 'disconnected', version: 3 }),
      account({ id: ids.other, state: 'ready' }),
    ],
    remove: async (id: string, version: number) => {
      writes.push([id, version]);
    },
  });
  await c.refresh();
  c.select(ids.other);
  c.confirmRemoval(true);
  await c.remove();
  c.select(ids.account);
  await c.remove();
  assert.deepEqual(writes, []);

  c.confirmRemoval(true);
  await c.remove();
  assert.deepEqual(writes, [[ids.account, 3]]);
  assert.deepEqual(
    c.state().accounts.map((row) => row.id),
    [ids.other],
  );
  assert.equal(c.state().selected, null);
  assert.equal(c.state().form, null);
});

test('unknown account removal can be retried for the same confirmed version', async () => {
  const writes: [string, number][] = [];
  const { controller: c } = setup({
    list: async () => [account({ state: 'disconnected', version: 4 })],
    remove: async (id: string, version: number) => {
      writes.push([id, version]);
      if (writes.length === 1) throw new ApiError('dependency_unavailable');
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.confirmRemoval(true);
  await c.remove();
  assert.equal(c.state().error, 'dependency_unavailable');
  assert.equal(c.state().accounts.length, 1);
  await c.remove();
  assert.deepEqual(writes, [
    [ids.account, 4],
    [ids.account, 4],
  ]);
  assert.equal(c.state().accounts.length, 0);
});

test('closing an unknown removal reconciles an account that is already gone', async () => {
  let stored = true;
  const { controller: c } = setup({
    list: async () =>
      stored ? [account({ state: 'disconnected', version: 4 })] : [],
    remove: async () => {
      stored = false;
      throw new ApiError('dependency_unavailable');
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.confirmRemoval(true);
  await c.remove();
  await c.confirmRemoval(false);
  assert.deepEqual(c.state().accounts, []);
  assert.equal(c.state().selected, null);
  assert.equal(c.state().form, null);
});

test('a failed reconciliation keeps the same-version removal retry available', async () => {
  const writes: number[] = [];
  const { controller: c } = setup({
    list: async () => {
      if (writes.length) throw new ApiError('dependency_unavailable');
      return [account({ state: 'disconnected', version: 4 })];
    },
    remove: async (_id, version) => {
      writes.push(version);
      if (writes.length === 1) throw new ApiError('dependency_unavailable');
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.confirmRemoval(true);
  await c.remove();
  await c.confirmRemoval(false);
  await c.remove();
  assert.deepEqual(writes, [4, 4]);
  assert.deepEqual(c.state().accounts, []);
});

test('a version conflict requires refreshing and confirming the current account again', async () => {
  const writes: number[] = [];
  let version = 5;
  const { controller: c } = setup({
    list: async () => [account({ state: 'disconnected', version })],
    remove: async (_id: string, expected: number) => {
      writes.push(expected);
      if (expected < version) throw new ApiError('conflict');
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.confirmRemoval(true);
  version++;
  await c.remove();
  assert.equal(c.state().error, 'conflict');
  await c.remove();
  assert.deepEqual(writes, [5]);
  await c.refresh();
  await c.remove();
  assert.deepEqual(writes, [5]);
  c.confirmRemoval(true);
  await c.remove();
  assert.deepEqual(writes, [5, 6]);
});
test('new account retry retains browser ID and baseline zero; validation rejects spaces in app password', async () => {
  const inputs: string[] = [];
  const { controller: c } = setup({
    save: async (id) => {
      inputs.push(id);
      throw new ApiError('conflict');
    },
  });
  await c.refresh();
  c.newAccount();
  c.edit({ label: '追加', login: 'me@example.com', app_password: 'bad pass' });
  await c.save();
  assert.equal(inputs.length, 0);
  c.edit({ app_password: 'password' });
  await c.save();
  await c.save();
  assert.deepEqual(inputs, [ids.request, ids.request]);
  assert.equal(c.state().form?.baseline, 0);
  c.dispose();
  assert.equal(c.state().form, null);
});

test('switching accounts retains uncertain acceptance identity; terminal follow-up gets a fresh UUID', async () => {
  let sequence = 0,
    fail = true;
  const requests: string[] = [];
  const api: MailAPI = {
    ...setup().api,
    list: async () => [account(), account({ id: ids.other })],
    requestProbe: async (_id, input) => {
      requests.push(input.request_id);
      if (fail) {
        fail = false;
        throw new ApiError('dependency_unavailable');
      }
      return probe({ state: 'succeeded' });
    },
  };
  const c = createMailController(
    api,
    async () => 's',
    () => {},
    () => {},
    () => `30000000-0000-4000-8000-${String(++sequence).padStart(12, '0')}`,
  );
  await c.refresh();
  c.select(ids.account);
  await c.requestProbe();
  c.select(ids.other);
  c.select(ids.account);
  assert.equal(c.state().uncertain, true);
  await c.requestProbe();
  await c.requestProbe();
  assert.equal(requests[0], requests[1]);
  assert.notEqual(requests[1], requests[2]);
});
test('refreshing a newer account version invalidates previous disconnect confirmation', async () => {
  let version = 1,
    calls = 0;
  const { controller: c } = setup({
    list: async () => [account({ version })],
    disconnect: async () => {
      calls++;
      return account();
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.confirmDisconnect(true);
  version = 2;
  await c.refresh();
  await c.disconnect();
  assert.equal(calls, 0);
});

test('folder save retains original edit revision and permits empty selection', async () => {
  let version = 1;
  const writes: { version: number; ids: string[] }[] = [];
  const folder = {
    id: ids.folder,
    name: '受信箱',
    delimiter: '/',
    selectable: true,
    available: true,
    selected: true,
  };
  const { controller: c } = setup({
    list: async () => [account({ version, state: 'ready', folders: [folder] })],
    saveFolders: async (_id, version, ids) => {
      writes.push({ version, ids });
      return account({
        state: 'ready',
        version: 3,
        folders: [{ ...folder, selected: false }],
      });
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.toggleFolder(ids.folder, false);
  version = 2;
  await c.refresh();
  await c.saveFolders();
  assert.deepEqual(writes, [{ version: 1, ids: [] }]);
  assert.equal(c.state().form?.baseline, 3);
  assert.equal(c.state().form?.foldersDirty, false);
});
test('clicking the current account preserves dirty input', async () => {
  const { controller: c } = setup();
  await c.refresh();
  c.select(ids.account);
  c.edit({ login: 'me@example.com' });
  c.select(ids.account);
  assert.equal(c.state().form?.login, 'me@example.com');
  assert.equal(c.state().form?.credentialsDirty, true);
});

test('polling never interrupts an in-flight manual refresh with a pending probe', async () => {
  let reads = 0,
    polls = 0;
  let signal!: AbortSignal;
  let finish!: (accounts: ReturnType<typeof account>[]) => void;
  const terminal = probe({ state: 'succeeded' });
  const { controller: c } = setup({
    list: async (_token, currentSignal) => {
      if (++reads === 1) return [account({ latest_probe: probe() })];
      signal = currentSignal!;
      return await new Promise((resolve) => {
        finish = resolve;
      });
    },
    probe: async () => {
      polls++;
      return probe({ state: 'running' });
    },
  });
  await c.refresh();
  c.select(ids.account);
  c.edit({ label: '編集中', login: 'me@example.com' });
  const refreshing = c.refresh();
  await c.poll();
  assert.equal(signal.aborted, false);
  assert.equal(polls, 0);
  finish([account({ version: 2, state: 'ready', latest_probe: terminal })]);
  await refreshing;
  assert.equal(c.state().status, 'ready');
  assert.equal(c.state().accounts[0].latest_probe?.state, 'succeeded');
  assert.equal(c.state().form?.label, '編集中');
  assert.equal(c.state().form?.baseline, 1);
  c.confirmDisconnect(true);
  await c.disconnect();
  assert.equal(c.state().accounts[0].state, 'disconnected');
});

for (const terminalState of ['succeeded', 'failed'] as const) {
  test(`uncertain replay returning ${terminalState} refreshes account metadata and preserves edits`, async () => {
    let reads = 0;
    let finish!: (accounts: ReturnType<typeof account>[]) => void;
    let started!: () => void;
    const metadataStarted = new Promise<void>((resolve) => {
      started = resolve;
    });
    const requests: string[] = [];
    const terminal = probe({
      state: terminalState,
      error_code: terminalState === 'failed' ? 'authentication_failed' : '',
    });
    const folder = {
      id: ids.folder,
      name: '受信箱',
      delimiter: '/',
      selectable: true,
      available: true,
      selected: false,
    };
    const { controller: c } = setup({
      list: async () => {
        if (++reads === 1) return [account()];
        started();
        return await new Promise((resolve) => {
          finish = resolve;
        });
      },
      requestProbe: async (_id, input) => {
        requests.push(input.request_id);
        if (requests.length === 1) throw new ApiError('dependency_unavailable');
        return terminal;
      },
    });
    await c.refresh();
    c.select(ids.account);
    await c.requestProbe();
    assert.equal(c.state().uncertain, true);
    const replay = c.requestProbe();
    await Promise.race([metadataStarted, replay]);
    assert.equal(reads, 2);
    c.edit({ login: 'edited@example.com', app_password: 'newpassword' });
    finish([
      account({
        version: 2,
        state: terminalState === 'succeeded' ? 'ready' : 'needs_reauth',
        folders: terminalState === 'succeeded' ? [folder] : [],
        last_error: terminal.error_code,
        latest_probe: terminal,
      }),
    ]);
    await replay;
    assert.deepEqual(requests, [ids.request, ids.request]);
    assert.equal(c.state().uncertain, false);
    assert.equal(c.state().status, 'ready');
    assert.equal(
      c.state().accounts[0].state,
      terminalState === 'succeeded' ? 'ready' : 'needs_reauth',
    );
    assert.equal(
      c.state().accounts[0].folders.length,
      terminalState === 'succeeded' ? 1 : 0,
    );
    assert.equal(c.state().form?.login, 'edited@example.com');
    assert.equal(c.state().form?.app_password, 'newpassword');
    assert.equal(c.state().form?.baseline, 1);
  });
}

test('authorization loss while refreshing terminal probe metadata clears private state', async () => {
  for (const code of ['authentication_required', 'access_denied'] as const) {
    let reads = 0;
    const f = setup({
      list: async () => {
        if (++reads > 1) throw new ApiError(code);
        return [account()];
      },
      requestProbe: async () => probe({ state: 'succeeded' }),
    });
    await f.controller.refresh();
    f.controller.select(ids.account);
    await f.controller.requestProbe();
    assert.equal(f.controller.state().status, 'denied');
    assert.deepEqual(f.controller.state().accounts, []);
    assert.equal(f.controller.state().form, null);
    assert.equal(f.denied(), 1);
  }
});
