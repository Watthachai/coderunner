import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { createFreestyleMain, localPath as mainLocalPath } from '../cmd/server/skillassets/assets/freestyle-main.mjs';
import { createFreestyleApp, localPath as appLocalPath } from '../cmd/server/skillassets/assets/freestyle-app.mjs';

// The entrance of a Freestyle module: the two shipped files, each in an app wired the way
// references/freestyle-apps.md says, on two real servers of one machine, with a browser that
// shares cookies between their ports as browsers do. Every case of the design's table is here.

const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;

function clock() {
  let t = Date.parse('2026-12-25T03:00:00Z');
  return { now: () => t, advance: ms => { t += ms; } };
}

// The part of a Prisma client the main app's file uses. Every call takes a turn of the event
// loop first, as a database does, so code that reads and then writes is caught racing itself.
function fakePrisma() {
  const matches = (row, where = {}) => Object.entries(where).every(([k, want]) => {
    const have = row[k] ?? null;
    if (want === undefined) return true; // Prisma: undefined is "not a condition"
    if (want === null || typeof want !== 'object') return have === want;
    if ('gt' in want) return have > want.gt;
    if ('lt' in want) return have < want.lt;
    throw new Error(`where.${k}: ${JSON.stringify(want)}`);
  });
  const table = key => {
    const rows = [];
    let id = 0;
    const turn = async fn => { await new Promise(r => setImmediate(r)); return fn(); };
    return {
      rows,
      create: ({ data }) => turn(() => { const row = { id: `e${++id}`, ...data }; rows.push(row); return { ...row }; }),
      findUnique: ({ where }) => turn(() => { const row = rows.find(r => matches(r, where)); return row ? { ...row } : null; }),
      findMany: () => turn(() => rows.map(r => ({ ...r })).sort((a, b) => (a[key] < b[key] ? -1 : 1))),
      updateMany: ({ where, data }) => turn(() => { const hit = rows.filter(r => matches(r, where)); hit.forEach(r => Object.assign(r, data)); return { count: hit.length }; }),
      deleteMany: ({ where }) => turn(() => { const hit = rows.filter(r => matches(r, where)); hit.forEach(r => rows.splice(rows.indexOf(r), 1)); return { count: hit.length }; }),
      upsert: ({ where, create, update }) => turn(() => { let row = rows.find(r => matches(r, where)); if (row) Object.assign(row, update); else rows.push(row = { ...create }); return { ...row }; }),
    };
  };
  return { freestyleApp: table('code'), freestyleEntry: table('id') };
}

// A server that hands its handler a Web Request, as Next.js does. The host in request.url is
// wrong on purpose: behind a proxy or in a container an app does not know its own address.
async function serve(t, handler, host = '127.0.0.1') {
  const server = http.createServer(async (req, res) => {
    try {
      const chunks = [];
      for await (const c of req) chunks.push(c);
      const body = ['GET', 'HEAD'].includes(req.method) ? undefined : Buffer.concat(chunks);
      const out = await handler(new Request(`http://0.0.0.0:3000${req.url}`, { method: req.method, headers: req.headers, body }));
      const headers = Object.fromEntries([...out.headers].filter(([k]) => k !== 'set-cookie'));
      if (out.headers.getSetCookie().length) headers['set-cookie'] = out.headers.getSetCookie();
      res.writeHead(out.status, headers).end(Buffer.from(await out.arrayBuffer()));
    } catch (e) { res.writeHead(500).end(String(e)); }
  });
  await new Promise(r => server.listen(0, host, r));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const port = server.address().port;
  return { port, url: `http://127.0.0.1:${port}`, close: () => { server.closeAllConnections(); return new Promise(r => server.close(r)); } };
}

// One person's browser: cookies per host name whatever the port, by path, redirects followed.
function browser() {
  const jar = new Map();
  const cookiesOf = host => jar.get(host) ?? jar.set(host, new Map()).get(host);
  async function step(address, init = {}) {
    const url = new URL(address);
    const sent = [...cookiesOf(url.hostname)].filter(([, c]) => url.pathname.startsWith(c.path)).map(([k, c]) => `${k}=${c.value}`).join('; ');
    const res = await fetch(url, { ...init, redirect: 'manual', headers: { accept: 'text/html', ...init.headers, ...(sent ? { cookie: sent } : {}) } });
    for (const line of res.headers.getSetCookie()) {
      const [pair, ...attributes] = line.split(/;\s*/);
      const name = pair.slice(0, pair.indexOf('=')), value = pair.slice(pair.indexOf('=') + 1);
      const path = attributes.find(a => /^path=/i.test(a))?.slice(5) ?? '/';
      if (attributes.some(a => /^max-age=0$/i.test(a))) cookiesOf(url.hostname).delete(name); else cookiesOf(url.hostname).set(name, { value, path, line });
    }
    return { url, status: res.status, to: res.headers.get('location'), headers: res.headers, text: await res.text() };
  }
  async function open(address, init) {
    const trail = [];
    for (let next = address; ; init = undefined) {
      const at = await step(next, init);
      trail.push(`${at.status} ${at.url.pathname}`);
      if (!at.to) return { ...at, trail };
      assert.ok(trail.length < 15, `going round in circles: ${trail.join(' → ')}`);
      next = new URL(at.to, at.url).href;
    }
  }
  return { step, open, jar, cookies: host => [...cookiesOf(host).keys()], block: () => { for (const c of jar.values()) c.clear(); } };
}

