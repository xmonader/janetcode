// Live sessions through the real server and real child processes: several
// conversations in one page, each in its own janetcode, driven in headless
// Chrome against a scripted OpenAI-compatible model started here. The
// server is started here too, so it can be killed outright and what it
// leaves behind looked at.
//
// The model answers by what it is sent:
//   "hold …"       → a reply that waits until the test releases it
//   "later <file>" → the same wait, then a write_file call for <file>
//   "write <file>" → a write_file call for <file>, then "Done."
//   "env"          → a bash call that writes its environment to env.txt
//   anything else  → "ok <what was said>"
//
// usage: node live.mjs <janetcode> <appPort> <cdpPort> <modelPort> <workDir>
// The environment is the server's, JANETCODE_WEB_TOKEN included.
import http from 'http';
import { spawn, execFileSync } from 'child_process';
import { existsSync, readFileSync, readdirSync, writeFileSync } from 'fs';
import { join } from 'path';

const [BIN, APP_PORT, CDP_PORT, MODEL_PORT, WORK] = process.argv.slice(2);
const TOKEN = process.env.JANETCODE_WEB_TOKEN;
const ORIGIN = `http://127.0.0.1:${APP_PORT}`;
const APP = `${ORIGIN}/?token=${TOKEN}`;
const sleep = (ms) => new Promise(r => setTimeout(r, ms));

