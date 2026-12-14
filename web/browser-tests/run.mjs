import assert from 'node:assert/strict';
import { runPushProbe } from './push-probe.mjs';
import { runPushInvitationProbe } from './push-invitation-probe.mjs';
import { runSubscriptionsLayoutProbe } from './subscriptions-layout-probe.mjs';
import { runSubscriptionLogoProbe } from './subscription-logo-probe.mjs';
import { runAutomaticLogoSearchProbe } from './automatic-logo-search-probe.mjs';
import { mkdir, writeFile } from 'node:fs/promises';
import {
  runTelemetryProbe,
  runPageTelemetryProbe,
} from './telemetry-probe.mjs';

const out = '/artifacts';
await mkdir(out, { recursive: true });
async function api(method, path, body) {
  const response = await fetch('http://browser:4444' + path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(40000),
  });
  const { value } = await response.json();
  if (!response.ok || value?.error) throw Error(JSON.stringify(value));
  return value;
}
let session;
let scenario = 'startup';
const results = [];
const js = (script) =>
  api('POST', session + '/execute/sync', { script, args: [] });
async function screenshot(name) {
  await writeFile(
    out + '/' + name + '.png',
    Buffer.from(await api('GET', session + '/screenshot'), 'base64'),
  );
}
async function wait(expression) {
  for (let i = 0; i < 150; i++) {
    if (await js('return ' + expression)) return;
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw Error(
    'Timeout: ' +
      expression +
      '\n' +
      (await js('return document.body.innerText')),
  );
}
async function click(expression) {
  const element = await js('return ' + expression);
  assert.ok(element, 'Missing control: ' + expression);
  await api(
    'POST',
    session +
      '/element/' +
      element['element-6066-11e4-a52e-4f735466cecf'] +
      '/click',
    {},
  );
}
async function closeMobileMenu() {
  // The full-screen shade's center sits underneath the open sidebar. Wait for
  // its transition, then hit-test and click the exposed shade using WebDriver.
  await wait(
    'document.querySelector("#workspace-sidebar").getBoundingClientRect().left===0',
  );
  const point = await js(`
    const shade=document.querySelector('button[aria-label="メニューを閉じる"]');
    const sidebar=document.querySelector('#workspace-sidebar');
    const bounds=shade.getBoundingClientRect(), panel=sidebar.getBoundingClientRect();
    const left=Math.max(0,bounds.left,panel.right), right=Math.min(innerWidth,bounds.right);
    const x=Math.floor((left+right)/2);
    const y=Math.floor((Math.max(0,bounds.top)+Math.min(innerHeight,bounds.bottom))/2);
    return {x,y,exposedWidth:right-left,hitShade:document.elementFromPoint(x,y)===shade};
  `);
  assert.ok(
    point.exposedWidth > 0,
    'Mobile sidebar must leave an exposed shade',
  );
  assert.equal(
    point.hitShade,
    true,
    'Close-menu click point must hit the exposed shade',
  );
  await api('POST', session + '/actions', {
    actions: [
      {
        type: 'pointer',
        id: 'sidebar-shade-pointer',
        parameters: { pointerType: 'mouse' },
        actions: [
          {
            type: 'pointerMove',
            origin: 'viewport',
            duration: 0,
            x: point.x,
            y: point.y,
          },
          { type: 'pointerDown', button: 0 },
          { type: 'pointerUp', button: 0 },
        ],
      },
    ],
  });
  await wait(
    `document.querySelector('button[aria-label="メニューを開く"]').getAttribute('aria-expanded')==='false' && document.querySelector('button[aria-label="メニューを閉じる"]')===null && document.activeElement===document.querySelector('button[aria-label="メニューを開く"]')`,
  );
  await wait(
    `document.querySelector('#workspace-sidebar').inert && document.querySelector('#workspace-sidebar').getBoundingClientRect().right<=0`,
  );
}
const button = (label) =>
  `Array.from(document.querySelectorAll('button')).find(e=>e.textContent.trim()===${JSON.stringify(label)})`;
async function input(expression, value, event = 'input') {
  await js(
    `const e=${expression};e.value=${JSON.stringify(value)};e.dispatchEvent(new Event('${event}',{bubbles:true}));`,
  );
}
const field = (label, type = 'input') =>
  `Array.from(document.querySelectorAll('label')).find(e=>e.textContent.includes(${JSON.stringify(label)})).querySelector('${type}')`;
const subscriptionConfirmation = `Array.from(document.querySelectorAll('label')).find(e=>e.textContent.includes('内容を確認しました'))?.querySelector('input[type="checkbox"]')`;
async function visit(mode, width) {
  scenario = `${width}-${mode}`;
  await api('POST', session + '/url', {
    url: `http://fixture:5199/browser-tests/index.html?mode=${mode}`,
  });
  await wait(
    'window.browserTest!==undefined && document.querySelector("main,dialog")!==null',
  );
}
async function apiTokenProbe(width) {
  const open = button('トークンを発行');
  const submit = 'document.querySelector("dialog[open] button[type=submit]")';
  const dialog = 'document.querySelector("dialog[open]")';
  const secretInput = `${dialog}?.querySelector('input[readonly],textarea[readonly]')`;
  const secretSelector = `document.querySelector('input[readonly],textarea[readonly]')`;
  const methods = 'return window.browserTest.requests.map(r=>r.method)';
  const start = async (mode) => {
    await visit(mode, width);
    assert.equal(
      await js('return document.querySelector("h1")?.textContent'),
      'API トークン',
    );
    await wait(`${open} && !${open}.disabled`);
    await click(open);
    await wait(`${dialog} !== null`);
    assert.equal(await js(`return ${submit}.disabled`), true);
    await input(field('トークン名'), ' 家計ダッシュボード ');
    await click(submit);
  };

  await start('api-tokens');
  await wait(`${secretInput}?.value.startsWith('cycrio_pat_')`);
  assert.equal(await js('return location.href.includes("cycrio_pat_")'), false);
  assert.equal(
    await js(
      'return JSON.stringify([localStorage,sessionStorage]).includes("cycrio_pat_")',
    ),
    false,
  );
  await click(button('コピー'));
  await wait('document.body.innerText.includes("コピーしました")');
  await layout();
  await click(button('完了'));
  await wait(`${dialog} === null && ${secretSelector} === null`);
  await wait('document.body.innerText.includes("家計ダッシュボード")');
  await click(button('失効する'));
  await wait(`${dialog}?.innerText.includes('家計ダッシュボード')`);
  await click(button('キャンセル'));
  await wait(`${dialog} === null`);
  assert.deepEqual(await js(methods), ['GET', 'POST']);
  await click(button('失効する'));
  await click('document.querySelector("dialog[open] button[type=submit]")');
  await wait('document.body.innerText.includes("有効なトークンはありません")');
  assert.deepEqual(await js(methods), ['GET', 'POST', 'DELETE']);

  await start('api-tokens-uncertain');
  await wait('document.body.innerText.includes("発行結果を確認できません")');
  assert.equal(await js(`return ${open}.disabled`), true);
  assert.deepEqual(await js(methods), ['GET', 'POST']);
  await click(button('一覧を再取得'));
  await wait(
    'document.querySelector("table")?.innerText.includes("家計ダッシュボード")',
  );
  assert.deepEqual(await js(methods), ['GET', 'POST', 'GET']);
  assert.equal(await js(`return ${secretSelector} === null`), true);

  await start('api-tokens');
  await wait(`${secretInput}?.value.startsWith('cycrio_pat_')`);
  await js('window.browserTest.switchAPITokenOwner()');
  await wait(`${dialog} === null && ${secretSelector} === null`);
  await wait('document.body.innerText.includes("有効なトークンはありません")');

  await start('api-tokens-late');
  await wait('typeof window.browserTest.releaseAPIToken === "function"');
  await js('window.browserTest.switchAPITokenOwner()');
  await wait('document.body.innerText.includes("有効なトークンはありません")');
  await js('window.browserTest.releaseAPIToken()');
  assert.equal(await js(`return ${secretSelector} === null`), true);
  assert.deepEqual(await js(methods), ['GET', 'POST', 'GET']);
  assert.deepEqual(await js('return window.browserTest.errors'), []);
  await layout();
  return { width, scenarios: ['api-tokens'], status: 'pass' };
}
async function candidateAttachProbe(width) {
  await visit('candidate-attach', width);
  const dialog = 'document.querySelector("dialog[open]")';
  const confirmation = `${dialog}.querySelector('section.attach input[type="checkbox"]')`;
  async function attachSelected() {
    await click(button('既存のサブスクに紐付ける'));
    const radio = `${dialog}?.querySelector('input[type="radio"]')`;
    await wait(`${radio} != null`);
    await click(radio);
    await click(confirmation);
    await click(button('確認したサブスクへ紐付ける'));
    await wait(`${dialog} === null`);
  }
  await wait(`${button('確認する')} != null`);
  await click(button('確認する'));
  await wait(
    `${dialog}?.innerText.includes('確認待ち 3 件のうち 3 件を選択中')`,
  );
  assert.equal(
    await js(
      `return ${dialog}.querySelectorAll('table.related-list tbody input[type="checkbox"]:checked').length`,
    ),
    3,
  );
  const sameContract = `Array.from(${dialog}.querySelectorAll('label')).find(label => label.innerText.includes('選択したメールは同じ契約'))?.querySelector('input')`;
  await wait(`${sameContract} != null`);
  await click(sameContract);
  await click(button('新規サブスクに登録'));
  await wait(
    `${dialog}?.innerText.includes('選択した候補 3 件') && ${dialog}.innerText.includes('契約種別')`,
  );
  await layout();
  await click(`${dialog}.querySelector('button[aria-label="閉じる"]')`);
  await wait(`${dialog} === null`);
  await click(button('確認する'));
  await wait(
    `${dialog}?.innerText.includes('確認待ち 3 件のうち 3 件を選択中')`,
  );
  assert.equal(
    await js(
      `return ${dialog}.querySelectorAll('table.related-list tbody input[type="checkbox"]:checked').length`,
    ),
    3,
  );
  await layout();
  const relatedComparison = `Array.from(${dialog}.querySelectorAll('summary')).find(summary => summary.innerText.includes('関連メールを比較・選択'))`;
  await click(relatedComparison);
  const thirdRelatedSource = `${dialog}.querySelectorAll('table.related-list tbody input[type="checkbox"]')[2]`;
  await click(thirdRelatedSource);
  await wait(
    `${dialog}?.innerText.includes('未選択の 1 件は確認一覧に残ります')`,
  );
  const narrowedGroupConfirmation = `Array.from(${dialog}.querySelectorAll('label')).find(label => label.innerText.includes('選択したメールは同じ契約'))?.querySelector('input')`;
  await click(narrowedGroupConfirmation);
  await attachSelected();
  await wait('document.body.innerText.includes("確認待ち 1 件")');
  await click(button('確認する'));
  await wait(`${button('既存のサブスクに紐付ける')} != null`);
  await attachSelected();
  await wait('document.body.innerText.includes("確認待ちの候補はありません")');
  assert.deepEqual(
    await js(
      'return window.browserTest.requests.filter(r => r.method === "POST").map(r => 1 + (r.body.additional_sources?.length ?? 0))',
    ),
    [2, 1],
  );
  await layout();
  return { width, scenario: 'candidate-attach', status: 'pass' };
}
async function layout() {
  assert.equal(
    await js('return document.documentElement.scrollWidth>innerWidth'),
    false,
    scenario + ': page overflow',
  );
  assert.equal(
    await js(
      'const d=document.querySelector("dialog[open]");return !!d&&d.scrollWidth>d.clientWidth',
    ),
    false,
    scenario + ': modal overflow',
  );
  assert.deepEqual(
    await js('return window.browserTest.errors'),
    [],
    scenario + ': fake API contract failed',
  );
}
async function saved() {
  await wait(
    'window.browserTest.saved!==null || window.browserTest.errors.length>0',
  );
  await layout();
  assert.ok(
    await js('return window.browserTest.saved'),
    scenario + ': save callback missing',
  );
}
async function openMailHistory() {
  await click('document.querySelector(\'a[href="/analysis?tab=attention"]\')');
  await wait(
    'document.querySelector(\'a[href="/analysis?tab=history"]\')!==null',
  );
  await click('document.querySelector(\'a[href="/analysis?tab=history"]\')');
  await wait("document.querySelector('.account-choice')!==null");
  await click("document.querySelector('.account-choice')");
  await wait("document.body.innerText.includes('取り込み 1 回')");
}
try {
  session =
    '/session/' +
    (
      await api('POST', '/session', {
        capabilities: {
          alwaysMatch: {
            browserName: 'chrome',
            'goog:chromeOptions': {
              args: [
                '--headless=new',
                '--no-sandbox',
                '--disable-dev-shm-usage',
                '--unsafely-treat-insecure-origin-as-secure=http://fixture:5199',
              ],
            },
            'goog:loggingPrefs': { browser: 'ALL' },
          },
        },
      })
    ).sessionId;
  results.push(
    await runPushInvitationProbe({
      api,
      session,
      visit,
      js,
      wait,
      click,
      layout,
      screenshot,
    }),
    await runPushProbe({
      api,
      session,
      visit,
      js,
      wait,
      click,
      layout,
      screenshot,
    }),
  );
  if (!process.env.PUSH_ONLY) {
    for (const width of [1280, 390, 320]) {
      await api('POST', session + '/goog/cdp/execute', {
        cmd: 'Emulation.setDeviceMetricsOverride',
        params: { width, height: 1100, deviceScaleFactor: 1, mobile: false },
      });
      results.push(await apiTokenProbe(width));
      results.push(await candidateAttachProbe(width));
    }
    results.push(
      await runSubscriptionLogoProbe({
        api,
        session,
        visit,
        js,
        wait,
        layout,
        screenshot,
      }),
    );
    results.push(
      await runAutomaticLogoSearchProbe({
        visit,
        js,
        wait,
        input,
        click,
        layout,
      }),
    );
    results.push(
      await runSubscriptionsLayoutProbe(
        api,
        session,
        visit,
        js,
        wait,
        layout,
        click,
        screenshot,
      ),
    );
  }
  for (const width of process.env.PUSH_ONLY ? [] : [1280, 390, 320]) {
    await api('POST', session + '/goog/cdp/execute', {
      cmd: 'Emulation.setDeviceMetricsOverride',
      params: { width, height: 1100, deviceScaleFactor: 1, mobile: false },
    });
    await visit('gmail-eligibility', width);
    const eligibilitySave = button('Gmail の適格性を保存');
    await wait(`${eligibilitySave} !== undefined`);
    assert.equal(await js(`return ${eligibilitySave}.disabled`), true);
    assert.deepEqual(
      await js('return window.browserTest.requests.map(r=>r.method)'),
      ['GET'],
    );
    await input(field('TypeSafe の組織 ID'), 'synthetic-org');
    await input(field('確認の有効期限（日本時間）'), '2035-06-15T09:00');
    await input(field('TypeSafe の確認根拠 ID'), 'ref/primary');
    await input(field('OpenRouter の確認根拠 ID'), 'ref/secondary');
    await click(field('TypeSafe の組織で ZDR が有効'));
    assert.equal(await js(`return ${eligibilitySave}.disabled`), true);
    await click(field('OpenRouter の固定配信先で ZDR'));
    await click(eligibilitySave);
    await wait(
      "document.body.innerText.includes('Gmail の送信先の適格性を保存しました')",
    );
    await layout();
    if (width !== 320)
      await screenshot(
        `gmail-eligibility-${width === 390 ? 'mobile' : 'desktop'}`,
      );
    await click(button('Gmail の適格性確認を取り消す'));
    await wait(
      "document.body.innerText.includes('Gmail の適格性確認を取り消しました')",
    );
    await layout();
    await visit('mail-permission-refresh', width);
    const primaryCheck = field('一次判定の保持・学習利用条件を確認しました');
    const secondaryCheck = field('二次処理の配信先と保持条件を確認しました');
    const refreshPermission = button('配信先情報を無料で更新');
    await wait(`${secondaryCheck} !== null`);
    assert.equal(await js(`return ${secondaryCheck}.disabled`), true);
    assert.equal(
      await js(
        `return ${secondaryCheck}.closest('article').contains(${refreshPermission})`,
      ),
      true,
      'The free update must be next to the blocked confirmation',
    );
    await click(field('本文全体の送信を許可する'));
    await click(primaryCheck);
    await click(refreshPermission);
    await wait(
      "document.body.innerText.includes('配信先情報を更新できませんでした')",
    );
    assert.equal(await js(`return ${secondaryCheck}.disabled`), true);
    await click(refreshPermission);
    await wait(`!${secondaryCheck}.disabled`);
    assert.equal(await js(`return ${primaryCheck}.checked`), true);
    assert.equal(await js(`return ${secondaryCheck}.checked`), false);
    await click(secondaryCheck);
    await click(button('確認した条件で本文送信を許可'));
    await wait(
      "document.body.innerText.includes('確認した条件で送信許可を保存しました')",
    );
    await layout();
    results.push({
      width,
      scenario: 'mail-permission-refresh',
      status: 'pass',
    });
    await visit('mail-frankly', width);
    await wait(button('＋ メールを接続') + '!==undefined');
    await click(button('＋ メールを接続'));
    await wait("document.querySelector('#mail-provider')!==null");
    await input(
      "document.querySelector('#mail-provider')",
      'franklymail',
      'change',
    );
    await wait(
      "document.body.innerText.includes('https://jmap.franklymail.com/jmap/session')",
    );
    await wait(
      `Array.from(document.querySelectorAll('img[src="/brand/services/franklymail.png"]')).some(image => image.complete && image.naturalWidth > 0)`,
    );
    assert.equal(
      await js(
        "return document.querySelector('#mail-host')===null && document.querySelector('#mail-port')===null",
      ),
      true,
    );
    assert.equal(
      await js("return document.querySelector('#mail-login').type"),
      'email',
    );
    assert.equal(
      await js("return document.querySelector('#mail-password').type"),
      'password',
    );
    assert.equal(
      await js(
        'return document.querySelector(\'a[href="https://franklymail.com/guides/jmap"]\')!==null',
      ),
      true,
    );
    await layout();
    await screenshot(`mail-frankly-${width}`);
    await input("document.querySelector('#mail-label')", '合成FranklyMail');
    await input(
      "document.querySelector('#mail-login')",
      'synthetic@example.com',
    );
    await input(
      "document.querySelector('#mail-password')",
      'synthetic-app-password',
    );
    await click(button('接続情報を保存'));
    await wait("window.browserTest.requests.some(r=>r.method==='PUT')");
    assert.deepEqual(
      await js(
        "return window.browserTest.requests.find(r=>r.method==='PUT').body",
      ),
      {
        expected_version: 0,
        label: '合成FranklyMail',
        login: 'synthetic@example.com',
        app_password: 'synthetic-app-password',
        provider: 'franklymail',
      },
    );
    await wait("document.body.innerText.includes('接続情報を保存しました')");
    assert.equal(
      await js(
        "return document.body.innerText.includes('synthetic-app-password')",
      ),
      false,
    );
    await click(button('接続情報を編集'));
    await wait("document.querySelector('#mail-password')!==null");
    assert.equal(
      await js("return document.querySelector('#mail-password').value"),
      '',
    );
    assert.equal(
      await js("return document.querySelector('#mail-login').value"),
      '',
    );
    assert.equal(
      await js("return document.querySelector('#mail-provider').disabled"),
      true,
    );
    await layout();
    results.push({ scenario: `${width}-mail-frankly`, status: 'pass' });
    scenario = `${width}-mail-removal`;
    assert.equal(
      await js(`return ${button('接続設定を削除')} === undefined`),
      true,
    );
    await click("document.querySelector('.mail-disconnect summary')");
    await click(button('連携を解除する'));
    await click(button('確認した連携を解除する'));
    await wait("document.body.innerText.includes('連携を解除しました')");
    await click(button('接続設定を削除'));
    await wait("document.querySelectorAll('dialog[open]').length === 2");
    await layout();
    assert.equal(
      await js(
        "const dialog=Array.from(document.querySelectorAll('dialog[open]')).at(-1); return dialog.scrollWidth>dialog.clientWidth",
      ),
      false,
    );
    await screenshot(`mail-removal-${width}`);
    await click(
      "Array.from(document.querySelectorAll('dialog[open]')).at(-1).querySelector('[aria-label=閉じる]')",
    );
    assert.equal(
      await js(
        "return window.browserTest.requests.some(r=>r.method==='DELETE')",
      ),
      false,
    );
    if (width === 320) {
      await click(
        'document.querySelector(\'dialog[open] [aria-label="閉じる"]\')',
      );
      await openMailHistory();
      await wait(
        'document.querySelector(\'a[href^="/settings/mail"]\')!==null',
      );
      await js(
        "window.browserTest.deferMailHistory = true; window.dispatchEvent(new Event('focus'))",
      );
      await wait("typeof window.browserTest.releaseMailHistory === 'function'");
      await click(button('処理済みメールを再解析'));
      const reanalysisConsent = field(
        'メール全文の再送信と全件の再解析による再課金に同意します',
      );
      await wait(`${reanalysisConsent}.disabled === false`);
      await click(reanalysisConsent);
      await click(button('同意して処理済みメールを再解析'));
      await wait(button('同じリクエストで受付を確認') + '!==undefined');
      await js(`
        const id = new URLSearchParams(location.search).get('account_id');
        void fetch('/synthetic/v1/mail/accounts/' + id, {
          method: 'DELETE',
          headers: { Authorization: 'Bearer synthetic', 'Content-Type': 'application/json' },
          body: JSON.stringify({ expected_version: 2, confirmed: true }),
        });
      `);
      await wait("window.browserTest.requests.some(r=>r.method==='DELETE')");
      await js('window.browserTest.releaseMailHistory()');
      await click(button('同じリクエストで受付を確認'));
      await wait(
        'document.querySelector(\'a[href^="/settings/mail"]\')===null',
      );
      await wait("document.body.innerText.includes('取り込み 1 回')");
      const accountReads =
        "window.browserTest.requests.filter(r=>r.url==='/synthetic/v1/mail/accounts/history').length";
      const previousReads = await js(`return ${accountReads}`);
      await click(button('更新'));
      await wait(`${accountReads} > ${previousReads}`);
    } else {
      await click(button('接続設定を削除'));
      await click(button('確認して削除する'));
      await wait(button('同じ削除操作を再試行') + '!==undefined');
      if (width === 390) {
        await click(button('接続一覧を確認して閉じる'));
      } else {
        await click(button('同じ削除操作を再試行'));
        await wait(
          "document.body.innerText.includes('接続設定を削除しました')",
        );
      }
      await wait("document.body.innerText.includes('登録済み 0 件')");
      assert.equal(
        await js('return document.querySelector("dialog[open]")'),
        null,
      );
      assert.deepEqual(
        await js(
          "return window.browserTest.requests.filter(r=>r.method==='DELETE').map(r=>r.body)",
        ),
        Array.from({ length: width === 390 ? 1 : 2 }, () => ({
          expected_version: 2,
          confirmed: true,
        })),
      );
      await openMailHistory();
    }
    assert.equal(
      await js(
        "return document.body.innerText.includes('次回確認（日本時間）')",
      ),
      false,
    );
    assert.equal(
      await js(
        'return document.querySelector(\'time[datetime="2026-10-25T00:01:00Z"]\') !== null',
      ),
      true,
    );
    assert.equal(
      await js('return document.querySelector(\'a[href^="/settings/mail"]\')'),
      null,
    );
    assert.equal(
      await js(`return ${button('取り込み設定')} === undefined`),
      true,
    );
    assert.equal(await js(`return ${button('再試行')} === undefined`), true);
    await click(button('詳細'));
    await wait("document.body.innerText.includes('取り込みの詳細')");
    await layout();
    await click(
      'document.querySelector(\'dialog[open] a[href*="tab=attention"]\')',
    );
    await wait(
      "document.querySelector('select option:checked')?.textContent.includes('合成FranklyMail')",
    );
    await wait(
      "window.browserTest.requests.some(r=>r.url.startsWith('/synthetic/v1/subscriptions/candidates?') && r.url.includes('account_id='))",
    );
    await wait("document.body.innerText.includes('履歴に残った合成サービス')");
    results.push({ scenario, status: 'pass' });
    await visit('healthchecks', width);
    if (width === 1280) {
      results.push(await runTelemetryProbe(api, session));
      // The SDK caches window.fetch at module evaluation. Reload to give the
      // next transport probe its own module realm and interception boundary.
      await visit('healthchecks', width);
      results.push(await runPageTelemetryProbe(api, session));
    }
    const healthchecksService =
      "Array.from(document.querySelectorAll('button.service-row')).find(e=>e.textContent.includes('Healthchecks.io'))";
    await wait(`${healthchecksService}!==undefined`);
    await click(healthchecksService);
    await wait("document.querySelector('#secret-healthchecks')!==null");
    await layout();
    await screenshot(`healthchecks-${width}`);
    await input(
      "document.querySelector('#secret-healthchecks')",
      'https://hc-ping.com/11111111-1111-4111-8111-111111111111',
    );
    await click(button('保存して監視を開始'));
    await wait(
      "document.body.innerText.includes('監視用Ping URLを保存しました。')",
    );
    assert.equal(
      await js("return document.querySelector('#secret-healthchecks').value"),
      '',
    );
    assert.equal(
      await js("return document.querySelector('#secret-healthchecks').type"),
      'password',
    );
    assert.equal(
      await js(
        "return window.browserTest.requests.filter(r=>r.method==='PUT').length",
      ),
      1,
    );
    await click(button('Healthchecks.io を無効化する'));
    assert.equal(
      await js(
        "return window.browserTest.requests.filter(r=>r.method==='DELETE').length",
      ),
      0,
    );
    await click(button('無効化を確定する'));
    await wait(
      "document.body.innerText.includes('監視通知の送信を停止しました。')",
    );
    assert.equal(
      await js(
        "return window.browserTest.requests.filter(r=>r.method==='DELETE').length",
      ),
      1,
    );
    await layout();
    results.push({ width, scenario: 'healthchecks', status: 'pass' });
    await visit('posthog', width);
    const posthogService =
      "Array.from(document.querySelectorAll('button.service-row')).find(e=>e.textContent.includes('PostHog'))";
    await wait(`${posthogService}!==undefined`);
    await click(posthogService);
    await wait("document.querySelector('#project-token-posthog')!==null");
    await layout();
    await screenshot(`posthog-${width}`);
    await input(
      "document.querySelector('#project-token-posthog')",
      'phc_synthetic_browser_token',
    );
    await input(
      "document.querySelector('#host-posthog')",
      'https://eu.i.posthog.com',
      'change',
    );
    await click(button('設定を登録する'));
    await wait(
      "document.body.innerText.includes('エラー追跡設定を保存しました。')",
    );
    assert.equal(
      await js("return document.querySelector('#project-token-posthog').value"),
      '',
    );
    assert.equal(
      await js("return document.querySelector('#project-token-posthog').type"),
      'password',
    );
    await click(button('PostHog を無効化する'));
    await click(button('無効化を確定する'));
    await wait(
      "document.body.innerText.includes('エラー追跡を無効化しました。')",
    );
    await layout();
    results.push({ width, scenario: 'posthog', status: 'pass' });
    for (const mode of ['scheduled-review', 'scheduled-uncertain']) {
      await visit(mode, width);
      await wait(`${button('効力日に予約する')}!==undefined`);
      await click(button('効力日に予約する'));
      await wait(
        `${button('選択した変更を予約')}!==undefined && document.body.innerText.includes('2040-12-01')`,
      );
      assert.equal(
        await js(`return ${button('選択した変更を予約')}.disabled`),
        true,
      );
      await click(field('通常継続料金', 'input'));
      assert.equal(
        await js(
          `return ${field('選択した変更と元の抽出情報を確認しました', 'input')}.disabled`,
        ),
        true,
      );
      assert.equal(
        await js(`return ${button('選択した変更を予約')}.disabled`),
        true,
        'Date approval is separately required',
      );
      assert.equal(
        await js(
          `return window.browserTest.requests.filter(r=>r.method==='POST'&&r.url.endsWith('/scheduled-changes')).length`,
        ),
        0,
      );
      await click(field('効力日 2040-12-01', 'input'));
      await wait(
        `!${field('選択した変更と元の抽出情報を確認しました', 'input')}.disabled`,
      );
      await click(field('選択した変更と元の抽出情報を確認しました', 'input'));
      await layout();
      await screenshot(`${mode}-${width}`);
      await click(button('選択した変更を予約'));
      if (mode === 'scheduled-uncertain') {
        await wait(`${button('同じ要求で予約を確認')}!==undefined`);
        await layout();
        await click(button('同じ要求で予約を確認'));
      }
      await wait('document.querySelector("[data-scheduled-saved]")!==null');
      assert.equal(
        await js('return window.browserTest.saved.amount'),
        '9',
        'Reservation must leave current contract unchanged',
      );
      await layout();
    }
    await visit('scheduled-list', width);
    await wait('document.querySelector("details summary")!==null');
    await click('document.querySelector("details summary")');
    await wait(`${button('予約を取り消す')}.getClientRects().length>0`);
    await layout();
    await screenshot(`scheduled-list-${width}`);
    await click(button('予約を取り消す'));
    await wait('document.querySelector("dialog[open]")!==null');
    assert.equal(
      await js(
        `return window.browserTest.requests.filter(r=>r.url.endsWith('/cancel')).length`,
      ),
      0,
    );
    await layout();
    await click(button('この予約を取り消す'));
    await wait(
      'document.querySelector("dialog[open]")===null && document.body.innerText.includes("取消済み")',
    );
    await layout();
    results.push({
      width,
      cases: ['scheduled-review', 'scheduled-uncertain', 'scheduled-list'],
      status: 'pass',
    });
    await visit('import-activity', width);
    await wait('document.querySelectorAll(".last-activity time").length===3');
    assert.deepEqual(
      await js(
        'return Array.from(document.querySelectorAll(".last-activity time"), e=>e.textContent)',
      ),
      ['2026/11/03 23:59:58', '2026/11/04 00:00:01', '2026/11/04 01:00:01'],
    );
    assert.ok(
      await js(
        'return document.querySelector(".last-activity").textContent.includes("追加 0 通")&&document.querySelector(".last-activity").textContent.includes("新しく追加されたメールはありません")',
      ),
    );
    assert.ok(
      await js(
        'return document.querySelector(".last-activity").textContent.includes("未解析")&&document.querySelector(".last-activity").textContent.includes("再解析")',
      ),
    );
    await layout();
    await screenshot(`import-activity-${width}`);
    results.push({ scenario: `import-activity-${width}`, passed: true });
    await visit('price-research', width);
    await wait(
      'document.querySelector("#research-model").options.length===122',
    );
    assert.equal(
      await js(
        'return document.querySelector("#research-model").selectedOptions[0].textContent.includes("model-120")',
      ),
      true,
    );
    assert.equal(
      await js(
        `return document.querySelectorAll('[aria-label="料金調査モデルのページ"]').length`,
      ),
      0,
    );
    assert.match(
      await js('return document.body.innerText'),
      /121 件 \/ 121 件/,
    );
    assert.match(await js('return document.body.innerText'), /19 件 \/ 2 件/);
    assert.equal(
      await js(`return ${button('選んだ提供元の公式価格を更新')}.disabled`),
      false,
      'manual research stays available with automatic research disabled',
    );
    await input('document.querySelector("#research-search")', 'model-120');
    await click(button('調査モデルを検索'));
    await wait('document.querySelector("#research-model").options.length===2');
    assert.equal(
      await js(
        'return document.querySelector("#research-model").selectedOptions[0].textContent.includes("model-120")',
      ),
      true,
    );
    await layout();
    await screenshot(`${width}-price-research`);
    assert.equal(
      await js(
        'return window.browserTest.requests.some(r=>r.url.endsWith("/trace"))',
      ),
      false,
    );
    await click(button('呼び出し履歴を取得'));
    await wait(
      'document.querySelector("#research-trace-call")?.options.length===3',
    );
    assert.equal(
      await js(
        'return window.browserTest.requests.some(r=>r.url.endsWith("/trace"))',
      ),
      false,
      'metadata must not fetch decrypted documents',
    );
    assert.equal(
      await js(
        'return document.querySelector("#research-trace-call").options[2].disabled',
      ),
      true,
      'legacy trace is unavailable',
    );
    await click(button('選択した送信・応答を表示'));
    await wait(
      'document.querySelector("dialog[open]")?.textContent.includes("synthetic-response")',
    );
    assert.equal(
      await js(
        'return window.browserTest.requests.some(r=>r.url.endsWith("/trace"))',
      ),
      true,
    );
    assert.equal(
      await js(
        'return document.querySelectorAll("dialog[open] script,dialog[open] img").length',
      ),
      0,
      'provider markup must remain escaped text',
    );
    assert.match(
      await js('return document.querySelector("dialog[open]").textContent'),
      /<script>synthetic-response<\/script>/,
    );
    assert.match(
      await js('return document.querySelector("dialog[open]").textContent'),
      /synthetic-prompt/,
    );
    assert.match(
      await js('return document.querySelector("dialog[open]").textContent'),
      /公式基準/,
    );
    assert.match(
      await js('return document.querySelector("dialog[open]").textContent'),
      /検証理由/,
    );
    if (width === 390) {
      await api('POST', session + '/goog/cdp/execute', {
        cmd: 'Emulation.setDeviceMetricsOverride',
        params: { width, height: 844, deviceScaleFactor: 1, mobile: false },
      });
    }
    await layout();
    if (width !== 320)
      await screenshot(
        `research-trace-${width === 390 ? 'mobile' : 'desktop'}`,
      );
    await click(
      'document.querySelector(\'dialog[open] button[aria-label="閉じる"]\')',
    );
    await wait('document.querySelector("dialog[open]")===null');
    assert.equal(
      await js(
        'return document.body.textContent.includes("synthetic-response")',
      ),
      false,
      'close purges decrypted document from DOM',
    );
    if (width === 390)
      await api('POST', session + '/goog/cdp/execute', {
        cmd: 'Emulation.setDeviceMetricsOverride',
        params: { width, height: 1100, deviceScaleFactor: 1, mobile: false },
      });
    await visit('integration-profile', width);
    await wait(
      `${button('本人へのテスト')} && !${button('本人へのテスト')}.disabled`,
    );
    await click(button('本人へのテスト'));
    await wait(
      'document.body.innerText.includes("本人の確認済みメールが同期待ちです")',
    );
    assert.equal(
      await js(`return ${button('テストメールを1通送信')}.disabled`),
      true,
    );
    await click(button('本人の確認済みメールを同期'));
    await wait('document.body.innerText.includes("本人メールの最終同期")');
    assert.equal(
      await js(
        'return window.browserTest.requests.filter(r=>r.url.endsWith("/test")).length',
      ),
      0,
      'Synchronizing a verified address must not send mail',
    );
    assert.equal(
      await js(
        'return document.body.innerText.includes("本人の確認済みメールが同期待ちです")',
      ),
      false,
    );
    await layout();
    await screenshot(`integration-profile-ready-${width}`);
    await click('document.querySelector(".confirmation input")');
    await click(button('テストメールを1通送信'));
    await wait('window.browserTest.requests.some(r=>r.url.endsWith("/test"))');
    assert.deepEqual(
      await js(
        'return window.browserTest.requests.filter(r=>r.method==="POST").map(r=>r.url)',
      ),
      [
        '/synthetic/v1/admin/integrations/profile/sync',
        '/synthetic/v1/admin/integrations/test',
      ],
    );
    await wait(`${button('送信履歴')} && !${button('送信履歴')}.disabled`);
    await click(button('送信履歴'));
    await wait('document.querySelector(".history li")!==null');
    assert.equal(
      await js(
        'return document.querySelector(".history li").textContent.includes("送信受付済み")',
      ),
      true,
    );
    assert.equal(
      await js('return document.querySelectorAll(".history li").length'),
      1,
    );
    assert.equal(
      await js(
        'return document.body.innerText.includes("送信記録はありません")',
      ),
      false,
    );
    await screenshot(`integration-profile-history-${width}`);
    await layout();
    for (const mode of ['erasure', 'erasure-uncertain']) {
      await visit(mode, width);
      assert.equal(
        await js(
          'return document.body.innerText.includes("Clerkのユーザーも削除") && document.body.innerText.includes("失敗した場合は自動で再試行") && document.body.innerText.includes("Google・Microsoftのアカウント自体は削除しません")',
        ),
        true,
        'Withdrawal must explain Clerk deletion and retries without promising Google or Microsoft account deletion',
      );
      await click(button('退会の確認へ'));
      await wait('document.querySelector("dialog[open]")!==null');
      await input(field('確認のため'), '退会する ');
      await click('document.querySelector("dialog input[type=checkbox]")');
      assert.equal(
        await js(`return ${button('退会してデータを削除')}.disabled`),
        true,
        'Wrong confirmation must block withdrawal',
      );
      assert.equal(await js('return window.browserTest.requests.length'), 0);
      await input(field('確認のため'), '退会する');
      await layout();
      await screenshot(`${mode}-confirmation-${width}`);
      await click(button('退会してデータを削除'));
      if (mode === 'erasure-uncertain') {
        await wait('document.body.innerText.includes("再送せず")');
        await click(button('退会の受付状況を確認'));
        await wait(`!${button('退会の受付状況を確認')}.disabled`);
        assert.equal(await js('return !!window.browserTest.signedOut'), false);
        await click(button('退会の受付状況を確認'));
      }
      await wait('window.browserTest.signedOut===true');
      assert.equal(
        await js('return document.querySelector("dialog")===null'),
        true,
        'Private account state must unmount',
      );
      assert.deepEqual(
        await js('return window.browserTest.requests.map(r=>r.method)'),
        mode === 'erasure-uncertain' ? ['POST', 'GET', 'GET'] : ['POST'],
      );
      await layout();
      await screenshot(`${mode}-${width}`);
    }
    await visit('anonymous-costs', width);
    await wait(
      'document.body.innerText.includes("匿名化した退会済み利用者の原価")',
    );
    assert.ok(
      await js(
        'return document.body.innerText.includes("利用者別・メール接続別・呼出し履歴には含めません")',
      ),
    );
    await layout();
    await screenshot(`anonymous-costs-${width}`);
    for (const mode of ['budget', 'budget-conflict', 'budget-uncertain']) {
      await visit(mode, width);
      await wait(
        `${button('ユーザー・メール別')} && !${button('ユーザー・メール別')}.disabled`,
      );
      await click(button('ユーザー・メール別'));
      await wait(
        'Array.from(document.querySelectorAll("button")).some(e=>e.textContent.trim()==="この利用者を表示")',
      );
      await click(button('この利用者を表示'));
      await wait('document.querySelector("#ai-budget-limit")!==null');
      await wait(`!${button('ユーザー・メール別')}.disabled`);
      assert.equal(
        await js(
          'return window.browserTest.requests.filter(r=>r.method==="GET"&&r.url.includes("/budgets/")).length',
        ),
        1,
        'Updating the usage report must not reload the same owner budget',
      );
      await input('document.querySelector("#ai-budget-limit")', '0');
      assert.equal(
        await js(`return ${button('月額上限を保存')}.disabled`),
        true,
      );
      await click('document.querySelector(".confirmation input")');
      await click(button('月額上限を保存'));
      if (mode === 'budget-conflict') {
        await wait('document.body.innerText.includes("元の基準")');
        assert.equal(
          await js('return document.querySelector("#ai-budget-limit").value'),
          '0',
        );
      } else {
        await wait(
          'document.body.innerText.includes("月額上限を保存しました")',
        );
        await wait('document.body.innerText.includes("新しい解析を停止")');
      }
      assert.equal(
        await js(
          'return window.browserTest.requests.filter(r=>r.method==="PUT"&&r.url.includes("/budgets/")).length',
        ),
        1,
      );
      if (mode === 'budget-uncertain')
        assert.deepEqual(
          await js(
            'const requests=window.browserTest.requests.filter(r=>r.url.includes("/budgets/"));const saved=requests.findIndex(r=>r.method==="PUT");return requests.slice(saved).map(r=>r.method)',
          ),
          ['PUT', 'GET'],
          'An uncertain save must read the stored result after its only PUT',
        );
      await layout();
      await screenshot(`${mode}-${width}`);
    }
    for (const mode of ['register', 'edit']) {
      await visit(mode, width);
      await wait('document.querySelector("form input")!==null');
      if (mode === 'register') await input(field('サービス名'), 'Example Mail');
      await input(field('周期の単位', 'select'), 'year', 'change');
      await input(field('請求周期の回数'), '');
      assert.equal(
        await js('return ' + field('請求周期の回数') + '.value'),
        '',
        'Cycle count should remain optional',
      );
      await click(subscriptionConfirmation);
      const submit = button(mode === 'edit' ? '変更を保存' : 'サブスクを登録');
      await wait(submit + '.disabled===false');
      await click(submit);
      await saved();
      assert.equal(
        await js('return window.browserTest.saved.interval_count'),
        1,
      );
      assert.equal(
        await js('return window.browserTest.saved.interval_unit'),
        'year',
      );
    }
    for (const mode of ['partial-amount', 'partial-currency', 'transaction']) {
      await visit(mode, width);
      const amount = field('通常継続料金');
      await wait('document.querySelector("select[aria-label=通貨]")!==null');
      assert.equal(
        await js('return ' + amount + '.value'),
        mode === 'partial-amount' ? '9' : '',
      );
      assert.equal(
        await js(
          'return document.querySelector("select[aria-label=通貨]").value',
        ),
        mode === 'partial-currency' ? 'USD' : '',
      );
      assert.equal(
        await js(
          'return document.querySelector("button[type=submit]").disabled',
        ),
        true,
      );
      if (mode === 'transaction') {
        await click(subscriptionConfirmation);
        await click(button('抽出された請求額を使う'));
        await wait(amount + '.value==="9"');
        assert.equal(
          await js('return ' + subscriptionConfirmation + '.checked'),
          false,
          'Applying transaction amount must reset confirmation',
        );
      } else if (mode === 'partial-amount') {
        assert.ok(
          await js(
            'return document.body.textContent.includes("通貨を選択してください")',
          ),
        );
        await input(
          'document.querySelector("select[aria-label=通貨]")',
          'USD',
          'change',
        );
      } else await input(amount, '9');
      await click(subscriptionConfirmation);
      await click(button('サブスクを登録'));
      await saved();
    }
    await visit('name', width);
    await wait('document.querySelector("dialog input")!==null');
    await input('document.querySelector("dialog input")', '仕事用のメール');
    await click(button('保存'));
    await saved();
    assert.equal(
      await js('return document.querySelector("[data-title]").textContent'),
      '仕事用のメール',
    );
    assert.equal(
      await js('return window.browserTest.saved.service'),
      'Example Mail',
    );
    await click(button('名前を再変更'));
    await wait('document.querySelector("dialog input")!==null');
    await js('window.browserTest.saved=null');
    await input('document.querySelector("dialog input")', '');
    await click(button('保存'));
    await saved();
    assert.equal(
      await js('return document.querySelector("[data-title]").textContent'),
      'Example Mail',
    );
    assert.equal(
      await js('return window.browserTest.saved.service'),
      'Example Mail',
    );

    await visit('attach', width);
    await wait('document.querySelector("input[type=radio]")!==null');
    assert.equal(
      await js(
        'return document.querySelector("input[type=checkbox]").disabled',
      ),
      true,
    );
    await click(button('次へ'));
    await wait(
      'window.browserTest.requests.some(r=>r.url.includes("offset=20"))',
    );
    await input('document.querySelector("input[type=search]")', 'Example');
    await click(button('検索'));
    await wait(
      'window.browserTest.requests.some(r=>r.url.includes("q=Example")&&r.url.includes("offset=0"))',
    );
    await wait('document.querySelector("input[type=radio]")!==null');
    await click('document.querySelector("input[type=radio]")');
    await wait(
      'document.querySelector("input[type=checkbox]").disabled===false',
    );
    assert.equal(
      await js('return ' + button('確認したサブスクへ紐付ける') + '.disabled'),
      true,
    );
    const metrics = await js(
      'const r=document.querySelector("input[type=radio]"),c=document.querySelector("input[type=checkbox]"),a=c.getBoundingClientRect(),b=c.nextElementSibling.getBoundingClientRect();return {radio:r.getBoundingClientRect().width,direction:getComputedStyle(c.closest("label")).flexDirection,aligned:a.right<=b.left&&Math.abs(a.top-b.top)<8}',
    );
    assert.equal(metrics.radio, 20, 'Radio should keep its 20px width');
    assert.equal(metrics.direction, 'row');
    assert.ok(
      metrics.aligned,
      'Confirmation text should align beside checkbox',
    );
    await layout();
    await click('document.querySelector("input[type=checkbox]")');
    await click(button('確認したサブスクへ紐付ける'));
    await saved();
    assert.equal(
      await js(
        'return window.browserTest.requests.filter(r=>r.method==="POST").length',
      ),
      1,
    );

    await visit('status', width);
    await wait('document.querySelectorAll(".source-state").length===2');
    if (width < 700) {
      await click(
        'document.querySelector("button[aria-label=メニューを開く]")',
      );
      await wait(
        'document.querySelector("button[aria-label=メニューを開く]").getAttribute("aria-expanded")==="true"',
      );
    }
    assert.equal(
      await js(
        'return document.querySelectorAll(".source-state.error").length',
      ),
      1,
    );
    assert.equal(
      await js(
        'return document.querySelectorAll(".source-state.ready").length',
      ),
      1,
    );
    const colors = await js(
      'return ["error","ready"].map(c=>getComputedStyle(document.querySelector(".source-state."+c)).backgroundColor)',
    );
    assert.deepEqual(
      colors,
      ['rgb(255, 146, 155)', 'rgb(108, 209, 164)'],
      'Stopped must be red and waiting must be green',
    );
    if (width < 700) await closeMobileMenu();
    assert.equal(
      await js(
        'return Array.from(document.querySelectorAll("dt")).filter(e=>e.textContent==="最終実行開始").length',
      ),
      2,
    );
    assert.equal(
      await js(
        'return document.querySelectorAll(".automation-activity time").length',
      ),
      5,
    );
    const activity = await js(
      'return Array.from(document.querySelectorAll(".automation-activity")).map(e=>Array.from(e.querySelectorAll("time")).map(t=>({at:t.dateTime,text:t.textContent})))',
    );
    for (const times of activity) {
      assert.deepEqual(times.slice(0, 2), [
        { at: '2026-11-01T12:00:00.000Z', text: '2026/11/01 21:00' },
        { at: '2026-11-01T12:05:00.000Z', text: '2026/11/01 21:05' },
      ]);
    }
    assert.equal(
      activity[0].length,
      2,
      'Stopped import must omit its stale next-check timestamp',
    );
    assert.equal(
      activity[1].length,
      3,
      'Waiting import must show its next-check timestamp',
    );
    assert.ok(
      await js(
        'return document.body.textContent.includes("停止中（予定なし）")',
      ),
    );
    await layout();
    for (const mode of [
      'change',
      'change-conflict',
      'change-uncertain',
      'change-source-conflict',
    ]) {
      await visit(mode, width);
      await wait('document.querySelector("input[type=radio]")!==null');
      await click('document.querySelector("input[type=radio]")');
      await click(button('契約の変更を確認'));
      await wait(
        'document.querySelectorAll(".change-review input[type=checkbox]").length===4',
      );
      const boxes =
        'document.querySelectorAll(".change-review input[type=checkbox]")';
      assert.equal(
        await js(`return Array.from(${boxes}).some(e=>e.checked)`),
        false,
      );
      await click(boxes + '[0]');
      await click(boxes + '[3]');
      await click(boxes + '[1]');
      assert.equal(
        await js(`return ${boxes}[3].checked`),
        false,
        'Changing selected fields must reset confirmation',
      );
      await click(boxes + '[1]');
      await click(boxes + '[3]');
      await layout();
      await click(button('選択した変更を反映'));
      if (mode === 'change-source-conflict') {
        await wait(button('一覧に戻って最新の抽出結果を確認') + '!==undefined');
        await click(button('最新の差分を確認し直す'));
        await wait(
          'window.browserTest.requests.filter(r=>r.url.endsWith("change-preview")).length===2 && Array.from(document.querySelectorAll("button")).some(e=>e.textContent.trim()==="一覧に戻って最新の抽出結果を確認")',
        );
        await click(button('一覧に戻って最新の抽出結果を確認'));
        assert.equal(await js('return window.browserTest.back'), true);
        await layout();
        continue;
      }
      if (mode === 'change-conflict') {
        await wait(button('最新の差分を確認し直す') + '!==undefined');
        assert.equal(
          await js(`return Array.from(${boxes}).some(e=>e.checked)`),
          false,
        );
        await click(button('最新の差分を確認し直す'));
        await wait(
          'window.browserTest.requests.filter(r=>r.url.endsWith("change-preview")).length===2 && document.querySelectorAll(".change-review input[type=checkbox]").length===4',
        );
        assert.equal(
          await js(`return Array.from(${boxes}).some(e=>e.checked)`),
          false,
        );
        await click(boxes + '[0]');
        await click(boxes + '[3]');
        await click(button('選択した変更を反映'));
      } else if (mode === 'change-uncertain') {
        await wait(button('同じ要求で変更を確認') + '!==undefined');
        assert.equal(
          await js(`return Array.from(${boxes}).every(e=>e.disabled)`),
          true,
        );
        assert.equal(
          await js(
            'return document.querySelector("input[type=radio]").disabled',
          ),
          true,
        );
        await click(button('同じ要求で変更を確認'));
      }
      await saved();
      assert.deepEqual(
        await js(
          'const s=window.browserTest.saved;return [s.amount,s.currency,s.interval_unit,s.interval_count,s.next_billing_date]',
        ),
        ['19', 'USD', 'month', 1, '2027-11-01'],
      );
      await wait('document.querySelector(".change-history details")!==null');
      await click('document.querySelector(".change-history summary")');
      assert.ok(
        await js(
          'return document.querySelector(".change-history").textContent.includes("変更前")&&document.querySelector(".change-history").textContent.includes("変更後")',
        ),
      );
      assert.equal(
        await js(
          'return document.querySelector(".change-history [data-label=変更後]").textContent',
        ),
        '19',
      );
      await layout();
    }
    await visit('lifecycle-create', width);
    await wait('document.querySelector("form input")!==null');
    await input(field('サービス名'), 'Example Mail');
    assert.equal(
      await js('return ' + field('自動更新（任意）', 'select') + '.value'),
      '',
    );
    await input(field('自動更新（任意）', 'select'), 'on', 'change');
    assert.equal(
      await js('return ' + field('自動更新（任意）', 'select') + '.value'),
      'on',
    );
    await input(field('自動更新（任意）', 'select'), '', 'change');
    await input(field('自動更新（任意）', 'select'), 'off', 'change');
    await input(field('無料期間終了日'), '2028-02-29');
    await input(field('利用終了日'), '2028-03-01');
    assert.equal(
      await js('return ' + field('通常継続料金') + '.value'),
      '',
      'Trial must not invent a recurring charge',
    );
    await click(subscriptionConfirmation);
    await click(button('サブスクを登録'));
    await saved();

    await visit('lifecycle-raw-edit', width);
    await wait('document.querySelector("input[type=date]")!==null');
    assert.equal(
      await js('return ' + field('次回請求日（任意）') + '.value'),
      '2027-11-01',
    );
    await input(field('プラン（任意）'), '仕事用');
    await click('document.querySelector("input[type=checkbox]")');
    await click(button('変更を保存'));
    await saved();
    await js('window.browserTest.saved=null');
    await input(field('次回請求日（任意）'), '');
    await click('document.querySelector("input[type=checkbox]")');
    await click(button('変更を保存'));
    await saved();

    await visit('change-lifecycle', width);
    await wait('document.querySelector("input[type=radio]")!==null');
    await click('document.querySelector("input[type=radio]")');
    await click(button('契約の変更を確認'));
    await wait(
      'document.querySelectorAll(".change-review input[type=checkbox]").length===5',
    );
    await click(
      'document.querySelectorAll(".change-review input[type=checkbox]")[0]',
    );
    await click(
      'document.querySelectorAll(".change-review input[type=checkbox]")[4]',
    );
    await click(button('選択した変更を反映'));
    await saved();
    assert.equal(await js('return window.browserTest.saved.auto_renew'), false);
    assert.equal(await js('return window.browserTest.saved.status'), 'active');
    await wait('document.querySelector(".change-history summary")!==null');
    await click('document.querySelector(".change-history summary")');
    assert.equal(
      await js(
        'return document.querySelector(".change-history [data-label=変更後]").textContent',
      ),
      '停止',
    );
    await layout();

    await visit('lifecycle-labels', width);
    await wait('document.body.textContent.includes("自動更新停止")');
    assert.ok(
      await js(
        'return document.body.textContent.includes("利用終了予定 2040-03-01")&&document.body.textContent.includes("利用終了 2020-03-01")&&document.body.textContent.includes("利用中")',
      ),
    );
    await layout();
    await visit('lifecycle-report', width);
    await wait(
      'document.body.textContent.includes("集計できる登録料金がありません")',
    );
    assert.ok(
      await js('return document.body.textContent.includes("利用終了 1")'),
    );
    await layout();
    for (const mode of [
      'notifications',
      'notifications-uncertain',
      'notifications-stale',
    ]) {
      await visit(mode, width);
      const bell =
        'Array.from(document.querySelectorAll("button")).find(e=>e.getAttribute("aria-label")?.startsWith("通知を開く"))';
      await wait(bell + '.getAttribute("aria-label").includes("未読2件")');
      await click(bell);
      await wait(
        'document.querySelector("dialog[open]")?.textContent.includes("値上げ候補")',
      );
      assert.equal(
        await js(
          'return document.querySelector("section[aria-label=本人の通知一覧] select").value',
        ),
        'unread',
      );
      await input(
        'document.querySelector("section[aria-label=本人の通知一覧] select")',
        'all',
        'change',
      );
      await wait(
        'document.querySelector("dialog[open]")?.textContent.includes("全 24 件")',
      );
      assert.ok(
        await js(
          'return document.querySelector("dialog[open]").textContent.includes("契約の一致は未確定")',
        ),
      );
      await layout();
      if (mode === 'notifications') {
        if (width < 700) {
          const geometry = await js(
            'const row=document.querySelector("dialog[open] tbody tr"),body=row.querySelector(".notification-body"),width=row.getBoundingClientRect().width;const fixed=body.getBoundingClientRect().width/width;let legacy;try{body.removeAttribute("data-primary");legacy=body.getBoundingClientRect().width/width;}finally{body.setAttribute("data-primary","");}return {fixed,legacy};',
          );
          assert.throws(
            () => assert.ok(geometry.legacy >= 0.75),
            { name: 'AssertionError' },
            'The regression must detect the old half-width fixture',
          );
          assert.ok(
            geometry.fixed >= 0.75,
            'Mobile notification text must use the full card width',
          );
        }
        await screenshot(`notifications-${width}`);
        await click(button('既読にする'));
        await wait(
          'document.querySelector("dialog[open]").textContent.includes("未読 1 件")',
        );
        await click(button('次へ'));
        await wait(
          'window.browserTest.requests.some(r=>r.url.includes("notifications?")&&r.url.includes("offset=20"))',
        );
        await wait(`${button('前へ')} && !${button('前へ')}.disabled`);
        await click(button('前へ'));
        await wait(
          'document.querySelector("dialog[open]").textContent.includes("値上げ候補")',
        );
        await click(button('通知状態を確認'));
        await wait(
          'document.querySelector("dialog[open]").textContent.includes("アプリ内に表示済み")',
        );
      }
      if (mode !== 'notifications-stale') {
        await click(button('通知設定'));
        await wait(
          'document.querySelector("section[aria-label=本人の通知設定] input[type=number]")!==null',
        );
        assert.equal(
          await js(
            'return Array.from(document.querySelectorAll("input[aria-label$=をメールで通知]")).every(e=>e.disabled)',
          ),
          true,
        );
        assert.equal(
          await js(
            'return document.querySelector("section[aria-label=本人の通知設定]").textContent.includes("メール通知は準備中")',
          ),
          mode !== 'notifications',
        );
        if (mode === 'notifications') {
          await click(
            'document.querySelector("input[aria-label=本人の検証済みメールへ通知を送る]")',
          );
          await click(
            'document.querySelector("input[aria-label=更新日をメールで通知]")',
          );
        }
        if (mode === 'notifications')
          await screenshot(`notification-settings-${width}`);
        await click(
          'document.querySelector("input[aria-label=更新日をアプリ内で通知]")',
        );
        await input(
          'document.querySelector("section[aria-label=本人の通知設定] input[type=number]")',
          '3',
        );
        await input(
          'document.querySelector("section[aria-label=本人の通知設定] select")',
          '21',
          'change',
        );
        await click(field('通知の種類とタイミングを確認しました'));
        await click(button('通知設定を保存'));
        if (mode === 'notifications-uncertain') {
          await wait(button('保存状況を再確認') + '!==undefined');
          assert.equal(
            await js(
              'return document.querySelector("dialog[open] button[aria-label=閉じる]").disabled',
            ),
            true,
          );
          await click(button('保存状況を再確認'));
          assert.equal(
            await js(
              'return window.browserTest.requests.filter(r=>r.method==="PUT").length',
            ),
            1,
          );
        }
        await wait(
          'document.querySelector("dialog[open]").textContent.includes("通知設定を保存しました")',
        );
        await click(button('通知一覧'));
        await wait(
          'document.querySelector("dialog[open]").textContent.includes("値上げ候補")',
        );
      }
      await click(
        'Array.from(document.querySelectorAll("dialog[open] a")).find(e=>e.textContent.trim()==="変更候補を確認")',
      );
      if (mode === 'notifications-stale') {
        await wait(
          'document.body.textContent.includes("候補は処理済みか更新されています")',
        );
        await click(button('確認一覧に戻る'));
      } else {
        await wait(
          'Array.from(document.querySelectorAll("dialog[open] button")).some(e=>e.textContent.trim()==="既存のサブスクに紐付ける")',
        );
        assert.equal(
          await js(
            'return window.browserTest.requests.filter(r=>r.url.includes("/subscription-candidates/")).length',
          ),
          1,
        );
        assert.equal(
          await js(
            'return window.browserTest.requests.some(r=>r.method==="POST"&&r.url.includes("/subscriptions"))',
          ),
          false,
        );
        await click(
          'document.querySelector("dialog[open] button[aria-label=閉じる]")',
        );
      }
      await wait(
        '!new URL(location.href).searchParams.has("result_id")&&!new URL(location.href).searchParams.has("event_index")',
      );
      await layout();
    }
    await visit('notifications-owner-change', width);
    await wait('typeof window.browserTest.releaseOldNotification==="function"');
    await js('window.browserTest.switchNotificationOwner()');
    const currentBell =
      'Array.from(document.querySelectorAll("button")).find(e=>e.getAttribute("aria-label")?.startsWith("通知を開く"))';
    await wait(currentBell + '.getAttribute("aria-label").includes("未読0件")');
    await js('window.browserTest.releaseOldNotification()');
    await click(currentBell);
    await wait(
      'document.querySelector("dialog[open]")?.textContent.includes("通知はありません")',
    );
    assert.equal(
      await js(
        'return document.body.textContent.includes("Old owner synthetic")',
      ),
      false,
    );
    assert.equal(
      await js(
        'return ' +
          currentBell +
          '.getAttribute("aria-label").includes("未読0件")',
      ),
      true,
    );
    await layout();
    const logs = await api('POST', session + '/log', { type: 'browser' });
    assert.deepEqual(
      logs.filter((entry) => ['SEVERE', 'WARNING'].includes(entry.level)),
      [],
    );
    results.push({
      width,
      cases: [
        'price-research',
        'research-trace',
        'integration-profile',
        'budget',
        'budget-conflict',
        'budget-uncertain',
        'register',
        'edit',
        'partial-amount',
        'partial-currency',
        'transaction',
        'name',
        'attach',
        'status',
        'change',
        'change-conflict',
        'change-uncertain',
        'change-source-conflict',
        'lifecycle-create',
        'lifecycle-raw-edit',
        'change-lifecycle',
        'lifecycle-labels',
        'lifecycle-report',
        'notifications',
        'notifications-uncertain',
        'notifications-stale',
        'notifications-owner-change',
      ],
      status: 'pass',
    });
  }
  console.log(JSON.stringify(results));
} catch (error) {
  if (session) {
    const capture = async (operation) => {
      try {
        return await operation();
      } catch (failure) {
        return { captureError: String(failure) };
      }
    };
    await capture(async () =>
      writeFile(
        out + '/failure.png',
        Buffer.from(await api('GET', session + '/screenshot'), 'base64'),
      ),
    );
    await writeFile(
      out + '/diagnostics.json',
      JSON.stringify(
        {
          scenario,
          error: String(error),
          text: await capture(() => js('return document.body.innerText')),
          trace: await capture(() => js('return window.browserTest')),
          logs: await capture(() =>
            api('POST', session + '/log', { type: 'browser' }),
          ),
        },
        null,
        2,
      ),
    ).catch(() => {});
  }
  throw error;
} finally {
  await writeFile(out + '/results.json', JSON.stringify(results, null, 2));
  if (session) await api('DELETE', session);
}
