// Real turns through the real server: janetcode --web talks to a scripted
// OpenAI-compatible model started here, and the page is driven in headless
// Chrome. Nothing is faked inside the page, so this covers what
// interact.mjs cannot: the model call, the permission round trip through
// /api/permission, the file really written, and the /events log replayed
// after a reload, including one in the middle of a streaming reply.
//
// The model answers by what it is sent:
//   "write <file>"  → a write_file call for <file>, then "Wrote <file>."
//                      once the result comes back (or "Not written." if
//                      the result is an error)
//   "drip"          → a reply streamed slowly, a word every 150 ms
//   "slowly"        → a bash call that prints, then waits, then "Ran it."
//   "make report"   → a bash call that writes a CSV, a PNG and a .env,
//                      then "Made it."
//   "hold"          → a reply that waits until the test releases it
//   "pause here"    → the same wait, then a list_dir call, then "Went on."
//   anything else   → "ok"
//
// usage: node turn.mjs <appURL> <cdpPort> <modelPort> <workDir>
import http from 'http';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'fs';
import { execFileSync } from 'child_process';
import { join } from 'path';

const [APP, CDP_PORT, MODEL_PORT, WORK] = process.argv.slice(2);
const sleep = (ms) => new Promise(r => setTimeout(r, ms));

const DRIP = 'one two three four five six seven eight nine ten done dripping'.split(' ');
const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';
let calls = 0;
// What the model was last told by the user, per call, and the held reply.
const heard = [];
let release = () => {};
const refused = new Set();
// What the model was told each tool call came to.
const results_ = [];
// How often a retried request held the prompt it retries.
const prompts = [];

function chunk(res, delta, finish = null) {
  res.write(`data: ${JSON.stringify({ model: 'turn-model', choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`);
}

function finish(res, reason) {
  chunk(res, {}, reason);
  res.write(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: 50, completion_tokens: 5 } })}\n\n`);
  res.end('data: [DONE]\n\n');
}

const model = http.createServer((req, res) => {
  if (req.url === '/v1/models') {
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end('{"data":[{"id":"turn-model"}]}');
    return;
  }
  if (req.url !== '/v1/chat/completions') { res.writeHead(404); res.end(); return; }
  let body = '';
  req.on('data', (d) => { body += d; });
  req.on('end', async () => {
    calls++;
    const msgs = JSON.parse(body).messages || [];
    const last = msgs[msgs.length - 1] || {};
    const lastUser = [...msgs].reverse().find(m => m.role === 'user') || {};
    const said = typeof lastUser.content === 'string' ? lastUser.content
      : (lastUser.content || []).map(p => p.text || '').join(' ');
    heard.push(said);
    if (last.role === 'tool') results_.push(String(last.content));
    // The first of these is refused, so there is a failed turn to retry.
    const flaky = (said.match(/flaky \w+/) || [])[0];
    if (flaky && !refused.has(flaky)) {
      refused.add(flaky);
      res.writeHead(400, { 'content-type': 'application/json' });
      res.end('{"error":{"message":"not this time"}}');
      return;
    }
    if (flaky) prompts.push(msgs.filter((m) => m.role === 'user' && JSON.stringify(m.content).includes(flaky)).length);
    res.writeHead(200, { 'content-type': 'text/event-stream' });
    if (/^(hold|pause here)/.test(said) && last.role === 'user') await new Promise(r => { release = r; });
    if (/^pause here/.test(said) && last.role === 'user') {
      chunk(res, { role: 'assistant', tool_calls: [{ index: 0, id: 'call_' + calls, type: 'function', function: { name: 'list_dir', arguments: '{"path":"."}' } }] });
      finish(res, 'tool_calls');
      return;
    }
    if (last.role === 'tool') {
      const file = (said.match(/write (\S+)/) || [])[1] || '?';
      const failed = /denied|not run|declined/i.test(String(last.content));
      chunk(res, { role: 'assistant', content: /^pause here/.test(said) ? 'Went on.' : /make report/.test(said) ? 'Made it.' : /slowly/.test(said) ? 'Ran it.' : failed ? 'Not written.' : `Wrote ${file}.` });
      finish(res, 'stop');
      return;
    }
    const w = said.match(/write (\S+)/);
    if (w) {
      chunk(res, { role: 'assistant', tool_calls: [{ index: 0, id: 'call_' + calls, type: 'function', function: { name: 'write_file', arguments: JSON.stringify({ path: w[1], content: `hi from the model\n` }) } }] });
      finish(res, 'tool_calls');
      return;
    }
    if (/make report/.test(said)) {
      const command = `printf 'a,b\\n1,2\\n' > report.csv; echo K=1 > .env; echo ${PNG} | base64 -d > chart.png`;
      chunk(res, { role: 'assistant', tool_calls: [{ index: 0, id: 'call_' + calls, type: 'function', function: { name: 'bash', arguments: JSON.stringify({ command }) } }] });
      finish(res, 'tool_calls');
      return;
    }
    if (/slowly/.test(said)) {
      chunk(res, { role: 'assistant', tool_calls: [{ index: 0, id: 'call_' + calls, type: 'function', function: { name: 'bash', arguments: JSON.stringify({ command: 'for i in 1 2 3 4; do echo live-line-$i; sleep 1; done' }) } }] });
      finish(res, 'tool_calls');
      return;
    }
    if (/drip/.test(said)) {
      for (const word of DRIP) {
        chunk(res, { content: word + ' ' });
        await sleep(150);
      }
      finish(res, 'stop');
      return;
    }
    chunk(res, { role: 'assistant', content: 'ok' });
    finish(res, 'stop');
  });
});
await new Promise(r => model.listen(Number(MODEL_PORT), '127.0.0.1', r));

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
// Uncaught exceptions anywhere in the page's scripts fail the run.
const pageErrors = [];
ws.onmessage = (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
  if (m.method === 'Runtime.exceptionThrown') pageErrors.push(String(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text).split('\n')[0]);
};
const cmd = (method, params = {}) => new Promise(res => { const id = ++seq; if (process.env.UI_TRACE === "2") console.error(">", id, method, String(params.expression || params.type || "").slice(0, 140)); pending.set(id, res); ws.send(JSON.stringify({ id, method, params })); });
await cmd('Runtime.enable');
const js = async (expression) => {
  const r = await cmd('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
  if (r.result.exceptionDetails) throw new Error('page JS error: ' + (r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text));
  return r.result.result.value;
};
const until = async (expr, ms = 10000) => {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) {
    try { if (await js(expr)) return true; } catch (_) { /* the page is reloading */ }
  }
  return false;
};
const results = [];
const check = (name, ok, extra = '') => { if (process.env.UI_TRACE) console.error(ok ? 'ok' : 'FAIL', name, ok ? '' : extra); results.push(`${ok ? 'PASS' : 'FAIL'} ${name}${extra ? ' — ' + extra : ''}`); };
const logText = () => js(`document.getElementById('log').innerText`);
const send = (text) => js(`(() => { const i = document.getElementById('input'); i.value = ${JSON.stringify(text)}; i.dispatchEvent(new Event('input', {bubbles:true})); document.getElementById('send').click(); })()`);
const idle = () => until(`document.getElementById('stop').hidden`, 15000);
// A page with a draft or a running turn asks before it is left, and nobody
// here would answer.
const reload = async () => { if (!(await until(`document.getElementById('stop').hidden && !document.getElementById('input').value.trim()`, 15000))) throw new Error('reload with a draft or a running turn: ' + await js(`document.getElementById('input').value`)); await cmd('Page.reload', { ignoreCache: true }); await sleep(300); await until(`document.readyState === 'complete' && !!document.getElementById('log')`); };

await sleep(1500);

// 1. A write the user allows: the card asks about the file, the file is
// written by the real tool, and the model's answer arrives.
await send('write hello.txt');
check('a write asks for permission', await until(`!document.getElementById('ask').hidden`));
const asked = await js(`document.getElementById('ask-line').textContent`);
check('…naming the file', /hello\.txt/.test(asked), asked);
await js(`document.querySelector('#ask [data-d="allow"]').click()`);
check('the card goes away once answered', await until(`document.getElementById('ask').hidden`));
check('the model answers after the tool result', await until(`document.getElementById('log').innerText.includes('Wrote hello.txt.')`), (await logText()).slice(-200));
const path = join(WORK, 'hello.txt');
check('the file is on disk', existsSync(path) && readFileSync(path, 'utf8') === 'hi from the model\n');
check('the tool row says it is done', await js(`!!document.querySelector('#log .tool.st-done')`));

// 2. A reload shows the same conversation, from the server's log.
await reload();
check('after a reload the answer is still there', await until(`document.getElementById('log').innerText.includes('Wrote hello.txt.')`), (await logText()).slice(-200));
check('…and so is the tool row', await until(`!!document.querySelector('#log .tool.st-done')`));

// 3. A write the user denies: nothing is written, and the model is told.
await idle();
await send('write denied.txt');
check('a second write asks again', await until(`!document.getElementById('ask').hidden`));
await js(`document.querySelector('#ask [data-d="deny"]').click()`);
check('a denied write is reported to the model', await until(`document.getElementById('log').innerText.includes('Not written.')`), (await logText()).slice(-200));
check('…and the file does not exist', !existsSync(join(WORK, 'denied.txt')));
check('…and the row says it was declined', await js(`!!document.querySelector('#log .tool.st-declined')`));

// 4. A reload in the middle of a streaming reply: the page picks the turn
// up from the log and shows the whole reply once it ends.
await idle();
await send('drip');
await until(`document.getElementById('log').innerText.includes('three')`);
await reload();
check('a reload mid-reply shows the whole reply', await until(`document.getElementById('log').innerText.includes('done dripping')`, 15000), (await logText()).slice(-200));
const once = await js(`(document.getElementById('log').innerText.match(/one two three/g) || []).length`);
check('…exactly once', once === 1, `seen ${once} times`);

// 5. Resuming an earlier conversation from the rail shows it. The server
// streams the loaded thread before it answers /api/load; the page used
// to clear the log when that answer came, wiping what had just arrived
// (a long thread overflowed the stream's buffer and came back on the
// reconnect, so it takes a short one to see it).
await until(`document.getElementById('stop').hidden`, 15000);
await js(`document.getElementById('new-chat').click()`);
check('a new chat starts empty', await until(`!document.getElementById('empty').hidden && !document.querySelector('#log article.turn')`));
await send('short one');
check('the short conversation is answered', await until(`[...document.querySelectorAll('#log article.turn:not(.you) .md')].some((n) => n.textContent.trim() === 'ok')`));
await until(`document.getElementById('stop').hidden`, 15000);
await js(`document.getElementById('new-chat').click()`);
await until(`!document.querySelector('#log article.turn')`);
const pick = `[...document.querySelectorAll('#sessions li[data-id]')].find((li) => li.textContent.includes('short one'))`;
check('the short conversation is in the rail', await until(`!!${pick}`));
// Whichever arrives first, the answer or the thread, no row of the
// loaded conversation may be taken down again once drawn.
await js(`window.__rm = 0; new MutationObserver((ms) => { for (const m of ms) for (const n of m.removedNodes) if (n.textContent && n.textContent.includes('short one')) window.__rm++; }).observe(document.getElementById('log'), { childList: true }); ${pick}?.click()`);
await sleep(1000);
check('a resumed conversation shows its thread', await until(`document.getElementById('log').innerText.includes('short one')`, 3000), (await logText()).slice(-200));
check('…and not the empty page', await js(`document.getElementById('empty').hidden`));
check('…and nothing of it was drawn and then wiped', (await js('window.__rm')) === 0);

// 6. A command that takes a while shows its last lines under its card
// while it runs, and the result takes their place.
await idle();
await send('slowly');
await until(`!document.getElementById('ask').hidden || !!document.querySelector('.live-out')`);
await js(`document.getElementById('ask').hidden || document.querySelector('#ask [data-d="allow"]').click()`);
const liveText = `(document.querySelector('#log .tool.st-running .live-out')?.textContent || '')`;
check('a running command shows its output', await until(`${liveText}.includes('live-line-2')`), await js(liveText));
check('the result replaces the live lines', await until(`document.getElementById('log').innerText.includes('Ran it.') && !document.querySelector('.live-out')`, 15000));
// 6. The queue: what waits is listed, and can be moved, deleted, edited
// back into the composer and sent now.
const enter = (text) => js(`(() => { const i = document.getElementById('input'); i.value = ${JSON.stringify(text)}; i.dispatchEvent(new Event('input', {bubbles:true})); i.form.requestSubmit(); })()`);
const queued = () => js(`[...document.querySelectorAll('#queue li .q-text')].map((n) => n.textContent)`);
const queueIs = (want) => until(`JSON.stringify([...document.querySelectorAll('#queue li .q-text')].map((n) => n.textContent)) === ${JSON.stringify(JSON.stringify(want))}`, 5000);
const rowClick = (text, act) => js(`[...document.querySelectorAll('#queue li')].find((li) => li.querySelector('.q-text').textContent === ${JSON.stringify(text)}).querySelector('[data-act="${act}"]').click()`);
await until(`document.getElementById('stop').hidden`, 15000);
await enter('hold the line');
await until(`!document.getElementById('stop').hidden`);
for (const t of ['q alpha', 'q beta', 'q gamma', '/effort high']) await enter(t);
check('waiting messages are listed, a setting marked as one', await queueIs(['q alpha', 'q beta', 'q gamma', 'Setting: /effort high']), JSON.stringify(await queued()));
check('…and a setting offers no edit or send', await js(`(() => { const li = document.querySelector('#queue li:last-child'); return !li.querySelector('[data-act="edit"], [data-act="send"]'); })()`));
await rowClick('q gamma', 'up');
check('move up reorders', await queueIs(['q alpha', 'q gamma', 'q beta', 'Setting: /effort high']), JSON.stringify(await queued()));
await rowClick('q beta', 'delete');
check('delete removes one', await queueIs(['q alpha', 'q gamma', 'Setting: /effort high']), JSON.stringify(await queued()));
await js(`(() => { const i = document.getElementById('input'); i.value = 'my draft'; i.dispatchEvent(new Event('input', {bubbles:true})); })()`);
await rowClick('q alpha', 'edit');
check('edit takes it out of the queue', await queueIs(['q gamma', 'Setting: /effort high']), JSON.stringify(await queued()));
check('…into the composer, under the draft', await until(`document.getElementById('input').value === 'my draft\\n\\nq alpha'`, 3000), await js(`document.getElementById('input').value`));
await js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); })()`);
await rowClick('q gamma', 'send');
check('send now takes it out of the queue', await queueIs(['Setting: /effort high']), JSON.stringify(await queued()));
await rowClick('Setting: /effort high', 'delete');
check('the list is hidden once empty', await until(`document.getElementById('queue').hidden`, 3000));
release();
await until(`document.getElementById('stop').hidden`, 15000);
await enter('after steering');
check('the sent-now message reached the model', await (async () => { for (let i = 0; i < 50; i++) { if (heard.some((h) => h.includes('q gamma'))) return true; await sleep(100); } return false; })(), JSON.stringify(heard.slice(-3)));
await until(`document.getElementById('stop').hidden`, 15000);

