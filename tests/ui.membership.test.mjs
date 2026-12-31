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

test('save and check sends only newly selected IDs, single check works across pages',async t=>{
  const accounts=Array.from({length:23},(_,i)=>({id:i+1,name:'账号 '+(i+1),type:'oauth',supported:true,schedulable:true,status:'active',suggested_model:'gpt-6.3-astra',suggested_expected:'gpt-6.3-astra'}));
  const targets=accounts.slice(0,21).map(({id})=>({account_id:id,model:'gpt-6.3-astra',expected:'gpt-6.3-astra',enabled:true}));
  const {dom,w,calls,state}=await setup({config:{targets},state:{accounts}});
  t.after(()=>dom.window.close());
  const d=w.document;
  d.querySelector('#recordsPager button:last-child').click();
  const single=d.querySelector('#records tr:not([hidden]) .single-check');
  assert.equal(single.closest('tr').dataset.accountId,'21');
  single.click();
  await tick();
  const command=()=>calls.filter(c=>c.type==='config.save'&&c.config.manual_request_id).at(-1).config;
  assert.deepEqual(Array.from(command().manual_ids),[21]);
  assert.equal(command().targets.length,21);
  state.manual_busy=false;
  d.getElementById('refresh').click();
  await tick();
  d.querySelector('#targetsPager button:last-child').click();
  for(const id of [22,23])d.querySelector('#targets tr[data-account-id="'+id+'"] input').click();
  d.getElementById('runNow').click();
  await tick();
  assert.deepEqual(Array.from(command().manual_ids),[22,23]);
  assert.equal(command().targets.length,23);
  state.manual_busy=false;
  d.getElementById('refresh').click();
  await tick();
  d.getElementById('runNow').click();
  await tick();
  assert.equal(command().manual_ids,null);
});

test('expanding groups scopes the command to confirmed new members only',async t=>{
  const template={model:'gpt-6.3-astra',expected:'gpt-6.3-astra',enabled:true};
  const accounts=[1,2,3].map(id=>({id,name:'组员 '+id,type:'oauth',supported:true,schedulable:true,status:'active',group_ids:[id]}));
  const targets=[{...template,account_id:3}];
  const {dom,w,calls}=await setup({
    config:{targets,group_ids:[1],group_model:template.model,group_expected:template.expected},
    state:{accounts,targets:[{...template,account_id:1}],configured_targets:targets,group_ids:[1]},
    respond({m,state,config}){
      if(m.type==='config.save'&&config.group_ids.length===2){
        state.group_ids=config.group_ids;
        state.targets=config.group_ids.map(id=>({...template,account_id:id}));
      }
    }
  });
  t.after(()=>dom.window.close());
  const groups=w.document.getElementById('group_ids');
  groups.value='1, 2';
  groups.dispatchEvent(new w.Event('input',{bubbles:true}));
  w.document.getElementById('runNow').click();
  await tick();
  const command=calls.find(c=>c.type==='config.save'&&c.config.manual_request_id);
  assert.deepEqual(Array.from(command.config.manual_ids),[2]);
});

test('retrying discovery before expanding a group excludes previously monitored members', async t => {
  const targets = [1, 2, 3].map(account_id => ({
    account_id, enabled:true, model:'gpt-6.3-astra', expected:'gpt-6.3-astra'
  }));
  const accounts = targets.map(({account_id:id}) => ({
    id, name:'组员 ' + id, type:'oauth', supported:true, status:'active', schedulable:true,
    group_ids:[id === 3 ? 2 : 1]
  }));
  const {dom,w,calls} = await setup({
    config:{targets:[],group_ids:[1],group_model:'gpt-6.3-astra',group_expected:'gpt-6.3-astra'},
    state:{accounts,targets:[],configured_targets:[],group_ids:[1],group_sync_error:'HTTP 503'},
    respond({m,state,config,response}) {
      if (m.type !== 'config.test' || config.manual_request_id) return;
      state.group_sync_error = '';
      state.group_ids = config.group_ids;
      state.targets = config.group_ids.includes(2) ? targets : targets.slice(0,2);
      response.result.status_json = JSON.stringify({...state,diagnostic:{kind:'connection'}});
    }
  });
  t.after(() => dom.window.close());
  const groups = w.document.getElementById('group_ids');
  groups.value = '1, 2';
  groups.dispatchEvent(new w.Event('input',{bubbles:true}));
  w.document.getElementById('runNow').click();
  await tick();
  const commands = calls.filter(c => c.type === 'config.save' && c.config.manual_request_id);
  assert.equal(commands.length,1);
  assert.deepEqual(Array.from(commands[0].config.manual_ids),[3]);
});

