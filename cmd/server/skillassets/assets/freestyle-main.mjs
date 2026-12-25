// FITT Freestyle entrance, the main app's side — shipped by Code Runner. Copy it unchanged; do not edit.
//
// A Freestyle module (F-01, F-02, …) is an app of its own that people open from this app's
// menu. This app tells it who the person is and whether they may enter; nothing else joins
// the two. The module's side is freestyle-app.mjs; references/freestyle-apps.md says how each
// is wired.
//
//   GET  /api/freestyle/enter     the person's browser, sent here by the module. Signed in
//                                 and allowed: back to the module's address with a ticket.
//   POST /api/freestyle/exchange  the module's server: the ticket for who the person is.
//   POST /api/freestyle/check     the module's server, at most every 5 minutes for each
//                                 person at work in it: may they stay?
//
// A ticket is good once, for a minute, for one module and for the browser that started. The
// database holds hashes of tickets and grants, never the thing itself.

import { createHash, randomBytes } from 'node:crypto';

export const TICKET_MS = 60_000;
export const ENTRY_MS = 7 * 24 * 60 * 60_000;
const TIMEOUT_MS = 5_000;
const CODE = /^F-\d{2}$/;

const hash = value => createHash('sha256').update(value).digest('base64url');
const random = () => randomBytes(32).toString('base64url');
const json = (status, body) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' } });
const redirect = location => new Response(null, { status: 303, headers: { location, 'cache-control': 'no-store', 'referrer-policy': 'no-referrer' } });
// The browser asking for a page, not a call made for it: Next.js fetches the page a sign-in
// leads to before it sends the browser, and would show what it met on the other site.
const byBrowser = request => Boolean(request.headers.get('accept')?.includes('text/html'));
const notByBrowser = () => new Response('Open this address in a browser.', { status: 406, headers: { 'content-type': 'text/plain; charset=utf-8', 'cache-control': 'no-store' } });
const escapeHtml = s => String(s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);

