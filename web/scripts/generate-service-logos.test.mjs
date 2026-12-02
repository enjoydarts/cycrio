import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';

test('can write the Go index and detects a stale index without replacing it', async (t) => {
  const directory = await mkdtemp(join(tmpdir(), 'cycrio-service-logos-'));
  t.after(() => rm(directory, { force: true, recursive: true }));
  const path = join(directory, 'index.json');
  execFileSync(process.execPath, [
    'scripts/generate-service-logos.mjs',
    '--write-go-index',
    path,
  ]);
  const source = await readFile(path, 'utf8');
  const index = JSON.parse(source);
  assert.equal(index.names.netflix, '/service-logos/netflix.svg');
  assert.equal(index.names.チャットgpt, '/brand/services/openai.ico');
  assert.equal(index.domains['last.fm'], '/service-logos/lastdotfm.svg');
  assert.doesNotMatch(source, /https?:\/\/|<svg|<path/);

  const check = (file) =>
    spawnSync(process.execPath, [
      'scripts/generate-service-logos.mjs',
      '--check-go-index',
      file,
    ]);
  const current = check(path);
  assert.equal(current.status, 0, current.stderr.toString());
  await writeFile(path, '{}');
  const stale = check(path);
  assert.notEqual(stale.status, 0);
  assert.match(stale.stderr.toString(), /make generate-service-logo-index/);
  assert.equal(await readFile(path, 'utf8'), '{}');
});

test('generates a broad local colored catalog and leaves unchanged output untouched', async () => {
  execFileSync(process.execPath, ['scripts/generate-service-logos.mjs']);
  const indexPath = 'src/lib/generated/service-logo-index.ts';
  const source = await readFile(indexPath, 'utf8');
  const index = JSON.parse(
    source
      .slice(source.indexOf(' = ') + 3)
      .trim()
      .replace(/;$/, ''),
  );
  assert.ok(Object.keys(index).length > 3000);
  assert.equal(index.spotify.slug, 'spotify');
  assert.equal(index.netflix.src, '/service-logos/netflix.svg');
  assert.equal(index.googleone.slug, 'googleone');
  assert.equal(index.gmail.src, '/brand/services/gmail.ico');
  assert.equal(index.snapchat.background, 'dark');
  assert.equal(index.spotify.background, undefined);
  assert.equal(index.amazonphotos.background, 'dark');
  assert.equal(index.amazonprime.background, 'dark');
  for (const ambiguous of ['c', 'backstage', 'graphite', 'spring']) {
    assert.equal(index[ambiguous], undefined);
  }
  assert.equal(index.csharp, undefined);
  assert.equal(index.cplusplus.slug, 'cplusplus');
  for (const slug of [
    'amazon',
    'adobe',
    'slack',
    'nintendo',
    'xbox',
    'hulu',
    'unext',
    'danimestore',
  ]) {
    assert.equal(index[slug]?.slug, slug);
  }
  for (const logo of Object.values(index)) {
    assert.match(logo.src, /^\/(service-logos|brand\/services)\/[a-z0-9_.-]+$/);
    await stat(`static${logo.src}`);
  }
  const svg = await readFile(`static${index.spotify.src}`, 'utf8');
  assert.match(svg, /fill="#[0-9A-Fa-f]{6}"/);
  assert.doesNotMatch(source, /<svg|<path/);
  const before = await stat(indexPath);
  execFileSync(process.execPath, ['scripts/generate-service-logos.mjs']);
  assert.equal((await stat(indexPath)).mtimeMs, before.mtimeMs);
});
