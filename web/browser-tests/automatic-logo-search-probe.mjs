import assert from 'node:assert/strict';

export async function runAutomaticLogoSearchProbe({
  visit,
  js,
  wait,
  input,
  click,
  layout,
}) {
  for (const width of [1280, 390]) {
    await visit('automatic-logo-search', width);
    const checkbox = `Array.from(document.querySelectorAll('label')).find(e=>e.textContent.includes('サービス名からロゴ候補を自動検索する'))?.querySelector('input[type="checkbox"]')`;
    const service = `Array.from(document.querySelectorAll('label')).find(e=>e.textContent.trim().startsWith('サービス名'))?.querySelector('input:not([type="checkbox"])')`;
    const searchRequests = `window.browserTest.requests.filter(r=>r.url.endsWith('/v1/service-logos/search'))`;
    await wait(`${checkbox} && ${service}`);
    await wait(
      `window.browserTest.requests.some(r=>r.method==='GET'&&r.url.endsWith('/v1/service-logos/preferences'))`,
    );
    assert.equal(await js(`return ${checkbox}.checked`), false);
    await input(service, 'Unknown Service');
    await new Promise((resolve) => setTimeout(resolve, 800));
    assert.equal(
      await js(`return ${searchRequests}.length`),
      0,
      'Default-off must not search',
    );

    await click(checkbox);
    await wait(`${checkbox}.checked`);
    await wait(
      `window.browserTest.requests.some(r=>r.method==='PUT'&&r.url.endsWith('/v1/service-logos/preferences')&&r.body.automatic_search===true)`,
    );
    await js(
      `${service}.dispatchEvent(new CompositionEvent('compositionstart',{bubbles:true}));`,
    );
    await input(service, 'Unknown Service Two');
    await new Promise((resolve) => setTimeout(resolve, 800));
    assert.equal(
      await js(`return ${searchRequests}.length`),
      0,
      'IME composition must not trigger search',
    );
    await js(
      `${service}.dispatchEvent(new CompositionEvent('compositionend',{bubbles:true}));`,
    );
    await wait(
      `${searchRequests}.some(r=>r.body?.automatic===true&&r.body?.name==='Unknown Service Two')`,
    );
    await wait(`document.querySelector('input[name="logo-domain-candidate"]')`);
    assert.equal(
      await js(
        `return Array.from(document.querySelectorAll('label')).find(e=>e.textContent.includes('公式サイトのドメイン'))?.querySelector('input')?.value`,
      ),
      '',
    );
    await click(
      `document.querySelector('input[name="logo-domain-candidate"]')`,
    );
    assert.equal(
      await js(
        `return Array.from(document.querySelectorAll('label')).find(e=>e.textContent.includes('公式サイトのドメイン'))?.querySelector('input')?.value`,
      ),
      'unknown-service.com',
    );
    await input(
      `Array.from(document.querySelectorAll('label')).find(e=>e.textContent.includes('公式サイトのドメイン'))?.querySelector('input')`,
      '',
    );

    await click(checkbox);
    await wait(
      `window.browserTest.requests.some(r=>r.method==='PUT'&&r.url.endsWith('/v1/service-logos/preferences')&&r.body.automatic_search===false)`,
    );
    await input(service, 'Manual Service Search');
    await new Promise((resolve) => setTimeout(resolve, 800));
    assert.equal(
      await js(
        `return ${searchRequests}.filter(r=>r.body?.name==='Manual Service Search').length`,
      ),
      0,
      'Opt-out must stop automatic searches',
    );
    await click(
      `Array.from(document.querySelectorAll('button')).find(e=>e.textContent.includes('Logo.devでロゴを探す'))`,
    );
    await wait(
      `${searchRequests}.some(r=>r.body?.name==='Manual Service Search'&&r.body?.automatic!==true)`,
    );
    await layout();
  }
  return {
    scenarios: [
      'automatic-logo-search-consent',
      'automatic-logo-search-mobile',
    ],
    status: 'pass',
  };
}
