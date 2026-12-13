import assert from 'node:assert/strict';

const remoteLogoID = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa';
const missingLogoID = 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb';
const bundledLogoID = 'cccccccc-cccc-4ccc-8ccc-cccccccccccc';
const noDomainLogoID = 'dddddddd-dddd-4ddd-8ddd-dddddddddddd';

export async function runSubscriptionLogoProbe({
  api,
  session,
  visit,
  js,
  wait,
  layout,
  screenshot,
}) {
  for (const width of [1280, 390]) {
    await api('POST', session + '/goog/cdp/execute', {
      cmd: 'Emulation.setDeviceMetricsOverride',
      params: { width, height: 1100, deviceScaleFactor: 1, mobile: false },
    });
    await visit('subscription-logos', width);
    await wait(
      'document.querySelectorAll(".table-SubscriptionListPanel tbody tr").length===4',
    );
    const row = (name) =>
      `Array.from(document.querySelectorAll('.table-SubscriptionListPanel tbody tr')).find(row => row.innerText.includes(${JSON.stringify(name)}))`;
    const remoteImage = `${row('Synthetic Remote Logo')}?.querySelector('.brand-icon img')`;
    await wait(`${remoteImage}?.complete && ${remoteImage}.naturalWidth > 0`);
    await wait(
      'window.browserTest.requests.filter(r => r.url.endsWith("/logo")).length === 2',
    );

    const remoteImageDetails = await js(
      `return {src:${remoteImage}.src,width:${remoteImage}.naturalWidth}`,
    );
    assert.equal(remoteImageDetails.src.startsWith('blob:'), true);
    assert.equal(remoteImageDetails.width, 1);

    const missingLogoRow = row('Synthetic Missing Logo');
    assert.equal(
      await js(
        `return !!${missingLogoRow}.querySelector('.brand-icon svg') && !${missingLogoRow}.querySelector('.brand-icon img')`,
      ),
      true,
    );
    const noDomainRow = row('Synthetic No Logo Domain');
    assert.equal(
      await js(
        `return !!${noDomainRow}.querySelector('.brand-icon svg') && !${noDomainRow}.querySelector('.brand-icon img')`,
      ),
      true,
    );
    const bundledImage = `${row('ADDress')}?.querySelector('.brand-icon img')`;
    assert.equal(
      await js(
        `return ${bundledImage}?.src.endsWith('/brand/services/address.png')`,
      ),
      true,
    );
    const logoRequests = await js(
      'return window.browserTest.requests.filter(r => r.url.endsWith("/logo")).map(r => r.url).sort()',
    );
    assert.deepEqual(logoRequests, [
      `/synthetic/v1/subscriptions/${remoteLogoID}/logo`,
      `/synthetic/v1/subscriptions/${missingLogoID}/logo`,
    ]);
    assert.equal(
      logoRequests.some((url) => url.includes(bundledLogoID)),
      false,
    );
    assert.equal(
      logoRequests.some((url) => url.includes(noDomainLogoID)),
      false,
    );
    await layout();
    if (width === 1280) await screenshot('subscription-logos-desktop');
    else await screenshot('subscription-logos-mobile');
  }
  return {
    scenarios: ['subscription-logo-png', 'subscription-logo-fallback'],
    status: 'pass',
  };
}