// 7. Comments on the diff: the + on a /diff line stores a draft that shows
// under the line, and the tray sends them all.
const git = (...a) => execFileSync('git', ['-C', WORK, '-c', 'user.name=t', '-c', 'user.email=t@example.com', '-c', 'commit.gpgsign=false', ...a]);
git('init', '-q');
writeFileSync(join(WORK, 'notes.txt'), 'one\ntwo\nthree\n');
git('add', 'notes.txt');
git('commit', '-qm', 'init');
writeFileSync(join(WORK, 'notes.txt'), 'one\nTWO <b>x</b>\nthree\n');
const key = async (k, code, keyCode, text) => {
  await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: k, code, windowsVirtualKeyCode: keyCode, text });
  await cmd('Input.dispatchKeyEvent', { type: 'keyUp', key: k, code, windowsVirtualKeyCode: keyCode });
};
const addAt = (n) => `[...document.querySelectorAll('#log pre.dc:last-of-type .dl[data-path="notes.txt"][data-line="${n}"]:not(.del) .dl-add')].pop()`;
await enter('/diff notes.txt');
check('a /diff sheet offers a + on its lines', await until(`!!${addAt(2)}`));
check('…and shows repository text as text', await js(`!document.querySelector('#log pre.dc b') && document.querySelector('#log pre.dc').textContent.includes('<b>x</b>')`));
check('…one tab stop for the sheet', await js(`document.querySelectorAll('#log pre.dc .dl-add[tabindex="0"]').length === 1`));
await js(`${addAt(2)}.click()`);
check('the + opens a comment box', await js(`document.activeElement.matches('.dc-box textarea')`));
await js(`document.activeElement.value = 'lower case please'`);
await key('Enter', 'Enter', 13, '\r');
check('Enter saves it under its line', await until(`document.querySelector('#log .dc-draft')?.textContent.includes('notes.txt:2')`, 5000), await js(`document.getElementById('status').textContent`));
check('…the box is gone', await js(`!document.querySelector('.dc-box')`));
check('…and the tray counts it', await js(`!document.getElementById('draft-tray').hidden && document.getElementById('draft-count').textContent === '1 comment'`));
await js(`document.querySelector('#log .dc-draft button').click()`);
check('Remove drops it', await until(`!document.querySelector('.dc-draft') && document.getElementById('draft-tray').hidden`, 5000));
await js(`${addAt(1)}.focus()`);
await key('ArrowDown', 'ArrowDown', 40);
await key('Enter', 'Enter', 13, '\r');
check('the keyboard reaches a line and opens its box', await until(`document.activeElement.matches('.dc-box textarea')`, 3000), await js(`document.activeElement.outerHTML.slice(0, 120)`));
await key('Escape', 'Escape', 27);
check('Escape closes the box', await js(`!document.querySelector('.dc-box') && document.activeElement.matches('.dl-add')`));
await js(`${addAt(3)}.click(); document.activeElement.value = 'and this one'; document.querySelector('.dc-box .dc-save').click()`);
await until(`!!document.querySelector('.dc-draft')`, 5000);
await reload();
check('drafts survive a reload', await until(`!!document.querySelector('#log .dc-draft') && !document.getElementById('draft-tray').hidden`, 8000));
const tail = `(() => { const v = document.getElementById('chat-view'); return v.scrollHeight - v.scrollTop - v.clientHeight; })()`;
check('…and the thread opens on its newest message', await until(`${tail} < 80`, 3000), await js(tail));
await js(`document.getElementById('draft-send').click()`);
check('Send clears the tray', await until(`document.getElementById('draft-tray').hidden`, 8000));
check('…and the comment reaches the model', await (async () => { for (let i = 0; i < 80; i++) { if (heard.some((h) => h.includes('and this one') && h.includes('notes.txt:3'))) return true; await sleep(100); } return false; })(), JSON.stringify(heard.slice(-2)).slice(0, 400));
await until(`document.getElementById('stop').hidden`, 15000);

