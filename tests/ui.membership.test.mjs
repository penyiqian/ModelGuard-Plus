import test from 'node:test';
import assert from 'node:assert/strict';
import {setup, tick} from './ui-fixture.mjs';

test('three removed holds leave exactly three monitored accounts and retain history', async () => {
  const enabled = [13002, 13024, 13033], removed = [13025, 13026, 13027];
  const ids = [...enabled, ...removed];
  const targets = ids.map(account_id => ({account_id, enabled: enabled.includes(account_id), model: 'gpt-6.1-terra', expected: 'gpt-6.1-terra'}));
  const records = Object.fromEntries(ids.map(account_id => [account_id, {account_id, status: removed.includes(account_id) ? 'quarantined' : 'passed', hold: removed.includes(account_id), recovery_passes: removed.includes(account_id) ? 1 : 0}]));
  const before = JSON.stringify(records);
  const {dom, w, calls, state} = await setup({config: {targets}, state: {targets, configured_targets: targets, target_count: 3, accounts: ids.map(id => ({id, name: `账号 ${id}`, status: 'active', schedulable: enabled.includes(id), supported: true})), state: {records, events: []}}});
  const rows = selector => Array.from(w.document.querySelectorAll(selector), row => Number(row.dataset.accountId));
  assert.deepEqual(rows('#records tr[data-account-id]'), enabled);
  assert.deepEqual(rows('#historyRecords tr[data-account-id]'), removed);
  assert.equal(w.document.getElementById('monitorSummary').textContent, '3 个账号');
  assert.equal(w.document.getElementById('targetCount').textContent, '3');
  assert.equal(w.document.getElementById('holdCount').textContent, '0');
  assert.equal(w.document.getElementById('recoverCount').textContent, '0');
  assert.equal(w.document.getElementById('historyPanel').open, false);
  assert.equal(JSON.stringify(state.state.records), before);
  assert.equal(calls.filter(call => call.type === 'config.save').length, 0);
  dom.window.close();
});

test('save removes a hold, draft re-selection does not count it, and saved re-selection restores it', async () => {
  const {dom, w, state, calls} = await setup();
  state.state.records[1].recovery_passes = 1;
  const toggle = checked => {
    const box = w.document.querySelector('#targets tr[data-account-id="1"] [data-field="enabled"]');
    box.checked = checked;
    box.dispatchEvent(new w.Event('change', {bubbles: true}));
  };
  const save = async () => {
    w.document.getElementById('configForm').dispatchEvent(new w.Event('submit', {cancelable: true}));
    await tick();
  };
  toggle(false);
  assert(w.document.querySelector('#records tr[data-account-id="1"]'));
  await save();
  assert.equal(w.document.querySelector('#records tr[data-account-id="1"]'), null);
  assert(w.document.querySelector('#historyRecords tr[data-account-id="1"]'));
  assert.equal(w.document.getElementById('holdCount').textContent, '0');
  toggle(true);
  assert.match(w.document.querySelector('#records tr[data-account-id="1"]').textContent, /待保存/);
  assert.equal(w.document.getElementById('holdCount').textContent, '0');
  assert.equal(w.document.getElementById('recoverCount').textContent, '0');
  await save();
  assert.equal(w.document.querySelector('#historyRecords tr[data-account-id="1"]'), null);
  assert.equal(w.document.getElementById('holdCount').textContent, '1');
  assert.equal(w.document.getElementById('recoverCount').textContent, '1');
  assert.equal(state.state.records[1].hold, true);
  assert.equal(calls.filter(call => call.type === 'config.save').length, 2);
  dom.window.close();
});

test('unmanaged pending changes stay in history without claiming a confirmed pause', async () => {
  const {dom, w} = await setup({config: {targets: []}, state: {target_count: 0, targets: [], state: {records: {2: {account_id: 2, status: 'pause_uncertain', pending: true, hold: false}}, events: []}}});
  assert.equal(w.document.querySelectorAll('#records tr[data-account-id]').length, 0);
  const row = w.document.querySelector('#historyRecords tr[data-account-id="2"]');
  assert.match(row.textContent, /未监测 · 调度变更待核对.*不自动检测或恢复/);
  assert(!row.textContent.includes('保留暂停'));
  assert.equal(w.document.getElementById('holdCount').textContent, '0');
  dom.window.close();
});

test('deleted enabled accounts leave live counts and retain pause history', async () => {
  const {dom, w, state, calls} = await setup();
  try {
    state.accounts = [];
    state.accounts_updated_at = '2026-11-05T00:00:00Z';
    state.state.records[1].recovery_passes = 1;
    w.document.getElementById('refresh').click();
    await tick();
    for (const id of ['targetCount', 'holdCount', 'recoverCount']) {
      assert.equal(w.document.getElementById(id).textContent, '0', id);
    }
    assert.match(w.document.getElementById('selectionSummary').textContent, /已选择 0 个/);
    assert.equal(w.document.querySelector('#records tr[data-account-id]'), null);
    assert.ok(w.document.querySelector('#historyRecords tr[data-account-id="1"]'));
    assert.ok(!calls.some(call => call.type === 'config.save'));
  } finally {
    dom.window.close();
  }
});

test('auto join excludes existing unchecked accounts and respects later opt-outs', async () => {
  const {dom,w,config,state} = await setup();
  try {
    const get = id => w.document.getElementById(id);
    get('auto_join').click();
    get('save').click();
    await tick();
    assert.equal(config.auto_join,true);
    assert.deepEqual(Array.from(config.excluded_ids),[2]);
    const target = {...config.targets[0], account_id:3};
    state.accounts.push({...state.accounts[0], id:3});
    state.configured_targets=config.targets;
    state.targets=[...config.targets,target];
    get('refresh').click();
    await tick();
    const box = w.document.querySelector('#targets tr[data-account-id="3"] [data-field="enabled"]');
    assert.equal(box.checked,true);
    box.click();
    get('save').click();
    await tick();
    assert.deepEqual(Array.from(config.excluded_ids),[2,3]);
    assert.equal(config.targets.length,1);
  } finally {dom.window.close();}
});

test('automatic cleanup prunes only confirmed IDs and preserves history',async()=>{
  const {dom,w,config,state,calls}=await setup({config:{auto_cleanup:true}});
  try {
    state.accounts=[];
    state.targets=[];
    state.configured_targets=config.targets;
    state.cleaned_ids=[1];
    state.accounts_error='403';
    w.document.getElementById('refresh').click();
    await tick();
    assert.equal(config.targets.length,1);
    state.accounts_error='';
    w.document.getElementById('refresh').click();
    await tick();
    assert.equal(config.targets.length,0);
    assert.equal(calls.filter(c=>c.type==='config.save').length,1);
    assert.equal(state.state.records[1].hold,true);
  } finally {dom.window.close();}
});