const holds = new Map(); // what was said -> release
let calls = 0;
function chunk(res, delta, finish = null) {
  res.write(`data: ${JSON.stringify({ model: 'live-model', choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`);
}
function finish(res, reason) {
  chunk(res, {}, reason);
  res.write(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: 50, completion_tokens: 5 } })}\n\n`);
  res.end('data: [DONE]\n\n');
}
function toolCall(res, name, args) {
  chunk(res, { role: 'assistant', tool_calls: [{ index: 0, id: 'call_' + (++calls), type: 'function', function: { name, arguments: JSON.stringify(args) } }] });
  finish(res, 'tool_calls');
}
const model = http.createServer((req, res) => {
  if (req.url === '/v1/models') { res.writeHead(200, { 'content-type': 'application/json' }); res.end('{"data":[{"id":"live-model"}]}'); return; }
  if (req.url !== '/v1/chat/completions') { res.writeHead(404); res.end(); return; }
  let body = '';
  req.on('data', (d) => { body += d; });
  req.on('end', async () => {
    const msgs = JSON.parse(body).messages || [];
    const last = msgs[msgs.length - 1] || {};
    const lastUser = [...msgs].reverse().find(m => m.role === 'user') || {};
    const text = typeof lastUser.content === 'string' ? lastUser.content : (lastUser.content || []).map(p => p.text || '').join(' ');
    const said = (text.match(/(hold|later|write) [\w.-]+|after the crash|\benv\b/) || [text])[0];
    res.writeHead(200, { 'content-type': 'text/event-stream' });
    if (last.role === 'tool') { chunk(res, { role: 'assistant', content: 'Done.' }); finish(res, 'stop'); return; }
    if (/^(hold|later) /.test(said)) await new Promise(r => holds.set(said, r));
    const w = said.match(/^(?:write|later) (\S+)/);
    if (w) return toolCall(res, 'write_file', { path: w[1], content: 'hi\n' });
    if (said === 'env') return toolCall(res, 'bash', { command: 'env > env.txt' });
    chunk(res, { role: 'assistant', content: 'ok ' + said });
    finish(res, 'stop');
  });
});
await new Promise(r => model.listen(Number(MODEL_PORT), '127.0.0.1', r));

let serverLog = '';
const front = spawn(BIN, ['--web', '--web-addr', `127.0.0.1:${APP_PORT}`], { cwd: WORK, env: process.env, stdio: ['ignore', 'pipe', 'pipe'] });
front.stdout.on('data', (d) => { serverLog += d; });
front.stderr.on('data', (d) => { serverLog += d; });
const results = [];
const check = (name, ok, extra = '') => { if (process.env.UI_TRACE) console.error(ok ? 'ok' : 'FAIL', name, ok ? '' : extra); results.push(`${ok ? 'PASS' : 'FAIL'} ${name}${!ok && extra ? ' — ' + extra : ''}`); };

const alive = (pid) => { try { return !/^\d+ \(.*\) Z/.test(readFileSync(`/proc/${pid}/stat`, 'utf8')); } catch (_) { return false; } };
const children = () => readdirSync('/proc').filter(p => /^\d+$/.test(p)).filter(p => {
  try { return readFileSync(`/proc/${p}/stat`, 'utf8').split(') ')[1].split(' ')[1] === String(front.pid) && readFileSync(`/proc/${p}/cmdline`, 'utf8').includes('--web-addr=127.0.0.1:0'); }
  catch (_) { return false; }
}).map(Number).sort((a, b) => a - b);
const memory = (pid) => {
  const kb = (file, key) => Number((readFileSync(`/proc/${pid}/${file}`, 'utf8').match(new RegExp(`^${key}:\\s+(\\d+)`, 'm')) || [])[1] || 0);
  return `RSS ${(kb('status', 'VmRSS') / 1024).toFixed(1)} MB, PSS ${(kb('smaps_rollup', 'Pss') / 1024).toFixed(1)} MB`;
};

for (let i = 0; i < 80; i++) { try { await fetch(ORIGIN); break; } catch (_) { await sleep(250); } }

async function target() {
  for (let i = 0; i < 40; i++) {
    try { return await (await fetch(`http://127.0.0.1:${CDP_PORT}/json/new?${APP}`, { method: 'PUT' })).json(); }
    catch (_) { await sleep(250); }
  }
  throw new Error('chrome not up');
}
const ws = new WebSocket((await target()).webSocketDebuggerUrl);
await new Promise(r => ws.onopen = r);
let seq = 0;
const pending = new Map();
const pageErrors = [];
const dialogs = [];
const cmd = (method, params = {}) => new Promise(res => { const id = ++seq; pending.set(id, res); ws.send(JSON.stringify({ id, method, params })); });
ws.onmessage = (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
  if (m.method === 'Runtime.exceptionThrown') pageErrors.push(String(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text).split('\n')[0]);
  if (m.method === 'Page.javascriptDialogOpening') {
    dialogs.push(m.params.type + ': ' + m.params.message);
    cmd('Page.handleJavaScriptDialog', { accept: true });
  }
};
await cmd('Runtime.enable');
await cmd('Page.enable');
const js = async (expression) => {
  const r = await cmd('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
  if (r.result.exceptionDetails) throw new Error('page JS error: ' + (r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text));
  return r.result.result.value;
};
const until = async (expr, ms = 15000) => {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) {
    try { if (await js(expr)) return true; } catch (_) { /* the page is loading */ }
  }
  return false;
};
const wait = async (fn, ms = 15000) => { for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) if (fn()) return true; return false; };
const at = (path) => until(`location.pathname === ${JSON.stringify(path)} && document.readyState === 'complete' && !!window.JanetLive && !document.getElementById('live-box').hidden && window.__es && window.__es.readyState === 1`);
const send = (text) => js(`(() => { const i = document.getElementById('input'); i.value = ${JSON.stringify(text)}; i.dispatchEvent(new Event('input', {bubbles:true})); document.getElementById('send').click(); })()`);
const log = () => js(`document.getElementById('log').innerText`);
const logHas = (text) => until(`document.getElementById('log').innerText.includes(${JSON.stringify(text)})`);
const rowState = (path, state) => until(`document.querySelector('.live-go[data-path=${JSON.stringify(path)}] .live-state')?.textContent === ${JSON.stringify(state)}`);
const go = async (path) => {
  const row = `.live-go[data-path=${JSON.stringify(path)}]`;
  if (!(await until(`!!document.querySelector('${row}')`))) throw new Error('no row for ' + path + ' on ' + await js(`location.pathname + ': ' + document.getElementById('live-box').outerHTML`));
  await js(`document.querySelector('${row}').click()`);
  return at(path);
};
const release = async (said) => { await wait(() => holds.has(said)); holds.get(said)?.(); holds.delete(said); };