// 8. Quoting a reply: a selection inside it offers Quote, which puts the
// text into the composer as a quote and keeps the draft.
await send('short quote');
await until(`document.getElementById('stop').hidden && [...document.querySelectorAll('#log article.turn:not(.you) .md')].some((n) => n.textContent.trim() === 'ok')`, 15000);
const theReply = `[...document.querySelectorAll('#log article.turn:not(.you) .md')].filter((n) => n.textContent.trim() === 'ok').pop()`;
const select = (node) => js(`(() => { const r = document.createRange(); r.selectNodeContents(${node}); const s = getSelection(); s.removeAllRanges(); s.addRange(r); })()`);
const quoteShown = `!document.querySelector('.quote-btn').hidden`;
await select(`[...document.querySelectorAll('#log article.turn.you .bubble')].pop()`);
await sleep(300);
check('a selection in your own message offers no Quote', !(await js(quoteShown)));
await select(theReply);
check('a selection in a reply offers Quote', await until(quoteShown, 3000));
await js(`getSelection().removeAllRanges()`);
check('…which goes with the selection', await until(`document.querySelector('.quote-btn').hidden`, 3000));
await js(`(() => { const i = document.getElementById('input'); i.value = 'before after'; i.focus(); i.setSelectionRange(6, 6); i.blur(); })()`);
await select(theReply);
await until(quoteShown, 3000);
const box = await js(`(() => { const r = document.querySelector('.quote-btn').getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; })()`);
for (const type of ['mousePressed', 'mouseReleased']) await cmd('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 });
check('clicking it inserts the quote at the cursor', await until(`document.getElementById('input').value === 'before\\n\\n> ok\\n\\n after'`, 3000), JSON.stringify(await js(`document.getElementById('input').value`)));
check('…with the composer focused', await js(`document.activeElement.id === 'input'`));
await js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); i.blur(); })()`);
await select(theReply);
await until(quoteShown, 3000);
await key('Tab', 'Tab', 9);
check('Tab reaches the button', await js(`document.activeElement.matches('.quote-btn')`));
await key('Enter', 'Enter', 13, '\r');
check('…and Enter quotes', await until(`document.getElementById('input').value === '> ok\\n\\n'`, 3000), JSON.stringify(await js(`document.getElementById('input').value`)));
await cmd('Emulation.setTouchEmulationEnabled', { enabled: true });
await js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); i.blur(); })()`);
await select(theReply);
await until(quoteShown, 3000);
const at = await js(`(() => { const r = document.querySelector('.quote-btn').getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; })()`);
await cmd('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [at] });
await cmd('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
check('a tap quotes', await until(`document.getElementById('input').value === '> ok\\n\\n'`, 3000), JSON.stringify(await js(`document.getElementById('input').value`)));
await cmd('Emulation.setTouchEmulationEnabled', { enabled: false });

// A message holding a credential is held: nothing reaches the model or the
// input history until the card is answered. Assembled so no key shape sits
// in the source.
const KEY = 'ghp_' + 'z9Y8'.repeat(9);
const cardShown = `!document.getElementById('hold-card').hidden`;
await idle();
let before = heard.length;
await send('use ' + KEY + ' for it');
check('a message with a credential brings up the card', await until(cardShown, 5000));
check('…which names the kind and not the value', await js(`(() => { const c = document.getElementById('hold-card').innerText; return c.includes('a GitHub token') && !c.includes(${JSON.stringify(KEY)}); })()`));
check('…with the least revealing choice focused', await js(`document.activeElement.dataset.choice === 'reference'`));
await sleep(300);
check('…and nothing is sent or remembered meanwhile', heard.length === before && !(await js(`Object.values(localStorage).join(' ').includes(${JSON.stringify(KEY)})`)));
await key('Escape', 'Escape', 27);
check('esc goes back to editing', await until(`!(${cardShown}) && document.getElementById('input').value === 'use ${KEY} for it'`, 3000));
await js(`document.getElementById('send').click()`);
await until(cardShown, 5000);
await js(`document.querySelector('#hold-card [data-choice="redact"]').click()`);
// The page shows the message a moment before the model is asked.
for (let i = 0; i < 80 && !heard.slice(before).some((h) => h.includes('use [redacted]')); i++) await sleep(100);
check('redacted, it is sent without the value', await until(`document.getElementById('log').innerText.includes('use [redacted] for it')`, 8000) && heard.length > before && heard.slice(before).every(h => !h.includes(KEY)) && heard.at(-1).includes('use [redacted]'), heard.at(-1));
await idle();
check('…and the history holds what was sent', await js(`(() => { const h = localStorage.getItem('janetcode-hist') || ''; return h.includes('use [redacted] for it') && !h.includes(${JSON.stringify(KEY)}); })()`));

// A note steering a running turn is held the same way.
await send('hold on');
await until(`document.body.classList.contains('busy') || !!document.getElementById('cancel')?.offsetParent`, 5000);
await sleep(300);
await js(`(() => { const i = document.getElementById('input'); i.value = 'also ' + ${JSON.stringify(KEY)}; i.focus(); i.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', ctrlKey: true, bubbles: true, cancelable: true })); })()`);
check('a steering note with a credential is held', await until(cardShown, 5000));
await js(`document.querySelector('#hold-card [data-choice=""]').click()`);
check('…and comes back to the composer', await until(`document.getElementById('input').value === 'also ${KEY}'`, 3000));
await js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); })()`);
release();
await idle();

// 9. Copy path and Open in editor, on tool rows, changed files and /diff
// file headers. The link is caught instead of followed.
await cmd('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
// The quoted draft would have the reload ask before leaving.
await js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); localStorage.removeItem('janetcode-editor'); localStorage.removeItem('janetcode-diff-view'); })()`);
await reload();
await send('write extra.txt');
await until(`!document.getElementById('ask').hidden`);
await js(`document.querySelector('#ask [data-d="allow"]').click()`);
await until(`document.getElementById('log').innerText.includes('Wrote extra.txt.') && document.getElementById('stop').hidden`, 15000);
await js(`window.__links = []; JanetEditor.go = (u) => window.__links.push(u); window.__copied = []; navigator.clipboard.writeText = async (t) => { window.__copied.push(t); }`);
const toolRow = `[...document.querySelectorAll('#log .tool')].filter((n) => n.querySelector('.sum')?.textContent.includes('extra.txt')).pop()`;
const wanted = join(WORK, 'extra.txt');
check('a tool row naming a file offers copy and open', await until(`!!${toolRow}?.querySelector('.fa-copy') && !!${toolRow}.querySelector('.fa-open')?.offsetParent`, 5000));
const wasOpen = await js(`${toolRow}.classList.contains('open')`);
await js(`${toolRow}.querySelector('.fa-copy').click()`);
check('Copy path copies the absolute path', await until(`window.__copied[0] === ${JSON.stringify(wanted)}`, 3000), await js(`JSON.stringify(window.__copied)`));
check('…without opening or closing the row', (await js(`${toolRow}.classList.contains('open')`)) === wasOpen);
// The hint is read at once: the turn's "done in" may replace it.
const pickHint = await js(`${toolRow}.querySelector('.fa-open').click(), document.getElementById('status').textContent`);
await sleep(200); // a dialog takes the focus a frame after it opens
check('Open with no editor picked asks for one', await js(`!document.getElementById('settings').hidden && !document.getElementById('editor-set').hidden && document.activeElement.matches('#editor-seg button')`) && pickHint.includes('Pick your editor'), await js(`[document.getElementById('settings').hidden, document.getElementById('editor-set').hidden, document.activeElement.outerHTML.slice(0, 80), document.getElementById('status').textContent].join(' / ')`));
await js(`document.querySelector('[data-editor-id="vscode"]').click()`);
check('…and picking it opens the file at its line', await until(`window.__links[0] === 'vscode://file' + ${JSON.stringify(wanted)} + ':1'`, 3000), await js(`JSON.stringify(window.__links)`));
check('…and the hint is gone', await js(`document.getElementById('settings').hidden && !document.getElementById('status').textContent.includes('Pick your editor')`), await js(`[document.getElementById('settings').hidden, document.getElementById('editor-set').hidden, document.activeElement.outerHTML.slice(0, 80), document.getElementById('status').textContent].join(' / ')`));
await js(`document.getElementById('work-toggle').click(); document.querySelector('.work-tabs [data-pane="files"]').click()`);
const fileRow = `[...document.querySelectorAll('#files li.frow')].find((li) => li.textContent.includes('extra.txt'))`;
check('a changed-file row offers copy and open', await until(`!!${fileRow}?.querySelector('.fa-open') && !!${fileRow}.querySelector('.fa-copy')`, 5000));
await js(`${fileRow}.querySelector('.fa-open').click()`);
check('…which opens without unfolding the row', await js(`window.__links.length === 2 && !${fileRow}.classList.contains('open')`));
await js(`document.getElementById('work-toggle').click()`);
check('an editor link encodes what would end the path early', (await js(`JanetEditor.url('zed', '/a b/c#?%.go', 7)`)) === 'zed://file/a%20b/c%23%3F%25.go:7');
check('…and keeps a Windows drive', (await js(`JanetEditor.url('cursor', 'C:\\\\x\\\\y.go', 0)`)) === 'cursor://file/C:/x/y.go:1');
check('…and refuses what is not an absolute path', (await js(`JanetEditor.url('vscode', 'x/y.go', 1) + JanetEditor.url('vscode', '//host/y', 1) + JanetEditor.url('nope', '/x', 1)`)) === '');
await js(`localStorage.setItem('janetcode-editor', 'none')`);
await reload();
check('with None picked there is no Open, but still Copy', await until(`!!${toolRow}?.querySelector('.fa-copy') && !${toolRow}.querySelector('.fa-open')?.offsetParent`, 8000));
await js(`localStorage.setItem('janetcode-editor', 'vscode')`);
await reload();

