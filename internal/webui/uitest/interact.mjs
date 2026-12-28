// Drive the real webui in headless Chrome over CDP: toggles + drag-resize.
// Assertions, not eyeballs — run: node interact.mjs <url>
// Requires chrome with --remote-debugging-port=9223 (see make ui-test).
import { mkdirSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
const CDP_PORT = Number(process.env.UI_CDP_PORT || 9223);
const APP = process.argv[2] || 'http://127.0.0.1:8787/';
const sleep = (ms) => new Promise(r => setTimeout(r, ms));

// The model behind the page. It refuses every request for good, so a turn
// ends at once, in an error. A port nobody listens on does not do that: a
// refused connection is retried for minutes, and the turn stayed busy
// through every later check.
if (process.env.UI_MODEL_PORT) {
  const model = createServer((req, res) => {
    req.resume();
    res.writeHead(400, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ error: { message: 'the ui-test model answers nothing' } }));
  });
  await new Promise((ok, no) => model.once('error', no).listen(Number(process.env.UI_MODEL_PORT), '127.0.0.1', ok));
}

async function getWsUrl() {
  for (let i = 0; i < 40; i++) {
    try {
      const r = await fetch(`http://127.0.0.1:${CDP_PORT}/json/new?${APP}`, { method: 'PUT' });
      return (await r.json()).webSocketDebuggerUrl;
    } catch (_) { await sleep(250); }
  }
  throw new Error('chrome not up');
}

