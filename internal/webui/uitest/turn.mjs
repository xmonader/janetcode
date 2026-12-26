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
//   "hold"          → a reply that waits until the test releases it
//   anything else   → "ok"
//
// usage: node turn.mjs <appURL> <cdpPort> <modelPort> <workDir>
import http from 'http';
import { existsSync, readFileSync, writeFileSync } from 'fs';
import { execFileSync } from 'child_process';
import { join } from 'path';

const [APP, CDP_PORT, MODEL_PORT, WORK] = process.argv.slice(2);
const sleep = (ms) => new Promise(r => setTimeout(r, ms));

const DRIP = 'one two three four five six seven eight nine ten done dripping'.split(' ');
let calls = 0;
// What the model was last told by the user, per call, and the held reply.
const heard = [];
let release = () => {};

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
    res.writeHead(200, { 'content-type': 'text/event-stream' });
    if (/^hold/.test(said) && last.role === 'user') await new Promise(r => { release = r; });
    if (last.role === 'tool') {
      const file = (said.match(/write (\S+)/) || [])[1] || '?';
      const failed = /denied|not run|declined/i.test(String(last.content));
      chunk(res, { role: 'assistant', content: /slowly/.test(said) ? 'Ran it.' : failed ? 'Not written.' : `Wrote ${file}.` });
      finish(res, 'stop');
      return;
    }
    const w = said.match(/write (\S+)/);
    if (w) {
      chunk(res, { role: 'assistant', tool_calls: [{ index: 0, id: 'call_' + calls, type: 'function', function: { name: 'write_file', arguments: JSON.stringify({ path: w[1], content: `hi from the model\n` }) } }] });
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
const cmd = (method, params = {}) => new Promise(res => { const id = ++seq; pending.set(id, res); ws.send(JSON.stringify({ id, method, params })); });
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
const check = (name, ok, extra = '') => results.push(`${ok ? 'PASS' : 'FAIL'} ${name}${extra ? ' — ' + extra : ''}`);
const logText = () => js(`document.getElementById('log').innerText`);
const send = (text) => js(`(() => { const i = document.getElementById('input'); i.value = ${JSON.stringify(text)}; i.dispatchEvent(new Event('input', {bubbles:true})); document.getElementById('send').click(); })()`);
const idle = () => until(`!document.body.classList.contains('busy') && !document.getElementById('cancel')?.offsetParent`, 15000);
const reload = async () => { await cmd('Page.reload', { ignoreCache: true }); await sleep(300); await until(`document.readyState === 'complete' && !!document.getElementById('log')`); };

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

check('no uncaught exceptions in the page', pageErrors.length === 0, pageErrors.join(' | '));
ws.close();
model.close();
for (const r of results) console.log(r);
const failed = results.filter(r => r.startsWith('FAIL')).length;
console.log(failed ? `${failed} FAILED` : 'ALL PASS');
process.exit(failed ? 1 : 0);