const read = (request, name) => request.headers.get('cookie')?.split('; ').find(c => c.startsWith(`${name}=`))?.slice(name.length + 1);
const go = (to, cookie) => { const headers = new Headers({ location: to }); if (cookie) headers.append('set-cookie', cookie); return new Response(null, { status: 303, headers }); };
const text = (body, status = 200) => new Response(body, { status, headers: { 'content-type': 'text/html; charset=utf-8' } });

// The system's main app: people, rights, sessions, a menu and the entrance's three routes.
async function startMain(t, time, { host } = {}) {
  const prisma = fakePrisma();
  const people = new Map([
    ['1', { name: 'สมชาย ใจดี', email: 'somchai@example.test', admin: false, passwordHash: 'never-leaves', active: true, rights: new Set(['F-01']) }],
    ['2', { name: 'ผู้ดูแลระบบ', email: 'admin@example.test', admin: true, passwordHash: 'never-leaves', active: true, rights: new Set() }],
    ['3', { name: 'สมหญิง ขยัน', email: 'somying@example.test', admin: false, passwordHash: 'never-leaves', active: true, rights: new Set() }],
  ]);
  const sessions = new Map();
  const asked = { exchange: 0, check: 0 };
  const freestyle = createFreestyleMain({
    prisma, now: time.now,
    who: async (userId, code) => { const p = people.get(userId); return p?.active && (p.admin || p.rights.has(code)) ? p : null; },
  });
  const site = {};
  Object.assign(site, await serve(t, async request => {
    const { pathname, searchParams } = new URL(request.url);
    const sid = read(request, 'session');
    const person = sessions.has(sid) ? { userId: sessions.get(sid), sessionId: sid } : null;
    if (site.answer) { const other = await site.answer(pathname, request); if (other) return other; }
    if (pathname === '/api/freestyle/enter') return freestyle.enter(request, person);
    if (pathname === '/api/freestyle/exchange') { asked.exchange++; return freestyle.exchange(request); }
    if (pathname === '/api/freestyle/check') { asked.check++; return freestyle.check(request); }
    if (pathname === '/login' && request.method === 'POST') {
      const id = `s${Math.random()}`;
      sessions.set(id, searchParams.get('as'));
      return go(mainLocalPath(searchParams.get('next')), `session=${id}; Path=/; HttpOnly`);
    }
    if (pathname === '/login') return text(`เข้าสู่ระบบ next=${searchParams.get('next')}`);
    if (pathname === '/logout') { await freestyle.signOut({ sessionId: sid }); sessions.delete(sid); return go('/login', 'session=; Path=/; Max-Age=0'); }
    if (!person) return go('/login');
    return text(JSON.stringify(await freestyle.appsFor(person.userId)));
  }, host));
  return Object.assign(site, { prisma, people, sessions, freestyle, asked });
}

// A Freestyle module: its own accounts, its own sessions, and the entrance.
async function startF(t, time, { code = 'F-01', name = 'จองห้องประชุม', env, host, fetchImpl } = {}) {
  const accounts = [{ id: 1, systemUserId: null, email: 'admin@example.test', name: 'ผู้ดูแลสำรอง', reserve: true, systemAdmin: false }];
  const sessions = new Map();
  const entrance = createFreestyleApp({ code, name, system: 'ระบบโรงงานตัวอย่าง', env, now: time.now, ...(fetchImpl && { fetchImpl }) });
  const learned = [];
  const site = {};
  const open = (account, grant, checkedAt) => { const id = `f${Math.random()}`; sessions.set(id, { account, grant, checkedAt }); return `${entrance.cookieName('session')}=${id}; Path=/; HttpOnly; SameSite=Lax`; };
  Object.assign(site, await serve(t, async request => {
    const { pathname, search } = new URL(request.url);
    if (pathname === '/api/freestyle/about') return entrance.about();
    if (pathname === '/api/freestyle/start') return entrance.start(request);
    if (pathname === '/api/freestyle/callback') {
      const { response, user, grant, checkedAt } = await entrance.callback(request);
      if (user) {
        learned.push(user);
        let account = accounts.find(a => a.systemUserId === user.id);
        if (!account) accounts.push(account = { id: accounts.length + 1, systemUserId: user.id, reserve: false });
        Object.assign(account, { name: user.name, email: user.email, systemAdmin: user.admin });
        response.headers.append('set-cookie', open(account, grant, checkedAt));
      }
      return response;
    }
    if (pathname === '/login' && request.method === 'POST') return go('/', open(accounts[0], null, null));
    if (pathname === '/login') return text('หน้าเข้าสู่ระบบของ F');
    const sid = read(request, entrance.cookieName('session'));
    const session = sessions.get(sid);
    if (session) {
      const still = await entrance.stillIn(session);
      if (still.checkedAt) session.checkedAt = still.checkedAt;
      if (still.user) Object.assign(session.account, { name: still.user.name, email: still.user.email, systemAdmin: still.user.admin });
      if (!still.active) sessions.delete(sid);
    }
    const now = sessions.get(sid);
    if (!now) { const way = entrance.wayIn(request); return way ? go(way) : new Response('{"error":"signed_out"}', { status: 401 }); }
    return text(`F ${pathname + search} เป็น ${now.account.name}${now.account.systemAdmin ? ' (ผู้ดูแล)' : ''}`);
  }, host));
  return Object.assign(site, { entrance, accounts, sessions, learned });
}

// A main app and F-01 on one machine, F-01 in the menu, and people to walk in.
async function pair(t, options = {}) {
  const time = clock();
  const main = await startMain(t, time, options);
  const env = { SYSTEM_URL: main.url, ALLOW_INSECURE_COOKIES: 'true', ...options.env };
  const f = await startF(t, time, { env, ...options });
  await main.freestyle.add(f.url);
  const signIn = async (b, userId) => { assert.equal((await b.step(`${main.url}/login?as=${userId}&next=/`, { method: 'POST' })).status, 303); };
  const tile = async (b, code = 'F-01') => JSON.parse((await b.open(main.url)).text).find(a => a.code === code)?.href;
  return { time, main, f, env, signIn, tile };
}

