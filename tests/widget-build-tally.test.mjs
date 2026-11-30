import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';

// The 📋 window's "ประวัติการแก้ไข" tab heads each build with how many of its tickets are of
// each kind (DV, 30 Nov 2026): "build #24 (bug 2 · feature 5 · style 1)". The widget is one
// closed script, so the two functions are lifted out of it and run here as they are.
const src = fs.readFileSync(new URL('../internal/buildstep/fitt-feedback.js', import.meta.url), 'utf8');
function lift(name) {
  const start = src.indexOf(`  function ${name}(`);
  assert.ok(start >= 0, `the widget has no function ${name}`);
  const end = src.indexOf('\n  }\n', start);
  return src.slice(start, end + 4);
}
const tally = new Function(`${lift('esc')}\n${lift('tally')}\nreturn tally;`)();
const of = (...cats) => cats.map((category) => ({ category }));

test('a build is headed by its count of each kind, in the order bug, feature, style', () => {
  assert.equal(tally(of('feature', 'bug', 'style', 'feature', 'bug', 'feature', 'feature', 'feature')), ' (bug 2 · feature 5 · style 1)');
});

test('a kind with no tickets is left out', () => {
  assert.equal(tally(of('feature', 'feature')), ' (feature 2)');
  assert.equal(tally(of('style', 'bug')), ' (bug 1 · style 1)');
});

test('a build with no tickets has no brackets', () => {
  assert.equal(tally([]), '');
});

test('a kind beyond the three is counted after them under its own name, escaped', () => {
  assert.equal(tally(of('error', 'bug', 'error')), ' (bug 1 · error 2)');
  assert.equal(tally(of('<b>x</b>', 'style')), ' (style 1 · &lt;b&gt;x&lt;/b&gt; 1)');
  assert.equal(tally(of('constructor', '__proto__', 'constructor')), ' (constructor 2 · __proto__ 1)');
});

test('a ticket without a kind is not counted', () => {
  assert.equal(tally([{}, { category: '' }, { category: 'bug' }]), ' (bug 1)');
  assert.equal(tally([{}]), '');
});

test('the build header carries the tally', () => {
  assert.ok(src.includes('<h4>build #" + esc(n) + tally(builds[n]) + "</h4>'));
});
