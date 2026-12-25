// FITT Freestyle entrance, the module's side — shipped by Code Runner. Copy it unchanged; do not edit.
//
// This app is a Freestyle module (F-01, F-02, …): an app of its own, with its own accounts
// and data, that people open from the menu of their system's main app. The main app says who
// the person is and whether they may enter; nothing else joins the two. The main app's side
// is freestyle-main.mjs; references/freestyle-apps.md says how each is wired.
//
//   SYSTEM_URL              the main app's address. Both the people's browsers and this app's
//                           server must reach it. Unset: only this app's own sign-in works.
//   ALLOW_INSECURE_COOKIES  "true" only when this app is served over plain http.
//
//   GET /api/freestyle/about     this module's code and name, for the main app to add it.
//   GET /api/freestyle/start     the way in: to the main app and back. ?to= the page to end on.
//   GET /api/freestyle/callback  back from the main app with a ticket; this app's server
//                                exchanges it for who the person is.
//
// While somebody works here the app asks the main app, at most every 5 minutes, whether they
// may stay. Its "no" is out. No answer is not a "no": they stay until 8 hours after its last
// "yes". Browsers share cookies between the ports of one machine, so every cookie of this app
// starts with its code (cookieName): any other name could sign people out of the main app.

import { createHash, randomBytes } from 'node:crypto';

export const ASK_MS = 5 * 60_000;
export const RETRY_MS = 30_000;
export const STAY_MS = 8 * 60 * 60_000;
const DOOR_WAIT_MS = 10_000; // somebody coming in waits this long for the main app to answer
const WORK_WAIT_MS = 5_000; // somebody at work, less: they stay either way
const START = '/api/freestyle/start';
const STATE = /^[01][\w-]{22}$/; // 1: this start is the second try

const hash = value => createHash('sha256').update(value).digest('base64url');
// The browser asking for a page, not a call made for it: Next.js fetches the page a sign-in
// leads to before it sends the browser, and would show what it met on the other site.
const byBrowser = request => Boolean(request.headers.get('accept')?.includes('text/html'));
const notByBrowser = () => new Response('Open this address in a browser.', { status: 406, headers: { 'content-type': 'text/plain; charset=utf-8', 'cache-control': 'no-store' } });
const escapeHtml = s => String(s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);