const ws = new WebSocket(await getWsUrl());
await new Promise(r => ws.onopen = r);
let seq = 0;
const pending = new Map();
// Every uncaught exception the page throws during the run, from any of
// its scripts: a name left behind when code moves between files is a
// ReferenceError only when that path runs.
const pageErrors = [];
ws.onmessage = (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
  // A reload with a draft or a running turn asks "Leave site?" (beforeunload);
  // nobody is there to answer in a headless run, so leave.
  if (m.method === 'Page.javascriptDialogOpening') cmd('Page.handleJavaScriptDialog', { accept: true });
  if (m.method === 'Runtime.exceptionThrown') {
    const d = m.params.exceptionDetails;
    pageErrors.push((d.exception && d.exception.description || d.text || '').split('\n')[0]);
  }
};
const cmd = (method, params = {}) => new Promise((res) => {
  const id = ++seq;
  pending.set(id, res);
  ws.send(JSON.stringify({ id, method, params }));
});
const evaljs = async (expression) => {
  const r = await cmd('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
  if (r.result.exceptionDetails) throw new Error('page JS error: ' + JSON.stringify(r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text));
  return r.result.result.value;
};

await cmd('Runtime.enable');
await cmd('Page.enable');
await sleep(2500); // let app.js boot, SSE settle
const results = [];
const check = (name, ok, extra = '') => { results.push(`${ok ? 'PASS' : 'FAIL'} ${name}${extra ? ' — ' + extra : ''}`); if (process.env.UI_LIVE) console.error(results[results.length-1]); };

// 0. the page carries the server's stamped build (stale-UI toast data)
check('build stamped into page', await evaljs(`window.__janetUIBuild && window.__janetUIBuild !== "__JANET_UI_BUILD__"`), await evaljs(`window.__janetUIBuild`));

// 0b. HTML pages (render_html): the frame is sandboxed without
// allow-same-origin, loads through the cookie the page already holds, and
// the script inside it cannot read this document or call the API.
const sessionsDir = process.argv[3];
if (sessionsDir) {
  const sid = await evaljs(`fetch('/api/state').then(r => r.json()).then(j => j.hello.session)`);
  mkdirSync(sessionsDir, { recursive: true });
  writeFileSync(`${sessionsDir}/${sid}.page-1.html`, `<!doctype html><html><head><title>probe</title></head><body><h1 id="h">probe</h1><a id="lnk" href="https://example.invalid/">out</a><script>
const r = {};
try { r.parentDoc = 'read:' + String(parent.document.title); } catch (e) { r.parentDoc = 'blocked:' + e.name; }
try { r.parentCookie = 'read:' + String(parent.document.cookie); } catch (e) { r.parentCookie = 'blocked:' + e.name; }
try { r.cookie = 'read:' + document.cookie; } catch (e) { r.cookie = 'blocked:' + e.name; }
try { r.storage = 'read:' + localStorage.length; } catch (e) { r.storage = 'blocked:' + e.name; }
try { r.topApp = 'read:' + String(top.JanetPages); } catch (e) { r.topApp = 'blocked:' + e.name; }
r.theme = document.documentElement.getAttribute('data-theme');
r.scheme = getComputedStyle(document.documentElement).colorScheme;
document.addEventListener('click', (e) => e.preventDefault());
document.getElementById('lnk').click();
r.target = document.getElementById('lnk').getAttribute('target');
new MutationObserver(() => parent.postMessage({ type: 'probe2', theme: document.documentElement.getAttribute('data-theme') }, '*')).observe(document.documentElement, { attributes: true });
fetch('/api/state').then(x => { r.fetch = 'status:' + x.status; }).catch(() => { r.fetch = 'blocked'; }).finally(() => parent.postMessage({ type: 'probe', r }, '*'));
</script></body></html>`);
  const probe = await evaljs(`new Promise((done) => {
    window.addEventListener('message', (ev) => { if (ev.data && ev.data.type === 'probe') done(ev.data.r); });
    const icon = () => '';
    const n = document.createElement('article');
    n.id = 'page-probe';
    document.getElementById('log').appendChild(n);
    JanetPages.build(n, { id: 'probe', kind: 'page', data: { sid: ${JSON.stringify(sid)}, n: 1, title: 'Probe page' } }, icon);
    setTimeout(() => done({ timeout: true }), 8000);
  })`);
  const fr = await evaljs(`(() => { const f = document.querySelector('#page-probe iframe'); return { sandbox: f.getAttribute('sandbox'), src: f.getAttribute('src') }; })()`);
  const tokens = (fr.sandbox || '').split(/\s+/);
  check('page frame is sandboxed with scripts but never allow-same-origin', tokens.includes('allow-scripts') && !tokens.includes('allow-same-origin') && !tokens.includes('allow-forms') && !tokens.includes('allow-top-navigation'), fr.sandbox);
  check('page frame URL carries no token', !/token/i.test(fr.src), fr.src);
  check('page loads and its script runs (cookie auth reaches the frame)', !probe.timeout && probe.theme !== undefined, JSON.stringify(probe));
  check('script in the page cannot read the parent document, its cookie or the app', /^blocked:/.test(probe.parentDoc) && /^blocked:/.test(probe.parentCookie) && /^blocked:/.test(probe.topApp), JSON.stringify(probe));
  check('page has an opaque origin: no cookie or storage of its own', /^blocked:/.test(probe.cookie) && /^blocked:/.test(probe.storage), JSON.stringify(probe));
  check('page cannot call the janetcode API (CSP connect-src none)', probe.fetch === 'blocked', JSON.stringify(probe));
  const appTheme = await evaljs(`document.documentElement.dataset.theme`);
  check('page receives the current theme and links open in a new tab', probe.theme === appTheme && probe.scheme === appTheme && probe.target === '_blank', JSON.stringify(probe));
  // A theme switch reaches the open page through the bridge, no reload.
  const flip = await evaljs(`new Promise((done) => {
    const want = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
    window.addEventListener('message', function once(ev) { if (ev.data && ev.data.type === 'probe2') { window.removeEventListener('message', once); done({ want, got: ev.data.theme }); } });
    JanetPages.setTheme(want);
    setTimeout(() => done({ want, got: 'timeout' }), 3000);
  })`);
  check('a theme switch reaches an open page', flip.want === flip.got, JSON.stringify(flip));
  const full = await evaljs(`(async () => {
    const wait = () => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
    const n = document.getElementById('page-probe');
    n.querySelector('.page-full').click(); await wait();
    const b = n.getBoundingClientRect();
    const on = n.classList.contains('full') && b.width >= innerWidth - 1 && b.height >= innerHeight - 1;
    n.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); await wait();
    return { on, off: !n.classList.contains('full'), w: b.width, h: b.height };
  })()`);
  check('page expands to full screen and closes on Escape', full.on && full.off, JSON.stringify(full));
  await evaljs(`document.getElementById('page-probe').remove(); 1`);
}

// 1. handles exist and are visible
// The empty page's chips are read from the repository the server runs in
// (this one), and a chip puts its prompt in the input.
const chip = await evaljs(`new Promise((done) => setTimeout(() => {
  const bs = [...document.querySelectorAll('#empty .chip')];
  const c = bs.find((b) => b.textContent === 'Check the last commit');
  if (c) c.click();
  const t = document.getElementById('input'), v = t.value; t.value = '';
  done({ labels: bs.map((b) => b.textContent), prompt: v });
}, 800))`);
check('empty-page chips come from the project', chip.labels.length === 4 && /^Explain what commit [0-9a-f]{7,} /.test(chip.prompt), JSON.stringify(chip));
check('nav handle visible', await evaljs(`!!document.getElementById('nav-resize') && getComputedStyle(document.getElementById('nav-resize')).cursor === 'col-resize'`));

// 2. nav drag +80px
const navBefore = await evaljs(`document.querySelector('.nav').getBoundingClientRect().width`);
let h = await evaljs(`(() => { const r = document.getElementById('nav-resize').getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + 200 }; })()`);
await cmd('Input.dispatchMouseEvent', { type: 'mousePressed', x: h.x, y: h.y, button: 'left', buttons: 1, clickCount: 1 });
for (let i = 1; i <= 8; i++) await cmd('Input.dispatchMouseEvent', { type: 'mouseMoved', x: h.x + i * 10, y: h.y, button: 'left', buttons: 1 });
await cmd('Input.dispatchMouseEvent', { type: 'mouseReleased', x: h.x + 80, y: h.y, button: 'left', buttons: 0, clickCount: 1 });
const navVar = await evaljs(`getComputedStyle(document.documentElement).getPropertyValue('--nav-w').trim()`);
check('nav drag widens rail', Math.abs(parseInt(navVar) - (navBefore + 80)) <= 2, `--nav-w=${navVar}, was ${navBefore}`);

// 3. nav double-click resets
h = await evaljs(`(() => { const r = document.getElementById('nav-resize').getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + 200 }; })()`);
await cmd('Input.dispatchMouseEvent', { type: 'mousePressed', x: h.x, y: h.y, button: 'left', buttons: 1, clickCount: 1 });
await cmd('Input.dispatchMouseEvent', { type: 'mouseReleased', x: h.x, y: h.y, button: 'left', buttons: 0, clickCount: 1 });
await cmd('Input.dispatchMouseEvent', { type: 'mousePressed', x: h.x, y: h.y, button: 'left', buttons: 1, clickCount: 2 });
await cmd('Input.dispatchMouseEvent', { type: 'mouseReleased', x: h.x, y: h.y, button: 'left', buttons: 0, clickCount: 2 });
const navAfterReset = await evaljs(`getComputedStyle(document.documentElement).getPropertyValue('--nav-w').trim()`);
check('nav dbl-click resets', Math.abs(parseInt(navAfterReset) - 276) <= 1, `--nav-w=${navAfterReset}`);

// 4. work drawer toggle (was covered by its own drawer). Start closed: a
// profile that remembers it open would make the first click close it.
await evaljs(`(() => { const s = document.querySelector('.shell'); if (!s.classList.contains('work-collapsed')) document.getElementById('work-toggle').click(); return 1; })()`);
await sleep(300);
await evaljs(`document.getElementById('work-toggle').click()`);
await sleep(400);
const workOpen = await evaljs(`!document.querySelector('.shell').classList.contains('work-collapsed') && getComputedStyle(document.getElementById('work')).transform === 'none'`);
check('work drawer opens from header toggle', workOpen);
const workBefore = await evaljs(`document.getElementById('work').getBoundingClientRect().width`);

// 5. drag the work drawer wider by 60px (drag left = wider)
h = await evaljs(`(() => { const r = document.getElementById('work-resize').getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + 200 }; })()`);
await cmd('Input.dispatchMouseEvent', { type: 'mousePressed', x: h.x, y: h.y, button: 'left', buttons: 1, clickCount: 1 });
// a profile that remembers a wide drawer is at the cap: drag it narrower
const wd = workBefore > 440 ? -1 : 1;
for (let i = 1; i <= 6; i++) await cmd('Input.dispatchMouseEvent', { type: 'mouseMoved', x: h.x - wd * i * 10, y: h.y, button: 'left', buttons: 1 });
await cmd('Input.dispatchMouseEvent', { type: 'mouseReleased', x: h.x - wd * 60, y: h.y, button: 'left', buttons: 0, clickCount: 1 });
const workAfter = await evaljs(`document.getElementById('work').getBoundingClientRect().width`);
check('work drawer drag resizes', Math.abs(workAfter - (workBefore + wd * 60)) <= 2, `${workBefore} -> ${workAfter}`);

// 6. work drawer closes again from the same toggle
await evaljs(`document.getElementById('work-toggle').click()`);
await sleep(400);
const workClosed = await evaljs(`document.querySelector('.shell').classList.contains('work-collapsed')`);
check('work drawer hides again', workClosed);

// 7. preview toggle both ways (was stuck: read hidden attr)
await evaljs(`document.getElementById('preview-toggle').click()`);
await sleep(400);
check('preview opens', await evaljs(`document.querySelector('.shell').classList.contains('pv-open') && getComputedStyle(document.getElementById('preview')).transform === 'none'`));
await evaljs(`document.getElementById('preview-toggle').click()`);
await sleep(400);
check('preview hides again', await evaljs(`!document.querySelector('.shell').classList.contains('pv-open')`));

// 8. the thread stays pinned to its tail while content grows under it
const grow = (n) => evaljs(`(() => { const log = document.getElementById('log'); for (let i = 0; i < ${n}; i++) { const d = document.createElement('div'); d.className = 'turn'; d.style.height = '120px'; d.textContent = 'filler ' + i; log.appendChild(d); } return 1; })()`);
const gap = () => evaljs(`(() => { const el = document.getElementById('chat-view'); return el.scrollHeight - el.scrollTop - el.clientHeight; })()`);
await evaljs(`document.getElementById('empty').hidden = true; 1`);
await grow(20);
await sleep(150);
check('pinned thread follows growth', (await gap()) < 2, `gap=${await gap()}`);
await grow(5);
await sleep(150);
check('pinned thread follows again', (await gap()) < 2, `gap=${await gap()}`);

// 8b. live thinking is a short window anchored to its newest line, not a
// two-line fragment: the last line is on screen, the first scrolled off.
const live = await evaljs(`(() => {
  const n = document.createElement('div'); n.className = 'turn thought';
  const lines = Array.from({length: 20}, (_, i) => 'thinking line ' + i).join('\\n');
  n.innerHTML = '<span class="lbl">Thinking</span><div class="thought-live"><pre class="thought-body"></pre></div>';
  n.querySelector('pre').textContent = lines;
  document.getElementById('log').appendChild(n);
  const box = n.querySelector('.thought-live').getBoundingClientRect();
  const pre = n.querySelector('pre').getBoundingClientRect();
  const lh = parseFloat(getComputedStyle(n.querySelector('pre')).lineHeight) || 16;
  const r = { boxH: box.height, lh, lastVisible: Math.abs(pre.bottom - box.bottom) < 1, firstHidden: pre.top < box.top - lh };
  n.remove();
  return r;
})()`);
check('live thinking shows its newest lines', live.lastVisible && live.firstHidden && live.boxH > 3 * live.lh && live.boxH < 8 * live.lh, JSON.stringify(live));

// 9. scrolling up unpins: further growth leaves the reader where they are
await evaljs(`(() => { const el = document.getElementById('chat-view'); el.scrollTop = 200; el.dispatchEvent(new Event('scroll')); return 1; })()`);
await sleep(100);
await grow(5);
await sleep(150);
const top = await evaljs(`document.getElementById('chat-view').scrollTop`);
check('reader scrolled up stays put', Math.abs(top - 200) <= 2, `scrollTop=${top}`);
check('jump-to-latest offered when away', await evaljs(`!document.getElementById('to-latest').hidden`));

// 10. messages and composer share one column, drawer open or not
const edges = () => evaljs(`(() => { const a = document.getElementById('log').getBoundingClientRect(), b = document.getElementById('composer').getBoundingClientRect(); return [Math.round(a.left - b.left), Math.round(a.right - b.right)]; })()`);
let e = await edges();
check('composer aligned with thread', Math.abs(e[0]) <= 1 && Math.abs(e[1]) <= 1, JSON.stringify(e));
await evaljs(`document.getElementById('work-toggle').click()`);
await sleep(450);
e = await edges();
check('composer aligned with drawer open', Math.abs(e[0]) <= 1 && Math.abs(e[1]) <= 1, JSON.stringify(e));
await evaljs(`document.getElementById('work-toggle').click()`);
await sleep(450);
check('closed drawer is not rendered', await evaljs(`getComputedStyle(document.getElementById('work')).visibility === 'hidden'`));

// 11. no text glyph stands in for an icon on a header, rail or composer button
const glyphs = await evaljs(`[...document.querySelectorAll('.top button, .nav-foot button, .composer-bar button, .findbar button, #to-latest')].filter(b => !b.querySelector('svg') && !/[A-Za-z]/.test(b.textContent)).map(b => b.id || b.className)`);
check('icon buttons draw SVG, not glyphs', glyphs.length === 0, glyphs.join(','));

// 11b. the vendored faces load and are the ones in use
check('Inter and JetBrains Mono load', await evaljs(`document.fonts.ready.then(() => document.fonts.check('14px Inter') && document.fonts.check('14px "JetBrains Mono"') && [...document.fonts].some(f => f.family.replace(/"/g, '') === 'Inter' && f.status === 'loaded'))`));
check('body text uses Inter', await evaljs(`getComputedStyle(document.body).fontFamily.startsWith('Inter')`));

// 12. phone width: the rail starts shut, and a tap on the dim closes it
await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
await evaljs(`localStorage.setItem('janetcode-nav-collapsed', ''); location.reload(); 1`);
await sleep(2000);
check('phone rail starts closed', await evaljs(`document.querySelector('.shell').classList.contains('nav-collapsed')`));
const phoneEmpty = await evaljs(`(() => {
  const chips = document.querySelector('#empty .chips');
  const last = chips.lastElementChild.getBoundingClientRect();
  const composer = document.getElementById('composer').getBoundingClientRect();
  return { columns: getComputedStyle(chips).gridTemplateColumns.split(' ').length, inside: last.right <= innerWidth && last.left >= 0, clear: last.bottom < composer.top };
})()`);
check('phone empty state uses one column and clears the composer', phoneEmpty.columns === 1 && phoneEmpty.inside && phoneEmpty.clear, JSON.stringify(phoneEmpty));
await evaljs(`document.getElementById('nav-open').click()`);
await sleep(300);
check('phone rail opens', await evaljs(`!document.querySelector('.shell').classList.contains('nav-collapsed')`));
await cmd('Input.dispatchMouseEvent', { type: 'mousePressed', x: 370, y: 400, button: 'left', buttons: 1, clickCount: 1 });
await cmd('Input.dispatchMouseEvent', { type: 'mouseReleased', x: 370, y: 400, button: 'left', buttons: 0, clickCount: 1 });
await sleep(300);
check('tap outside closes phone rail', await evaljs(`document.querySelector('.shell').classList.contains('nav-collapsed')`));
check('phone rail state not persisted', await evaljs(`localStorage.getItem('janetcode-nav-collapsed') === ''`));

// 13. a turn that ends while the tab is in the background marks the tab
// title, and looking at the tab clears it. The stub provider refuses the
// request, so the turn ends fast — in an error, which still ends it.
await cmd('Emulation.setDeviceMetricsOverride', { width: 1280, height: 800, deviceScaleFactor: 1, mobile: false });
await evaljs(`location.reload(); 1`);
await sleep(2000);
await evaljs(`(() => { window.__hidden = false; Object.defineProperty(document, 'hidden', { configurable: true, get: () => window.__hidden }); return 1; })()`);
await evaljs(`(() => { window.__hidden = true; const t = document.getElementById('input'); t.value = 'hello'; t.dispatchEvent(new Event('input', { bubbles: true })); document.getElementById('send').click(); return 1; })()`);
let badged = false;
for (let i = 0; i < 40 && !badged; i++) { await sleep(500); badged = await evaljs(`document.title.startsWith('● ')`); }
check('background turn end badges the tab title', badged, await evaljs(`document.title`));
await evaljs(`(() => { window.__hidden = false; document.dispatchEvent(new Event('visibilitychange')); return 1; })()`);
await sleep(100);
check('looking at the tab clears the badge', await evaljs(`!document.title.startsWith('●')`), await evaljs(`document.title`));

// 14. a permission card with a rule picker does not also print the rule
// on a line of its own; one without a picker still names the rule.
await cmd('Page.enable');
await cmd('Page.addScriptToEvaluateOnNewDocument', { source: `(() => { const ES = window.EventSource; window.EventSource = function (u) { const e = new ES(u); window.__es = e; return e; }; window.EventSource.prototype = ES.prototype; })()` });
await evaljs(`location.reload(); 1`);
await sleep(2000);
const ask = (perm) => evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'permission', permission: ${JSON.stringify(perm)} }) }); const r = document.getElementById('ask-rule'); return { rule: !r.hidden, text: r.textContent, picker: !document.getElementById('ask-rungs').hidden }; })()`);
const withPicker = await ask({ name: 'bash', summary: 'python -m pytest', rule: 'bash(python *)', rungs: [{ rule: 'bash(python -m pytest *)' }, { rule: 'bash(python *)' }], ruleIndex: 1 });
check('rule picker shown without a duplicate rule line', withPicker.picker && !withPicker.rule, JSON.stringify(withPicker));
const noPicker = await ask({ name: 'edit_file', summary: 'a.go', rule: 'edit_file' });
check('rule line shown when there is no picker', !noPicker.picker && noPicker.rule && noPicker.text.includes('edit_file'), JSON.stringify(noPicker));

// 15. a provider failure is laid out as what failed, what to do and the
// code; a failure a retry cannot fix offers no Retry button.
const errCard = (x) => evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'entry', entry: { id: 'e-' + Math.random(), kind: 'error', error: true, text: 'x', data: ${JSON.stringify(x)} } }) }); const n = [...document.querySelectorAll('.turn.err')].pop(); return { head: n.querySelector('.err-head')?.firstChild?.textContent, next: n.querySelector('.err-next')?.textContent, meta: n.querySelector('.err-meta')?.textContent, retry: !!n.querySelector('.retry-btn') }; })()`);
await evaljs(`(() => { const t = document.getElementById('input'); t.value = 'hi'; return 1; })()`);
const auth = await errCard({ headline: 'Authentication failed', next: 'Check the API key for fake in the config file.', code: 'HTTP 401', reason: 'Unauthorized', retry: false });
check('error card reads headline, next step, code', auth.head === 'Authentication failed' && auth.next.startsWith('Check the API key') && auth.meta === 'HTTP 401 · Unauthorized', JSON.stringify(auth));
check('no Retry where a retry cannot help', !auth.retry, JSON.stringify(auth));
const fixed = await evaljs(`(() => {
  window.__es.onmessage({ data: JSON.stringify({ type: 'entry', entry: { id: 'e-fix', kind: 'error', error: true, text: 'x', data: { headline: 'Authentication failed', next: 'Check the API key for OpenRouter in the connection settings.', fix: 'connect' } } }) });
  const b = [...document.querySelectorAll('.turn.err')].pop().querySelector('.fix-btn');
  if (!b) return { button: false };
  b.click();
  return new Promise((done) => setTimeout(() => { const c = document.getElementById('connect'); const open = !c.hidden; document.getElementById('cx-cancel').click(); done({ button: true, label: b.textContent, open }); }, 300));
})()`);
check('a key failure offers a Fix connection button that opens the form', fixed.button && fixed.label === 'Fix connection' && fixed.open, JSON.stringify(fixed));
const connectRace = await evaljs(`(async () => {
  const real = window.fetch;
  window.fetch = (url, opts) => String(url).startsWith('/api/connect') ? new Promise(resolve => setTimeout(() => resolve(new Response(JSON.stringify({ providers: [] }))), 400)) : real(url, opts);
  window.JanetApp.openConnect();
  document.getElementById('cx-cancel').click();
  await new Promise(r => setTimeout(r, 550));
  window.fetch = real;
  return { closed: document.getElementById('connect').hidden, focusStolen: document.activeElement === document.getElementById('cx-provider'), inert: document.querySelector('.shell').inert };
})()`);
check('closing provider setup cancels its pending focus handoff', connectRace.closed && !connectRace.focusStolen && !connectRace.inert, JSON.stringify(connectRace));