try {
  check('the main page offers a new live session', await until(`!!window.JanetLive && window.JanetLive.offered()`), serverLog);
  await sleep(500);

  // Two turns at once.
  await send('hold one');
  check('the main turn is running', await wait(() => holds.has('hold one')));
  await js(`document.getElementById('live-new').click()`);
  check('starting one goes to /s/1/', await at('/s/1/'), await js(`location.href + ' ' + document.getElementById('live-note').textContent`) + serverLog);
  check('…after saying both work in the same files', dialogs.some(d => d.includes('same files') && d.includes(WORK)), dialogs.join(' | '));
  check('the new session is empty', !(await log()).includes('hold one'));
  check('the list in the child shows the main one working', await rowState('/', 'working'));
  await send('hold two');
  check('both turns are running at once', await wait(() => holds.has('hold one') && holds.has('hold two')));
  check('…and both rows say working', await rowState('/', 'working') && await rowState('/s/1/', 'working'));
  check('switching back with a turn running', await go('/'));
  check('…asks nothing', !dialogs.some(d => d.startsWith('beforeunload')), dialogs.join(' | '));
  check('…and the main turn is still running', (await log()).includes('hold one') && await until(`!document.getElementById('stop').hidden`));
  await release('hold one');
  check('the main reply arrives', await logHas('ok hold one'));
  check('the other is still working', await rowState('/s/1/', 'working'));
  await release('hold two');
  check('…and ends out of sight, so is not read yet', await rowState('/s/1/', 'finished, not read'));
  check('its reply is there on switching to it', await go('/s/1/') && await logHas('ok hold two'));
  check('…and not the main one', !(await log()).includes('ok hold one'));

  // Drafts.
  await js(`(() => { const i = document.getElementById('input'); i.value = 'draft of the second'; i.dispatchEvent(new Event('input', {bubbles:true})); })()`);
  await go('/');
  check('a draft stays with its session', await js(`document.getElementById('input').value === ''`), await js(`document.getElementById('input').value`));
  await go('/s/1/');
  check('…and is there again', await until(`document.getElementById('input').value === 'draft of the second'`));
  await js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); })()`);

  // Switching many times leaves no streams behind to use up the browser's
  // connections.
  let switched = true;
  for (let i = 0; i < 10 && switched; i++) switched = await go(i % 2 ? '/s/1/' : '/');
  check('ten switches in a row all load', switched && await logHas('ok hold two'), await js(`location.pathname`));

  // A permission prompt in the hidden one.
  await send('later hidden.txt');
  await wait(() => holds.has('later hidden.txt'));
  await go('/');
  await js(`(() => { window.__said = []; const say = window.JanetLiveNotify; window.JanetLiveNotify = (l) => { window.__said.push(l); say(l); }; })()`);
  await release('later hidden.txt');
  check('the hidden one needs an answer', await rowState('/s/1/', 'needs you'));
  check('…and the page says which', await until(`window.__said.some(l => l.includes('waiting for your answer'))`));
  check('…with no card in the main session', await js(`document.getElementById('ask').hidden`));
  const chip = `document.getElementById('needs-chip')`;
  check('the header counts it', await until(`!${chip}.hidden && ${chip}.textContent === '1 needs you'`), await js(`${chip}?.textContent`));
  check('…and so does the tab title', await js(`document.title.startsWith('● 1 ')`), await js(`document.title`));
  await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 800, deviceScaleFactor: 1, mobile: false });
  check('a narrow screen shows it with the list closed', await until(`(() => { const r = ${chip}.getBoundingClientRect(); return r.width > 0 && r.left >= 0 && r.right <= 390 && document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2) === ${chip}; })()`, 3000), await js(`JSON.stringify(${chip}.getBoundingClientRect())`));
  await cmd('Emulation.clearDeviceMetricsOverride');
  check('the shortcuts sheet lists its key', await js(`[...document.querySelectorAll('#help dt')].some((n) => n.textContent === 'Alt N')`));
  await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'n', code: 'KeyN', windowsVirtualKeyCode: 78, modifiers: 1 });
  check('Alt+N goes to the session that needs you', await at('/s/1/'), await js(`location.pathname`));
  check('…where nothing else is counted', await until(`${chip}.hidden && !document.title.startsWith('●')`), await js(`document.title`));
  await go('/');
  check('the chip is there again on the way back', await until(`!${chip}.hidden`));
  await js(`${chip}.click()`);
  await at('/s/1/');
  check('its card is in its own page', await until(`!document.getElementById('ask').hidden && document.getElementById('ask-line').textContent.includes('hidden.txt')`));
  await js(`document.querySelector('#ask [data-d="allow"]').click()`);
  check('answered there, the file is written', await logHas('Done.') && existsSync(join(WORK, 'hidden.txt')));
  // Its files and its Pause button are its own process's, not the main one's.
  const got = await js(`(async () => {
    for (let i = 0; i < 50 && !document.querySelector('.turn-downloads .dl-get'); i++) await new Promise((r) => setTimeout(r, 100));
    const a = document.querySelector('.turn-downloads .dl-get');
    if (!a) return 'no card';
    const r = await fetch(a.href);
    return [new URL(a.href).pathname, r.status, r.headers.get('content-security-policy'), r.headers.get('content-disposition')].join(' | ');
  })()`);
  check('a download comes from its own session, still sandboxed', got.startsWith('/s/1/api/download | 200 | ') && got.includes('sandbox') && got.includes('attachment'), got);
  await send('hold three');
  check('its turn can be paused', await until(`!document.getElementById('pause').hidden`));
  await js(`document.getElementById('pause').click()`);
  check('…from its own page', await until(`document.getElementById('pause').dataset.state === 'pending'`));
  release('hold three');
  check('…and the reply still arrives', await logHas('ok hold three'));

  // Finished while nobody was looking: unread until a visible page shows it.
  const listed = (n) => js(`fetch('/api/live', {cache:'no-store'}).then(r => r.json()).then(d => d.sessions.find(s => s.n === ${n}).unread || '')`);
  const readBtn = `document.querySelector('.live-read')`;
  const hide = (hidden) => js(`(() => { Object.defineProperty(document, 'hidden', { configurable: true, get: () => ${hidden} }); document.dispatchEvent(new Event('visibilitychange')); })()`);
  await send('hold u1');
  await wait(() => holds.has('hold u1'));
  await go('/');
  check('nothing to mark while nothing is unread', await until(`${readBtn}.hidden && ${chip}.hidden`));
  await release('hold u1');
  check('a turn that finished out of sight is marked, in words', await rowState('/s/1/', 'finished, not read'));
  check('…the header counts it, quietly', await until(`!${chip}.hidden && ${chip}.textContent === '1 finished' && ${chip}.classList.contains('quiet')`), await js(`${chip}.textContent`));
  check('…and the tab title does not', !(await js(`document.title.startsWith('● 1 ')`)), await js(`document.title`));
  await cmd('Page.reload', { ignoreCache: true });
  await sleep(300);
  check('…and a reload keeps the mark', await at('/') && await rowState('/s/1/', 'finished, not read'));
  await send('seen here');
  await logHas('ok seen here');
  await sleep(1500);
  check('a turn that finishes on the page in view is never unread', await listed(0) === '', await listed(0));
  await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'n', code: 'KeyN', windowsVirtualKeyCode: 78, modifiers: 1 });
  check('Alt+N goes to the unread one', await at('/s/1/'), await js(`location.pathname`));
  let read = false;
  for (let i = 0; i < 40 && !read; i++, await sleep(100)) read = await listed(1) === '';
  check('…which is read once it is on screen', read);
  await send('hold u2');
  await wait(() => holds.has('hold u2'));
  await hide(true);
  await release('hold u2');
  await logHas('ok hold u2');
  await sleep(1500);
  check('a hidden tab has read nothing', await listed(1) === 'finished', await listed(1));
  await hide(false);
  read = false;
  for (let i = 0; i < 40 && !read; i++, await sleep(100)) read = await listed(1) === '';
  check('…until it is looked at', read);
  await send('hold u3');
  await wait(() => holds.has('hold u3'));
  await go('/');
  await release('hold u3');
  check('mark all read is offered', await until(`!${readBtn}.hidden`));
  await js(`${readBtn}.click()`);
  check('…and clears every mark', await until(`${readBtn}.hidden && ${chip}.hidden`) && await listed(1) === '' && await rowState('/s/1/', 'idle'));
  // One to answer beside one to read, in a list made up for it: the order
  // in it puts the unread one first.
  await js(`(() => { const real = window.fetch; window.__real = real; window.fetch = (u, i) => u === '/api/live' && !i?.method ? Promise.resolve(new Response(JSON.stringify({ offered: true, dir: '/w', sessions: [
    { n: 0, path: '/', state: 'idle' }, { n: 8, path: '/s/8/', title: 'broke', state: 'idle', turns: 1, unread: 'failed' }, { n: 9, path: '/s/9/', title: 'asks', state: 'needs you' }] }))) : real(u, i); document.dispatchEvent(new Event('visibilitychange')); })()`);
  check('both show, the answer first', await until(`${chip}.textContent === '1 needs you · 1 failed' && !${chip}.classList.contains('quiet')`), await js(`${chip}.textContent`));
  check('…a failure says so', await rowState('/s/8/', 'failed, not read'));
  await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 800, deviceScaleFactor: 1, mobile: false });
  check('…and the chip fits a narrow screen', await until(`(() => { const r = ${chip}.getBoundingClientRect(); return r.width > 0 && r.left >= 0 && r.right <= 390 && document.getElementById('work-toggle').getBoundingClientRect().right <= 390; })()`, 3000), await js(`JSON.stringify(document.getElementById('work-toggle').getBoundingClientRect())`));
  await cmd('Emulation.clearDeviceMetricsOverride');
  await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'n', code: 'KeyN', windowsVirtualKeyCode: 78, modifiers: 1 });
  check('Alt+N answers before it reads', await until(`location.pathname === '/s/9/'`), await js(`location.pathname`));
  await cmd('Page.navigate', { url: ORIGIN + '/s/1/' });
  await at('/s/1/');

  // What a child's commands see.
  await send('env');
  await until(`!document.getElementById('ask').hidden`);
  await js(`document.querySelector('#ask [data-d="allow"]').click()`);
  check('the command ran', await wait(() => existsSync(join(WORK, 'env.txt')) && readFileSync(join(WORK, 'env.txt'), 'utf8').includes('PATH=')));
  await sleep(500);
  const env = readFileSync(join(WORK, 'env.txt'), 'utf8');
  check('no web token or child marker in a command’s environment', !env.includes(TOKEN) && !env.includes('JANETCODE_WEB'), env.split('\n').filter(l => l.includes('JANET')).join(' '));
  const [child1] = children();
  const procText = readFileSync(`/proc/${child1}/cmdline`, 'utf8') + readFileSync(`/proc/${child1}/environ`, 'utf8');
  check('no token in the child’s arguments or starting environment', !procText.includes(TOKEN) && !procText.includes('JANETCODE_WEB_TOKEN'));

  // The terminal's websocket through the proxy.
  const term = await js(`new Promise((done) => { let seen = ''; const s = new WebSocket('ws://' + location.host + JanetPath('/api/term')); s.onopen = () => s.send(JSON.stringify({type:'in', data:'echo term-$((40+2))\\n'})); s.onmessage = (e) => { seen += e.data; if (seen.includes('term-42')) { s.close(); done(true); } }; s.onerror = () => done('error'); setTimeout(() => done(seen), 8000); })`);
  check('the terminal works under the prefix', term === true, String(term));

  // The stream survives a reload.
  await cmd('Page.reload', { ignoreCache: true });
  await sleep(300);
  check('a reload of a child page shows its conversation', await at('/s/1/') && await logHas('ok hold two'));

  // An earlier conversation, open live beside.
  await go('/');
  await js(`document.getElementById('new-chat').click()`);
  check('a new conversation in the main session', await until(`[...document.querySelectorAll('#sessions li[data-id]')].some(li => li.innerText.includes('hold one') && li.querySelector('[data-sess-menu]')) && !document.getElementById('log').innerText.includes('hold one') && window.JanetLive.offered()`));
  const earlier = await js(`[...document.querySelectorAll('#sessions li[data-id]')].find(li => li.innerText.includes('hold one'))?.dataset.id || ''`);
  await js(`document.querySelector('#sessions li[data-id="${earlier}"] [data-sess-menu]').click()`);
  await js(`document.querySelector('.sess-menu [data-act="live"]').click()`);
  check('open live beside goes to a new child', await at('/s/2/'), await js(`location.pathname`));
  check('…on that conversation', await logHas('ok hold one'));
  await go('/');
  await until(`!!document.querySelector('#sessions li[data-id="${earlier}"]')`);
  await js(`document.querySelector('#sessions li[data-id="${earlier}"] span').click()`);
  check('picking a conversation a live session holds goes to it', await at('/s/2/'), await js(`location.pathname + ' ' + document.getElementById('status').textContent`));

  // Memory, then a picture.
  await go('/');
  await sleep(2000);
  console.log('memory: front ' + memory(front.pid));
  for (const [i, pid] of children().entries()) console.log(`memory: child ${i + 1} ` + memory(pid));
  if (process.env.UI_LIVE_SHOT) {
    await cmd('Emulation.setDeviceMetricsOverride', { width: 1280, height: 720, deviceScaleFactor: 1, mobile: false });
    await sleep(500);
    writeFileSync(process.env.UI_LIVE_SHOT, Buffer.from((await cmd('Page.captureScreenshot', { format: 'png' })).result.data, 'base64'));
  }

  // Stop.
  const two = children()[1];
  await js(`document.querySelector('.live-stop[data-stop="2"]').click()`);
  check('stop takes it off the list', await until(`!document.querySelector('.live-go[data-path="/s/2/"]')`));
  check('…and ends its process', await wait(() => !alive(two)));

  // A crash.
  process.kill(children()[0], 'SIGKILL');
  check('a killed child shows as stopped', await rowState('/s/1/', 'stopped'));
  check('…saying why', await until(`!!document.querySelector('.live-error')?.textContent`), await js(`document.getElementById('live-list').innerText`));
  await send('after the crash');
  check('…and the main session goes on', await logHas('ok after the crash'));
  await js(`document.querySelector('.live-go[data-path="/s/1/"]').click()`);
  check('its page says it has stopped', await until(`location.pathname === '/s/1/' && document.body.innerText.includes('has stopped')`));
  await cmd('Page.navigate', { url: ORIGIN + '/' });
  await at('/');

  // The front killed outright, with a turn running in a child.
  await js(`document.getElementById('live-new').click()`);
  await at('/s/3/');
  await send('hold last');
  await wait(() => holds.has('hold last'));
  await go('/');
  await js(`document.getElementById('live-new').click()`);
  await at('/s/4/');
  const left = children();
  check('two children before the kill', left.length === 2, String(left));
  const sessions = join(process.env.XDG_DATA_HOME, 'janetcode', 'sessions');
  process.kill(front.pid, 'SIGKILL');
  check('no child outlives a killed front', await wait(() => left.every(p => !alive(p)), 15000), left.filter(alive).join(' '));
  const locks = readdirSync(sessions, { recursive: true }).filter(f => String(f).endsWith('.lock'));
  const held = locks.filter(f => { try { execFileSync('flock', ['-n', join(sessions, String(f)), 'true']); return false; } catch (_) { return true; } });
  check('…and no session is left held', locks.length > 0 && held.length === 0, `${held.length} of ${locks.length}`);

  check('no uncaught exceptions in the page', pageErrors.length === 0, pageErrors.join(' | '));
} catch (e) {
  check('the run finished', false, e.message + ' ' + String(e.stack).split('\n').filter(l => l.includes('live.mjs')).join(' '));
} finally {
  for (const pid of children()) try { process.kill(pid, 'SIGKILL'); } catch (_) {}
  try { front.kill('SIGKILL'); } catch (_) {}
}
ws.close();
model.close();
model.closeAllConnections();
for (const r of results) console.log(r);
const failed = results.filter(r => r.startsWith('FAIL')).length;
if (failed) console.log(serverLog.slice(-2000));
console.log(failed ? `${failed} FAILED` : 'ALL PASS');
process.exit(failed ? 1 : 0);
