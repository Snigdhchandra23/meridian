// Browser test for the Meridian viewer: view, evaluate, edit, undo, save, write the file, XSS probe.
const puppeteer = require('puppeteer-core');
const fs = require('fs');
// Driven by run.sh: E2E_DIR holds graph.json (the file the viewer was started with) and store/;
// MERIDIAN_URL is where the viewer listens; screenshots go to E2E_SHOTS.
const S = process.env.E2E_DIR;
const URL = process.env.MERIDIAN_URL;
const SHOTS = process.env.E2E_SHOTS || S;
const CHROME = process.env.CHROME || (process.platform === 'darwin' ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'google-chrome');
if (!S || !URL) { console.error('run this through viewer/e2e/run.sh (make e2e)'); process.exit(2); }
fs.mkdirSync(SHOTS, { recursive: true });
let failures = 0;
const check = (name, ok, extra) => { console.log((ok ? 'PASS ' : 'FAIL ') + name + (ok || extra === undefined ? '' : '  -> ' + JSON.stringify(extra))); if (!ok) failures++; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

(async () => {
  const b = await puppeteer.launch({ executablePath: CHROME, headless: 'new', args: ['--no-sandbox'] });
  const p = await b.newPage();
  const errs = [];
  p.on('pageerror', (e) => errs.push('pageerror: ' + e.message));
  p.on('console', (m) => { if (m.type() === 'error') errs.push('console: ' + m.text()); });
  let dialogs = [];
  p.on('dialog', async (d) => { const next = dialogs.shift(); dialogs.push; if (next === undefined) { await d.dismiss(); } else if (next === true) await d.accept(); else if (next === false) await d.dismiss(); else await d.accept(next); });
  await p.setViewport({ width: 1500, height: 900 });
  await p.goto(URL, { waitUntil: 'networkidle0' });
  const settle = async () => { await sleep(700); await p.waitForNetworkIdle({ idleTime: 250 }); };
  const q = (fn, ...a) => p.evaluate(fn, ...a);
  await settle();

  // ---- view mode ----
  check('7 nodes and 6 edges drawn', (await q(() => [document.querySelectorAll('g.node').length, document.querySelectorAll('g.edge:not(.lbl)').length])).join() === '7,6');
  check('no stray "null" text in the toolbar', !(await q(() => document.querySelector('#toolbar').textContent)).includes('null'));
  check('toolbar shows valid', (await q(() => document.querySelector('#toolbar .chip.ok')?.textContent)) === 'valid');
  check('numeric facts default to 0 (no error nodes on first view)', (await q(() => document.querySelectorAll('g.node.err').length)) === 0);
  await p.screenshot({ path: SHOTS + '/s1_view.png' });

  // type facts: heavy-overdue user
  const setFact = async (name, value) => {
    await p.evaluate((name, value) => {
      const lbl = [...document.querySelectorAll('#left label.field')].find((l) => l.querySelector('.lbl')?.textContent.startsWith(name + ' '));
      const i = lbl.querySelector('input'); i.value = value; i.dispatchEvent(new Event('input', { bubbles: true }));
    }, name, value);
  };
  await setFact('overdue_amount', '5000'); await setFact('card_utilisation_pct', '80'); await setFact('enquiries_6m', '4'); await setFact('active_loans', '1');
  await settle();
  const next = await q(() => [...document.querySelectorAll('#results .list')][0].innerText);
  check('first recommendation is clear_overdue', /1\. clear_overdue/.test(next), next);
  check('reached nodes are marked', (await q(() => document.querySelectorAll('g.node.reached').length)) >= 3);
  check('blank-risk node is greyed (keep_dormant_card_alive)', await q(() => document.querySelector('g.node[data-node="keep_dormant_card_alive"]').classList.contains('out')));

  // highlight a path
  await p.evaluate(() => [...document.querySelectorAll('#results .list')][1].querySelector('li').click());
  await sleep(150);
  check('selecting a path dims the rest', (await q(() => document.querySelectorAll('g.node.dim').length)) > 0);
  await p.screenshot({ path: SHOTS + '/s2_facts_path.png' });
  await p.evaluate(() => [...document.querySelectorAll('#results .list')][1].querySelector('li').click());

  // weight set
  await p.select('#left select', 'enquiry-focus@1'); await settle();
  const next2 = await q(() => [...document.querySelectorAll('#results .list')][0].innerText);
  check('weight set reorders: no_new_enquiries first', /1\. no_new_enquiries/.test(next2), next2);
  await p.select('#left select', ''); await settle();

  // inspector in view mode is read-only
  await p.evaluate(() => document.querySelector('g.node[data-node="reduce_card_usage"]').dispatchEvent(new PointerEvent('pointerup', { bubbles: true, button: 0 })));
  await sleep(200);
  check('inspector shows the clicked node', (await q(() => document.querySelector('#right input')?.value)) === 'reduce_card_usage');
  check('inspector is read-only until Edit', await q(() => [...document.querySelectorAll('#right input[type=text], #right textarea')].every((i) => i.disabled)));
  check('trace tab lists nodes', (await (async () => { await p.evaluate(() => [...document.querySelectorAll('.tab')].find((t) => t.textContent === 'Trace').click()); await sleep(100); return q(() => document.querySelectorAll('#bottom table.t tbody tr').length); })()) >= 7);
  await p.evaluate(() => [...document.querySelectorAll('.tab')].find((t) => t.textContent === 'Forest').click());
  await p.screenshot({ path: SHOTS + '/s3_inspect.png' });

  // ---- edit mode ----
  await p.evaluate(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent === 'Edit').click());
  await sleep(150);
  check('edit toggles on', !!(await q(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent === '+ Node'))));
  check('inspector becomes editable', await q(() => !document.querySelector('#right input[type=text]').disabled));

  // add node
  dialogs = ['budget_check'];
  await p.evaluate(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent === '+ Node').click());
  await settle();
  check('node added and selected', (await q(() => document.querySelector('#right input')?.value)) === 'budget_check');
  check('8 nodes now', (await q(() => document.querySelectorAll('g.node').length)) === 8);
  check('dirty chip appears', !!(await q(() => document.querySelector('.chip.dirty'))));

  // break it with a bad expression, see the problem, fix it
  const setArea = async (label, value) => p.evaluate((label, value) => {
    const f = [...document.querySelectorAll('#right label.field')].find((l) => l.querySelector('.lbl')?.textContent.startsWith(label));
    const a = f.querySelector('textarea, input'); a.value = value; a.dispatchEvent(new Event('input', { bubbles: true }));
  }, label, value);
  await setArea('applies when', 'overdue_amount >'); await settle();
  check('bad expression is reported', (await q(() => document.querySelector('#toolbar .chip.bad')?.textContent || '')).includes('problem'));
  check('save is disabled while invalid', await q(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent.startsWith('Save version')).disabled));
  await p.evaluate(() => [...document.querySelectorAll('.tab')].find((t) => t.textContent.startsWith('Problems')).click()); await sleep(100);
  check('problem text names the node', (await q(() => document.querySelector('#bottom').innerText)).includes('budget_check'));
  await p.screenshot({ path: SHOTS + '/s4_problem.png' });
  await setArea('applies when', 'overdue_amount == 0.0'); await settle();
  check('fixed expression clears the problems', (await q(() => document.querySelector('#toolbar .chip.ok')?.textContent)) === 'valid');

  // connect pay_on_time -> budget_check
  await p.evaluate(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent === 'Connect').click());
  // Real mouse click at the node's centre (synthetic events once hid a pointer-capture bug).
  const click = async (id) => {
    const r = await p.evaluate((id) => { const b = document.querySelector(`g.node[data-node="${id}"] rect`).getBoundingClientRect(); return [b.x + b.width / 2, b.y + b.height / 2]; }, id);
    await p.mouse.click(r[0], r[1]);
  };
  await click('pay_on_time'); await sleep(100);
  check('connect mode prompts for the target', (await q(() => document.querySelector('#hint').textContent)).includes('pay_on_time'));
  await click('budget_check'); await settle();
  check('edge created and selected', (await q(() => [document.querySelectorAll('g.edge:not(.lbl)').length, document.querySelector('#right h3').textContent])).join() === '7,Edge');
  // connect mode stays on after an edge, so a second attempt at the same edge is a duplicate
  check('connect mode stays on for more edges', await q(() => [...document.querySelectorAll('#toolbar button.on')].some((x) => x.textContent === 'Connect')));
  await click('pay_on_time'); await click('budget_check'); await sleep(200);
  check('duplicate edge is rejected with a message', (await q(() => document.querySelector('#toast').textContent)).includes('already'));
  check('still 7 edges', (await q(() => document.querySelectorAll('g.edge:not(.lbl)').length)) === 7);
  await p.keyboard.press('Escape'); await sleep(150);
  check('Escape leaves connect mode', await q(() => ![...document.querySelectorAll('#toolbar button.on')].some((x) => x.textContent === 'Connect') && document.querySelector('#hint').hidden));
  // change the edge type to requires via the inspector
  await p.evaluate(() => { const sel = [...document.querySelectorAll('#right label.field')].find((l) => l.querySelector('.lbl')?.textContent === 'type').querySelector('select'); sel.value = 'excludes'; sel.dispatchEvent(new Event('change', { bubbles: true })); });
  await settle();
  check('edge restyled as excludes', await q(() => !!document.querySelector('g.edge.type-excludes')));

  // changes tab
  await p.evaluate(() => [...document.querySelectorAll('.tab')].find((t) => t.textContent.startsWith('Changes')).click()); await sleep(150);
  const changes = await q(() => document.querySelector('#bottom').innerText);
  check('changes tab lists the added node and edge', /budget_check/.test(changes) && /excludes/.test(changes), changes);
  await p.screenshot({ path: SHOTS + '/s5_edit.png' });

  // undo everything with the real shortcut
  await p.evaluate(() => document.activeElement && document.activeElement.blur());
  for (let i = 0; i < 12; i++) { await sleep(750); await p.keyboard.down('Control'); await p.keyboard.press('KeyZ'); await p.keyboard.up('Control'); }
  await settle();
  check('undo restores the original graph', (await q(() => [document.querySelectorAll('g.node').length, document.querySelectorAll('g.edge:not(.lbl)').length, !!document.querySelector('.chip.dirty')])).join() === '7,6,false');
  await p.keyboard.down('Control'); await p.keyboard.down('Shift'); await p.keyboard.press('KeyZ'); await p.keyboard.up('Shift'); await p.keyboard.up('Control'); await settle();
  check('redo brings a change back', await q(() => !!document.querySelector('.chip.dirty')));

  // rename + weight edit + save
  await p.evaluate(() => document.querySelector('g.node[data-node="no_new_enquiries"]').dispatchEvent(new PointerEvent('pointerup', { bubbles: true, button: 0 })));
  await sleep(200);
  await p.evaluate(() => { const i = document.querySelector('#right input'); i.value = 'avoid_enquiries'; i.dispatchEvent(new Event('change', { bubbles: true })); });
  await settle();
  check('rename shows on the canvas', await q(() => !!document.querySelector('g.node[data-node="avoid_enquiries"]') && !document.querySelector('g.node[data-node="no_new_enquiries"]')));
  await p.evaluate(() => { const rows = [...document.querySelectorAll('#right .row')]; const row = rows.find((r) => r.querySelector('input')?.value === 'impact'); const v = row.querySelectorAll('input')[1]; v.value = '45'; v.dispatchEvent(new Event('input', { bubbles: true })); });
  await settle();

  dialogs = ['3'];
  await p.evaluate(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent.startsWith('Save version')).click());
  await settle(); await sleep(400);
  check('saved version 3 appears in the picker', (await q(() => [...document.querySelectorAll('#toolbar select option')].map((o) => o.textContent))).includes('v3'));
  check('no longer dirty after saving', !(await q(() => !!document.querySelector('.chip.dirty'))));
  check('version file exists on disk', fs.existsSync(S + '/store/credit-roadmap/3.json'));

  // saving the same version number with different content is refused
  await p.evaluate(() => document.querySelector('g.node[data-node="pay_on_time"]').dispatchEvent(new PointerEvent('pointerup', { bubbles: true, button: 0 }))); await sleep(150);
  await p.evaluate(() => { const rows = [...document.querySelectorAll('#right .row')]; const row = rows.find((r) => r.querySelector('input')?.value === 'impact'); const v = row.querySelectorAll('input')[1]; v.value = '61'; v.dispatchEvent(new Event('input', { bubbles: true })); });
  await settle();
  dialogs = ['3'];
  await p.evaluate(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent.startsWith('Save version')).click());
  await settle(); await sleep(300);
  check('re-saving version 3 with new content is refused', (await q(() => document.querySelector('#toast').textContent)).includes('already exists'));

  // write file
  dialogs = [true];
  const before = fs.readFileSync(S + '/graph.json', 'utf8');
  await p.evaluate(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent.startsWith('Write ')).click());
  await settle(); await sleep(300);
  const after = fs.readFileSync(S + '/graph.json', 'utf8');
  check('Write file updates graph.json', before !== after && after.includes('avoid_enquiries') && after.includes('budget_check') && JSON.parse(after).nodes.length === 8 && JSON.parse(after).nodes.find((n) => n.id === 'pay_on_time').weights.impact === '61');
  await p.screenshot({ path: SHOTS + '/s6_saved.png' });

  // open the old version back
  dialogs = [true];
  await p.select('#toolbar select', '3'); await settle();

  // ---- XSS probe: hostile ids and text must be shown as text, never run ----
  dialogs = ['<img src=x onerror="window.__pwned=1">'];
  await p.evaluate(() => [...document.querySelectorAll('#toolbar button')].find((x) => x.textContent === '+ Node').click()); await settle();
  await p.evaluate(() => { const f = [...document.querySelectorAll('#right label.field')].find((l) => l.querySelector('.lbl')?.textContent === 'kind').querySelector('input'); f.value = '<script>window.__pwned=2</script>'; f.dispatchEvent(new Event('input', { bubbles: true })); });
  await settle();
  check('hostile text did not execute', (await q(() => window.__pwned)) === undefined);
  check('hostile node shown as plain text', await q(() => [...document.querySelectorAll('g.node text.id')].some((t) => t.textContent.startsWith('<img'))));
  check('no injected elements', (await q(() => document.querySelectorAll('img[src="x"], #canvas script').length)) === 0);

  const unexpected = errs.filter((e) => !e.includes('409'));  // the 409 is the refused re-save above, logged by the browser
  check('no page or console errors (besides the deliberate 409)', unexpected.length === 0, unexpected);
  check('the deliberate 409 was the only logged error', errs.length === 1, errs);
  await b.close();
  console.log(failures ? `\n${failures} FAILED` : '\nall passed');
  process.exit(failures ? 1 : 0);
})().catch((e) => { console.error('CRASH', e); process.exit(2); });