// 16. a long working directory keeps its end — the project name — and
// the full path is one hover away.
const cwdShown = await evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'hello', hello: { cwd: '/tmp/claude-1000/-home-x-wspace-janetcode/f8c3ae96/scratchpad/dog/proj/py-bug', cwd_short: '/tmp/claude-1000/-home-x-wspace-janetcode/f8c3ae96/scratchpad/dog/proj/py-bug', model: 'm', provider: 'p', version: window.__janetUIBuild } }) }); const c = document.getElementById('cwd'); return { text: c.textContent, title: c.title }; })()`);
check('long cwd keeps the project end', cwdShown.text === '…/dog/proj/py-bug' && cwdShown.title.endsWith('/py-bug'), JSON.stringify(cwdShown));
check('session times are not set in monospace', await evaljs(`(() => { const d = document.createElement('span'); d.className = 'when'; document.getElementById('sessions').appendChild(d); const f = getComputedStyle(d).fontFamily; d.remove(); return !/Mono|monospace/.test(f); })()`));

// 17. keyboard and screen reader. Every control a pointer can use has a
// name a screen reader can say, and Tab reaches the ones a session needs.
const unnamed = await evaljs(`(() => {
  const vis = (el) => el.offsetParent !== null && getComputedStyle(el).visibility !== 'hidden';
  const nameOf = (el) => {
    if (el.getAttribute('aria-label')) return el.getAttribute('aria-label');
    const by = el.getAttribute('aria-labelledby');
    if (by) return by.split(' ').map(id => document.getElementById(id)?.textContent || '').join(' ').trim();
    if (el.labels && el.labels.length) return [...el.labels].map(l => l.textContent).join(' ').trim();
    return (el.textContent || '').trim() || el.getAttribute('title') || '';
  };
  return [...document.querySelectorAll('button, a[href], input:not([type=hidden]), select, textarea, [role=button], [role=tab]')]
    .filter(vis).filter(el => !nameOf(el)).map(el => el.id || el.className || el.tagName).slice(0, 12);
})()`);
check('every visible control has an accessible name', unnamed.length === 0, JSON.stringify(unnamed));
const landmarks = await evaljs(`(() => ({
  log: document.getElementById('log').getAttribute('role'),
  announcer: document.getElementById('sr-announce')?.getAttribute('aria-live'),
  ask: document.getElementById('ask').getAttribute('role'),
  palette: document.getElementById('palette').getAttribute('role'),
  paletteLabel: document.getElementById('palette').getAttribute('aria-label'),
}))()`);
check('the conversation is a log, announced through one polite live region', landmarks.log === 'log' && landmarks.announcer === 'polite', JSON.stringify(landmarks));
check('the approval card and the palette are labelled dialogs', landmarks.ask === 'alertdialog' && landmarks.palette === 'dialog' && !!landmarks.paletteLabel, JSON.stringify(landmarks));

// Tab from the top of the page: the composer, send, the model, the
// palette, settings and help must all be reachable, each with a visible
// focus ring.
await evaljs(`document.activeElement && document.activeElement.blur(); document.body.focus(); 1`);
const reached = new Set();
let ringless = [];
for (let i = 0; i < 90; i++) {
  await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 });
  await cmd('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9 });
  const f = await evaljs(`(() => { const a = document.activeElement; if (!a || a === document.body) return null; const cs = getComputedStyle(a); return { id: a.id || a.getAttribute('aria-label') || a.className, ring: (cs.outlineStyle !== 'none' && cs.outlineWidth !== '0px') || cs.boxShadow !== 'none' || a.tagName === 'TEXTAREA' }; })()`);
  if (!f) continue;
  reached.add(f.id);
  if (!f.ring) ringless.push(f.id);
}
const need = ['input', 'send', 'model', 'search-btn', 'settings-btn', 'help-btn'];
const missing = need.filter(id => !reached.has(id));
check('Tab reaches the composer, send, model, palette, settings and help', missing.length === 0, 'missing ' + JSON.stringify(missing));
ringless = [...new Set(ringless)];
check('every control Tab lands on shows where focus is', ringless.length === 0, JSON.stringify(ringless.slice(0, 10)));

// The sound setting is a switch: its sentence toggles it, and it says
// its state to assistive tech.
const sw = await evaljs(`(() => {
  const b = document.getElementById('sound-btn');
  const before = b.getAttribute('aria-checked');
  b.closest('label').querySelector('span').click();
  const after = b.getAttribute('aria-checked');
  b.click();
  return { role: b.getAttribute('role'), before, after, back: b.getAttribute('aria-checked') };
})()`);
check('the sound switch toggles from its label and reports aria-checked', sw.role === 'switch' && sw.before === 'false' && sw.after === 'true' && sw.back === 'false', JSON.stringify(sw));

// A dialog opened from the keyboard takes focus, and Escape gives it back
// to the composer.
await evaljs(`document.getElementById('input').focus(); 1`);
await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'k', code: 'KeyK', modifiers: 2, windowsVirtualKeyCode: 75 });
await cmd('Input.dispatchKeyEvent', { type: 'keyUp', key: 'k', code: 'KeyK', modifiers: 2, windowsVirtualKeyCode: 75 });
await sleep(200);
const palOpen = await evaljs(`!document.getElementById('palette').hidden && document.activeElement.id === 'palette-q'`);
await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 });
await cmd('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 });
await sleep(200);
const palBack = await evaljs(`document.getElementById('palette').hidden && document.activeElement.id === 'input'`);
check('Ctrl+K opens the palette with focus in it; Escape returns to the composer', palOpen && palBack, JSON.stringify({ palOpen, palBack }));

const paletteModal = await evaljs(`(async () => {
  const wait = () => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
  const opener = document.getElementById('search-btn');
  opener.focus(); opener.click(); await wait();
  const q = document.getElementById('palette-q');
  q.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }));
  const active = q.getAttribute('aria-activedescendant');
  const option = document.getElementById(active);
  const opened = { inert: document.querySelector('.shell').inert, active, role: option?.getAttribute('role'), selected: option?.getAttribute('aria-selected') };
  q.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }));
  opened.trapped = document.activeElement === q;
  q.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
  await wait();
  return { ...opened, closed: document.getElementById('palette').hidden, restored: document.activeElement === opener, inertAfter: document.querySelector('.shell').inert };
})()`);
check('palette is a focus-trapped listbox and returns to its invoker', paletteModal.inert && paletteModal.trapped && paletteModal.role === 'option' && paletteModal.selected === 'true' && paletteModal.closed && paletteModal.restored && !paletteModal.inertAfter, JSON.stringify(paletteModal));

const settingsState = await evaljs(`(async () => {
  document.getElementById('settings-btn').click();
  await new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
  const states = ['theme', 'density', 'font'].map(name => [...document.querySelectorAll('#' + name + '-seg button')].map(b => b.getAttribute('aria-pressed')));
  document.getElementById('settings-close').click();
  await new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
  return states;
})()`);
check('appearance controls expose their selected state', settingsState.every(rows => rows.filter(v => v === 'true').length === 1), JSON.stringify(settingsState));

// An approval is announced and takes focus — to the card, never to
// Allow, so a stray Enter approves nothing — unless the user is typing.
const perm = (summary) => evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'permission', permission: { name: 'bash', summary: '${summary}', preview: '${summary}' } }) }); return 1; })()`);
await evaljs(`(() => { const t = document.getElementById('input'); t.value = ''; t.focus(); return 1; })()`);
await perm('make test');
await sleep(300);
const askFocus = await evaljs(`({ on: document.activeElement.id, said: document.getElementById('sr-announce')?.textContent || '' })`);
check('an approval is announced and takes focus to the card, not to Allow', askFocus.on === 'ask' && /Approval needed/.test(askFocus.said) && /make test/.test(askFocus.said), JSON.stringify(askFocus));
await evaljs(`document.getElementById('ask').hidden = true; 1`);
await evaljs(`(() => { const t = document.getElementById('input'); t.value = 'half a thought'; t.focus(); return 1; })()`);
await perm('make lint');
await sleep(300);
check('…but not away from a half-typed message', await evaljs(`document.activeElement.id === 'input' && document.getElementById('input').value === 'half a thought'`));
await evaljs(`document.getElementById('ask').hidden = true; document.getElementById('input').value = ''; 1`);