function page(status, title, message) {
  const html = `<!doctype html><html lang="th"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${escapeHtml(title)}</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font-family:system-ui,sans-serif;background:#f6f7f9;color:#1f2933}main{max-width:32rem;padding:2rem;text-align:center}h1{font-size:1.4rem;margin:0 0 .75rem}p{margin:0 0 1.25rem;line-height:1.6}a{color:#1d5fd1}</style></head><body><main><h1>${escapeHtml(title)}</h1><p>${escapeHtml(message)}</p><a href="/">กลับหน้าเมนู</a></main></body></html>`;
  return new Response(html, { status, headers: { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store', 'referrer-policy': 'no-referrer' } });
}

// The JSON of a request or an answer; null when it is not JSON or not small.
async function smallJson(message) {
  let text = '';
  const decoder = new TextDecoder();
  for await (const chunk of message.body ?? []) {
    text += decoder.decode(chunk, { stream: true });
    if (text.length > 4096) return null;
  }
  try { return JSON.parse(text); } catch { return null; }
}

async function wordsOf(request, names) {
  const body = await smallJson(request);
  return body && names.every(n => typeof body[n] === 'string' && body[n]) ? body : null;
}

function siteAddress(value) {
  try {
    const url = new URL(String(value ?? '').trim());
    return /^https?:$/.test(url.protocol) && !url.username && !url.password ? url.origin : null;
  } catch { return null; }
}

/**
 * A page of this app, or "/" for anything that would lead to another site. The sign-in page
 * sends people on to localPath(next), never to next itself.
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

/**
 * who(userId, code) is the app's own answer to "may this person enter that module": their
 * name, e-mail and whether they are an administrator of this app, or null when they may not
 * enter (no right, account closed, no such person). It is asked at every entry and check.
 *
 * @param {{
 *   prisma: any,
 *   who: (userId: string, code: string) => Promise<{ name: string, email: string | null, admin: boolean } | null>,
 *   fetchImpl?: typeof fetch,
 *   now?: () => number,
 * }} options
 */
export function createFreestyleMain({ prisma, who, fetchImpl = (...args) => globalThis.fetch(...args), now = Date.now }) {
  async function personOf(grant, code) {
    const entry = await prisma.freestyleEntry.findUnique({ where: { grantHash: hash(grant) } });
    if (!entry || entry.appCode !== code || entry.endedAt || entry.createdAt.getTime() <= now() - ENTRY_MS) return null;
    if (!(await prisma.freestyleApp.findUnique({ where: { code } }))) return null;
    const person = await who(entry.userId, code);
    // Cut to a length the module always takes: an answer it cannot read is none.
    return person ? { id: entry.userId, name: String(person.name ?? '').slice(0, 200), email: String(person.email ?? '').slice(0, 320), admin: person.admin === true } : null;
  }

  // Asks the site at an address which module it is. Its errors are for the administrator.
  async function moduleAt(address) {
    const site = siteAddress(address);
    if (!site) throw new Error('ที่อยู่ไม่ถูกต้อง ใส่แบบ https://rooms.example.com หรือ http://192.168.1.10:3001');
    let about = null;
    try {
      const answer = await fetchImpl(`${site}/api/freestyle/about`, { headers: { accept: 'application/json' }, redirect: 'manual', cache: 'no-store', signal: AbortSignal.timeout(TIMEOUT_MS) });
      if (answer.status === 200) about = await smallJson(answer);
    } catch (e) {
      throw new Error(`แอปหลักเปิดที่อยู่นี้ไม่ได้ (${e?.cause?.code ?? e?.name}) ตรวจว่าแอปทำงานอยู่ และเครื่องที่ติดตั้งแอปหลักเปิด ${site} ได้`);
    }
    const code = about?.code, name = typeof about?.name === 'string' ? about.name.trim() : '';
    if (!CODE.test(code) || !name) throw new Error('ที่อยู่นี้ไม่ใช่แอป Freestyle (F-01, F-02, …)');
    if (about.connected !== true) throw new Error(`${code} ยังไม่รู้ที่อยู่ของแอปหลัก ตั้ง SYSTEM_URL ให้ ${code} แล้วลองอีกครั้ง`);
    return { code, name, address: site };
  }

  async function inMenu(app) {
    await prisma.freestyleApp.upsert({ where: { code: app.code }, create: app, update: { name: app.name, address: app.address } });
    return app;
  }

  return {
    /**
     * GET /api/freestyle/enter. person: who is signed in here, or null (also for somebody who
     * still has to change a first password or pass a second factor). signIn: the sign-in
     * page's address up to where the way back goes.
     * @param {Request} request
     * @param {{ userId: string | number, sessionId?: string | null } | null} person
     * @param {string} [signIn]
     * @returns {Promise<Response>}
     */
    async enter(request, person, signIn = '/login?next=') {
      if (!byBrowser(request)) return notByBrowser();
      const url = new URL(request.url);
      const [code, state, challenge] = ['app', 'state', 'challenge'].map(k => url.searchParams.get(k) ?? '');
      if (!CODE.test(code) || !/^[\w-]{20,64}$/.test(state) || !/^[\w-]{43}$/.test(challenge)) {
        return page(400, 'ลิงก์เข้าแอปไม่ครบ', 'เปิดแอปจากเมนูอีกครั้ง');
      }
      if (!person) return redirect(signIn + encodeURIComponent(url.pathname + url.search));
      const app = await prisma.freestyleApp.findUnique({ where: { code } });
      if (!app) return page(404, `ไม่มี ${code} ในเมนูของระบบนี้`, 'ผู้ดูแลระบบเพิ่มแอปได้ที่หน้าผู้ใช้และสิทธิ์ (A-02)');
      const userId = String(person.userId);
      if (!(await who(userId, code))) return page(403, `คุณยังไม่มีสิทธิ์เข้า ${code} ${app.name}`, 'ขอสิทธิ์จากผู้ดูแลระบบ แล้วเปิดแอปอีกครั้ง');
      const ticket = random();
      await prisma.freestyleEntry.deleteMany({ where: { createdAt: { lt: new Date(now() - ENTRY_MS) } } });
      await prisma.freestyleEntry.create({ data: { appCode: code, userId, sessionId: person.sessionId ?? null, challenge, ticketHash: hash(ticket), createdAt: new Date(now()) } });
      // Only to the address an administrator saved, whatever the link says.
      return redirect(`${app.address}/api/freestyle/callback?${new URLSearchParams({ ticket, state })}`);
    },

    /** POST /api/freestyle/exchange. @param {Request} request @returns {Promise<Response>} */
    async exchange(request) {
      const asked = await wordsOf(request, ['app', 'ticket', 'verifier']);
      if (!asked) return json(400, { error: 'bad_request' });
      const grant = random();
      // One statement claims the ticket: of any number of requests with it, one gets in.
      const { count } = await prisma.freestyleEntry.updateMany({
        where: { ticketHash: hash(asked.ticket), appCode: asked.app, challenge: hash(asked.verifier), grantHash: null, endedAt: null, createdAt: { gt: new Date(now() - TICKET_MS) } },
        data: { grantHash: hash(grant) },
      });
      const user = count === 1 ? await personOf(grant, asked.app) : null;
      return user ? json(200, { user, grant }) : json(403, { error: 'refused' });
    },

    /** POST /api/freestyle/check. @param {Request} request @returns {Promise<Response>} */
    async check(request) {
      const asked = await wordsOf(request, ['app', 'grant']);
      if (!asked) return json(400, { error: 'bad_request' });
      const user = await personOf(asked.grant, asked.app);
      return json(200, user ? { active: true, user } : { active: false });
    },

    /**
     * Call wherever this app ends sessions on purpose: signing out (that session's id), a new
     * password or an administrator's decision (the user's id). Not when a session runs out.
     * @param {{ sessionId?: string | null, userId?: string | number | null }} whose
     * @returns {Promise<void>}
     */
    async signOut({ sessionId, userId }) {
      const whose = sessionId ? { sessionId } : userId ? { userId: String(userId) } : null;
      if (!whose) return; // nobody was signed in; an empty filter would end everybody's
      await prisma.freestyleEntry.updateMany({ where: { ...whose, endedAt: null }, data: { endedAt: new Date(now()) } });
    },

    /**
     * Puts the module at an address in the menu. For administrators only, like move: both
     * throw an Error whose message is for the administrator. A module that is in the menu
     * keeps its address: people sent to another site would tell it who they are.
     * @param {unknown} address
     * @returns {Promise<{ code: string, name: string, address: string }>}
     */
    async add(address) {
      const app = await moduleAt(address);
      const had = await prisma.freestyleApp.findUnique({ where: { code: app.code } });
      if (had && had.address !== app.address) throw new Error(`${app.code} อยู่ในเมนูแล้วที่ ${had.address} ถ้าย้ายเครื่องแล้ว ให้เปลี่ยนที่อยู่ของ ${app.code} แทนการเพิ่มใหม่`);
      return inMenu(app);
    },

    /**
     * Gives a module in the menu the address it moved to.
     * @param {string} code
     * @param {unknown} address
     * @returns {Promise<{ code: string, name: string, address: string }>}
     */
    async move(code, address) {
      if (!(await prisma.freestyleApp.findUnique({ where: { code } }))) throw new Error(`${code} ยังไม่อยู่ในเมนู`);
      const app = await moduleAt(address);
      if (app.code !== code) throw new Error(`ที่อยู่นี้เป็นของ ${app.code} ไม่ใช่ ${code}`);
      return inMenu(app);
    },

    /**
     * The menu's Freestyle group for one person: the modules they may enter. Each opens in a
     * new tab with a plain <a href target="_blank" rel="noopener">.
     * @param {string | number} userId
     * @returns {Promise<{ code: string, name: string, href: string }[]>}
     */
    async appsFor(userId) {
      const apps = await prisma.freestyleApp.findMany({ orderBy: { code: 'asc' } });
      const allowed = await Promise.all(apps.map(app => who(String(userId), app.code)));
      return apps.filter((_, i) => allowed[i]).map(({ code, name, address }) => ({ code, name, href: `${address}/api/freestyle/start` }));
    },
  };
}