test('pressing the tile lets the person in, and F learns who they are and nothing else', async t => {
  const { main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const at = await b.open(await tile(b));
  assert.equal(at.text, 'F / เป็น สมชาย ใจดี');
  assert.deepEqual(at.trail, ['303 /api/freestyle/start', '303 /api/freestyle/enter', '303 /api/freestyle/callback', '200 /']);
  assert.deepEqual(f.learned, [{ id: '1', name: 'สมชาย ใจดี', email: 'somchai@example.test', admin: false }]);
  // Both apps on one machine: browsers share cookies between ports, and neither signs the other out.
  assert.deepEqual(b.cookies('127.0.0.1').sort(), ['f01_session', 'session']);
  assert.match((await b.open(main.url)).text, /F-01/);
});

test('the main app\'s administrator is one in F, and so is told apart from the reserve one', async t => {
  const { f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '2');
  assert.equal((await b.open(await tile(b))).text, 'F / เป็น ผู้ดูแลระบบ (ผู้ดูแล)');
  // The same e-mail as F's reserve administrator: another account all the same.
  assert.deepEqual(f.accounts.map(a => [a.systemUserId, a.reserve]), [[null, true], ['2', false]]);
});

test('opening F\'s address signed out goes to the main app\'s sign-in and comes back to the same page', async t => {
  const { main, f, signIn } = await pair(t);
  const b = browser();
  const signInPage = await b.open(`${f.url}/rooms/12?day=2026-12-25&view=week`);
  assert.equal(signInPage.url.host, new URL(main.url).host);
  assert.match(signInPage.text, /^เข้าสู่ระบบ next=\/api\/freestyle\/enter\?/);
  const next = signInPage.url.searchParams.get('next');
  const back = await b.open(`${main.url}/login?as=1&next=${encodeURIComponent(next)}`, { method: 'POST' });
  assert.equal(back.url.href, `${f.url}/rooms/12?day=2026-12-25&view=week`);
  assert.equal(back.text, 'F /rooms/12?day=2026-12-25&view=week เป็น สมชาย ใจดี');
  await signIn(b, '1');
});

test('no right: no tile, and the address does not let them in', async t => {
  const { main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '3');
  assert.equal(await tile(b), undefined);
  const at = await b.open(f.url);
  assert.equal(at.status, 403);
  assert.match(at.text, /ยังไม่มีสิทธิ์เข้า F-01 จองห้องประชุม/);
  assert.equal(main.prisma.freestyleEntry.rows.length, 0);
  assert.deepEqual(f.learned, []);
});

test('a right taken away while they work: out of F at its next question, and only out of that F', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  await b.open(await tile(b));
  main.people.get('1').rights.delete('F-01');
  time.advance(4 * MIN);
  assert.equal((await b.open(f.url)).text, 'F / เป็น สมชาย ใจดี');
  time.advance(MIN);
  assert.match((await b.open(f.url)).text, /ยังไม่มีสิทธิ์เข้า F-01/);
  assert.equal(f.sessions.size, 0);
  assert.equal(main.sessions.size, 1, 'still signed in at the main app');
});

test('signing out of the main app is out of F too; another browser of the same person stays', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const office = browser(), phone = browser();
  for (const b of [office, phone]) { await signIn(b, '1'); await b.open(await tile(b)); }
  await office.open(`${main.url}/logout`);
  time.advance(5 * MIN);
  assert.match((await office.open(f.url)).text, /^เข้าสู่ระบบ next=/);
  assert.equal((await phone.open(f.url)).text, 'F / เป็น สมชาย ใจดี');
  // Every session of the person ended at once: a new password, or an administrator's decision.
  await main.freestyle.signOut({ userId: '1' });
  main.sessions.clear();
  time.advance(5 * MIN);
  assert.match((await phone.open(f.url)).text, /^เข้าสู่ระบบ next=/);
});

test('a main app session that only runs out does not throw anybody out of F', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  await b.open(await tile(b));
  main.sessions.clear();
  time.advance(3 * HOUR);
  assert.equal((await b.open(f.url)).text, 'F / เป็น สมชาย ใจดี');
});

test('what changes at the main app reaches F: a new name, an administrator no longer, an account closed, F off the menu', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '2');
  await b.open(await tile(b));
  Object.assign(main.people.get('2'), { admin: false, name: 'อดีตผู้ดูแล', rights: new Set(['F-01']) });
  time.advance(5 * MIN);
  assert.equal((await b.open(f.url)).text, 'F / เป็น อดีตผู้ดูแล');
  main.people.get('2').active = false;
  time.advance(5 * MIN);
  assert.match((await b.open(f.url)).text, /ยังไม่มีสิทธิ์เข้า F-01/);

  const c = browser();
  await signIn(c, '1');
  await c.open(await tile(c));
  main.prisma.freestyleApp.rows.length = 0;
  time.advance(5 * MIN);
  const gone = await c.open(f.url);
  assert.equal(gone.status, 404);
  assert.match(gone.text, /ไม่มี F-01 ในเมนู/);
});