// An approval in a hidden tab raises a desktop notification; a visible
// tab does not need one.
await evaljs(`(() => {
  window.__notes = [];
  window.Notification = function (title, opts) { window.__notes.push({ title, body: opts && opts.body }); };
  window.Notification.permission = 'granted';
  window.Notification.requestPermission = async () => 'granted';
  return 1; })()`);
await evaljs(`(async () => { const b = document.getElementById('notif-btn'); if (!b.classList.contains('on')) b.click(); await new Promise(r => setTimeout(r, 50)); return 1; })()`);
await perm('go vet');
await sleep(200);
const seenVisible = await evaljs(`window.__notes.length`);
await evaljs(`document.getElementById('ask').hidden = true; Object.defineProperty(document, 'hidden', { configurable: true, get: () => true }); 1`);
await perm('go build');
await sleep(200);
const note = await evaljs(`window.__notes[0] || null`);
check('an approval in a hidden tab raises a notification', seenVisible === 0 && note && /approval needed/.test(note.title) && /go build/.test(note.body), JSON.stringify({ seenVisible, note }));
await evaljs(`delete document.hidden; document.getElementById('ask').hidden = true; const b = document.getElementById('notif-btn'); if (b.classList.contains('on')) b.click(); 1`);

// A finished turn is announced once, not token by token.
await evaljs(`(() => { const es = window.__es; es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: true, phase: 'Writing', mode: 'ask' } }) }); es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: false, mode: 'ask', status: 'done in 4s' } }) }); return 1; })()`);
await sleep(300);
const doneSaid = await evaljs(`document.getElementById('sr-announce')?.textContent || ''`);
check('a finished turn is announced', /done in 4s/.test(doneSaid), JSON.stringify(doneSaid));

// The composer mode chip opens the permission menu in place: every mode
// including allow-all is a row, the active one is marked, and picking a
// row drives the same toggle command as the session-panel switches.
await evaljs(`document.getElementById('mode-chip').click()`);
const menu = await evaljs(`(() => { const m = document.getElementById('mode-menu'); return { open: !m.hidden, rows: m.querySelectorAll('[data-key]').length, yolo: !!m.querySelector('[data-key="YOLO"]'), away: !!m.querySelector('[data-key="AWAY"]'), askOn: !!m.querySelector('[data-key="ask"].on') }; })()`);
check('mode chip opens the composer mode menu', menu.open && menu.rows === 7 && menu.yolo && menu.away && menu.askOn, JSON.stringify(menu));
await evaljs(`document.querySelector('#mode-menu [data-key="YOLO"]').click()`);
let chipNow = '';
for (let i = 0; i < 10 && chipNow !== 'Allow all'; i++) { await sleep(300); chipNow = await evaljs(`document.getElementById('mode-chip').textContent.trim()`); }
check('Allow all tools row switches the mode', chipNow === 'Allow all', chipNow);
// And back: Ask first is not a toggle, it turns off whatever is on.
await evaljs(`document.getElementById('mode-chip').click()`);
const yoloMarked = await evaljs(`!!document.querySelector('#mode-menu [data-key="YOLO"].on')`);
check('menu marks the active mode', yoloMarked);
await evaljs(`document.querySelector('#mode-menu [data-key="ask"]').click()`);
chipNow = '';
for (let i = 0; i < 10 && chipNow !== 'Ask first'; i++) { await sleep(300); chipNow = await evaljs(`document.getElementById('mode-chip').textContent.trim()`); }
check('Ask first row turns the mode off again', chipNow === 'Ask first', chipNow);
// The files chip shows only in explicit file mode: it counts what is
// admitted, lists the paths in its tooltip, and clicking it asks for /admit.
const filesDefault = await evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: false, mode: 'ask', file_mode: 'workspace' } }) }); return document.getElementById('files-chip').hidden; })()`);
check('files chip is hidden in the default workspace mode', filesDefault === true, String(filesDefault));
const filesExplicit = await evaljs(`(() => {
  window.__es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: false, mode: 'ask', file_mode: 'explicit', admitted: ['src/', 'main.go'], attached: ['README.md'] } }) });
  const c = document.getElementById('files-chip');
  return { hidden: c.hidden, text: c.textContent.trim(), title: c.title };
})()`);
check('files chip shows explicit mode, the admitted count and the paths', filesExplicit.hidden === false && /explicit/.test(filesExplicit.text) && /2 admitted/.test(filesExplicit.text) && /src\/, main\.go/.test(filesExplicit.title) && /README\.md/.test(filesExplicit.title), JSON.stringify(filesExplicit));
const filesClick = await evaljs(`(async () => { window.__cmds = []; const f = window.fetch; window.fetch = (u, o) => { if (String(u).includes('/api/command')) window.__cmds.push(JSON.parse(o.body).text); return Promise.resolve(new Response('{}')); }; document.getElementById('files-chip').click(); await new Promise(r => setTimeout(r, 100)); window.fetch = f; return window.__cmds; })()`);
check('clicking the files chip asks for /admit', JSON.stringify(filesClick) === '["/admit"]', JSON.stringify(filesClick));
await evaljs(`window.__es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: false, mode: 'ask', file_mode: 'workspace' } })}); 1`);
await evaljs(`document.getElementById('mode-menu').hidden = true; 1`);
const modeKeys = await evaljs(`(() => {
  const chip = document.getElementById('mode-chip');
  chip.click();
  const menu = document.getElementById('mode-menu');
  const before = { expanded: chip.getAttribute('aria-expanded'), role: document.activeElement.getAttribute('role'), checked: document.activeElement.getAttribute('aria-checked') };
  menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }));
  const moved = document.activeElement.dataset.key;
  menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
  const escaped = { closed: menu.hidden, expandedAfter: chip.getAttribute('aria-expanded'), restored: document.activeElement === chip };
  chip.click();
  menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }));
  return { ...before, ...escaped, moved, tabClosed: menu.hidden, tabRestored: document.activeElement === chip };
})()`);
check('permission menu supports arrows, radio state, Escape and focus return', modeKeys.expanded === 'true' && modeKeys.role === 'menuitemradio' && modeKeys.checked === 'true' && modeKeys.moved === 'AUTO' && modeKeys.closed && modeKeys.expandedAfter === 'false' && modeKeys.restored && modeKeys.tabClosed && modeKeys.tabRestored, JSON.stringify(modeKeys));

// The /usage card keeps each model's name, calls and figures apart: the
// share bar used to take the row's whole width and push the name onto
// the figures.
const usage = await evaljs(`(() => {
  window.__es.onmessage({ data: JSON.stringify({ type: 'entry', entry: { id: 'u-1', kind: 'usage', data: { in: 21000, out: 3400, models: [
    { model: 'deepseek/deepseek-v4-flash', calls: 3, in: 20000, out: 3000, cache_read: 9000, cache_write: 0, cost_usd: 0.0017 },
    { model: 'qwen/qwen3-coder-30b-a3b-instruct', calls: 1, in: 1000, out: 400, cache_read: 0, cache_write: 0 } ] } } }) });
  const card = [...document.querySelectorAll('.turn.card')].pop();
  const box = card.getBoundingClientRect();
  const overlaps = [...card.querySelectorAll('.crow')].some((r) => {
    const b = r.querySelector('b').getBoundingClientRect(), c = r.querySelector('.cms').getBoundingClientRect();
    return b.right > c.left + 1 && b.bottom > c.top + 1;
  });
  const spills = [...card.querySelectorAll('.crow *')].some((el) => el.getBoundingClientRect().right > box.right + 1);
  return { overlaps, spills };
})()`);
check('usage card rows keep name and figures apart', !usage.overlaps && !usage.spills, JSON.stringify(usage));

// A reply with an unbroken token wraps inside the column instead of
// running past it or being cut off.
const wide = await evaljs(`(() => {
  window.__es.onmessage({ data: JSON.stringify({ type: 'entry', entry: { id: 'a-long', kind: 'assistant', done: true, text: 'token: ' + 'A'.repeat(600) + ' and /home/user/projects/' + 'deeply/'.repeat(40) + 'file.go' } }) });
  const md = [...document.querySelectorAll('.md')].pop();
  return { scroll: md.scrollWidth, client: md.clientWidth };
})()`);
check('an unbroken token wraps inside the column', wide.scroll <= wide.client + 1, JSON.stringify(wide));

// The permission card colours its diff like every other diff on the page.
await evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'permission', permission: { id: 'p-diff', name: 'edit_file', summary: 'a.go', preview: '--- a/a.go\\n+++ b/a.go\\n@@ -1,2 +1,2 @@\\n package a\\n-var x = 1\\n+var x = 2' } }) }); return 1; })()`);
const addColour = await evaljs(`(() => { const a = document.querySelector('#ask-preview .add'); const plain = document.querySelector('#ask-preview'); return a ? [getComputedStyle(a).color, getComputedStyle(plain).color] : null; })()`);
check('the permission card colours added lines', addColour && addColour[0] !== addColour[1], JSON.stringify(addColour));
const askQ = await evaljs(`document.getElementById('ask-line').textContent`);
check('the permission card asks about the action, not the tool name', askQ === 'Edit a.go?', askQ);
await evaljs(`(() => { document.getElementById('ask').hidden = true; return 1; })()`);