function page(status, title, message, detail, links) {
  const html = `<!doctype html><html lang="th"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${escapeHtml(title)}</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,sans-serif;background:#f6f7f9;color:#1f2933}main{max-width:34rem;padding:2rem;text-align:center}h1{font-size:1.4rem;margin:0 0 .75rem}p{margin:0 0 1.25rem;line-height:1.6}small{display:block;margin-top:1.75rem;line-height:1.6;color:#52606d;overflow-wrap:anywhere}a{color:#1d5fd1;margin:0 .6rem;display:inline-block}</style></head><body><main><h1>${escapeHtml(title)}</h1><p>${escapeHtml(message)}</p>${links.map(([href, label]) => `<a href="${escapeHtml(href)}">${escapeHtml(label)}</a>`).join('')}<small>${escapeHtml(detail)}</small></main></body></html>`;
  return new Response(html, { status, headers: { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store', 'referrer-policy': 'no-referrer' } });
}

function redirect(location, cookie) {
  const headers = new Headers({ location, 'cache-control': 'no-store', 'referrer-policy': 'no-referrer' });
  if (cookie) headers.append('set-cookie', cookie);
  return new Response(null, { status: 303, headers });
}

// The JSON of an answer; null when it is not JSON or not small.
async function smallJson(message) {
  let text = '';
  const decoder = new TextDecoder();
  for await (const chunk of message.body ?? []) {
    text += decoder.decode(chunk, { stream: true });
    if (text.length > 4096) return null;
  }
  try { return JSON.parse(text); } catch { return null; }
}

function personIn(answer) {
  const u = answer?.user;
  if (!u || typeof u.id !== 'string' || !u.id || typeof u.name !== 'string' || typeof u.email !== 'string' || typeof u.admin !== 'boolean') return null;
  return { id: u.id, name: u.name, email: u.email, admin: u.admin };
}

/**
 * A page of this app, or "/" for anything that would lead to another site.
 * @param {unknown} value
 * @returns {string}
 */
export function localPath(value) {
  try {
    const url = new URL(String(value ?? ''), 'http://here.invalid');
    const path = url.pathname + url.search + url.hash;
    if (url.origin === 'http://here.invalid' && !path.startsWith('//')) return path;
  } catch { /* not an address at all */ }
  return '/';
}

// Where somebody ends after coming in: never the entrance again, nor a page too long to keep.
function wayBack(value) {
  const path = localPath(value);
  return path.startsWith('/api/freestyle/') || path.length > 1500 ? '/' : path;
}

/**
 * code, name and system come from freestyle.json. signInPath: this app's own sign-in page.
 *
 * @typedef {{ id: string, name: string, email: string, admin: boolean }} SystemPerson
 * @param {{
 *   code: string, name: string, system?: string, signInPath?: string,
 *   env?: Record<string, string | undefined>, fetchImpl?: typeof fetch, now?: () => number,
 * }} options
 */
export function createFreestyleApp({ code, name, signInPath = '/login', env = process.env, fetchImpl = (...args) => globalThis.fetch(...args), now = Date.now }) {
  const cookieName = what => `${code.toLowerCase().replace('-', '')}_${what}`;
  const asking = new Map(); // one question per person at a time, however many requests wait for it
  // When to ask again after no answer: about anybody while nothing answers at all, so that not
  // each person waits in turn; else about that one person, so that nobody holds up another.
  let anybodyAt = -Infinity;
  const personAt = new Map();

  // The main app's address: null when unset, "" when it is set to something that is none.
  function systemUrl() {
    const value = (env.SYSTEM_URL ?? '').trim();
    if (!value) return null;
    try {
      const url = new URL(value);
      if (/^https?:$/.test(url.protocol)) return (url.origin + url.pathname).replace(/\/+$/, '');
    } catch { /* not an address */ }
    return '';
  }

  async function ask(what, body, waitMs = DOOR_WAIT_MS) {
    const address = `${systemUrl()}/api/freestyle/${what}`;
    try {
      const answer = await fetchImpl(address, { method: 'POST', headers: { 'content-type': 'application/json', accept: 'application/json' }, body: JSON.stringify(body), redirect: 'manual', cache: 'no-store', signal: AbortSignal.timeout(waitMs) });
      return { status: answer.status, body: await smallJson(answer), got: `${address} → ${answer.status}` };
    } catch (e) {
      return { status: 0, body: null, got: `${address} → ${e?.cause?.code ?? e?.name}` };
    }
  }

  const startPath = (to, again) => `${START}?${new URLSearchParams({ to, ...(again && { again: '1' }) })}`;
  const reserve = [signInPath, 'เข้าด้วยบัญชีผู้ดูแลสำรอง'];
  const noAnswer = (got, to) => page(503, `${code} ติดต่อแอปหลักไม่ได้`, 'ตอนนี้ยังเข้าใช้ไม่ได้ ลองอีกครั้งในอีกสักครู่ ถ้ายังไม่ได้ให้แจ้งผู้ดูแลระบบ',
    `สำหรับผู้ดูแล: เครื่องที่ติดตั้ง ${code} ต้องเปิดที่อยู่ของแอปหลัก (SYSTEM_URL) ได้ ผลที่ได้ตอนนี้: ${got}`, [[startPath(to), 'ลองอีกครั้ง'], reserve]);
  const noAddress = () => page(500, `${code} ยังตั้งค่าไม่ครบ`, 'ที่อยู่ของแอปหลักไม่ถูกต้อง แจ้งผู้ดูแลระบบ',
    'สำหรับผู้ดูแล: ตั้ง SYSTEM_URL เป็นที่อยู่ของแอปหลัก แบบ https://erp.example.com หรือ http://192.168.1.10:3000', [reserve]);

  return {
    /** The name of a cookie of this app: its session's is cookieName("session"). @param {string} what @returns {string} */
    cookieName,

    /** Whether people come in through a main app. @returns {boolean} */
    connected: () => Boolean(systemUrl()),

    /** GET /api/freestyle/about. @returns {Response} */
    about: () => new Response(JSON.stringify({ code, name, connected: Boolean(systemUrl()) }), { headers: { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' } }),

    /**
     * For a request nobody is signed in for: the path of this app to send the browser to, or
     * null when it is a call of the app's own (a link fetched ahead, a server action, fetch).
     * Answer those 401: sent on, they would end on another site and fail without a word.
     * @param {Request} request
     * @returns {string | null}
     */
    wayIn(request) {
      if (!byBrowser(request)) return null;
      const { pathname, search } = new URL(request.url);
      return startPath(pathname + search);
    },

    /** GET /api/freestyle/start. @param {Request} request @returns {Promise<Response>} */
    async start(request) {
      if (!byBrowser(request)) return notByBrowser();
      const system = systemUrl();
      if (system === null) return redirect(signInPath);
      if (!system) return noAddress();
      const { searchParams } = new URL(request.url);
      const to = wayBack(searchParams.get('to'));
      // Asked first whether it is there: with the main app down the person is told so here,
      // beside the reserve administrator's way in, not left on an address that is dead.
      const there = await ask('check', { app: code, grant: 'hello' });
      if (there.status !== 200 || there.body?.active !== false) return noAnswer(there.got, to);
      const state = (searchParams.get('again') === '1' ? '1' : '0') + randomBytes(16).toString('base64url');
      const verifier = randomBytes(32).toString('base64url');
      const secure = env.ALLOW_INSECURE_COOKIES === 'true' ? '' : '; Secure';
      // A cookie for each start, so two tabs opened at once do not undo each other.
      const cookie = `${cookieName('entry')}_${state}=${verifier}.${Buffer.from(to).toString('base64url')}; Path=/api/freestyle; HttpOnly; SameSite=Lax; Max-Age=3600${secure}`;
      return redirect(`${system}/api/freestyle/enter?${new URLSearchParams({ app: code, state, challenge: hash(verifier) })}`, cookie);
    },

    /**
     * GET /api/freestyle/callback. With a user the person is in: start a new session for them
     * that keeps grant and checkedAt, put its cookie on the response, and return it. Without
     * one, return the response as it is.
     * @param {Request} request
     * @returns {Promise<{ response: Response, user?: SystemPerson, grant?: string, checkedAt?: Date }>}
     */
    async callback(request) {
      const system = systemUrl();
      if (!system) return { response: system === null ? redirect(signInPath) : noAddress() };
      const { searchParams } = new URL(request.url);
      const state = searchParams.get('state') ?? '', again = state.startsWith('1');
      const cookie = `${cookieName('entry')}_${state}`;
      const kept = STATE.test(state) ? request.headers.get('cookie')?.split(/;\s*/).find(c => c.startsWith(`${cookie}=`))?.slice(cookie.length + 1) : undefined;
      if (!kept) {
        // The sign-in took too long, or this app is known to the main app by another name than
        // the one the person used. A second start puts either right.
        if (!again) return { response: redirect(startPath('/', true)) };
        return { response: page(400, `เข้า ${code} ไม่สำเร็จ`, 'เบราว์เซอร์ไม่ได้ส่งคุกกี้ของแอปนี้กลับมา อนุญาตคุกกี้ของที่อยู่นี้ แล้วลองอีกครั้ง',
          'สำหรับผู้ดูแล: ถ้าเปิดแอปนี้ผ่าน http ธรรมดา ให้ตั้ง ALLOW_INSECURE_COOKIES เป็น true', [[START, 'ลองอีกครั้ง'], reserve]) };
      }
      const [verifier, way = ''] = kept.split('.');
      const to = wayBack(Buffer.from(way, 'base64url').toString());
      // The date too: Next.js drops Max-Age=0 from a line when the app sets cookies of its own.
      const done = `${cookie}=; Path=/api/freestyle; Expires=${new Date(0).toUTCString()}; Max-Age=0`;
      const got = await ask('exchange', { app: code, ticket: searchParams.get('ticket') ?? '', verifier });
      if (got.status === 403 && got.body?.error === 'refused') {
        if (!again) return { response: redirect(startPath(to, true), done) };
        return { response: page(403, `เข้า ${code} ไม่สำเร็จ`, 'แอปหลักไม่รับรองการเข้าใช้ครั้งนี้ ลองอีกครั้ง ถ้ายังไม่ได้ให้แจ้งผู้ดูแลระบบ',
          'สำหรับผู้ดูแล: SYSTEM_URL ต้องเป็นที่อยู่ของแอปหลักตัวเดียวกับที่ผู้ใช้เปิดอยู่', [[startPath(to), 'ลองอีกครั้ง'], reserve]) };
      }
      const user = got.status === 200 ? personIn(got.body) : null, grant = got.body?.grant;
      if (!user || typeof grant !== 'string' || !grant) return { response: noAnswer(got.got, to) };
      return { response: redirect(to, done), user, grant, checkedAt: new Date(now()) };
    },

    /**
     * Call wherever the app finds out who is signed in, before serving them. active false: end
     * the session. checkedAt and user, when given: save them, the person as they are now.
     * A session without a grant is the reserve administrator's: never asked about.
     * @param {{ grant?: string | null, checkedAt?: Date | string | number | null }} session
     * @returns {Promise<{ active: boolean, checkedAt?: Date, user?: SystemPerson }>}
     */
    async stillIn({ grant, checkedAt }) {
      if (!grant) return { active: true };
      const since = now() - new Date(checkedAt ?? NaN).getTime();
      if (since < ASK_MS) return { active: true };
      if (now() >= Math.max(anybodyAt, personAt.get(grant) ?? -Infinity)) {
        if (!asking.has(grant)) asking.set(grant, ask('check', { app: code, grant }, WORK_WAIT_MS).finally(() => asking.delete(grant)));
        const { status, body } = await asking.get(grant);
        const user = personIn(body);
        if (status === 200 && body?.active === false) return { active: false };
        if (status === 200 && body?.active === true && user) return { active: true, checkedAt: new Date(now()), user };
        for (const [g, at] of personAt) if (at <= now()) personAt.delete(g);
        if (status) personAt.set(grant, now() + RETRY_MS); else anybodyAt = now() + RETRY_MS;
      }
      return { active: since < STAY_MS };
    },
  };
}