test('the main app is down: people in F stay up to 8 hours after its last yes, nobody new enters, the reserve account works', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const href = await tile(b);
  await b.open(href);
  await main.close();
  time.advance(8 * HOUR - 1);
  assert.equal((await b.open(f.url)).text, 'F / เป็น สมชาย ใจดี');
  time.advance(MIN);
  const out = await b.open(f.url);
  assert.equal(out.status, 503);
  assert.equal(out.url.host, new URL(f.url).host, 'told here, not left on a dead address');
  assert.match(out.text, /F-01 ติดต่อแอปหลักไม่ได้/);
  assert.match(out.text, /href="\/login"/, 'the way in for the reserve administrator');
  assert.equal((await browser().open(href)).status, 503);
  const admin = browser();
  assert.equal((await admin.open(`${f.url}/login`, { method: 'POST' })).text, 'F / เป็น ผู้ดูแลสำรอง');
  time.advance(30 * DAY);
  assert.equal((await admin.open(f.url)).text, 'F / เป็น ผู้ดูแลสำรอง', 'its session is F\'s own business');
});

test('anything that is not an answer is not a no: a suspended or read-only app, a sign-in page, an error', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const href = await tile(b);
  const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
  for (const [what, other] of Object.entries({
    'the suspension page': () => text('ระงับบริการชั่วคราว', 503),
    'a refused write': () => json({ error: 'read_only' }, 423),
    'a sign-in page': () => text('<h1>เข้าสู่ระบบ</h1>'),
    'a redirect to it': () => go('/login'),
    'a guard\'s 401': () => json({ active: false }, 401),
    'not found': () => text('404', 404),
    'an error': () => { throw new Error('database down'); },
    'an empty object': () => json({}),
    'a yes without a person': () => json({ active: true }),
    'a no that is a word': () => json({ active: 'false' }),
  })) {
    main.answer = null;
    await b.open(href);
    main.answer = path => (path === '/api/freestyle/check' ? other() : null);
    time.advance(6 * MIN);
    assert.equal((await b.open(f.url)).text, 'F / เป็น สมชาย ใจดี', what);
    assert.equal((await browser().open(f.url)).status, 503, `${what}: nobody new gets in`);
    time.advance(8 * HOUR - 6 * MIN);
    assert.equal((await b.open(f.url)).status, 503, `${what}: nor is it a yes`);
  }
});

test('a main app that never answers is waited for 10 seconds at the door and 5 at work', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const href = await tile(b);
  await b.open(href);
  main.answer = () => new Promise(() => {});
  const waits = [];
  t.mock.method(AbortSignal, 'timeout', ms => { waits.push(ms); return AbortSignal.abort(new DOMException('', 'TimeoutError')); });
  time.advance(6 * MIN);
  assert.equal((await b.open(f.url)).text, 'F / เป็น สมชาย ใจดี');
  const out = await b.open(href);
  assert.equal(out.status, 503);
  assert.match(out.text, /TimeoutError/);
  assert.deepEqual(waits, [5_000, 10_000]);
});

test('F asks at most every 5 minutes, once however many requests arrive, and every 30 seconds while there is no answer', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  await b.open(await tile(b));
  main.asked.check = 0;
  for (let i = 0; i < 5; i++) { time.advance(59_000); await b.open(f.url); }
  assert.equal(main.asked.check, 0);
  time.advance(5_000);
  await Promise.all(Array.from({ length: 6 }, () => b.open(f.url)));
  assert.equal(main.asked.check, 1);

  let unanswered = 0;
  main.answer = path => { if (path !== '/api/freestyle/check') return null; unanswered++; return text('ล่ม', 502); };
  time.advance(5 * MIN);
  for (let i = 0; i < 4; i++) { await b.open(f.url); time.advance(9_000); }
  assert.equal(unanswered, 1);
  await b.open(f.url);
  assert.equal(unanswered, 2, 'asked again once 30 seconds had passed');
});

test('while the main app is gone one person in 30 seconds finds out, not each in turn', async t => {
  let tries = 0;
  const { time, main, f, signIn, tile } = await pair(t, { fetchImpl: (...args) => { tries++; return fetch(...args); } });
  main.people.get('3').rights.add('F-01');
  const one = browser(), other = browser();
  await signIn(one, '1'); await one.open(await tile(one));
  await signIn(other, '3'); await other.open(await tile(other));
  await main.close();
  time.advance(5 * MIN);
  tries = 0;
  for (const b of [one, other, one, other]) assert.match((await b.open(f.url)).text, /^F \//);
  assert.equal(tries, 1);
  time.advance(30_000);
  await other.open(f.url);
  await one.open(f.url);
  assert.equal(tries, 2);
});

test('an answer about one person that makes no sense holds up nobody else\'s question', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  main.people.get('3').rights.add('F-01');
  const odd = browser(), other = browser();
  await signIn(odd, '1'); await odd.open(await tile(odd));
  await signIn(other, '3'); await other.open(await tile(other));
  const oddOne = [...f.sessions.values()].find(s => s.account.systemUserId === '1').grant;
  let askedOfOdd = 0;
  for (const answer of [() => new Response('{"active":true}'), () => { throw new Error('this row is broken'); }]) {
    main.answer = async (path, request) => {
      if (path !== '/api/freestyle/check' || JSON.parse(await request.clone().text()).grant !== oddOne) return null;
      askedOfOdd++;
      return answer();
    };
    time.advance(5 * MIN);
    askedOfOdd = 0;
    await odd.open(f.url);
    await odd.open(f.url);
    assert.equal(askedOfOdd, 1, 'their own question waits 30 seconds');
    main.asked.check = 0;
    await other.open(f.url);
    assert.equal(main.asked.check, 1, 'the other one is asked about at once');
  }
  main.people.get('3').rights.delete('F-01');
  time.advance(5 * MIN);
  await odd.open(f.url);
  assert.equal((await other.open(f.url)).status, 403);
});

