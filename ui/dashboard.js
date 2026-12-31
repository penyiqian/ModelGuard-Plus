"use strict";
const policyDefaults={mode:"",min_seconds:900,max_seconds:14400,account_requests:0,daily_tokens:0,request_price:0,monthly_limit:0,disable_updates:false,
  disable_quota:false,ignore_quota_reset:false,buffer_minutes:5,fallback_hours:5,
  limit_minutes:15,allow_bulk_retry:false,disable_force:false,forget_cooldown:false};
function readPolicy(){
  const policy={};
  for(const [key,initial] of Object.entries(policyDefaults)){
    const input=$(key);
    const value=input.type==="checkbox"?(input.checked !== input.hasAttribute("data-inverse")):input.type==="number"?Number(input.value):input.value;
    if(value!==initial)policy[key]=value;
  }
  return Object.keys(policy).length?policy:undefined;
}
function fillPolicy(policy){
  for(const [key,initial] of Object.entries(policyDefaults)){
    const input=$(key);
    if(input.type==="checkbox")input.checked=(policy[key]??initial) !== input.hasAttribute("data-inverse");
    else input.value=policy[key]??initial;
  }
}
function element(tag,text,className){
  const el=document.createElement(tag);
  el.textContent=text;
  if(className)el.className=className;
  return el;
}
function paginate(id,rerender){
  const panel=$(id+"Pager");
  if(!panel.children.length){
    const size=element("select","");
    size.id=id+"Size";
    size.setAttribute("aria-label","每页数量");
    for(const count of [10,20,50,100])size.add(new Option(count+" 条 / 页",count));
    size.value="20";
    size.onchange=()=>{panel.page=1;rerender();};
    const turn=(label,delta)=>{
      const button=element("button",label,"text-button");
      button.type="button";
      button.onclick=()=>{panel.page+=delta;rerender();};
      return button;
    };
    panel.page=1;
    panel.append(size,turn("上一页",-1),element("span",""),turn("下一页",1));
  }
  const [size,prev,counter,next]=panel.children;
  const results=[];
  for(const row of $(id).querySelectorAll("tr[data-account-id]")){
    row.dataset.matched=String(!row.hidden);
    if(!row.hidden)results.push(row);
  }
  const limit=Number(size.value),pages=Math.max(1,Math.ceil(results.length/limit));
  panel.page=Math.max(1,Math.min(pages,panel.page));
  prev.disabled=panel.page===1;
  next.disabled=panel.page===pages;
  counter.textContent=panel.page+" / "+pages;
  panel.hidden=results.length<=10;
  if(id==="targets")$("selectPage").hidden=pages===1;
  results.forEach((row,index)=>{row.hidden=Math.floor(index/limit)!==panel.page-1;});
}
$("selectPage").onclick=()=>{
  for(const box of $("targets").querySelectorAll('tr:not([hidden]) [data-field="enabled"]:enabled'))box.checked=true;
  markDirty();
};
$("causeFilter").onchange=filterRecords;
for(const button of document.querySelectorAll("[data-jump]"))button.onclick=()=>{
  const panel=$(button.dataset.jump);
  if(panel.tagName==="DETAILS")panel.open=true;
  panel.scrollIntoView?.({block:"start"});
};
const systemDark=window.matchMedia?.("(prefers-color-scheme:dark)");
function applyTheme(){
  const selected=$("theme").value;
  document.documentElement.dataset.theme=selected==="system"?(systemDark?.matches?"dark":"light"):selected;
}
try{$("theme").value=localStorage.getItem("modelguard.theme")||"system";}catch{}
applyTheme();
systemDark?.addEventListener?.("change",applyTheme);
$("theme").onchange=()=>{
  applyTheme();
  try{localStorage.setItem("modelguard.theme",$("theme").value);}catch{}
};
function percent(n,total){return total?(100*n/total).toFixed(1)+"%":"—";}
function ranking(id,items){
  const panel=$(id);
  panel.replaceChildren();
  for(const [label,value,caption] of items){
    const line=element("div","","stat-line");
    const bar=document.createElement("progress");
    bar.max=1;
    bar.value=value;
    line.append(element("span",label),bar,element("span",caption));
    panel.append(line);
  }
  if(!items.length)panel.append(element("span","暂无数据","hint"));
}
function distribution(id,counts){
  const sum=Object.values(counts).reduce((a,b)=>a+b,0);
  ranking(id,Object.entries(counts).sort((a,b)=>b[1]-a[1]).map(([key,n])=>[key,n/sum,n+" · "+percent(n,sum)]));
}
function quality(id,entries){
  const score=entry=>entry.passed/entry.total;
  entries.sort((a,b)=>score(b)-score(a)||b.total-a.total);
  ranking(id,entries.map(item=>[item.name,score(item),item.passed+"/"+item.total+" · "+percent(item.passed,item.total)]));
}
function renderTrend(stats,hours){
  const trend=stats.trend;
  const max=Math.max(1,...trend.map(bucket=>bucket.total));
  const chart=$("trend");
  chart.replaceChildren();
  let total=0,passed=0,latency=0;
  const step=hours===24?1:24;
  const end=(Math.floor(Date.now()/3600000)+1)*3600000;
  const stamp=i=>new Date(end-(trend.length-i)*step*3600000).toLocaleString("zh-CN",{month:"numeric",day:"numeric",hour:"2-digit",hour12:false});
  trend.forEach((bucket,i)=>{
    const column=element("div","","bar");
    column.title=stamp(i)+" 起 · 通过 "+bucket.passed+" / "+bucket.total;
    column.setAttribute("aria-label",column.title);
    for(const count of [bucket.total-bucket.passed,bucket.passed]){
      const segment=element("span","");
      segment.style.height=100*count/max+"%";
      column.append(segment);
    }
    chart.append(column);
    total+=bucket.total;passed+=bucket.passed;latency+=bucket.latency_ms||0;
  });
  setText($("rangeStart"),trend.length ? stamp(0) : "");
  setText($("trendTotal"),total+" 轮检测");
  setText($("trendSummary"),total?"通过率 "+percent(passed,total)+" · 平均每轮 "+(latency/total/1000).toFixed(1)+" 秒":"此时段还没有检测记录");
}
function renderQuality(stats,s){
  const current=new Set(activeTargets(s).filter(currentTarget).map(t=>t.account_id));
  const ranked=[],groups=new Map();
  for(const [key,entry] of Object.entries(stats.accounts)){
    const id=Number(key),account=accountsByID.get(id);
    if(!current.has(id))continue;
    ranked.push({...entry,name:account?.name||"#"+id});
    const provider = savedConfig.providers?.[id];
    const labels = provider ? [provider] : (account?.group_ids || []).map(group => "分组 #" + group);
    if (!labels.length) labels.push("未标注");
    for (const name of new Set(labels)) {
      if (!groups.has(name)) groups.set(name,{name,total:0,passed:0});
      groups.get(name).total += entry.total;
      groups.get(name).passed += entry.passed;
    }
  }
  quality("healthRank",ranked);
  quality("providers",[...groups.values()]);
  distribution("modelStats",stats.models);
  distribution("causeStats",stats.causes);
}
const actions={cooldown:"进入冷却",forced_check:"强制检测",paused:"自动暂停",recovered:"自动恢复",manual_check:"手动检测",config_applied:"配置变更",target_archived:"移出监测",target_rejoined:"重新加入",target_added:"加入监测",checks_stopped:"停止检测",managed_pause:"接管暂停",external_resume:"外部恢复",pause_intent:"请求暂停",recovery_intent:"请求恢复",pause_unconfirmed:"暂停待确认",recovery_unconfirmed:"恢复待确认"};
function renderLog(id,events,query=""){
  const panel=$(id);
  panel.replaceChildren();
  for(const event of events.slice().reverse()){
    const line=[date(event.at),event.account_id?"#"+event.account_id:"系统",actions[event.action]||event.action,event.reason].join(" · ");
    if(line.includes(query))panel.append(element("div",line));
    if(panel.childElementCount>=100)break;
  }
  if(!panel.children.length)setText(panel,"暂无匹配记录");
}
function auditEvents(s){return s?.state?.audit_events||s?.state?.events||[];}
$("auditSearch").oninput=()=>renderLog("auditLog",auditEvents(lastStatus),$("auditSearch").value.trim());
$("range").onchange=()=>renderDashboard(lastStatus);
function renderQuota(s,today){
  const now=Date.now();
  const targets=s.group_sync_error ? s.targets || [] : activeTargets(s);
  const cooling=targets.filter(currentTarget).map(t=>s.state?.records?.[t.account_id])
    .filter(r=>Date.parse(r?.cooldown_until)>now);
  const count=window=>cooling.filter(r=>r.quota_window===window).length;
  const soon=cooling.filter(r=>Date.parse(r.cooldown_until)-now<=3600000).length;
  setText($("quotaStats"),`冷却中 ${cooling.length} 个 · 5 小时额度耗尽 ${count("5h")} 个 · 周额度耗尽 ${count("7d")} 个 · 其他额度不足 ${count("quota")} 个 · 临时限流 ${count("rate")} 个 · 1 小时内到期 ${soon} 个`);
  setText($("quotaSavings"),`今日跳过或提前结束 ${today.skipped||0} 轮，预计节省 ${today.saved_requests||0} 次采样请求`);
}
function renderDashboard(s){
  if(!s)return;
  $("overview").hidden=onboarding;
  for(const button of document.querySelectorAll("[data-jump]"))button.hidden=onboarding&&$("overview").contains($(button.dataset.jump));
  const hours=Number($("range").value);
  const stats=s.analytics?.[hours]||{trend:[],accounts:{},causes:{},models:{}};
  renderTrend(stats,hours);
  if(s.analytics?.error)setText($("trendSummary"),s.analytics.error);
  renderQuality(stats,s);
  const categories=new Set(Object.values(s.state?.records||{}).filter(r=>r.status!=="archived"&&r.category).map(r=>r.category));
  const select=$("causeFilter"),value=select.value;
  if(value)categories.add(value);
  if([...categories].join("|")!==select.dataset.keys){
    select.replaceChildren(new Option("全部原因",""));
    for(const category of categories)select.add(new Option(category,category));
    select.value=value;
    select.dataset.keys=[...categories].join("|");
  }
  const now=new Date().toISOString(),spend=s.state?.spending||{};
  const today=spend.day===now.slice(0,10)?spend:{};
  renderQuota(s,today);
  const month=spend.day?.startsWith(now.slice(0,7))?spend.month_cost:0;
  const used=s.budget?.used??s.state?.requests??0,limit=s.budget?.limit||savedConfig.daily_requests||0;
  setText($("costStats"),"请求 "+used+" / "+limit+" · 已上报 "+(today.tokens||0)+" Token · 用量未知或进行中 "+(today.unknown||0)+" 次");
  $("costProgress").value=limit?100*used/limit:0;
  const costs="今日预估 ¥"+(today.day_cost||0).toFixed(4)+" · 本月预估 ¥"+(month||0).toFixed(4);
  setText($("spendStats"),savedConfig.policy?.request_price?costs:"可在智能巡检与成本控制中设置每次请求的估价");
  const events=auditEvents(s);
  renderLog("controlLog",events.filter(e=>["paused","recovered"].includes(e.action)));
  renderLog("auditLog",events,$("auditSearch").value.trim());
  const u=s.updates;
  const check=u?.checked&&!u.checked.startsWith("0001")?date(u.checked)+" · 当前 v"+u.current+" · "+(u.new_version?"发现新版本 ":"最新发布 ")+(u.latest||"检查失败")+" · "+u.bank:"等待首次自动检查";
  setText($("updateStatus"),savedConfig.policy?.disable_updates?"自动检查已关闭":check);
}