for (const scenario of ['failed sync', 'initial sync', 'sync still failing', 'invisible old account']) {
  test('adding an account never widens the manual run during ' + scenario, async t => {
    const accounts = [1,2,3].map(id => ({
      id, name:'账号 ' + id, type:'oauth', supported:true, status:'active', schedulable:true,
      suggested_model:'gpt-6.3-astra', suggested_expected:'gpt-6.3-astra'
    }));
    const targets = [1,2].map(account_id => ({
      account_id, enabled:true, model:'gpt-6.3-astra', expected:'gpt-6.3-astra'
    }));
    const initial = scenario === 'initial sync';
    const invisible = scenario === 'invisible old account';
    if (invisible) accounts.splice(1,1);
    const managed = invisible ? targets.slice(0,1) : targets;
    const {dom,w,calls} = await setup({
      config:{auto_cleanup:true,targets},
      state:{accounts,configured_targets:targets,targets:initial ? [] : managed,
        accounts_loading:initial,group_sync_error:initial || invisible ? '' : 'HTTP 503',
        accounts_updated_at:initial ? '0001-01-01T00:00:00Z' : '2026-12-31T10:00:00Z'},
      respond({m,state,config,response}) {
        if (m.type !== 'config.test' || config.manual_request_id) return;
        if (scenario === 'sync still failing') {
          response.result = {success:false,message:'HTTP 503'};
          return;
        }
        Object.assign(state,{targets,accounts_loading:false,group_sync_error:'',accounts_updated_at:'2026-12-31T10:01:00Z'});
        response.result.status_json = JSON.stringify({...state,diagnostic:{kind:'connection'}});
      }
    });
    t.after(() => dom.window.close());
    const d = w.document;
    d.querySelector('#targets tr[data-account-id="3"] input').click();
    d.getElementById('runNow').click();
    await tick();
    const commands = calls.filter(c => c.type === 'config.save' && c.config.manual_request_id);
    if (scenario === 'sync still failing') {
      assert.equal(commands.length,0);
      assert.equal(d.getElementById('save').disabled,false);
      assert.match(d.getElementById('message').textContent,/503/);
      return;
    }
    assert.equal(commands.length,1);
    assert.deepEqual(Array.from(commands[0].config.manual_ids),[3]);
  });
}

for (const action of ['save', 'model', 'remove', 'settings']) {
  test('dirty ' + action + ' never creates an implicit full check', async t => {
    const targets = [1, 2].map(account_id => ({account_id, enabled:true, model:'gpt-6.1-terra', expected:'gpt-6.1-terra'}));
    const {dom,w,calls} = await setup({config:{targets}, state:{targets}});
    t.after(() => dom.window.close());
    const d = w.document;
    const row = d.querySelector('#targets tr[data-account-id="2"]');
    if (action === 'remove') row.querySelector('[data-field="enabled"]').click();
    else if (action === 'settings') d.getElementById('auto_pause').click();
    else {
      const input = row.querySelector('[data-field="model"]');
      input.value = 'gpt-6.3-astra';
      input.dispatchEvent(new w.Event('input', {bubbles:true}));
    }
    d.getElementById(action === 'save' ? 'save' : 'runNow').click();
    await tick();
    const saves = calls.filter(m => m.type === 'config.save');
    assert.equal(saves.length, action === 'model' ? 2 : 1);
    if (action === 'model') assert.deepEqual(Array.from(saves[1].config.manual_ids), [2]);
    else assert.ok(!calls.some(m => m.type === 'config.test' || m.config?.manual_request_id));
  });
}

test('a rejected scoped command retries only the saved selection', async t => {
  let reject = true;
  const {dom,w,calls} = await setup({respond({m,response,state}) {
    if (reject && m.type === 'config.test') {
      reject = false;
      state.manual_busy = false;
      response.result = {success:false, message:'暂时无法入队'};
    }
  }});
  t.after(() => dom.window.close());
  const d = w.document;
  d.querySelector('#targets tr[data-account-id="2"] [data-field="enabled"]').click();
  d.getElementById('runNow').click();
  await tick();
  assert.equal(d.getElementById('runLabel').textContent, '重试指定账号');
  d.getElementById('runNow').click();
  await tick();
  const commands = calls.filter(m => m.type === 'config.save' && m.config.manual_request_id);
  assert.deepEqual(commands.map(m => Array.from(m.config.manual_ids)), [[2], [2]]);
});