test('a name of any length gets across', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  Object.assign(main.people.get('1'), { name: 'ก'.repeat(50_000), email: `${'x'.repeat(9_000)}@example.test` });
  const b = browser();
  await signIn(b, '1');
  assert.match((await b.open(await tile(b))).text, /^F \/ เป็น ก{200}$/);
  main.people.get('1').rights.delete('F-01');
  time.advance(5 * MIN);
  assert.equal((await b.open(f.url)).status, 403);
});

test('a ticket is good once, for a minute, for its F and for the browser that started', async t => {
  const { time, main, signIn } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const { createHash } = await import('node:crypto');
  const verifier = 'v'.repeat(43), state = `0${'s'.repeat(22)}`;
  const challenge = createHash('sha256').update(verifier).digest('base64url');
  const ticket = async () => new URL((await b.step(`${main.url}/api/freestyle/enter?app=F-01&state=${state}&challenge=${challenge}`)).to).searchParams.get('ticket');
  const exchange = async body => { const r = await fetch(`${main.url}/api/freestyle/exchange`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) }); return { status: r.status, body: await r.json() }; };

  const one = await ticket();
  const first = await exchange({ app: 'F-01', ticket: one, verifier });
  assert.equal(first.status, 200);
  assert.deepEqual(Object.keys(first.body).sort(), ['grant', 'user']);
  assert.deepEqual(first.body.user, { id: '1', name: 'สมชาย ใจดี', email: 'somchai@example.test', admin: false });
  const refused = { status: 403, body: { error: 'refused' } };
  assert.deepEqual(await exchange({ app: 'F-01', ticket: one, verifier }), refused, 'twice');
  const mine = await ticket();
  assert.deepEqual(await exchange({ app: 'F-02', ticket: mine, verifier }), refused, 'another F');
  assert.equal((await exchange({ app: 'F-01', ticket: mine, verifier })).status, 200, 'and that did not use it up');
  const check = async (app, grant) => (await fetch(`${main.url}/api/freestyle/check`, { method: 'POST', body: JSON.stringify({ app, grant }) })).json();
  assert.equal((await check('F-01', first.body.grant)).active, true);
  main.people.get('1').rights.add('F-02');
  main.prisma.freestyleApp.rows.push({ code: 'F-02', name: 'อีกแอป', address: 'http://127.0.0.1:9' });
  assert.deepEqual(await check('F-02', first.body.grant), { active: false }, 'one F\'s grant says nothing to another');
  assert.deepEqual(await exchange({ app: 'F-01', ticket: await ticket(), verifier: 'w'.repeat(43) }), refused, 'another browser');
  const late = await ticket();
  time.advance(61_000);
  assert.deepEqual(await exchange({ app: 'F-01', ticket: late, verifier }), refused, 'late');
  const lost = await ticket();
  main.people.get('1').rights.clear();
  assert.deepEqual(await exchange({ app: 'F-01', ticket: lost, verifier }), refused, 'the right went in between');
  main.people.get('1').rights.add('F-01');

  // Two servers, or a copied address, at the same moment.
  const raced = await ticket();
  const answers = await Promise.all(Array.from({ length: 12 }, () => exchange({ app: 'F-01', ticket: raced, verifier })));
  assert.equal(answers.filter(a => a.status === 200).length, 1);

  // What the database holds opens nothing.
  const kept = JSON.stringify(main.prisma.freestyleEntry.rows);
  for (const secret of [one, late, lost, raced, first.body.grant, verifier]) assert.ok(!kept.includes(secret));

  for (const body of ['', 'null', '[]', '{"app":1}', '{"app":"F-01","ticket":{"gt":""},"verifier":"x"}', `{"app":"${'x'.repeat(9000)}"}`]) {
    for (const what of ['exchange', 'check']) {
      const r = await fetch(`${main.url}/api/freestyle/${what}`, { method: 'POST', body });
      assert.equal(r.status, 400, `${what} ${body.slice(0, 40)}`);
    }
  }
});

test('an entry is dead after 7 days: the person comes in anew, and the old ones are swept', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const entries = main.prisma.freestyleEntry.rows;
  const b = browser();
  await signIn(b, '1');
  const start = await b.step(await tile(b));
  await b.step(start.to); // a ticket nobody ever used
  await b.open(await tile(b));
  for (let day = 1; day < 7; day++) { time.advance(DAY); assert.deepEqual((await b.open(f.url)).trail, ['200 /']); }
  assert.equal(entries.length, 2);
  time.advance(DAY);
  const again = await b.open(f.url);
  assert.equal(again.text, 'F / เป็น สมชาย ใจดี');
  assert.equal(again.trail.length, 5, 'through the main app, which still knows them');
  time.advance(1);
  await b.open(await tile(b));
  assert.ok(entries.length && entries.every(e => time.now() - e.createdAt < 7 * DAY), 'old entries are gone');
});