// 10. The turn rail: a mark per prompt, and keys to step between them.
const users = `document.querySelectorAll('#log > article.turn.you')`;
const railMarks = `document.querySelectorAll('#turn-rail button')`;
check('the rail has a mark for every prompt', await until(`${users}.length >= 3 && ${railMarks}.length === ${users}.length && !document.getElementById('turn-rail').hidden`, 8000), await js(`${users}.length + ' prompts, ' + ${railMarks}.length + ' marks'`));
check('…named by the first line', await js(`${railMarks}[0].getAttribute('aria-label').startsWith('Prompt 1 of ') && ${railMarks}[0].getAttribute('aria-label').endsWith(${users}[0].querySelector('.bubble').textContent.split('\\n')[0])`));
check('…with one tab stop', await js(`document.querySelectorAll('#turn-rail button[tabindex="0"]').length === 1`));
const marked = `[...${railMarks}].findIndex((b) => b.getAttribute('aria-current') === 'true')`;
await js(`${railMarks}[0].focus()`);
check('focus shows the first line', await js(`!document.getElementById('turn-tip').hidden && document.getElementById('turn-tip').textContent === ${users}[0].querySelector('.bubble').textContent.split('\\n')[0]`));
await key('ArrowDown', 'ArrowDown', 40);
check('arrows walk the marks', await js(`document.activeElement === ${railMarks}[1]`));
await js(`${railMarks}[0].click()`);
const topOf = (i) => `Math.round(${users}[${i}].getBoundingClientRect().top - document.getElementById('chat-view').getBoundingClientRect().top)`;
check('a mark jumps to its prompt and is current', await until(`${topOf(0)} >= 0 && ${topOf(0)} < 60 && ${marked} === 0`, 3000), await js(`${topOf(0)} + ' ' + ${marked}`));
await js(`document.activeElement.blur()`);
await key('n', 'KeyN', 78, 'n');
check('n goes to the next prompt', await until(`${marked} === 1`, 3000), await js(marked));
await key('p', 'KeyP', 80, 'p');
check('p goes back', await until(`${marked} === 0`, 3000), await js(marked));
await js(`(() => { const v = document.getElementById('chat-view'); v.scrollTop = v.scrollHeight; })()`);
check('scrolling moves the current mark', await until(`${marked} === ${railMarks}.length - 1`, 3000), await js(marked));
await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 800, deviceScaleFactor: 1, mobile: false });
check('a phone has no rail', await until(`!document.getElementById('turn-rail').offsetParent`, 3000));
await cmd('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });

// 11. The /diff sheet side by side.
writeFileSync(join(WORK, 'notes.txt'), 'one\nthe quick red fox\nthree\nfour\n');
git('commit', '-qam', 'more');
writeFileSync(join(WORK, 'notes.txt'), 'one\nthe quick brown fox\nthree\n');
await enter('/diff notes.txt');
const sheet = `[...document.querySelectorAll('#log pre.dc')].pop()`;
const viewBtn = (as) => `${sheet}.previousElementSibling.querySelector('[data-view-as="${as}"]')`;
check('a wide /diff sheet offers the two layouts', await until(`${sheet}?.textContent.includes('brown') && !${sheet}.previousElementSibling.querySelector('.dv-seg').hidden`, 8000));
check('…and its file header offers copy and open', await js(`!!${sheet}.querySelector('.fa-copy') && !!${sheet}.querySelector('.fa-open')`));
await js(`window.__links = []; JanetEditor.go = (u) => window.__links.push(u); ${sheet}.querySelector('.fa-open').click()`);
check('…at the first changed line', (await js('window.__links[0]')) === 'vscode://file' + join(WORK, 'notes.txt') + ':2', await js('window.__links[0]'));
const marks = `[...${sheet}.querySelectorAll('.mark')].map((n) => n.textContent).join('|')`;
check('changed words are marked', (await js(marks)) === 'red|brown', await js(marks));
const inSheet = (line, del) => `${sheet}.querySelector('.dl[data-line="${line}"]${del ? '.del' : ':not(.del)'} .dl-add')`;
await js(`${inSheet(2)}.click(); document.activeElement.value = 'half typed'`);
await js(`${viewBtn('split')}.click()`);
check('Split puts the old line beside the new', await until(`${sheet}.classList.contains('split') && [...${sheet}.querySelectorAll('.dp')].some((p) => p.children[0].textContent.includes('red fox') && p.children[1].textContent.includes('brown fox'))`, 3000));
check('…keeping what was being typed', await js(`${sheet}.querySelectorAll('.dc-box').length === 1 && ${sheet}.querySelector('.dc-box textarea').value === 'half typed'`));
check('…and saying which is on', await js(`${viewBtn('split')}.getAttribute('aria-pressed') === 'true' && ${viewBtn('unified')}.getAttribute('aria-pressed') === 'false'`));
check('…one tab stop', await js(`${sheet}.querySelectorAll('.dl-add[tabindex="0"]').length === 1`));
await js(`${sheet}.querySelector('.dc-box .dc-save').click()`);
check('a comment saves from the split view', await until(`${sheet}.querySelector('.dc-draft')?.textContent.includes('notes.txt:2') && !${sheet}.querySelector('.dc-box')`, 5000), await js(`document.getElementById('status').textContent`));
await js(`${inSheet(4, true) }?.focus()`);
await js(`[...${sheet}.querySelectorAll('.dl.del .dl-add')].pop().focus()`);
await key('Enter', 'Enter', 13, '\r');
check('the keyboard comments on a removed line', await until(`document.activeElement.matches('.dc-box textarea') && document.activeElement.getAttribute('aria-label').startsWith('Comment on notes.txt')`, 3000));
await key('Escape', 'Escape', 27);
check('…and Escape returns to it', await js(`!${sheet}.querySelector('.dc-box') && !!document.activeElement.closest('.dl.del')`));
await reload();
check('the layout is remembered, with its draft', await until(`!!${sheet}?.classList.contains('split') && !!${sheet}.querySelector('.dc-draft')`, 8000));
await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 800, deviceScaleFactor: 1, mobile: false });
check('a narrow sheet goes back to unified, without the toggle', await until(`!${sheet}.classList.contains('split') && ${sheet}.previousElementSibling.querySelector('.dv-seg').hidden && !!${sheet}.querySelector('.dc-draft')`, 3000));
await cmd('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
await until(`${sheet}.classList.contains('split')`, 3000);
await js(`${viewBtn('unified')}.click()`);
check('Unified comes back', await js(`!${sheet}.classList.contains('split') && !!${sheet}.querySelector('.dc-draft')`));
await js(`document.getElementById('draft-discard').click()`);
await until(`document.getElementById('draft-tray').hidden`, 5000);

// 12. Files a turn made, by a shell command too, are offered for download.
await idle();
await js(`document.getElementById('new-chat').click()`);
await until(`!document.querySelector('#log article.turn')`);
await send('make report');
await until(`!document.getElementById('ask').hidden || document.getElementById('log').innerText.includes('Made it.')`, 15000);
await js(`document.getElementById('ask').hidden || document.querySelector('#ask [data-d="allow"]').click()`);
const card = `document.querySelector('#log .turn-downloads')`;
const names = `[...document.querySelectorAll('#log .turn-downloads .dl-name')].map((n) => n.textContent).join(' ')`;
check('the files a command wrote are offered', await until(`${names} === 'chart.png report.csv'`, 15000), await js(names));
check('…with their size', (await js(`[...${card}.querySelectorAll('.dl-size')].pop().textContent`)).includes('8'), await js(`${card}.textContent`));
check('…an image drawn', await until(`${card}.querySelector('img')?.naturalWidth === 1`, 5000));
check('…under the answer, with the reader still at the end', await until(`${card}.previousElementSibling && ${tail} < 80`, 3000), await js(tail));
const got = await js(`fetch([...${card}.querySelectorAll('.dl-get')].pop().getAttribute('href')).then(async (r) => [r.status, r.headers.get('content-disposition'), r.headers.get('x-content-type-options'), await r.text()])`);
check('…and Download sends the file as an attachment', got[0] === 200 && got[1] === 'attachment; filename=report.csv' && got[2] === 'nosniff' && got[3] === 'a,b\n1,2\n', JSON.stringify(got));
check('…but never the .env beside it', (await js(`fetch('/api/download?path=' + encodeURIComponent(${JSON.stringify(join(WORK, '.env'))})).then((r) => r.status)`)) === 403);
await reload();
check('the files are still offered after a reload', await until(`${names} === 'chart.png report.csv'`, 8000), await js(names));
await idle();
await send('write take.txt');
await until(`!document.getElementById('ask').hidden`);
await js(`document.querySelector('#ask [data-d="allow"]').click()`);
check('a tool row offers Download beside Copy path', await until(`!![...document.querySelectorAll('#log .tool')].find((n) => n.textContent.includes('take.txt'))?.querySelector('a.fa-get[download]')`, 15000));
await idle();

// 13. Pause holds the turn before its next model call; Resume goes on.
const status = `document.getElementById('status').textContent`;
const pauseBtn = `document.getElementById('pause')`;
check('no Pause button with no turn running', await js(`${pauseBtn}.hidden`));
await send('pause here');
check('a running turn offers Pause', await until(`!${pauseBtn}.hidden && ${pauseBtn}.getAttribute('aria-label') === 'Pause'`, 5000));
const before13 = calls;
await js(`${pauseBtn}.click()`);
check('…which says it waits for the step to end', await until(`${status}.includes('pausing after this step')`, 3000), await js(status));
release();
check('the turn then pauses', await until(`${status}.startsWith('paused · /pause resumes')`, 8000), await js(status));
await sleep(700);
check('…with no further model call', calls === before13, `${calls - before13} more`);
check('…and the button now resumes', await js(`${pauseBtn}.getAttribute('aria-label') === 'Resume' && !document.getElementById('stop').hidden`));
await js(`${pauseBtn}.click()`);
check('Resume goes on to the answer', await until(`document.getElementById('log').innerText.includes('Went on.')`, 8000), (await logText()).slice(-200));
await idle();
await enter('/pause');
check('/pause with no turn says so', await until(`document.getElementById('log').innerText.includes('no turn is running to pause')`, 3000));

// 14. Up and Down recall history only from the first and last line.
await cmd('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
const draft = () => js(`document.getElementById('input').value`);
const compose = (text, caret) => js(`(() => { const i = document.getElementById('input'); i.value = ${JSON.stringify(text)}; i.dispatchEvent(new Event('input', {bubbles:true})); i.focus(); const at = ${caret ?? 'i.value.length'}; i.setSelectionRange(at, at); })()`);
const up = () => key('ArrowUp', 'ArrowUp', 38);
const down = () => key('ArrowDown', 'ArrowDown', 40);
const newest = await js(`JSON.parse(localStorage.getItem('janetcode-hist')).at(-1)`);
await compose('first line\nsecond line');
await up();
check('Up below the first line moves the caret and recalls nothing', (await draft()) === 'first line\nsecond line' && (await js(`document.getElementById('input').selectionStart`)) <= 10, await draft());
await up();
check('…and on the first line recalls', (await draft()) === newest, await draft());
await down();
check('Down past the newest brings the draft back', (await draft()) === 'first line\nsecond line', await draft());
await compose('word '.repeat(60).trim());
await up();
check('a soft-wrapped line counts as a line', (await draft()) === 'word '.repeat(60).trim(), await draft());
await compose('word '.repeat(60).trim(), 0);
await down();
check('…going down too', (await draft()) === 'word '.repeat(60).trim(), await draft());
await up();
await up();
check('…and the first of them recalls', (await draft()) === newest, await draft());
await compose('keep me');
await js(`document.getElementById('input').select()`);
await up();
check('a selection recalls nothing', (await draft()) === 'keep me', await draft());
await compose('');
await up();
await key('!', 'Digit1', 49, '!');
await down();
check('Down does not throw away an edited recall', (await draft()) === newest + '!', await draft());
await compose('');

// 15. A card is answered only from the card: what is typed for the
// composer stays text, and a card does not take the focus from typing.
const askUp = `!document.getElementById('ask').hidden`;
const onCard = `document.getElementById('ask').contains(document.activeElement)`;
const type = async (text) => { for (const c of text) await key(c, 'Key' + c.toUpperCase(), c.toUpperCase().charCodeAt(0), c); };
const answered = () => sleep(500).then(() => js(`document.getElementById('ask').hidden`));
await idle();
await send('write keys.txt');
await type('h');
await until(askUp);
check('a card arriving on a keystroke leaves the focus alone', await js(`document.activeElement.id === 'input'`), await js(`document.activeElement.id`));
await compose('');
await type('yarnc');
check('letters in the composer type, and answer nothing', (await draft()) === 'yarnc' && !(await answered()), await draft());
check('the card says which keys answer it', await js(`/Shift.*y once.*n deny/.test(document.getElementById('ask-keys').textContent)`));
await compose('');
const shiftTab = async () => { await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9, modifiers: 8 }); await cmd('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9, modifiers: 8 }); };
await shiftTab();
check('Shift+Tab reaches the card', await js(onCard), await js(`document.activeElement.outerHTML.slice(0, 100)`));
await sleep(600);
await type('n');
check('…and there a letter answers', await until(`document.getElementById('ask').hidden`, 5000));
check('…giving the composer the focus back', await until(`document.activeElement.id === 'input'`, 3000));
await idle();
await sleep(1100);
await send('write settle.txt');
await until(askUp);
check('a card arriving while nobody types takes the focus', await js(onCard));
await type('y');
await sleep(200);
await type('a');
check('…and ignores letters typed just as it does', !(await answered()));
await sleep(200);
await type('y');
check('…then takes its keys', await until(`document.getElementById('ask').hidden`, 5000) && await until(`document.getElementById('stop').hidden`, 15000) && existsSync(join(WORK, 'settle.txt')));
// A secret or a question arriving mid-word takes neither focus nor keys.
await compose('');
await type('h');
await js(`window.__es.onmessage({ data: JSON.stringify({ type: 'secret', secret: { id: 'sx', name: 'T', env_var: 'T' } }) })`);
check('a secret card does not take the focus from typing', await js(`document.activeElement.id === 'input' && !document.getElementById('secret-card').hidden`));
await js(`window.__es.onmessage({ data: JSON.stringify({ type: 'secret', secret: null }) })`);
await js(`window.__es.onmessage({ data: JSON.stringify({ type: 'question', question_id: 'qx', questions: [{ prompt: 'Port?', recommended: '1', options: [{ label: '1' }] }] }) })`);
check('…nor does a question', await js(`document.activeElement.id === 'input'`), await js(`document.activeElement.outerHTML.slice(0, 80)`));
await js(`window.__es.onmessage({ data: JSON.stringify({ type: 'question' }) })`);
await compose('');

// 16. Composing, touch screens and Esc over a draft.
await idle();
const composing = (sel, keyName, extra) => js(`(() => { const e = new KeyboardEvent('keydown', Object.assign({ key: '${keyName}', bubbles: true, cancelable: true }, ${JSON.stringify(extra)})); ${sel}.dispatchEvent(e); return e.defaultPrevented; })()`);
const inputEl = `document.getElementById('input')`;
await compose('にほん');
const turnsBefore = await js(`document.querySelectorAll('#log article.turn.you').length`);
const took = [await composing(inputEl, 'Enter', { isComposing: true }), await composing(inputEl, 'Enter', { keyCode: 229 }), await composing(inputEl, 'ArrowUp', { isComposing: true }), await composing(inputEl, 'Escape', { isComposing: true })];
await sleep(300);
check('Enter, Up and Esc are left to an input method that is composing', !took.includes(true) && (await draft()) === 'にほん' && (await js(`document.querySelectorAll('#log article.turn.you').length`)) === turnsBefore, JSON.stringify([took, await draft()]));
check('…on a question card too', await composing(`document.getElementById('q-other-text')`, 'Enter', { isComposing: true }));
await compose('');
await send('hold esc');
await until(`!document.getElementById('stop').hidden`);
const stopped = () => sleep(600).then(() => js(`document.getElementById('stop').hidden`));
await compose('not yet');
const esc = () => key('Escape', 'Escape', 27);
await esc();
check('Esc over a draft leaves the turn running', !(await stopped()));
check('…and says how to stop it', await js(`document.getElementById('steer-hint').textContent.includes('Esc again')`), await js(`document.getElementById('steer-hint').textContent`));
check('…for a moment only', await until(`document.getElementById('steer-hint').textContent.includes('to steer')`, 4000));
await esc();
await esc();
check('Esc twice stops it, keeping the draft', await until(`document.getElementById('stop').hidden`, 5000) && (await draft()) === 'not yet');
release();
await compose('');
await send('hold esc empty');
await until(`!document.getElementById('stop').hidden`);
await compose('');
await esc();
check('Esc in an empty composer stops the turn at once', await until(`document.getElementById('stop').hidden`, 5000));
release();
await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 800, deviceScaleFactor: 1, mobile: true });
await cmd('Emulation.setTouchEmulationEnabled', { enabled: true });
check('the page sees a touch screen', await js(`matchMedia('(pointer: coarse) and (hover: none)').matches`));
await compose('one');
await key('Enter', 'Enter', 13, '\r');
await sleep(300);
check('there Enter breaks the line', (await draft()) === 'one\n', JSON.stringify(await draft()));
await compose('hold touch');
await js(`document.getElementById('send').click()`);
await until(`!document.getElementById('stop').hidden`);
check('…and Send stays up to queue with', await js(`!!document.getElementById('send').offsetParent`));
release();
await idle();
await cmd('Emulation.setTouchEmulationEnabled', { enabled: false });
await cmd('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });

// 17. Retry carries the failed turn on, after a reload too.
await idle();
await js(`document.getElementById('new-chat').click()`);
await until(`!document.querySelector('#log article.turn')`);
const retryBtn = `[...document.querySelectorAll('#log .turn.err .retry-btn')].pop()`;
const retried = () => until(`[...document.querySelectorAll('#log article.turn:not(.you) .md')].some((n) => n.textContent.trim() === 'ok')`, 10000);
await send('flaky one');
check('a failed turn offers Retry', await until(`!!${retryBtn} && !${retryBtn}.hidden`, 10000));
await js(`${retryBtn}.click()`);
check('…which answers it', await retried());
check('…without sending the prompt a second time', prompts.join() === '1' && (await js(`document.querySelectorAll('#log article.turn.you').length`)) === 1, prompts.join());
await idle();
await js(`document.getElementById('new-chat').click()`);
await until(`!document.querySelector('#log article.turn')`);
await send('flaky two');
await until(`!!${retryBtn} && !${retryBtn}.hidden`, 10000);
await reload();
check('Retry is offered after a reload', await until(`!!${retryBtn} && !${retryBtn}.hidden`, 8000));
await js(`${retryBtn}?.click()`);
check('…and works there', await retried() && prompts.join() === '1,1', prompts.join());
await idle();

// 18. Deny with a reason.
await idle();
const why = `document.getElementById('ask-why')`;
const openWhy = `document.getElementById('ask-why-open')`;
const toldAt = async (n) => { for (let i = 0; i < 80 && results_.length <= n; i++) await sleep(100); return results_[n] || ''; };
let told = results_.length;
await send('write why.txt');
await until(askUp);
check('the card offers a reason, closed', await js(`!!${openWhy}.offsetParent && ${why}.hidden`));
await js(`${openWhy}.click()`);
check('…which opens a field', await js(`document.activeElement.id === 'ask-why-text'`));
await esc();
check('…that Esc closes, denying nothing', await js(`${why}.hidden && !document.getElementById('ask').hidden`));
await sleep(600);
await type('w');
check('w opens it from the card', await until(`document.activeElement.id === 'ask-why-text'`, 3000));
await js(`document.getElementById('ask-why-text').value = 'use other.txt, key ' + ${JSON.stringify(KEY)}`);
await key('Enter', 'Enter', 13, '\r');
const got18 = await toldAt(told);
check('Enter denies and the model gets the reason', /denied.*The user said: use other\.txt/.test(got18), got18);
check('…with a credential redacted', got18.includes('[redacted]') && !got18.includes(KEY), got18);
check('…and nothing written', !existsSync(join(WORK, 'why.txt')));
await idle();
told = results_.length;
await send('write why2.txt');
await until(askUp);
await js(`document.querySelector('#ask [data-d="deny"]').click()`);
const plain = await toldAt(told);
check('plain Deny is one click and says no reason', /denied/.test(plain) && !plain.includes('The user said'), plain);
await idle();

// 19. A diff of several files: a list, headers that fold, ticks.
await idle();
await js(`document.getElementById('new-chat').click()`);
await until(`!document.querySelector('#log article.turn')`);
mkdirSync(join(WORK, 'rv'), { recursive: true });
const rv = (name, body) => writeFileSync(join(WORK, 'rv', name), body);
for (const [name, body] of [['a.txt', 'one\ntwo\n'], ['b c.txt', 'x\n'], ['go.sum', 'mod v1\n'], ['gone.txt', 'bye\n'], ['old.txt', 'same\nsame\nsame\n']]) rv(name, body);
git('add', 'rv');
git('commit', '-qm', 'rv', '--', 'rv');
rv('a.txt', 'one\nTWO\n');
rv('b c.txt', '-- not a header\n');
rv('go.sum', 'mod v2 zebrahash\n');
git('rm', '-q', 'rv/gone.txt');
git('mv', 'rv/old.txt', 'rv/new.txt');
await enter('/diff rv');
const many = `[...document.querySelectorAll('#log .sheet.dr-multi')].pop()`;
const fileOf = (name) => `[...${many}.querySelectorAll('.dr-file')].find((n) => n.querySelector('.dr-toggle').title.endsWith(${JSON.stringify(name)}))`;
const rowOf = (name) => `[...${many}.querySelectorAll('.dr-nav li button')].find((n) => n.title.endsWith(${JSON.stringify(name)}))`;
const progress = `${many}.querySelector('.dr-progress').textContent`;
const linesOf = (name) => `${fileOf(name)}.querySelectorAll('.dl').length`;
check('a diff of several files lists them', await until(`${many}?.querySelectorAll('.dr-nav li').length === 5`, 8000));
check('…beside the diff on a wide screen', await until(`${many}.querySelector('.dr').classList.contains('dr-wide') && ${many}.querySelector('.dr-nav').open`, 3000));
check('…with their statuses', (await js(`[...${many}.querySelectorAll('.dr-letter')].map((n) => n.textContent).sort().join('')`)) === 'DMMMR', await js(`${many}.querySelector('.dr-nav').textContent`));
check('…and progress', (await js(progress)) === '0 of 5 reviewed', await js(progress));
check('a lock file starts folded, saying why', await js(`${fileOf('go.sum')}.textContent.includes('folded: lock file') && ${linesOf('go.sum')} === 0 && ${fileOf('go.sum')}.querySelector('.dr-toggle').getAttribute('aria-expanded') === 'false'`));
check('…a line that looks like a header is content', await js(`${fileOf('b c.txt')}.querySelector('.dl.add').textContent.includes('-- not a header')`));
await js(`${fileOf('go.sum')}.querySelector('.dr-toggle').click()`);
check('…and unfolds', await js(`${linesOf('go.sum')} > 0`));
await js(`${fileOf('go.sum')}.querySelector('.dr-toggle').click()`);
await js(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true, bubbles: true }))`);
const findFor = (q) => js(`(() => { const i = document.getElementById('find-q'); i.value = ${JSON.stringify(q)}; i.dispatchEvent(new Event('input', { bubbles: true })); })()`);
await findFor('zebrahash');
check('find opens a folded file that holds the text', await until(`${linesOf('go.sum')} > 0 && !!${fileOf('go.sum')}.querySelector('.find-hit')`, 3000));
await js(`document.getElementById('find-close').click()`);
check('…and closes it again', await js(`${linesOf('go.sum')} === 0`));
await js(`${fileOf('a.txt')}.querySelector('.dl[data-line="2"]:not(.del) .dl-add').click(); document.activeElement.value = 'why caps'; document.querySelector('.dc-box .dc-save').click()`);
await until(`!!${fileOf('a.txt')}.querySelector('.dc-draft')`, 5000);
await js(`${fileOf('a.txt')}.querySelector('.dr-toggle').click()`);
check('a folded file says it has a comment, in header and list', await js(`${linesOf('a.txt')} === 0 && ${fileOf('a.txt')}.querySelector('.dr-comments').textContent === '1 comment' && ${rowOf('a.txt')}.textContent.includes('1 comment')`));
await js(`${fileOf('a.txt')}.querySelector('.dr-comments').click()`);
check('…and going to it unfolds the file', await js(`!!${fileOf('a.txt')}.querySelector('.dc-draft')`));
await js(`${fileOf('a.txt')}.querySelector('.dl .dl-add').click(); document.activeElement.value = 'half'; ${many}.querySelector('.dr-bar button').click()`);
check('Fold all leaves no lines in the page', await js(`${many}.querySelectorAll('.dr-body .dl').length === 0`));
await js(`${rowOf('a.txt')}.click()`);
check('choosing a file unfolds it and keeps what was typed', await js(`${linesOf('a.txt')} > 0 && ${fileOf('a.txt')}.querySelector('.dc-box textarea')?.value === 'half' && document.activeElement === ${fileOf('a.txt')}.querySelector('.dr-toggle')`), await js(`document.activeElement.outerHTML.slice(0, 160)`));
check('…with its header in sight, clear of the bar above', await js(`(() => { const h = ${fileOf('a.txt')}.querySelector('.dr-head').getBoundingClientRect(); const at = document.elementFromPoint(h.left + 20, h.top + 6); return !!at?.closest('.dr-head'); })()`), await js(`(() => { const h = ${fileOf('a.txt')}.querySelector('.dr-head').getBoundingClientRect(); return h.top + ' ' + document.elementFromPoint(h.left + 20, h.top + 6)?.outerHTML.slice(0, 100); })()`));
await js(`${fileOf('a.txt')}.querySelector('.dc-box button:last-of-type').click(); ${fileOf('a.txt')}.querySelector('.dr-reviewed input').click()`);
check('Reviewed folds the file and counts it', await js(`${linesOf('a.txt')} === 0 && ${progress} === '1 of 5 reviewed'`), await js(progress));
check('…storing hashes, not the diff', await js(`!/TWO|a\.txt/.test(localStorage.getItem('janetcode-reviewed'))`), await js(`localStorage.getItem('janetcode-reviewed')`));
await reload();
check('the tick survives a reload', await until(`${many} && ${progress} === '1 of 5 reviewed' && ${linesOf('a.txt')} === 0`, 8000));
await sleep(20);
rv('a.txt', 'one\nTHREE\n');
await enter('/diff rv');
check('a changed diff loses its tick and says so', await until(`document.querySelectorAll('#log .sheet.dr-multi').length === 2 && ${progress} === '0 of 5 reviewed' && !${fileOf('a.txt')}.querySelector('.dr-changed').hidden && ${rowOf('a.txt')}.textContent.includes('changed since') && ${linesOf('a.txt')} > 0`, 8000), await js(progress));
await cmd('Emulation.setDeviceMetricsOverride', { width: 390, height: 800, deviceScaleFactor: 1, mobile: false });
check('a phone folds the list above the diff', await until(`!${many}.querySelector('.dr').classList.contains('dr-wide') && !${many}.querySelector('.dr-nav').open && !!${many}.querySelector('.dr-nav summary').offsetParent`, 3000));
check('…without scrolling sideways', await js(`document.documentElement.scrollWidth <= 390`), await js(`document.documentElement.scrollWidth`));
await cmd('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
await enter('/diff rv/b?c.txt');
check('one file has a header and no list', await until(`(() => { const s = [...document.querySelectorAll('#log .sheet')].pop(); return !s.classList.contains('dr-multi') && s.querySelectorAll('.dr-head').length === 1; })()`, 8000));
await js(`document.getElementById('draft-discard').click()`);
await until(`document.getElementById('draft-tray').hidden`, 5000);
{
// 19. A big paste is a chip, and every way out of the composer sends it whole.
await idle();
await js(`document.getElementById('new-chat').click()`);
await until(`!document.querySelector('#log article.turn')`);
const rows = (tag, n) => Array.from({ length: n }, (_, i) => tag + ' line ' + (i + 1)).join('\n');
const paste = (text) => js(`(() => { const i = document.getElementById('input'); i.focus(); const d = new DataTransfer(); d.setData('text/plain', ${JSON.stringify(text)}); return !i.dispatchEvent(new ClipboardEvent('paste', { clipboardData: d, bubbles: true, cancelable: true })); })()`);
const chipNames = () => js(`[...document.querySelectorAll('#paste-chips .paste-open')].map((b) => b.textContent).join('|')`);
const clear = () => js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); i.focus(); })()`);
const exec = (c) => js(`document.execCommand('${c}')`);
const got = async (want) => { for (let i = 0; i < 100; i++) { if (heard.some((h) => h.includes(want))) return true; await sleep(100); } return false; };
const enter = () => key('Enter', 'Enter', 13, '\r');
await clear();
check('a small paste is left to the browser', !(await paste('just\ntwo lines')) && (await chipNames()) === '');
const big = rows('alpha', 240);
await compose('see ');
check('a big paste is taken over', await paste(big.replace(/\n/g, '\r\n')));
check('…leaving a placeholder', /^see \[paste #\d+ \+240 lines\]$/.test(await draft()), await draft());
check('…and a chip', /^Pasted text #\d+ · 240 lines$/.test(await chipNames()), await chipNames());
await exec('undo');
check('undo takes the paste back', (await draft()) === 'see ' && (await chipNames()) === '', await draft());
await exec('redo');
check('…and redo brings it again', (await chipNames()) !== '');
await key('Backspace', 'Backspace', 8);
check('Backspace removes the whole placeholder', (await draft()) === 'see ' && (await chipNames()) === '', await draft());
await exec('undo');
check('…which undo restores', (await chipNames()) !== '', await draft());
await js(`(() => { const i = document.getElementById('input'); i.setSelectionRange(i.value.length, i.value.length); })()`);
await paste(rows('beta', 12));
check('a second paste has its own chip', (await chipNames()).split('|').length === 2, await chipNames());
await js(`document.querySelector('#paste-chips .paste-open').click()`);
check('a chip opens to the text', await js(`!document.getElementById('paste-edit').hidden && document.getElementById('paste-text').value === ${JSON.stringify(big)} && document.activeElement.id === 'paste-text'`));
await js(`document.getElementById('paste-text').value += '\\nadded'`);
await esc();
check('Esc keeps the edit and closes', await js(`document.getElementById('paste-edit').hidden`) && (await chipNames()).includes('241 lines'), await chipNames());
await js(`document.querySelectorAll('#paste-chips .paste-x')[1].click()`);
check('a chip can be removed', (await chipNames()).split('|').length === 1, await chipNames());
await js(`document.querySelector('#paste-chips .paste-open').click()`);
await js(`document.querySelector('[data-paste="text"]').click()`);
check('…or put back as text', (await draft()) === 'see ' + big + '\nadded' && (await chipNames()) === '');
await clear();
await paste(big);
await paste(rows('beta', 12));
await enter();
check('the model gets both pastes, where they were', await got(big + rows('beta', 12)), JSON.stringify(heard.at(-1)).slice(0, 200));
await idle();
await compose('');
await key('ArrowUp', 'ArrowUp', 38);
check('Up recalls the whole text', (await draft()) === big + rows('beta', 12), (await draft()).slice(0, 80));
await clear();

const slashed = '/clear\n' + rows('gamma', 15);
await paste(slashed);
await enter();
check('a paste that starts with / is a prompt', await got(slashed), JSON.stringify(heard.at(-1)).slice(0, 200));
await idle();
check('…and ran no command', await js(`document.querySelectorAll('#log article.turn.you').length`) === 2);
await compose('');
await key('ArrowUp', 'ArrowUp', 38);
check('…and is recalled as a chip', /^\[paste #\d+ \+16 lines\]$/.test(await draft()), await draft());
await clear();

const kept = rows('kept', 20);
await compose('draft ');
await paste(kept);
await js(`window.JanetLeaving = true`);
await cmd('Page.reload', { ignoreCache: true });
await sleep(500);
await until(`document.readyState === 'complete' && !!document.querySelector('#paste-chips .paste-open')`);
check('a reload keeps the draft with its paste', /^draft \[paste #\d+ \+20 lines\]$/.test(await draft()) && (await chipNames()).includes('20 lines'), await draft());
await clear();
await paste('h'.repeat(250000));
check('a paste too big to keep says so', await until(`!document.getElementById('paste-note').hidden`, 3000));
await clear();
check('…until it is gone', await js(`document.getElementById('paste-note').hidden`));

await send('hold queue');
await until(`!document.getElementById('stop').hidden`);
const queued = '/queued\n' + rows('delta', 14);
await paste(queued);
await enter();
check('a pasted message queues', await until(`!!document.querySelector('#queue [data-act="edit"]')`, 5000));
await js(`document.querySelector('#queue [data-act="edit"]').click()`);
check('…and is edited as a chip', await until(`/^\\[paste #\\d+ \\+15 lines\\]$/.test(document.getElementById('input').value)`, 5000), await draft());
await enter();
await until(`!!document.querySelector('#queue [data-act="edit"]')`, 5000);
release();
check('…then sent whole', await got(queued), JSON.stringify(heard.at(-1)).slice(0, 200));
await idle();

await send('pause here steer');
await until(`!document.getElementById('stop').hidden`);
const steered = rows('epsilon', 13);
await paste(steered);
await cmd('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, modifiers: 2 });
await until(`document.getElementById('input').value === ''`, 5000);
await sleep(300);
release();
check('Ctrl+Enter steers with the whole paste', await got(steered), JSON.stringify(heard.at(-1)).slice(0, 200));
await idle();

const secretive = rows('zeta', 11) + '\nkey ' + KEY;
await compose('here ');
await paste(secretive);
const held = await draft();
await enter();
check('a paste holding a credential is held', await until(`!document.getElementById('hold-card').hidden`, 5000));
check('…before the model sees it', !heard.some((h) => h.includes('zeta line 1')));
await esc();
check('…and going back keeps the chip', await until(`document.getElementById('hold-card').hidden`) && (await draft()) === held && (await chipNames()) !== '', await draft());
await enter();
await until(`!document.getElementById('hold-card').hidden`, 5000);
await js(`document.querySelector('#hold-card [data-choice="redact"]').click()`);
check('…or sends it redacted', await got('here ' + rows('zeta', 11) + '\nkey [redacted]'), JSON.stringify(heard.at(-1)).slice(0, 200));
await idle();
}

// 20. A selection in tool output, a diff or the terminal is added to the
// prompt, fenced under where it came from.
{
  await idle();
  await js(`document.getElementById('new-chat').click()`);
  await until(`!document.querySelector('#log article.turn')`);
  const clear = () => js(`(() => { const i = document.getElementById('input'); i.value = ''; i.dispatchEvent(new Event('input', {bubbles:true})); i.blur(); })()`);
  const draft = () => js(`document.getElementById('input').value`);
  const btn = `document.querySelector('.quote-btn')`;
  const offered = () => until(`!${btn}.hidden && ${btn}.textContent === 'Add to prompt'`, 3000);
  const altA = () => cmd('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'a', code: 'KeyA', windowsVirtualKeyCode: 65, modifiers: 1 });
  const selectAll = (node) => js(`(() => { const r = document.createRange(); r.selectNodeContents(${node}); const s = getSelection(); s.removeAllRanges(); s.addRange(r); })()`);
  await send('slowly');
  await until(`!document.getElementById('ask').hidden || !!document.querySelector('#log .tool')`);
  await sleep(300);
  await js(`document.getElementById('ask').hidden || document.querySelector('#ask [data-d="allow"]').click()`);
  await until(`document.querySelector('#log .tool.st-done')`, 20000);
  await idle();
  const open = `(() => { const t = document.querySelector('#log .tool'); if (!t.querySelector('pre')) t.querySelector('.head').click(); })()`;
  await js(`(() => { const g = document.querySelector('.tool-group.folded .tg-toggle'); if (g) g.click(); })()`);
  await js(open);
  await clear();
  await selectAll(`document.querySelector('#log .tool pre.out')`);
  check('a selection in tool output offers Add to prompt', await offered());
  await js(`${btn}.click()`);
  check('…with the command and a fence', await until(`/^bash: for i in [^\\n]*\\n\`\`\`\\nlive-line-1\\nlive-line-2\\nlive-line-3\\nlive-line-4[\\s\\S]*\\n\`\`\`\\n\\n$/.test(document.getElementById('input').value)`, 3000), JSON.stringify(await draft()));
  await js(`document.execCommand('undo')`);
  check('…which undo takes back', (await draft()) === '', await draft());

  // An edit's own diff, on its tool card.
  writeFileSync(join(WORK, 'card.txt'), 'old text\n');
  await send('write card.txt');
  await until(askUp);
  await js(`document.querySelector('#ask [data-d="allow"]').click()`);
  await until(`document.getElementById('log').innerText.includes('Wrote card.txt.')`);
  await idle();
  await clear();
  await selectAll(`[...document.querySelectorAll('#log .tool pre.diff')].pop()`);
  check('a selection in an edit is offered', await offered());
  await js(`${btn}.click()`);
  check('…with path and lines, and no line numbers', await until(`/^card\\.txt, line 1\\n\`\`\`diff\\n-old text\\n\\+hi from the model\\n\`\`\`\\n\\n$/.test(document.getElementById('input').value)`, 3000), JSON.stringify(await draft()));
  await clear();

  writeFileSync(join(WORK, 'sel.txt'), 'one\ntwo\n```\nfour\n');
  execFileSync('git', ['init', '-q'], { cwd: WORK });
  execFileSync('git', ['add', '-A'], { cwd: WORK });
  execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@t', 'commit', '-qm', 'sel'], { cwd: WORK });
  writeFileSync(join(WORK, 'sel.txt'), 'one\n2\n```\nfour\n');
  await js(`(() => { const i = document.getElementById('input'); i.value = '/diff'; i.dispatchEvent(new Event('input', {bubbles:true})); i.form.requestSubmit(); })()`);
  await js(`document.getElementById('input').dispatchEvent(new KeyboardEvent('keydown', {key:'Enter', bubbles:true, cancelable:true}))`);
  const sheet = `[...document.querySelectorAll('#log .sheet pre.sheetbody')].pop()`;
  await until(`!!${sheet}?.querySelector('.dl.add[data-path="sel.txt"]')`);
  await clear();
  for (const split of [false, true]) {
    if (split) {
      await js(`[...document.querySelectorAll('#log .sheet button')].find((b) => /side by side|split/i.test(b.textContent + b.title + (b.getAttribute('aria-label') || '')))?.click()`);
      check('the sheet goes side by side', await until(`!!${sheet}.querySelector('.dp')`, 3000));
    }
    await selectAll(sheet);
    check('a selection in a diff is offered' + (split ? ', side by side' : ''), await offered());
    await altA();
    const want = 'sel.txt, lines 1-4\n````diff\n';
    check('…by Alt+A, with path, lines and a longer fence', await until(`document.getElementById('input').value.startsWith(${JSON.stringify(want)})`, 3000), JSON.stringify(await draft()));
    check('…keeping the signs and leaving gutters and buttons', /\n one\n-two\n\+2\n ```\n four\n````\n\n$/.test(await draft()), JSON.stringify(await draft()));
    await clear();
  }

  // A big one is a chip that names where it is from.
  writeFileSync(join(WORK, 'sel.txt'), Array.from({ length: 30 }, (_, i) => 'new ' + i).join('\n') + '\n');
  await js(`(() => { const i = document.getElementById('input'); i.value = '/diff'; i.dispatchEvent(new Event('input', {bubbles:true})); i.form.requestSubmit(); })()`);
  await js(`document.getElementById('input').dispatchEvent(new KeyboardEvent('keydown', {key:'Enter', bubbles:true, cancelable:true}))`);
  await until(`!!${sheet}?.textContent.includes('new 29')`);
  await clear();
  await selectAll(sheet);
  await offered();
  await js(`${btn}.click()`);
  check('a big selection is a chip', /^\[paste #\d+ \+\d+ lines\]\n\n$/.test(await draft()), await draft());
  const chip = await js(`document.querySelector('#paste-chips .paste-open')?.textContent`);
  check('…named for its origin', /^sel\.txt, (lines 1-30|removed)[^#]* #\d+ · \d+ lines$/.test(chip), chip);
  await clear();

  // Several files: each block names its own, and a name with an @ in it, like
  // one in the lines, attaches nothing.
  writeFileSync(join(WORK, 'sel.txt'), 'a\n');
  execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@t', 'commit', '-qam', 'small'], { cwd: WORK });
  writeFileSync(join(WORK, 'sel.txt'), 'see @card.txt\n');
  writeFileSync(join(WORK, '@at.txt'), 'x\n');
  execFileSync('git', ['add', '-N', '@at.txt'], { cwd: WORK });
  await js(`(() => { const i = document.getElementById('input'); i.value = '/diff'; i.dispatchEvent(new Event('input', {bubbles:true})); i.form.requestSubmit(); })()`);
  await js(`document.getElementById('input').dispatchEvent(new KeyboardEvent('keydown', {key:'Enter', bubbles:true, cancelable:true}))`);
  await until(`${sheet}?.querySelectorAll('.dr-file').length === 2`);
  await clear();
  await js(`document.querySelectorAll('#log .dr-bar button').forEach((b) => { if (b.textContent === 'Unfold all') b.click(); })`);
  await selectAll(sheet);
  await offered();
  await altA();
  await js(`document.querySelector('#paste-chips .paste-open')?.click()`);
  await js(`document.querySelector('#paste-edit [data-paste="text"]').click()`);
  const two = await draft();
  check('a selection over two files names both', two.includes('\\@at.txt, line 1\n```diff\n') && /(^|\n)sel\.txt, /.test(two) && two.includes('+see @card.txt'), JSON.stringify(two));
  const heardBefore = heard.length;
  await js(`document.getElementById('input').form.requestSubmit()`);
  for (let i = 0; i < 80 && !heard.slice(heardBefore).some((h) => h.includes('see @card.txt')); i++) await sleep(100);
  const sentTwo = heard.slice(heardBefore).find((h) => h.includes('see @card.txt')) || '';
  check('…and attaches none of them', sentTwo !== '' && !sentTwo.includes('<attached') && !sentTwo.includes('\\u003cattached'), sentTwo.slice(-300));
  await idle();
  await clear();

  // The terminal: its own selection, by the keyboard, with a secret in it.
  await js(`document.querySelector('#view-ring [data-view="terminal"]').click()`);
  const screen = `document.querySelector('#terminal .xterm-rows')?.textContent || ''`;
  await until(`/\\S/.test(${screen})`);
  await sleep(500);
  const typeIn = async (s) => { await cmd('Input.insertText', { text: s }); await key('Enter', 'Enter', 13, '\r'); };
  await typeIn(`clear; printf 'pad  \\033[31mred\\033[0m   \\n'; echo token ${KEY.slice(0, 4)}''${KEY.slice(4)}`);
  await until(`(${screen}).includes('token ${KEY}')`);
  await sleep(300);
  const up = () => cmd('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'ArrowUp', code: 'ArrowUp', windowsVirtualKeyCode: 38, modifiers: 9 });
  for (let i = 0; i < 3; i++) await up();
  check('the keyboard selects terminal lines', await until(`!document.querySelector('.term-add').hidden`, 3000));
  await altA();
  check('…and Alt+A adds them in the chat', await until(`document.getElementById('input').value.startsWith('Terminal\\n\`\`\`\\n') && !document.getElementById('chat-view').hidden`, 3000), JSON.stringify(await draft()));
  const term = await draft();
  check('…without padding or escapes', term.includes('pad  red\n') && term.includes('token ' + KEY) && !/[\x1b]|[^\S\n]\n/.test(term), JSON.stringify(term));
  const before = heard.length;
  await js(`document.getElementById('send').click()`);
  check('a credential from the terminal is held', await until(`!document.getElementById('hold-card').hidden`, 5000) && heard.length === before);
  await js(`document.querySelector('#hold-card [data-choice="redact"]').click()`);
  const redacted = async () => { for (let i = 0; i < 100; i++) { if (heard.some((h) => h.includes('token [redacted]'))) return true; await sleep(100); } return false; };
  check('…and reaches the model redacted', await redacted() && heard.every((h) => !h.includes(KEY)), JSON.stringify(heard.at(-1)).slice(0, 200));
  await idle();
}

check('no uncaught exceptions in the page', pageErrors.length === 0, pageErrors.join(' | '));
ws.close();
model.close();
for (const r of results) console.log(r);
const failed = results.filter(r => r.startsWith('FAIL')).length;
console.log(failed ? `${failed} FAILED` : 'ALL PASS');
process.exit(failed ? 1 : 0);
