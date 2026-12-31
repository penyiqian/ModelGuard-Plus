import test from 'node:test';
import assert from 'node:assert/strict';
import {setup, tick} from './ui-fixture.mjs';

async function loadBackup(w, config) {
  const input = w.document.getElementById('importFile');
  const text = JSON.stringify({format:'ModelGuard/1',config});
  Object.defineProperty(input,'files',{configurable:true,value:[{size:text.length,text:async()=>text}]});
  await input.onchange();
}

test('backup export omits local authority, transient actions and nested credentials', async t => {
  const {w,dom,config} = await setup({config:{test_key:'private',manual_request_id:'nonce',manual_ids:[1],policy:{mode:'smart',extra:'private'}}});
  t.after(()=>dom.window.close());
  let blob;
  w.URL.createObjectURL = data => {blob=data;return 'blob:test';};
  w.HTMLAnchorElement.prototype.click = ()=>{};
  w.document.getElementById('exportConfig').click();
  const text = await new Promise(resolve=>{
    const reader = new w.FileReader();
    reader.onload = ()=>resolve(reader.result);
    reader.readAsText(blob);
  });
  assert(!text.includes(config.admin_key));
  assert(!/private|admin_url|manual_ids|nonce|data_dir/.test(text));
  assert.equal(JSON.parse(text).config.policy.mode,'smart');
});

test('backup preview keeps the saved scope, honors exclusions and can be rolled back', async t=>{
  const {w,dom,config,calls} = await setup({config:{policy:{mode:'saving'},concurrency:5}});
  t.after(()=>dom.window.close());
  const get = id=>w.document.getElementById(id);
  const original = JSON.parse(JSON.stringify(config));
  const target = {...config.targets[0],account_id:2};
  await loadBackup(w,{...config,targets:[target],admin_key:'foreign',admin_url:'https://foreign.invalid',manual_request_id:'injected',policy:{},auto_join:true,excluded_ids:[1,42],concurrency:2});
  get('applyBackup').click();
  assert.equal(get('targetCount').textContent,'1');
  assert(w.document.querySelector('#records tr[data-account-id="1"]'));
  assert.equal(get('admin_key').value,original.admin_key);
  assert(!calls.some(c=>c.type==='config.save'));
  get('discard').click();
  assert.equal(get('mode').value,'saving');
  get('applyBackup').click();
  get('save').click();
  await tick();
  assert.equal(config.admin_key,original.admin_key);
  assert.equal(config.admin_url,original.admin_url);
  assert.equal(config.manual_request_id,undefined);
  assert.equal(config.concurrency,2);
  assert.equal(config.policy?.mode,undefined);
  assert.deepEqual(Array.from(config.excluded_ids),[1,42]);
  assert.deepEqual(Array.from(config.targets,x=>x.account_id),[2]);
  get('rollback').click();
  get('save').click();
  await tick();
  assert.deepEqual(Array.from(config.targets,x=>x.account_id),[1]);
  assert.equal(config.policy.mode,'saving');
  assert.equal(config.concurrency,5);
  assert(!config.auto_join);
});

test('importing an empty automatic exclusion list clears previous exclusions',async t=>{
  const {w,dom,config} = await setup({config:{auto_join:true,excluded_ids:[1,88],targets:[]}});
  t.after(()=>dom.window.close());
  const get = id=>w.document.getElementById(id);
  await loadBackup(w,{auto_join:true,targets:[],enabled:true});
  get('applyBackup').click();
  assert(w.document.querySelector('#targets tr[data-account-id="1"] [data-field="enabled"]').checked);
  get('save').click();
  await tick();
  assert.deepEqual(Array.from(config.excluded_ids),[]);
  assert.equal(config.targets.length,0);
});