// Reconnecting to a server that restarted in another session says so.
await evaljs(`(() => { const rf = window.fetch; window.__rf2 = rf; window.fetch = (u, o) => String(u).includes('/api/state') ? Promise.resolve(new Response(JSON.stringify({ hello: { session: 'another-session' } }))) : rf(u, o); window.__es.onerror(); window.__es.onopen(); return 1; })()`);
await sleep(300);
const restarted = await evaljs(`({ shown: !document.getElementById('reload-toast').hidden, text: document.getElementById('reload-msg').textContent })`);
check('a restart into a new session is announced', restarted.shown && /new session/.test(restarted.text), JSON.stringify(restarted));
await evaljs(`(() => { window.fetch = window.__rf2; document.getElementById('reload-toast').hidden = true; return 1; })()`);

// A message sent while the server is unreachable stays in the composer
// instead of vanishing with an unhandled rejection.
// A turn the server is still finishing from an earlier step would put
// its own status over the one under test; let it end first.
for (let i = 0; i < 30 && await evaljs(`document.getElementById('status')?.classList.contains('busy')`); i++) await sleep(200);
await sleep(500);
await evaljs(`(() => { window.__realFetch = window.fetch; window.fetch = (u, o) => String(u).includes('/api/prompt') ? Promise.reject(new TypeError('Failed to fetch')) : window.__realFetch(u, o); return 1; })()`);
await evaljs(`(() => { const i = document.getElementById('input'); i.value = 'are you there?'; i.dispatchEvent(new Event('input')); document.getElementById('composer').requestSubmit(); return 1; })()`);
await sleep(300);
const kept = await evaljs(`({ value: document.getElementById('input').value, status: document.getElementById('status')?.textContent || '' })`);
check('an unsent message stays in the composer', kept.value === 'are you there?' && /Cannot reach janetcode/.test(kept.status), JSON.stringify(kept));
await evaljs(`(() => { window.fetch = window.__realFetch; document.getElementById('input').value = ''; return 1; })()`);

// The header does not put jargon or a false signal up: the effort chip
// says "auto", and the dot is not green while no model is connected.
const header = await evaljs(`(() => {
  window.__es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: false, mode: 'ask', effort: '' } }) });
  window.__es.onmessage({ data: JSON.stringify({ type: 'hello', hello: { connected: false, model: '', provider: '', version: window.__janetUIBuild } }) });
  const conn = document.getElementById('conn');
  const idle = getComputedStyle(conn, '::before').backgroundColor;
  window.__es.onmessage({ data: JSON.stringify({ type: 'hello', hello: { connected: true, model: 'm', provider: 'p', version: window.__janetUIBuild } }) });
  const live = getComputedStyle(conn, '::before').backgroundColor;
  const chip = document.getElementById('effort-chip');
  return { effort: chip.textContent.trim(), label: chip.getAttribute('aria-label'), idle, live };
})()`);
check('the effort chip says effort: auto, not default', header.effort === 'effort: auto' && header.label === 'Effort: auto', JSON.stringify(header));
check('the connection dot is not green with no model', header.idle !== header.live, JSON.stringify(header));
await evaljs(`(() => { if (!document.getElementById('connect').hidden) document.getElementById('cx-cancel').click(); return 1; })()`);
await sleep(50);

// The model menu heads a group with the service it reaches, says sizes
// the way people do, and opens on the model in use.
const modelMenu = await evaljs(`(() => new Promise((done) => {
  const rf = window.fetch;
  window.fetch = (u, o) => String(u).includes('/api/models') ? Promise.resolve(new Response(JSON.stringify({ groups: [{ provider: 'openai', label: 'openrouter', models: [
    { model: 'aion-labs/aion-2.0', context: 131072 }, { model: 'x/big', context: 1049000 }, { model: 'deepseek/v4-flash', context: 128000, current: true }] }] }))) : rf(u, o);
  document.getElementById('model').click();
  setTimeout(() => {
    window.fetch = rf;
    const rows = [...document.querySelectorAll('#switch-menu .menu-row')].map((r) => r.textContent);
    const head = document.querySelector('#switch-menu .menu-group')?.textContent || '';
    const q = document.getElementById('switch-q');
    const active = document.getElementById(q.getAttribute('aria-activedescendant'));
    const semantics = { expanded: document.getElementById('model').getAttribute('aria-expanded'), combobox: q.getAttribute('role'), list: document.getElementById('switch-list').getAttribute('role'), selected: active?.getAttribute('aria-selected'), current: active?.textContent.includes('deepseek/v4-flash') };
    q.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    semantics.restored = document.activeElement === document.getElementById('model');
    semantics.activeAfter = document.activeElement.id || document.activeElement.tagName;
    semantics.inert = document.querySelector('.shell').inert;
    semantics.expandedAfter = document.getElementById('model').getAttribute('aria-expanded');
    done({ head, rows, semantics });
  }, 400);
}))()`);
check('the model menu names the service, not "openai"', modelMenu.head.startsWith('openrouter'), JSON.stringify(modelMenu));
check('the model menu opens on the model in use', (modelMenu.rows[0] || '').startsWith('deepseek/v4-flash'), JSON.stringify(modelMenu.rows));
check('context sizes read 1M, not 1049k ctx · live', modelMenu.rows.some((r) => r.includes('1M context')) && !modelMenu.rows.some((r) => /live|ctx/.test(r)), JSON.stringify(modelMenu.rows));
check('model picker exposes its active option and restores trigger focus', modelMenu.semantics.expanded === 'true' && modelMenu.semantics.combobox === 'combobox' && modelMenu.semantics.list === 'listbox' && modelMenu.semantics.selected === 'true' && modelMenu.semantics.current && modelMenu.semantics.restored && modelMenu.semantics.expandedAfter === 'false', JSON.stringify(modelMenu.semantics));
const switchTab = await evaljs(`(async () => {
  document.getElementById('model').click();
  await new Promise(r => setTimeout(r, 300));
  const q = document.getElementById('switch-q');
  q.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }));
  return { closed: document.getElementById('switch-menu').hidden, restored: document.activeElement === document.getElementById('model') };
})()`);
check('model picker closes on Tab without losing focus', switchTab.closed && switchTab.restored, JSON.stringify(switchTab));

const providerChoice = await evaljs(`(() => new Promise((done) => {
  const original = window.fetch;
  const commands = [];
  window.fetch = (u, o) => {
    if (String(u).includes('/api/models')) return Promise.resolve(new Response(JSON.stringify({ groups: [
      { provider: 'opencode-go', label: 'OpenCode Go', models: [{ model: 'kimi-k3', current: true }] },
      { provider: 'opencode-zen', label: 'OpenCode Zen', models: [{ model: 'kimi-k3' }] }
    ] })));
    if (String(u).includes('/api/command')) { commands.push(JSON.parse(o.body).text); return Promise.resolve(new Response('{}')); }
    return original(u, o);
  };
  document.getElementById('model').click();
  setTimeout(() => {
    const all = [...document.querySelectorAll('#switch-menu .menu-row')].map(r => r.textContent);
    const q = document.getElementById('switch-q');
    q.value = 'opencode-zen kimi'; q.dispatchEvent(new Event('input', { bubbles: true }));
    const filtered = [...document.querySelectorAll('#switch-menu .menu-row')].map(r => r.textContent);
    document.querySelector('#switch-menu .menu-row')?.click();
    setTimeout(() => { window.fetch = original; done({ all, filtered, commands }); }, 50);
  }, 400);
}))()`);
check('model rows keep both providers for the same model', providerChoice.all.length === 2 && providerChoice.all.some(r => r.includes('opencode-go')) && providerChoice.all.some(r => r.includes('opencode-zen')), JSON.stringify(providerChoice));
check('model search accepts a provider and a model', providerChoice.filtered.length === 1 && providerChoice.filtered[0].includes('opencode-zen'), JSON.stringify(providerChoice));
check('model selection keeps the chosen provider', providerChoice.commands[0] === '/model opencode-zen kimi-k3', JSON.stringify(providerChoice.commands));

const removal = await evaljs(`(async () => {
  const original = window.fetch, ask = window.confirm;
  const sent = [], asked = [];
  let saved = true;
  window.fetch = (u, o) => {
    if (!String(u).includes('/api/connect')) return original(u, o);
    if (o) { sent.push(JSON.parse(o.body)); saved = false; return Promise.resolve(new Response(JSON.stringify({ ok: true, note: 'removed old' }))); }
    return Promise.resolve(new Response(JSON.stringify({ providers: saved ? [{ name: 'old', label: 'old', type: 'openai', configured: true, has_key: true, keys: 1 }] : [] })));
  };
  const wait = () => new Promise(r => setTimeout(r, 200));
  const card = { headline: 'Authentication failed', next: 'x', fix: 'connect' };
  window.__es.onmessage({ data: JSON.stringify({ type: 'entry', entry: { id: 'e-remove', kind: 'error', error: true, text: 'x', data: card } }) });
  await wait();
  [...document.querySelectorAll('button')].filter(b => b.textContent === 'Fix connection').pop().click();
  await wait();
  const btn = document.getElementById('cx-remove');
  const shown = !btn.hidden;
  window.confirm = (q) => { asked.push(q); return false; };
  btn.click(); await wait();
  const kept = sent.length === 0;
  window.confirm = () => true;
  btn.click(); await wait(); await wait();
  const out = { shown, asked, kept, sent, msg: document.getElementById('cx-msg').textContent, gone: btn.hidden };
  document.getElementById('cx-cancel').click();
  window.fetch = original; window.confirm = ask;
  return out;
})()`);
check('removing a provider asks first, then offers it no longer', removal.shown && removal.kept && removal.asked[0] === 'Remove old and its saved key?' && removal.sent[0]?.action === 'remove' && removal.sent[0].name === 'old' && removal.msg === 'removed old' && removal.gone, JSON.stringify(removal));