test('signing out with nobody signed in ends nobody\'s entry', async t => {
  const { time, main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  await b.open(await tile(b));
  for (const nobody of [{}, { sessionId: undefined }, { sessionId: null, userId: null }, { sessionId: '' }]) await main.freestyle.signOut(nobody);
  time.advance(5 * MIN);
  assert.deepEqual((await b.open(f.url)).trail, ['200 /'], 'still in, not in again');
});

test('the main app sends people to the address it has, whatever the link says', async t => {
  const { main, f, signIn } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const good = `state=0${'s'.repeat(22)}&challenge=${'c'.repeat(43)}`;
  const sent = await b.step(`${main.url}/api/freestyle/enter?app=F-01&${good}&to=https://evil.test&address=https://evil.test&redirect_uri=https://evil.test`);
  assert.equal(new URL(sent.to).origin, f.url);
  assert.equal(new URL(sent.to).pathname, '/api/freestyle/callback');
  assert.equal(sent.headers.get('cache-control'), 'no-store');
  assert.equal((await b.step(`${main.url}/api/freestyle/enter?app=F-07&${good}`)).status, 404);
  for (const query of ['', 'app=F-01', `app=B-01&${good}`, `app=F-01&state=x&challenge=${'c'.repeat(43)}`, `app=F-01&state=0${'s'.repeat(22)}&challenge=short`, `app=F-01&state=0${'<'.repeat(22)}&challenge=${'c'.repeat(43)}`]) {
    assert.equal((await b.step(`${main.url}/api/freestyle/enter?${query}`)).status, 400, query);
  }
});

test('the way back is a page of the app itself', () => {
  for (const localPath of [mainLocalPath, appLocalPath]) {
    for (const good of ['/', '/rooms/12?day=1&to=https://x.test#top', '/%2F%2Fevil.test', '/ห้อง/๑']) assert.equal(new URL(localPath(good), 'http://a').href, new URL(good, 'http://a').href);
    for (const bad of [null, undefined, '', '//evil.test', '/\\evil.test', '\\\\evil.test', 'https://evil.test', 'javascript:alert(1)', '/\t/evil.test', '/\n/evil.test', '/.//evil.test', '/x/..//evil.test', ' //evil.test', '/\\/evil.test', 'http:evil.test']) {
      assert.equal(new URL(localPath(bad), 'http://a').origin, 'http://a', JSON.stringify(bad));
      assert.doesNotMatch(localPath(bad), /^\/[/\\]|evil\.test:|^https?:/, JSON.stringify(bad));
    }
  }
});

test('after coming in nobody is sent round again, or to another site', async t => {
  const { f, signIn } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  for (const to of ['https://evil.test/', '//evil.test', '/\\evil.test', '/api/freestyle/start', '/api/freestyle/start?to=/x']) {
    const at = await b.open(`${f.url}/api/freestyle/start?to=${encodeURIComponent(to)}`);
    assert.equal(at.url.href, `${f.url}/`, to);
  }
});

test('only the browser asking for a page is sent to the entrance; the app\'s own calls are refused', async t => {
  const { main, f } = await pair(t);
  const b = browser();
  const page = await b.step(`${f.url}/rooms/12?day=1&q=a b`);
  assert.equal(page.status, 303);
  assert.equal(new URL(page.to, f.url).searchParams.get('to'), '/rooms/12?day=1&q=a%20b');
  // A form sent before the page's scripts are there is the browser asking, too.
  assert.equal((await b.step(`${f.url}/rooms/12`, { method: 'POST', headers: { accept: 'text/html,application/xhtml+xml,*/*;q=0.8' } })).status, 303);
  // A link fetched ahead, a server action, fetch: sent on, they would end on another site, and
  // a long list of links would leave a cookie each.
  main.asked.check = 0;
  for (const accept of ['*/*', 'text/x-component', 'application/json', '']) {
    const own = await b.step(`${f.url}/rooms/12`, { headers: { accept } });
    assert.equal(own.status, 401, accept);
    assert.equal(own.to, null);
  }
  assert.equal(main.asked.check, 0);
  assert.deepEqual(b.cookies('127.0.0.1'), []);
});

// Next.js fetches the page a server action's redirect leads to, on the server, and shows the
// browser what it got. Let through, that call would go out to F and back to the sign-in page,
// which is what somebody who had just signed in would see. Refused, it sends the browser.
test('the entrance is for the browser itself: a call made ahead of it is refused and leaves nothing', async t => {
  const { main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const start = await b.step(await tile(b));
  const cookies = b.cookies('127.0.0.1');
  main.asked.check = 0;
  for (const accept of ['text/x-component', '*/*', '']) {
    for (const address of [start.to, `${f.url}/api/freestyle/start`]) {
      const early = await b.step(address, { headers: { accept, rsc: '1' } });
      assert.equal(early.status, 406, `${accept} ${address}`);
      assert.equal(early.to, null);
      assert.match(early.headers.get('content-type'), /^text\/plain/);
    }
  }
  assert.equal(main.prisma.freestyleEntry.rows.length, 0);
  assert.equal(main.asked.check, 0);
  assert.deepEqual(b.cookies('127.0.0.1'), cookies);
  assert.equal((await b.open(start.to)).text, 'F / เป็น สมชาย ใจดี', 'the browser then goes the same way itself');
});

test('a lost cookie starts again by itself once, then says why', async t => {
  const { main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  // A sign-in that took too long: the cookie of the first start is gone.
  const start = await b.step(await tile(b));
  const enter = await b.step(start.to);
  for (const k of b.cookies('127.0.0.1')) if (k.startsWith('f01_entry')) b.jar.get('127.0.0.1').delete(k);
  assert.equal((await b.open(enter.to)).text, 'F / เป็น สมชาย ใจดี');

  // A browser that never sends them back: told, not sent round for ever.
  const walk = async (address, cookies) => {
    for (let i = 0, next = address; i < 12; i++) {
      const res = await fetch(next, { redirect: 'manual', headers: { accept: 'text/html', cookie: next.startsWith(main.url) ? cookies : '' } });
      if (!res.headers.get('location')) return { status: res.status, text: await res.text() };
      next = new URL(res.headers.get('location'), next).href;
    }
    assert.fail('sent round for ever');
  };
  const told = await walk(await tile(b), `session=${b.jar.get('127.0.0.1').get('session').value}`);
  assert.equal(told.status, 400);
  assert.match(told.text, /คุกกี้/);
  assert.match(told.text, /ALLOW_INSECURE_COOKIES/);
});

test('a ticket the main app does not take starts again once, then says so', async t => {
  const { main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  let refusals = 1;
  main.answer = path => (path === '/api/freestyle/exchange' && refusals-- > 0 ? new Response('{"error":"refused"}', { status: 403 }) : null);
  assert.equal((await b.open(await tile(b))).text, 'F / เป็น สมชาย ใจดี');
  refusals = 9;
  const at = await b.open(await tile(b));
  assert.equal(at.status, 403);
  assert.match(at.text, /SYSTEM_URL/);
  assert.equal(f.learned.length, 1);
});

test('F opened under another name than the one in the menu still lets the person in, at the menu\'s', async t => {
  const { f, main, signIn } = await pair(t, { host: undefined });
  const b = browser();
  await signIn(b, '1');
  const at = await b.open(`http://localhost:${f.port}/rooms`).catch(e => { if (e.cause?.code === 'ECONNREFUSED') return null; throw e; });
  if (!at) return t.skip('localhost is not 127.0.0.1 on this machine');
  assert.equal(at.url.host, new URL(f.url).host);
  assert.match(at.text, /เป็น สมชาย ใจดี/);
  assert.ok(main.url);
});

test('two tabs opened at once both get in', async t => {
  const { signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const href = await tile(b);
  const [a1, b1] = [await b.step(href), await b.step(href)];
  const [a2, b2] = [await b.step(a1.to), await b.step(b1.to)];
  for (const at of [a2, b2]) assert.deepEqual((await b.open(at.to)).trail, ['303 /api/freestyle/callback', '200 /']);
  assert.deepEqual(b.cookies('127.0.0.1').sort(), ['f01_session', 'session'], 'nothing left behind');
});

test('a second person pressing the tile enters as themselves, whoever the browser had in F', async t => {
  const { main, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  assert.match((await b.open(await tile(b))).text, /สมชาย/);
  await b.open(`${main.url}/logout`);
  await signIn(b, '2');
  assert.match((await b.open(await tile(b))).text, /เป็น ผู้ดูแลระบบ/);
});

test('cookies F sets carry its code, and are for this browser and this app only', async t => {
  const { f, env, time } = await pair(t);
  const line = (await browser().step(`${f.url}/api/freestyle/start`)).headers.getSetCookie();
  assert.equal(line.length, 1);
  assert.match(line[0], /^f01_entry_0[\w-]{22}=[^;]+; Path=\/api\/freestyle; HttpOnly; SameSite=Lax; Max-Age=3600$/);
  const secure = await startF(t, time, { env: { SYSTEM_URL: env.SYSTEM_URL } });
  assert.match((await browser().step(`${secure.url}/api/freestyle/start`)).headers.getSetCookie()[0], /; Secure$/);
  assert.equal(createFreestyleApp({ code: 'F-12', name: 'x', env: {} }).cookieName('session'), 'f12_session');
});

test('the cookie of a sign-in is over when the sign-in is, however the line is rewritten', async t => {
  // Next.js writes every Set-Cookie line anew once a route calls cookies().set(), and leaves
  // Max-Age=0 out on the way. Only a date that has passed still ends the cookie then.
  const { signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  const callback = await b.step((await b.step((await b.step(await tile(b))).to)).to);
  const line = callback.headers.getSetCookie().find(l => l.startsWith('f01_entry_'));
  assert.match(line, /; Max-Age=0$/);
  const date = line.split(/;\s*/).find(a => /^expires=/i.test(a));
  assert.equal(Date.parse(date?.slice('expires='.length)), 0);
});

test('F without the main app\'s address works with its own sign-in alone', async t => {
  const time = clock();
  for (const env of [{}, { SYSTEM_URL: '' }, { SYSTEM_URL: '  ' }]) {
    const f = await startF(t, time, { env });
    assert.equal((await browser().open(`${f.url}/rooms`)).text, 'หน้าเข้าสู่ระบบของ F');
    assert.equal((await browser().open(`${f.url}/api/freestyle/callback?ticket=x&state=y`)).text, 'หน้าเข้าสู่ระบบของ F');
    assert.deepEqual(await (await fetch(`${f.url}/api/freestyle/about`)).json(), { code: 'F-01', name: 'จองห้องประชุม', connected: false });
    assert.equal((await browser().open(`${f.url}/login`, { method: 'POST' })).text, 'F / เป็น ผู้ดูแลสำรอง');
  }
});

test('the main app\'s address may end in a slash; one that is no address is named, not ignored', async t => {
  const { main, time } = await pair(t);
  const b = browser();
  await b.step(`${main.url}/login?as=1&next=/`, { method: 'POST' });
  const f = await startF(t, time, { env: { SYSTEM_URL: ` ${main.url}/ `, ALLOW_INSECURE_COOKIES: 'true' } });
  await main.freestyle.move('F-01', f.url);
  assert.equal((await b.open(f.url)).text, 'F / เป็น สมชาย ใจดี');
  for (const wrong of ['erp.example.test', 'ftp://erp.example.test', 'http://']) {
    const g = await startF(t, time, { env: { SYSTEM_URL: wrong } });
    const at = await browser().open(g.url);
    assert.equal(at.status, 500, wrong);
    assert.match(at.text, /SYSTEM_URL/);
    assert.equal((await (await fetch(`${g.url}/api/freestyle/about`)).json()).connected, false);
  }
});

test('the main app goes down between the ticket and F\'s question: said so, and nobody is in', async t => {
  const { main, f, signIn, tile } = await pair(t);
  const b = browser();
  await signIn(b, '1');
  main.answer = path => (path === '/api/freestyle/exchange' ? text('ล่ม', 502) : null);
  const at = await b.open(await tile(b));
  assert.equal(at.status, 503);
  assert.match(at.text, /ติดต่อแอปหลักไม่ได้/);
  assert.match(at.text, /502/, 'what it got, for whoever installs it');
  assert.deepEqual(f.learned, []);
  // An answer without a person in it is none.
  main.answer = path => (path === '/api/freestyle/exchange' ? new Response('{"user":{"id":""},"grant":"g"}') : null);
  assert.equal((await b.open(await tile(b))).status, 503);
  assert.deepEqual(f.learned, []);
});

test('adding an F: the main app asks it for its code and name', async t => {
  const { main, f, time, env } = await pair(t);
  const again = await main.freestyle.add(`  ${f.url}/login?next=/x#y `);
  assert.deepEqual(again, { code: 'F-01', name: 'จองห้องประชุม', address: f.url }, 'pasted from the address bar');
  const second = await startF(t, time, { code: 'F-02', name: 'ทะเบียนรถ', env });
  await main.freestyle.add(second.url);
  assert.deepEqual((await main.freestyle.appsFor('2')).map(a => [a.code, a.name, a.href]), [
    ['F-01', 'จองห้องประชุม', `${f.url}/api/freestyle/start`], ['F-02', 'ทะเบียนรถ', `${second.url}/api/freestyle/start`],
  ]);
  assert.deepEqual((await main.freestyle.appsFor('1')).map(a => a.code), ['F-01'], 'only what they may enter');
  // The name follows the app's.
  main.prisma.freestyleApp.rows[0].name = 'ชื่อเก่า';
  assert.equal((await main.freestyle.add(f.url)).name, 'จองห้องประชุม');
  assert.equal(main.prisma.freestyleApp.rows[0].name, 'จองห้องประชุม');
});

test('a module in the menu gets another address only when an administrator says it moved', async t => {
  const { main, f, time, env } = await pair(t);
  const other = await startF(t, time, { env });
  const second = await startF(t, time, { code: 'F-02', name: 'ทะเบียนรถ', env });
  const addresses = () => main.prisma.freestyleApp.rows.map(a => `${a.code} ${a.address}`);
  // Another site that says it is F-01: people sent there would hand it who they are.
  await assert.rejects(main.freestyle.add(other.url), e => { assert.ok(e.message.includes('F-01') && e.message.includes(f.url), e.message); return true; });
  assert.deepEqual(addresses(), [`F-01 ${f.url}`]);
  await assert.rejects(main.freestyle.move('F-01', second.url), /F-02.*ไม่ใช่ F-01/);
  await assert.rejects(main.freestyle.move('F-02', second.url), /F-02 ยังไม่อยู่ในเมนู/);
  assert.deepEqual(addresses(), [`F-01 ${f.url}`]);
  assert.deepEqual(await main.freestyle.move('F-01', `${other.url}/login`), { code: 'F-01', name: 'จองห้องประชุม', address: other.url });
  assert.deepEqual(addresses(), [`F-01 ${other.url}`]);
});

test('adding refuses what is not a connected F, in words an administrator can act on', async t => {
  const { main, time } = await pair(t);
  const before = main.prisma.freestyleApp.rows.length;
  const refuses = async (address, why) => assert.rejects(main.freestyle.add(address), e => { assert.match(e.message, why); return true; }, String(address));
  for (const wrong of ['', '   ', 'rooms.example.test', 'ftp://rooms.example.test', 'javascript:alert(1)', 'http://', 'http://user:pass@rooms.example.test', null, 42]) await refuses(wrong, /ที่อยู่ไม่ถูกต้อง/);
  await refuses((await startF(t, time, { env: {} })).url, /F-01 .*SYSTEM_URL/);
  const answers = other => serve(t, async () => other());
  await refuses((await answers(() => text('<h1>เว็บอื่น</h1>'))).url, /ไม่ใช่แอป Freestyle/);
  await refuses((await answers(() => text('404', 404))).url, /ไม่ใช่แอป Freestyle/);
  await refuses((await answers(() => new Response('{"code":"B-01","name":"x","connected":true}'))).url, /ไม่ใช่แอป Freestyle/);
  await refuses((await answers(() => new Response('{"code":"F-01","name":"","connected":true}'))).url, /ไม่ใช่แอป Freestyle/);
  await refuses((await answers(() => new Response(`{"code":"F-01","name":"${'x'.repeat(70_000)}","connected":true}`))).url, /ไม่ใช่แอป Freestyle/);
  const inside = await startF(t, time, { env: { SYSTEM_URL: 'http://127.0.0.1:1' } });
  await refuses((await answers(() => go(`${inside.url}/api/freestyle/about`))).url, /ไม่ใช่แอป Freestyle/);
  const dead = await answers(() => text('x'));
  await dead.close();
  await refuses(dead.url, /เปิดที่อยู่นี้ไม่ได้/);
  assert.equal(main.prisma.freestyleApp.rows.length, before);
});

test('a name with markup in it is shown, not run', async t => {
  const { main, time, env, signIn } = await pair(t);
  const f = await startF(t, time, { code: 'F-03', name: '<img src=x onerror=alert(1)>"\'&', env });
  await main.freestyle.add(f.url);
  const b = browser();
  await signIn(b, '3');
  const at = await b.open(f.url);
  assert.equal(at.status, 403);
  assert.ok(!at.text.includes('<img'));
  assert.match(at.text, /&lt;img src=x onerror=alert\(1\)&gt;/);
  await main.close();
  assert.ok(!(await browser().open(f.url)).text.includes('<img'));
});
