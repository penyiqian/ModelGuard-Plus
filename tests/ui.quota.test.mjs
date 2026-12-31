import test from 'node:test';
import assert from 'node:assert/strict';
import {setup, tick, html, js} from './ui-fixture.mjs';

function quotaStatus(){
  const until = new Date(Date.now() + 1800000).toISOString();
  return {
    spending:{day:new Date().toISOString().slice(0,10), skipped:2, saved_requests:5},
    records:{
      1:{account_id:1, status:'skipped', quota_window:'5h', category:'5 小时额度耗尽', cooldown_until:until, next_at:until},
      9:{account_id:9, status:'archived', quota_window:'7d', cooldown_until:until}
    }
  };
}

test('cooldown includes only monitored accounts and force targets one account',async t=>{
  const {dom,w,calls} = await setup({state:{state:quotaStatus()}});
  t.after(()=>dom.window.close());
  const d=w.document;
  const row=d.querySelector('#records tr[data-account-id="1"]');
  assert.match(row.textContent,/额度冷却.*5 小时额度耗尽/);
  assert.match(row.textContent,/30 分钟后复测/);
  assert.match(d.getElementById('quotaStats').textContent,/冷却中 1 个.*周额度耗尽 0 个.*1 小时内到期 1 个/);
  assert.match(d.getElementById('quotaSavings').textContent,/2 轮.*5 次/);
  const check=row.querySelector('.single-check');
  assert.equal(check.textContent,'强制检测');
  check.click();
  await tick();
  const command=calls.find(c=>c.type==='config.save' && c.config.manual_request_id);
  assert.deepEqual(Array.from(command.config.manual_ids),[1]);
  assert.equal(command.config.force_check,true);
});

test('quota settings save and undo survive removal of backup controls',async t=>{
  assert.doesNotMatch(html+js,/backupPanel|importDraft|导出配置|导入配置|备份与还原/);
  const {dom,w,config} = await setup({state:{state:quotaStatus()}});
  t.after(()=>dom.window.close());
  const get=id=>w.document.getElementById(id);
  for (const key of ['disable_quota','ignore_quota_reset','allow_bulk_retry','disable_force','forget_cooldown']) {
    assert.equal(get(key).checked,true,key);
  }
  get('disable_force').click();
  get('fallback_hours').value='6';
  get('fallback_hours').dispatchEvent(new w.Event('input',{bubbles:true}));
  get('save').click();
  await tick();
  assert.equal(config.policy.disable_force,true);
  assert.equal(config.policy.fallback_hours,6);
  assert.equal(w.document.querySelector('#records .single-check').hidden,true);
  get('disable_force').click();
  get('discard').click();
  assert.equal(get('disable_force').checked,false);
  assert.equal(get('fallback_hours').value,'6');
});