const guesses = await evaljs(`(() => new Promise((done) => {
  const original = window.fetch;
  window.fetch = (u, o) => String(u).includes('/api/models') ? Promise.resolve(new Response(JSON.stringify({ groups: [
    { provider: 'p', models: [{ model: 'claude-sonnet' }, { model: 'gpt-4-preview', current: true }] }] }))) : original(u, o);
  document.getElementById('model').click();
  setTimeout(() => {
    window.fetch = original;
    const q = document.getElementById('switch-q');
    const top = (v) => { q.value = v; q.dispatchEvent(new Event('input', { bubbles: true })); return document.querySelector('#switch-menu .menu-row.on')?.textContent; };
    const out = { word: top('cldsnt'), slip: top('sonet'), id: top('gpt-9-preview') };
    q.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    done(out);
  }, 400);
}))()`);
check('model search forgives slips but keeps a full new id as typed', guesses.word.startsWith('claude-sonnet') && guesses.slip.startsWith('claude-sonnet') && guesses.id.includes('switch to “gpt-9-preview”'), JSON.stringify(guesses));

// Muted and faint text stay readable (WCAG AA, 4.5:1) in both themes.
const contrastOf = `(() => {
  const lum = (r, g, b) => [r, g, b].map(v => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }).reduce((s, v, i) => s + v * [0.2126, 0.7152, 0.0722][i], 0);
  const rgba = (c) => c.match(/[0-9.]+/g).map(Number);
  const bg = rgba(getComputedStyle(document.body).backgroundColor);
  const out = {};
  for (const v of ['--mute', '--faint']) {
    const el = document.createElement('span'); el.style.color = 'var(' + v + ')'; document.body.appendChild(el);
    const [r, g, b, a = 1] = rgba(getComputedStyle(el).color); el.remove();
    const mix = [r, g, b].map((c, i) => c * a + bg[i] * (1 - a));
    const l1 = lum(...mix), l2 = lum(...bg);
    out[v] = +((Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05)).toFixed(2);
  }
  return out;
})()`;
for (const th of ['light', 'dark']) {
  await evaljs(`(() => { document.documentElement.dataset.theme = '${th}'; return 1; })()`);
  const c = await evaljs(contrastOf);
  check(`muted and faint text reach 4.5:1 (${th})`, c['--mute'] >= 4.5 && c['--faint'] >= 4.5, JSON.stringify(c));
}

