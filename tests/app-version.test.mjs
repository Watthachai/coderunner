import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { readAppVersion, versionVerdict } from '../internal/buildstep/verify-delivery.mjs';

const stamp = { version: '6.12.1.0', build: 43, built_at: '2026-12-18T03:12:00Z' };

test('the page a visitor lands on shows the version and build from app-version.json, however React splits the text', () => {
  for (const html of [
    '<footer>เวอร์ชัน 6.12.1.0 · build 43 · 18 ธ.ค. 69 10:12</footer>',
    '<footer>เวอร์ชัน <!-- -->6.12.1.0<!-- --> · build <!-- -->43<!-- --> · <!-- -->18 ธ.ค. 69 10:12</footer>',
    '<p><span>เวอร์ชัน 6.12.1.0</span> &middot; <span>build 43</span> · 18 ธ.ค. 69</p>',
    '<p>เวอร์ชัน&nbsp;6.12.1.0 &#183; build&nbsp;43</p>',
  ]) assert.equal(versionVerdict(html, stamp), null, html);
  for (const html of [
    '<footer>เวอร์ชัน 1.0.0 · build 43</footer>',
    '<footer>เวอร์ชัน 6.12.1.0 · build 42</footer>',
    '<footer>เวอร์ชัน 6.12.1.0 · build 430</footer>',
    '<footer>เวอร์ชัน 16.12.1.0 · build 43</footer>',
    '<footer>6.12.1.0 · build 43</footer>',
    '<script>self.__next_f.push("เวอร์ชัน 6.12.1.0 · build 43")</script><main>login</main>',
    '',
  ]) assert.match(versionVerdict(html, stamp), /app-version\.md/, html);
  assert.equal(versionVerdict('<main>login</main>', null), null, 'an app without the file is not checked');
});

test('app-version.json is CRN\'s: missing is none, a hand-made one is refused', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'crn-app-version-'));
  try {
    assert.equal(await readAppVersion(dir), null);
    await fs.writeFile(path.join(dir, 'app-version.json'), JSON.stringify(stamp));
    assert.deepEqual(await readAppVersion(dir), stamp);
    for (const bad of [{ ...stamp, version: '1.0.0' }, { ...stamp, build: '43' }, { ...stamp, build: 0 }, { version: '6.12.1.0' }]) {
      await fs.writeFile(path.join(dir, 'app-version.json'), JSON.stringify(bad));
      await assert.rejects(readAppVersion(dir), /app-version\.json/);
    }
    await fs.writeFile(path.join(dir, 'app-version.json'), 'not json');
    await assert.rejects(readAppVersion(dir), /app-version\.json/);
  } finally { await fs.rm(dir, { recursive: true, force: true }); }
});
