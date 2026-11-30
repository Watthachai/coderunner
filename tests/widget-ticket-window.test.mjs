import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';

// The 📋 window, as DV asked on 30 Nov 2026 for OKR's users: a tab of what is being worked
// on and one of what is fixed, a plain line under each status, and a search over the list.
// The widget is one closed script, so these functions are lifted out of it and run as
// they are.
const src = fs.readFileSync(new URL('../internal/buildstep/fitt-feedback.js', import.meta.url), 'utf8');
function lift(name) {
  let start = src.indexOf(`  function ${name}(`);
  let end;
  if (start >= 0) end = src.indexOf('\n  }\n', start) + 4;
  else {
    start = src.indexOf(`  var ${name} = `);
    end = src.indexOf(';\n', start) + 2;
  }
  assert.ok(start >= 0, `the widget has no ${name}`);
  return src.slice(start, end);
}
const parts = ['esc', 'TCAT', 'THINT', 'text', 'senderOf', 'hint', 'stage', 'found'].map(lift).join('\n');
const { hint, stage, found } = new Function(`${parts}\nreturn { hint, stage, found };`)();

test('what DV is working on is "อยู่ระหว่างดำเนินการ"; what a build fixed is "แก้ไขแล้ว"', () => {
  for (const s of ['received', 'in_progress', 'in_review']) assert.equal(stage({ status: s }), 'doing', s);
  for (const s of ['fixed', 'on_uat']) assert.equal(stage({ status: s }), 'done', s);
  for (const s of ['pending_send', 'withheld', 'sending', 'send_delayed', 'send_failed', 'closed', 'later', undefined]) {
    assert.equal(stage({ status: s }), '', String(s));
  }
});

test('every status a sent ticket can have gets a plain line; an unknown one gets none', () => {
  for (const s of ['withheld', 'sending', 'send_delayed', 'send_failed', 'received', 'in_progress', 'in_review', 'fixed', 'on_uat', 'closed']) {
    assert.ok(hint({ status: s }).length > 8, s);
  }
  assert.equal(hint({ status: 'later' }), '');
  assert.equal(hint({ status: 'constructor' }), '');
  assert.equal(hint({}), '');
});

test('the line for a ticket DV will not do gives no reason of its own', () => {
  assert.doesNotMatch(hint({ status: 'closed' }), /เพราะ|เนื่องจาก/);
});

const ticket = {
  text: 'ปุ่มบันทึกกดแล้วไม่ไป', page: '/bsa/deals', category: 'bug', status: 'fixed', status_label: 'แก้แล้ว build #24',
  build_no: 24, sender_name: 'Jidapa', sender_is_me: false, customer_reason: null,
};

test('a search finds a ticket by its words, page, kind, status, sender or build', () => {
  for (const q of ['', '  ', 'ปุ่มบันทึก', 'BSA/DEALS', 'bug', '🐞', 'แก้แล้ว', 'jidapa', '#24', 'build 24', 'ปุ่ม jidapa']) {
    assert.equal(found(ticket, q), true, JSON.stringify(q));
  }
});

test('a search with a word the ticket lacks finds nothing', () => {
  for (const q of ['ลูกค้า', 'ปุ่ม ลูกค้า', '#25', 'undefined', 'null']) assert.equal(found(ticket, q), false, q);
  assert.equal(found({ id: 'x' }, 'undefined'), false);
});

test('my own ticket is found as mine', () => {
  assert.equal(found({ ...ticket, sender_is_me: true }, 'คุณ'), true);
});