// A first visit follows the OS: a light system gets the light theme.
await cmd('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'light' }] });
await evaljs(`(() => { localStorage.removeItem('janetcode-theme'); location.reload(); return 1; })()`);
await sleep(1500);
const firstTheme = await evaljs(`({ theme: document.documentElement.dataset.theme, choice: document.documentElement.dataset.themeChoice })`);
check('a first visit follows a light OS', firstTheme.theme === 'light' && firstTheme.choice === 'system', JSON.stringify(firstTheme));
await cmd('Emulation.setEmulatedMedia', { features: [] });

// Before the first message the context chip stays hidden: the system
// prompt alone is not "context used". It shows once there is a turn.
const ctxChip = async () => evaljs(`(() => new Promise((done) => {
  const rf = window.fetch;
  window.fetch = (u, o) => String(u).includes('/api/workspace') ? Promise.resolve(new Response(JSON.stringify({ ctx_pct: 9, ctx_label: '7k / 80k' }))) : rf(u, o);
  window.__es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: false, mode: 'ask' } }) });
  setTimeout(() => { window.fetch = rf; done(document.getElementById('ctx-chip').hidden); }, 400);
}))()`);
await evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'reset' }) }); return 1; })()`);
check('no context chip before the first message', await ctxChip() === true, 'shown');
await evaljs(`(() => { window.__es.onmessage({ data: JSON.stringify({ type: 'entry', entry: { id: 'u-ctx', kind: 'user', text: 'hi' } }) }); return 1; })()`);
check('the context chip shows once there is a turn', await ctxChip() === false, 'hidden');

// The file card of a turn tags each file with the tool call that wrote it
// and lists the checks the turn ran, each with its verdict and the call
// it followed (the files and checks of /api/workspace).
const fileCard = await evaljs(`(() => new Promise((done) => {
  const rf = window.fetch;
  const ws = { files: [{ seq: 1, turn: 1, path: 'pkg/a.go', add: 3, del: 1, call: 'c7' }],
    checks: [{ turn: 1, command: 'go test ./pkg', failed: true, calls: ['c8'] }, { turn: 1, command: 'go vet ./...', failed: false, calls: [] }] };
  window.fetch = (u, o) => String(u).includes('/api/workspace') ? Promise.resolve(new Response(JSON.stringify(ws))) : rf(u, o);
  window.__es.onmessage({ data: JSON.stringify({ type: 'status', status: { running: false, mode: 'ask' } }) });
  setTimeout(() => {
    window.fetch = rf;
    const card = document.querySelector('.turn-files[data-turn-files="1"]');
    const rows = card ? [...card.querySelectorAll('[data-testid="turn-check"]')].map((r) => r.textContent.replace(/\\s+/g, ' ').trim()) : [];
    const tag = card && card.querySelector('[data-testid="file-call"]');
    done({ card: !!card, tag: tag ? tag.textContent : '', rows, header: card ? card.querySelector('header').textContent : '' });
  }, 500);
}))()`);
check('the file card tags the file with its tool call', fileCard.card && fileCard.tag === 'call c7', JSON.stringify(fileCard));
check('the file card lists each check with its verdict and call', fileCard.rows.length === 2 && fileCard.rows[0] === 'check go test ./pkg after call c8failed' && fileCard.rows[1] === 'check go vet ./...passed', JSON.stringify(fileCard));

// On a phone the Session panel does not reopen over the thread because it
// was left open on a desktop, and the two drawers never stack.
await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
await evaljs(`(() => { localStorage.setItem('janetcode-work-collapsed', ''); location.reload(); return 1; })()`);
await sleep(1500);
const phone = await evaljs(`(() => {
  const sh = document.querySelector('.shell');
  const start = { work: !sh.classList.contains('work-collapsed'), nav: !sh.classList.contains('nav-collapsed') };
  sh.classList.add('work-collapsed', 'nav-collapsed');
  document.getElementById('work-toggle').click();
  document.getElementById('nav-toggle').click();
  const both = !sh.classList.contains('work-collapsed') && !sh.classList.contains('nav-collapsed');
  sh.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  const closed = sh.classList.contains('work-collapsed') && sh.classList.contains('nav-collapsed');
  return { start, both, closed };
})()`);
check('a phone opens with the Session panel shut', !phone.start.work, JSON.stringify(phone));
check('the two drawers never stack on a phone', !phone.both, JSON.stringify(phone));
check('a tap on the dim closes the drawers', phone.closed, JSON.stringify(phone));
const pill = await evaljs(`(() => {
  window.__es.onmessage({ data: JSON.stringify({ type: 'hello', hello: { connected: true, model: 'openrouter · deepseek/deepseek-v4-flash', provider: 'openrouter', version: window.__janetUIBuild } }) });
  window.__es.onerror();
  const b = document.getElementById('model'), c = document.getElementById('conn');
  const w = (id) => Math.round(document.querySelector(id)?.getBoundingClientRect().width || 0);
  const r = { text: b.innerText.trim(), cut: b.scrollWidth > b.clientWidth + 1, conn: c.getBoundingClientRect().width, need: b.scrollWidth, has: b.clientWidth, ring: w('#view-ring'), right: w('.top-right'), open: w('#nav-open'), top: w('header.top') };
  window.__es.onopen();
  return r;
})()`);
check('a phone shows the model, not its vendor prefix', pill.text === 'deepseek-v4-flash' && pill.has >= 90, JSON.stringify(pill));
check('reconnecting is a dot on a phone, not a word', pill.conn < 30, JSON.stringify(pill));
await cmd('Emulation.clearDeviceMetricsOverride');

// The trajectory view (trajectory.js) opens, fetches, and takes its keys:
// "/" focuses its search, Escape leaves the field alone.
const trajCheck = await evaljs(`(async () => {
  const errors = [];
  window.addEventListener('error', (e) => errors.push(e.message));
  document.querySelector('#view-ring [data-view=trajectory]').click();
  await new Promise(r => setTimeout(r, 600));
  const shown = !document.getElementById('trajectory').hidden;
  document.activeElement.blur();
  document.dispatchEvent(new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true }));
  const focused = document.activeElement === document.getElementById('traj-search');
  document.querySelector('#view-ring [data-view=chat]').click();
  return { shown, focused, errors };
})()`);
check('the trajectory view opens and "/" focuses its search', trajCheck.shown && trajCheck.focused && !trajCheck.errors.length, JSON.stringify(trajCheck));

// An answer names the prompt it was written for, and the next prompt, which
// can arrive while that answer is still being sent, keeps its card.
const promptIds = await evaljs(`(async () => {
  const say = (m) => window.__es.onmessage({ data: JSON.stringify(m) });
  const plain = window.fetch;
  const sent = [];
  let next = null;
  window.fetch = async (url, init) => {
    if (url !== '/api/question' && url !== '/api/secret') return plain(url, init);
    sent.push(JSON.parse(init.body).id);
    if (next) say(next);
    return new Response('{"ok":"1"}');
  };
  const settle = () => new Promise(r => setTimeout(r, 50));
  const question = (id, prompt) => ({ type: 'question', question_id: id, questions: [{ prompt, options: [{ label: 'Yes' }] }] });
  const secret = (id, name) => ({ type: 'secret', secret: { id, name, env_var: name } });
  const out = {};
  try {
    const answer = () => document.querySelector('#q-opts button[data-label=Yes]').click();
    say(question('q-one', 'first?'));
    next = question('q-two', 'second?');
    answer(); await settle();
    out.question = document.getElementById('questions').hidden ? '' : document.getElementById('q-prompt').textContent;
    next = null;
    answer(); await settle();
    const send = () => { document.getElementById('secret-input').value = 'v'; document.getElementById('secret-card').requestSubmit(); };
    say(secret('s-one', 'ONE'));
    next = secret('s-two', 'TWO');
    send(); await settle();
    out.secret = document.getElementById('secret-card').hidden ? '' : document.getElementById('secret-title').textContent;
    next = null;
    send(); await settle();
    out.cleared = document.getElementById('questions').hidden && document.getElementById('secret-card').hidden;
  } finally { window.fetch = plain; }
  out.sent = sent.join();
  return out;
})()`);
check('an answer names its prompt and leaves the next one up', promptIds.sent === 'q-one,q-two,s-one,s-two' && promptIds.question === 'second?' && promptIds.secret.includes('TWO') && promptIds.cleared, JSON.stringify(promptIds));

// The terminal tab (terminal.js) builds xterm over the pty socket, and a
// theme switch reaches it.
const termCheck = await evaljs(`(async () => {
  document.querySelector('#view-ring [data-view=terminal]').click();
  await new Promise(r => setTimeout(r, 1200));
  const shown = !document.getElementById('terminal').hidden && !!document.querySelector('#terminal .xterm');
  const before = getComputedStyle(document.querySelector('#terminal .xterm-viewport') || document.body).backgroundColor;
  document.getElementById('theme-toggle').click();
  await new Promise(r => setTimeout(r, 200));
  const after = getComputedStyle(document.querySelector('#terminal .xterm-viewport') || document.body).backgroundColor;
  document.getElementById('theme-toggle').click();
  // A paste longer than the server takes in one message goes in pieces that
  // add up to it, with no character cut in two. Nothing is really sent.
  const frames = [];
  const send = WebSocket.prototype.send;
  WebSocket.prototype.send = function (d) { frames.push(d); };
  const big = 'x' + '\u{1F600}'.repeat(400000);
  const clip = new DataTransfer();
  clip.setData('text/plain', big);
  document.querySelector('#terminal .xterm-helper-textarea').dispatchEvent(new ClipboardEvent('paste', { clipboardData: clip, bubbles: true, cancelable: true }));
  await new Promise(r => setTimeout(r, 200));
  WebSocket.prototype.send = send;
  const typed = frames.map((f) => JSON.parse(f)).filter((m) => m.type === 'in').map((m) => m.data);
  const paste = {
    whole: typed.join('').includes(big), pieces: typed.length,
    fits: frames.every((f) => new TextEncoder().encode(f).length < 1 << 20),
    cut: typed.some((d) => !d.isWellFormed()),
  };
  document.querySelector('#view-ring [data-view=chat]').click();
  return { shown, restyled: before !== after, hiddenAgain: document.getElementById('terminal').hidden, paste };
})()`);
check('the terminal tab opens a shell and follows the theme', termCheck.shown && termCheck.restyled && termCheck.hiddenAgain, JSON.stringify(termCheck));
check('a long paste reaches the terminal in pieces', termCheck.paste.whole && termCheck.paste.pieces > 1 && termCheck.paste.fits && !termCheck.paste.cut, JSON.stringify(termCheck.paste));

const tabKeys = await evaljs(`(async () => {
  const ring = document.getElementById('view-ring');
  const chat = ring.querySelector('[data-view=chat]');
  chat.click(); chat.focus();
  ring.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }));
  await new Promise(r => requestAnimationFrame(r));
  const current = document.activeElement;
  const view = { selected: current.getAttribute('aria-selected'), controls: current.getAttribute('aria-controls'), panelRole: document.getElementById('trajectory').getAttribute('role'), labelled: document.getElementById('trajectory').getAttribute('aria-labelledby'), tabStops: [...ring.querySelectorAll('[role=tab]')].filter(b => b.tabIndex === 0).length };
  chat.click();
  const sessions = document.querySelector('.sess-tabs');
  const active = sessions.querySelector('[data-tab=active]');
  active.click(); active.focus();
  sessions.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }));
  const archived = sessions.querySelector('[data-tab=archived]');
  const session = { selected: archived.getAttribute('aria-selected'), focused: document.activeElement === archived, controls: archived.getAttribute('aria-controls'), panel: document.getElementById('sessions').getAttribute('aria-labelledby') };
  active.click(); active.focus();
  return { view, session };
})()`);
check('main view tabs implement keyboard and panel semantics', tabKeys.view.selected === 'true' && tabKeys.view.controls === 'trajectory' && tabKeys.view.panelRole === 'tabpanel' && tabKeys.view.labelled === 'view-tab-trajectory' && tabKeys.view.tabStops === 1, JSON.stringify(tabKeys.view));
check('session tabs implement roving keyboard selection', tabKeys.session.selected === 'true' && tabKeys.session.focused && tabKeys.session.controls === 'sessions' && tabKeys.session.panel === 'sessions-tab-archived', JSON.stringify(tabKeys.session));
// Attaching: the paperclip's file picker and a drop on the composer each
// upload once and put an @path in the input. The picker gives a FileList,
// which has no forEach; a drop on the composer used to reach two drop
// handlers and upload twice.
const attach = await evaljs(`(async () => {
  const input = document.getElementById('input');
  const real = window.fetch;
  let uploads = 0;
  window.fetch = (url, opts) => {
    if (String(url).includes('/api/upload')) { uploads++; return Promise.resolve(new Response(JSON.stringify({ paths: ['notes.txt'] }), { status: 200 })); }
    return real(url, opts);
  };
  const dt = () => { const d = new DataTransfer(); d.items.add(new File(['hi'], 'notes.txt', { type: 'text/plain' })); return d; };
  const errors = [];
  window.addEventListener('error', (e) => errors.push(e.message));
  window.addEventListener('unhandledrejection', (e) => errors.push(String(e.reason)));
  input.value = '';
  const pick = document.getElementById('attach-file');
  pick.files = dt().files;
  pick.dispatchEvent(new Event('change'));
  await new Promise(r => setTimeout(r, 300));
  const afterPick = { uploads, value: input.value };
  input.value = '';
  const form = document.getElementById('composer');
  form.dispatchEvent(new DragEvent('drop', { dataTransfer: dt(), bubbles: true, cancelable: true }));
  await new Promise(r => setTimeout(r, 300));
  window.fetch = real;
  return { afterPick, drops: uploads - afterPick.uploads, value: input.value, errors };
})()`);
check('the file picker attaches the file', attach.afterPick.uploads === 1 && attach.afterPick.value.includes('@notes.txt') && !attach.errors.length, JSON.stringify(attach));
check('a drop on the composer uploads once', attach.drops === 1 && attach.value.includes('@notes.txt'), JSON.stringify(attach));

// Motion: an entry that arrives alone rises into place; a burst (a
// replay, a reconnect) is simply there.
const motion = await evaljs(`(async () => {
  const send = (id) => window.__es.onmessage({ data: JSON.stringify({ type: 'entry', entry: { id, kind: 'note', text: id } }) });
  await new Promise(r => setTimeout(r, 120));
  send('mo-alone');
  await new Promise(r => setTimeout(r, 120));
  send('mo-b1'); send('mo-b2'); send('mo-b3');
  const has = (id) => document.querySelector('[data-id="' + id + '"]').hasAttribute('data-enter');
  return { alone: has('mo-alone'), burst: [has('mo-b2'), has('mo-b3')] };
})()`);
check('a lone entry rises in, a burst does not', motion.alone && !motion.burst[0] && !motion.burst[1], JSON.stringify(motion));
await evaljs(`document.getElementById('settings-btn').click(); 1`);
const sheetMotion = await evaljs(`getComputedStyle(document.querySelector('#settings .help-card')).animationName`);
await evaljs(`document.getElementById('settings-close').click(); 1`);
await cmd('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] });
await evaljs(`document.getElementById('settings-btn').click(); 1`);
const reducedMotion = await evaljs(`getComputedStyle(document.querySelector('#settings .help-card')).animationName`);
await evaljs(`document.getElementById('settings-close').click(); 1`);
await cmd('Emulation.setEmulatedMedia', { features: [] });
check('sheets move gently and reduced-motion removes the movement', sheetMotion === 'sheet-in' && reducedMotion === 'none', JSON.stringify({ sheetMotion, reducedMotion }));

// The agent dashboard opens from the sidebar, lists the live session in
// a group, shows the dispatch box, and closes with Escape.
const dash = await evaljs(`(async () => {
  const wait = (ms) => new Promise(r => setTimeout(r, ms));
  document.getElementById('dash-btn').focus();
  document.getElementById('dash-btn').click();
  await wait(700);
  const root = document.getElementById('dashboard');
  const out = {
    open: !root.hidden,
    groups: [...root.querySelectorAll('.dash-col')].map(c => c.dataset.group),
    cards: root.querySelectorAll('.dash-card').length,
    live: !!root.querySelector('.dash-card.cur'),
    dispatch: !document.getElementById('dash-dispatch-form').hidden,
    expanded: document.getElementById('dash-btn').getAttribute('aria-expanded'),
    role: root.getAttribute('role'),
    inert: document.querySelector('.shell').inert,
  };
  const focusable = [...root.querySelectorAll('button, input, [tabindex]:not([tabindex="-1"])')].filter(el => !el.disabled && el.offsetParent !== null);
  const first = focusable[0], last = focusable[focusable.length - 1];
  last.focus();
  root.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }));
  out.trapped = document.activeElement === first;
  root.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  await wait(50);
  out.closed = root.hidden;
  out.restored = document.activeElement === document.getElementById('dash-btn');
  out.inertAfter = document.querySelector('.shell').inert;
  return out;
})()`);
check('the dashboard lists sessions in three groups', dash.open && dash.groups.join() === 'awaiting,working,idle' && dash.live && dash.expanded === 'true', JSON.stringify(dash));
check('the dashboard offers dispatch and closes on Escape', dash.dispatch && dash.closed, JSON.stringify(dash));
check('dashboard traps focus, isolates the page and restores its opener', dash.role === 'dialog' && dash.inert && dash.trapped && dash.restored && !dash.inertAfter, JSON.stringify(dash));

const viewerModal = await evaljs(`(async () => {
  const wait = () => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
  const opener = document.getElementById('work-toggle');
  opener.focus();
  document.getElementById('viewer-path').textContent = 'example.diff';
  document.getElementById('viewer').hidden = false;
  await wait();
  const opened = { role: document.querySelector('.viewer-card').getAttribute('role'), focused: document.activeElement === document.getElementById('viewer-close'), inert: document.querySelector('.shell').inert };
  document.getElementById('viewer-close').click();
  await wait();
  return { ...opened, closed: document.getElementById('viewer').hidden, restored: document.activeElement === opener, inertAfter: document.querySelector('.shell').inert };
})()`);
check('file viewer behaves as a modal and returns focus', viewerModal.role === 'dialog' && viewerModal.focused && viewerModal.inert && viewerModal.closed && viewerModal.restored && !viewerModal.inertAfter, JSON.stringify(viewerModal));

await evaljs(`document.getElementById('new-chat').click(); 1`);
await sleep(500);
const sessionMenuKeys = await evaljs(`(() => {
  const trigger = document.querySelector('#sessions [data-sess-menu]');
  if (!trigger) return { present: false };
  trigger.focus(); trigger.click();
  const menu = document.querySelector('.sess-menu');
  const opened = { present: true, expanded: trigger.getAttribute('aria-expanded'), role: menu?.getAttribute('role'), first: document.activeElement.dataset.act };
  menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }));
  const moved = document.activeElement.dataset.act;
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
  return { ...opened, moved, closed: !document.querySelector('.sess-menu'), restored: document.activeElement === trigger, expandedAfter: trigger.getAttribute('aria-expanded') };
})()`);
check('conversation actions support arrows, Escape and focus restoration', sessionMenuKeys.present && sessionMenuKeys.expanded === 'true' && sessionMenuKeys.role === 'menu' && sessionMenuKeys.first === 'rename' && sessionMenuKeys.moved === 'archive' && sessionMenuKeys.closed && sessionMenuKeys.restored && sessionMenuKeys.expandedAfter === 'false', JSON.stringify(sessionMenuKeys));

// Guest links: the header button makes a link and the bar shows it; a
// guest's message appears as a Request with Send and Dismiss; Stop clears it.
const guestUI = await evaljs(`(async () => {
  const wait = async (f) => { for (let i = 0; i < 40; i++) { if (f()) return true; await new Promise(r => setTimeout(r, 100)); } return false; };
  const bar = document.getElementById('guest-bar');
  document.getElementById('share-btn').click();
  const shown = await wait(() => !bar.hidden);
  const pressed = document.getElementById('share-btn').getAttribute('aria-pressed');
  const link = (await (await fetch('/api/guest')).json());
  const path = link.path;
  await fetch(path); // opening the page binds the link to this browser
  const say = await fetch(path + 'say', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ text: '<b>hello</b> from a guest' }) });
  const got = await wait(() => document.querySelectorAll('#guest-reqs li').length === 1);
  const li = document.querySelector('#guest-reqs li');
  const text = li ? li.querySelector('.guest-text').textContent : '';
  const injected = li ? li.querySelector('.guest-text b') !== null : false;
  const buttons = li ? [...li.querySelectorAll('button')].map(b => b.textContent) : [];
  if (li) [...li.querySelectorAll('button')].find(b => b.textContent === 'Dismiss').click();
  const dismissed = await wait(() => document.querySelectorAll('#guest-reqs li').length === 0);
  document.getElementById('guest-stop').click();
  const stopped = await wait(() => bar.hidden);
  const after = (await fetch(path)).status;
  return { shown, pressed, say: say.status, got, text, injected, buttons, dismissed, stopped, after };
})()`);
check('guest link: share, request with Send/Dismiss, stop', guestUI.shown && guestUI.pressed === 'true' && guestUI.say === 200 && guestUI.got && guestUI.text === '<b>hello</b> from a guest' && !guestUI.injected && guestUI.buttons.join() === 'Send,Dismiss' && guestUI.dismissed && guestUI.stopped && guestUI.after === 404, JSON.stringify(guestUI));

// A notification's link (?approve=1) on a phone: the page opens, the
// permission card that arrives takes focus although a draft is half
// typed, is on screen with its buttons reachable, and the parameter is
// gone from the address bar so a reload does not repeat it.
await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
await cmd('Page.navigate', { url: new URL('/?approve=1', APP).href });
await sleep(2500);
const deep = await evaljs(`(async () => {
  const input = document.getElementById('input');
  input.focus(); input.value = 'half a thought';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  window.__es.onmessage({ data: JSON.stringify({ type: 'permission', permission: { id: 'p-deep', name: 'bash', summary: 'make deploy', preview: 'make deploy' } }) });
  await new Promise((r) => setTimeout(r, 300));
  const ask = document.getElementById('ask'), r = ask.getBoundingClientRect();
  const allow = ask.querySelector('button[data-d="allow"]'), ar = allow ? allow.getBoundingClientRect() : null;
  return { search: location.search, focused: document.activeElement === ask, shown: !ask.hidden,
    inView: r.top >= 0 && r.bottom <= innerHeight, allowReachable: !!ar && ar.width > 0 && ar.bottom <= innerHeight, draft: input.value, w: innerWidth, h: r.height };
})()`);
check('an approval link focuses the pending prompt over a draft', deep.focused && deep.shown && deep.draft === 'half a thought', JSON.stringify(deep));
check('an approval link leaves the address bar clean', deep.search === '', JSON.stringify(deep));
check('the prompt and its Allow button fit a 390px screen', deep.w === 390 && deep.inView && deep.allowReachable, JSON.stringify(deep));
// Without ?approve the prompt does not steal focus from a draft.
await cmd('Page.navigate', { url: new URL('/', APP).href });
await sleep(2500);
const calm = await evaljs(`(async () => {
  const input = document.getElementById('input');
  input.focus(); input.value = 'still typing';
  window.__es.onmessage({ data: JSON.stringify({ type: 'permission', permission: { id: 'p-calm', name: 'bash', summary: 'make deploy', preview: 'make deploy' } }) });
  await new Promise((r) => setTimeout(r, 200));
  return { onInput: document.activeElement === input };
})()`);
check('a prompt without the link leaves a typing user alone', calm.onInput, JSON.stringify(calm));
await cmd('Emulation.clearDeviceMetricsOverride');

// A prompt link (?prompt=) fills the composer as a draft and does nothing
// else: markup stays text, nothing is sent, settings do not move, the
// parameter leaves the address bar, an existing draft is kept, and a
// huge prompt is cut.
const modeText = `(document.getElementById('mode-chip') || document.querySelector('[data-testid="mode-chip"]') || { textContent: '' }).textContent`;
const clearDrafts = () => evaljs(`(() => { Object.keys(localStorage).filter((k) => k.startsWith('janetcode-draft')).forEach((k) => localStorage.removeItem(k)); return 1; })()`);
await clearDrafts();
const modeBefore = await evaljs(modeText);
const evil = '<img src=x onerror="window.__pwned=1"> & <b>bold</b>\nsecond line';
await cmd('Page.navigate', { url: new URL('/?mode=yolo&model=nonesuch&prompt=' + encodeURIComponent(evil), APP).href });
await sleep(2500);
const pl = await evaljs(`(async () => {
  const input = document.getElementById('input');
  const st = await (await fetch('/api/state')).json();
  return { value: input.value, search: location.search, focused: document.activeElement === input,
    injected: document.querySelectorAll('#composer img, #composer b').length, pwned: !!window.__pwned,
    sent: (st.entries || []).filter((e) => e.kind === 'user').length, running: !!(st.status && st.status.running),
    mode: ${modeText} };
})()`);
check('a prompt link fills the composer with the text verbatim', pl.value === evil && pl.focused, JSON.stringify(pl));
check('a prompt link is text, not markup', pl.injected === 0 && !pl.pwned, JSON.stringify(pl));
check('a prompt link never sends and leaves the address bar clean', pl.sent === 0 && !pl.running && !pl.search.includes('prompt'), JSON.stringify(pl));
check('a prompt link cannot change the mode', pl.mode === modeBefore, JSON.stringify({ before: modeBefore, after: pl.mode }));
await clearDrafts();
await cmd('Page.navigate', { url: new URL('/?prompt=' + encodeURIComponent('x'.repeat(20000)), APP).href });
await sleep(2500);
const cut = await evaljs(`({ n: document.getElementById('input').value.length, note: document.getElementById('link-note').textContent })`);
check('a prompt link is cut at 8000 characters and says so', cut.n === 8000 && /cut at 8000/.test(cut.note), JSON.stringify(cut));
await clearDrafts();
await evaljs(`(() => { localStorage.setItem('janetcode-draft', 'my own draft'); return 1; })()`);
await cmd('Page.navigate', { url: new URL('/?prompt=' + encodeURIComponent('from a link'), APP).href });
await sleep(2500);
const keptDraft = await evaljs(`({ v: document.getElementById('input').value })`);
check('a prompt link does not replace a draft', keptDraft.v === 'my own draft', JSON.stringify(keptDraft));
await clearDrafts();

// Session control: a page alone on the session shows no bar; when another
// client takes control the bar says who and offers to take it back at a
// turn boundary; a page opened with ?observe=1 follows read-only.
await cmd('Page.navigate', { url: new URL('/', APP).href });
await sleep(2500);
const ctlBar = `(() => { const b = document.getElementById('control-bar'); return { hidden: b.hidden, text: document.getElementById('control-state').textContent }; })()`;
const ctl0 = await evaljs(ctlBar);
check('control bar is hidden for the only client', ctl0.hidden === true, JSON.stringify(ctl0));
const otherTook = await evaljs(`(async () => { const r = await fetch('/api/control', { method: 'POST', headers: { 'content-type': 'application/json', 'X-Janet-Client': 'other-device', 'X-Janet-Client-Name': 'the phone' }, body: JSON.stringify({ action: 'take' }) }); return r.status; })()`);
check('another client can take control from an idle page', otherTook === 200, String(otherTook));
await sleep(1500); // the stream re-reads the control state every 500ms
const ctl1 = await evaljs(ctlBar);
check('control bar names who controls the session', ctl1.hidden === false && ctl1.text.includes('the phone'), JSON.stringify(ctl1));
const refused = await evaljs(`(async () => { const r = await fetch('/api/prompt', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ text: 'hello' }) }); const j = await r.json(); return { status: r.status, code: j.conflict && j.conflict.code, holder: j.conflict && j.conflict.state.holder.client }; })()`);
check('a change from the page is refused with a conflict', refused.status === 409 && refused.code === 'lease_held' && refused.holder === 'other-device', JSON.stringify(refused));
await evaljs(`document.getElementById('control-take').click()`);
await sleep(1500);
const ctl2 = await evaljs(ctlBar);
check('Take control hands the session to this page', ctl2.hidden === true, JSON.stringify(ctl2));
await cmd('Page.navigate', { url: new URL('/?observe=1', APP).href });
await sleep(2500);
const ctl3 = await evaljs(ctlBar);
check('?observe=1 follows read-only', ctl3.hidden === false && ctl3.text.startsWith('Watching read-only'), JSON.stringify(ctl3));
await evaljs(`fetch('/api/control', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ action: 'release' }) }).then(() => 1)`);

check('no uncaught exceptions in the page', pageErrors.length === 0, pageErrors.join(' | '));

console.log(results.join('\n'));
const failed = results.filter(r => r.startsWith('FAIL'));
console.log(failed.length ? `${failed.length} FAILURES` : 'ALL PASS');
ws.close();
process.exit(failed.length ? 1 : 0);
