"use strict";
function markDirty(){
  retryScope = null;
  saveError = "";
  dirty=true;collectDrafts();
  for(const row of $("targets").querySelectorAll("tr[data-account-id]")){
    const enabled=row.querySelector('[data-field="enabled"]').checked;
    row.querySelector('[data-field="model"]').required=enabled;row.querySelector('[data-field="expected"]').required=enabled;
  }
  filterAccounts();updateControls();if(lastStatus)renderRecords(lastStatus);
}
$("configForm").addEventListener("input",e=>{if(!["accountSearch","accountFilter","targetsSize"].includes(e.target.id))markDirty();});
$("configForm").addEventListener("change",e=>{if(!["accountSearch","accountFilter","targetsSize"].includes(e.target.id))markDirty();});
$("group_ids").addEventListener("invalid", () => {
  message("分组 ID 只能填写正整数，请用逗号或空格分隔", true);
});
$("accountSearch").oninput=filterAccounts;$("accountFilter").onchange=filterAccounts;
$("selectVisible").onclick=()=>{for(const row of $("targets").querySelectorAll("tr[data-account-id]")){const box=row.querySelector('[data-field="enabled"]');if(row.dataset.matched==="true"&&!box.disabled)box.checked=true;}markDirty();};
$("clearSelection").onclick=()=>{for(const box of $("targets").querySelectorAll('[data-field="enabled"]'))if(!box.disabled)box.checked=false;markDirty();};
$("toggleKey").onclick=()=>{const visible=$("admin_key").type==="password";$("admin_key").type=visible?"text":"password";$("toggleKey").textContent=visible?"隐藏":"显示";$("toggleKey").setAttribute("aria-label",visible?"隐藏管理员访问密钥":"显示管理员访问密钥");$("toggleKey").setAttribute("aria-pressed",String(visible));};
$("manageAccounts").onclick=()=>{
  $("configPanel").open=!$("configPanel").open;
  if($("configPanel").open){
    $("configPanel").scrollIntoView?.({block:"start",behavior:window.matchMedia?.("(prefers-reduced-motion: reduce)").matches?"auto":"smooth"});
    if(runtimeReady&&savedConfig.admin_key&&!busy)discover($("refreshAccounts"));
  }
};
$("showSamples").onchange=()=>{if(lastStatus)render(lastStatus);};
$("configForm").addEventListener("invalid",e=>{for(let n=e.target.parentElement;n;n=n.parentElement)if(n.tagName==="DETAILS")n.open=true;},true);
$("refresh").onclick=async()=>{
  if(!loaded){try{const r=await send("config.load");fill(r.config||{});}catch(e){message("配置读取失败，请重试："+e.message,true);return;}}
  await refresh(true);
};
$("refreshAccounts").onclick=()=>discover($("refreshAccounts"));
$("diagnose").onclick=()=>discover($("diagnose"));
$("stopNow").onclick=async()=>{
  if(busy||!runtimeReady)return;
  busy=true;stateEpoch++;updateControls();
  try{
    // Stop is an explicit command; preserve both committed settings and UI drafts.
    const current=await send("config.load");
    const config={...current.config,manual_request_id:"",manual_ids:null,force_check:false,stop_request_id:crypto.randomUUID()};
    await send("config.save",{config});
    savedConfig.manual_request_id="";
    savedConfig.stop_request_id=config.stop_request_id;
    const response=await send("config.test"),result=response.result||{};
    if(!result.success)throw new Error(result.message||"停止请求未被接收");
    const status=snapshot(result),receipt=status.stop_request;
    if(status.diagnostic?.kind!=="stop"||!receipt?.accepted||receipt.id!==config.stop_request_id){
      throw new Error("未收到本次停止请求的回执，请刷新状态后重试");
    }
    render(status);message(result.message||"停止请求已接收，已有暂停保持不变");
    await refresh(true);
  }catch(error){message(error.message,true);}
  finally{busy=false;updateControls();}
};
function settingMatches(key, left, right) {
  if (key === "targets") return sameSelections(left || [], right || []);
  if (key === "policy") {
    return Object.entries(policyDefaults).every(([field, initial]) =>
      (left?.[field] ?? initial) === (right?.[field] ?? initial));
  }
  if (key === "providers") return JSON.stringify(left || {}) === JSON.stringify(right || {});
  if (key === "group_ids" || key === "excluded_ids") {
    const ordered = ids => [...(ids || [])].sort((a,b) => a-b);
    return JSON.stringify(ordered(left)) === JSON.stringify(ordered(right));
  }
  if (key === "admin_url") return left?.replace(/\/+$/, "") === right?.replace(/\/+$/, "");
  if (bools.includes(key)) return !!left === !!right;
  if (strings.includes(key)) return (left || "") === (right || "");
  return left === right;
}
async function saveConfig(){
  if(!validateGroups())throw new Error("请修正分组或新成员模板配置");
  if ($("auto_join").checked && !savedConfig.auto_join && !groupIDs().length &&
      (!Array.isArray(lastStatus?.accounts) || lastStatus.accounts_loading || lastStatus.accounts_error ||
       lastStatus.accounts_updated_at?.startsWith("0001") || hardConfigChanged())) {
    throw new Error("请先保存连接并成功加载账号，再开启自动加入");
  }
  const draft=readConfig(),current=await send("config.load"),config={...(current.config||{})};
  const fields = [...bools,...strings,...nums,"targets","group_ids","excluded_ids","policy","providers"];
  const changed = fields.filter(key => !settingMatches(key, draft[key], savedConfig[key]));
  for (const key of changed) config[key] = draft[key];
  const changedTargets = !sameSelections(config.targets || [], current.config?.targets || []);
  await send("config.save", {config});
  const saved = (await send("config.load")).config;
  if (!saved || changed.some(key => !settingMatches(key, saved[key], draft[key]))) {
    throw new Error("宿主未确认配置，草稿已保留，请重试");
  }
  if (changedTargets) staleTargets = savedConfig.targets || [];
  fill(saved);
}
async function saveSettings(e) {
  e.preventDefault();
  if (busy) return;
  saveError = "";
  const invalid = $("configForm").querySelector("input:invalid, select:invalid");
  if (invalid) {
    const label = invalid.getAttribute("aria-label") || invalid.labels?.[0]?.firstChild?.textContent || invalid.id;
    saveError = label + "：" + invalid.validationMessage;
    updateControls();
    invalid.reportValidity();
    return;
  }
  if ((manualBusy || batchBusy) && hardConfigChanged()) {
    message("连接或状态目录正在使用，请先停止当前检测再保存；其他设置可立即保存");
    return;
  }
  busy = true;
  stateEpoch++;
  $("save").setAttribute("aria-busy", "true");
  updateControls();
  try {
    await saveConfig();
    message("配置已保存");
  } catch (error) {
    saveError = "保存失败：" + error.message;
    message(saveError, true);
    return;
  } finally {
    busy = false;
    $("save").removeAttribute("aria-busy");
    updateControls();
  }
  await refresh(true);
}
$("save").onclick = saveSettings;
$("configForm").onsubmit = saveSettings;
$("runNow").onclick=()=>runChecks();
function membershipUnconfirmed(status) {
  return !Array.isArray(status?.targets) || status.group_sync_error || status.accounts_error ||
    status.accounts_updated_at?.startsWith("0001") ||
    (status.accounts_loading && !status.accounts_updated_at);
}
async function confirmedMembership() {
  const status = snapshot(await testSavedConnection());
  if (membershipUnconfirmed(status)) throw new Error("账号同步未完成，请刷新后重试");
  return status;
}
async function runChecks(ids=null,force=false){
  if(ids && dirty){message("请先保存或撤销当前修改，再单独检测",true);return;}
  if(busy||manualBusy||!runtimeReady||lastStatus?.runtime_error)return;
  if(!$("configForm").reportValidity())return;
  if(!validateGroups())return;
  const draft=readConfig(),wasOnboarding=onboarding;
  const dynamic = savedConfig.auto_join || savedConfig.auto_cleanup || savedConfig.group_ids?.length;
  const scopeChanged = dirty && !ids && (
    !settingMatches("group_ids", draft.group_ids, savedConfig.group_ids) ||
    !settingMatches("auto_join", draft.auto_join, savedConfig.auto_join) ||
    !settingMatches("excluded_ids", draft.excluded_ids, savedConfig.excluded_ids) ||
    (draft.group_ids.length && (draft.group_model !== (savedConfig.group_model || "") ||
      draft.group_expected !== (savedConfig.group_expected || ""))));
  if(!ids && !draft.targets.some(currentTarget)&&!draft.group_ids.length&&!(draft.auto_join&&automatic.size)){message("请先勾选至少一个检测账号",true);$("accountSearch").focus();return;}
  const retry = !dirty && !ids ? retryScope : null;
  busy=true;stateEpoch++;updateControls();
  try{
    // Compare the draft with a confirmed pre-save membership. A failed or
    // incomplete discovery must not turn every configured account into a new one.
    const baseline = dirty && dynamic && membershipUnconfirmed(lastStatus)
      ? await confirmedMembership() : lastStatus;
    const monitored = new Map(activeTargets(baseline).filter(t => t.enabled).map(t => [t.account_id,t]));
    if (dirty || retry) {
      // null means an explicit full run. Empty changes must never send it.
      const before = retry?.before || monitored;
      const resolveMembers = retry ? !retry.ids : scopeChanged;
      const changed = target => {
        if (!currentTarget(target)) return false;
        const prior = before.get(target.account_id) || (!resolveMembers && configured.get(target.account_id));
        return !prior?.enabled || prior.model !== target.model || prior.expected !== target.expected;
      };
      if (retry) ids = retry.ids;
      else {
        if (!resolveMembers) ids = draft.targets.filter(changed).map(t => t.account_id);
        await saveConfig();
        retryScope = {before, ids};
      }
      if (resolveMembers) {
        const status = await confirmedMembership();
        ids = status.targets.filter(changed).map(t => t.account_id);
        retryScope.ids = ids;
      }
      if (!ids.length) {
        retryScope = null;
        message("配置已保存，没有新增或换模的账号");
        await refresh(true);
        return;
      }
    }
    // Load the committed host config; do not overwrite it with stale UI state.
    const current=await send("config.load");
    const config={...current.config,manual_request_id:crypto.randomUUID(),manual_ids:ids,force_check:force,stop_request_id:""};
    const saved=await send("config.save",{config});
    const committed=saved.config||(await send("config.load")).config;
    if(!!committed.force_check!==force||committed.manual_request_id!==config.manual_request_id||JSON.stringify(committed.manual_ids??null)!==JSON.stringify(ids)){
      throw new Error("宿主未确认本次检测范围，请刷新后重试");
    }
    fill(committed);
    const started=await send("config.test");
    if(!started.result.success)throw new Error(started.result.message||"无法开始检测");
    const status=snapshot(started.result);
    const receipt=status.manual_request;
    const accepted=receipt?.accepted&&receipt.id===config.manual_request_id;
    const matching=status.state?.manual?.id===config.manual_request_id;
    if(!accepted&&!matching&&!(status.manual_busy&&!status.diagnostic))throw new Error("未收到本次检测的入队回执，请刷新状态后重试");
    retryScope = null;
    message(started.result.message||"已加入检测队列");
    render(status);
    if(wasOnboarding){$("configPanel").open=false;$("runTitle").setAttribute("tabindex","-1");$("runTitle").focus({preventScroll:true});}
    await refresh(true);
  }catch(e){message(e.message,true);}
  finally{busy=false;updateControls();}
};
$("monitorSearch").oninput=filterRecords;$("monitorFilter").onchange=filterRecords;
$("configForm").addEventListener("keydown",e=>{if(e.key==="Enter"&&["accountSearch","monitorSearch"].includes(e.target.id))e.preventDefault();});
$("stepConnect").onclick=()=>openStep("connectSection","admin_url");
$("stepAccounts").onclick=()=>openStep("accountsSection","accountSearch");
$("stepReview").onclick=()=>openStep("reviewSection","enabled");
$("reviewSelection").onclick=()=>openStep("reviewSection","enabled");
$("discard").onclick=()=>{fill(savedConfig);message("已撤销尚未保存的修改");};
$("startSetup").onclick=()=>$("runNow").click();
function updateSelectedModels(upgrade) {
  collectDrafts();
  const astra = "gpt-6.3-astra";
  let changed = 0, locked = 0;
  for (const [id, target] of drafts) {
    if (!target.enabled) continue;
    const account = accountsByID.get(id);
    if (!upgrade && !account?.supported) continue;
    const next = upgrade ? {model: astra, expected: astra} : recommendedTarget(account);
    if (!next.model || !next.expected || (target.model === next.model && target.expected === next.expected)) continue;
    if (!upgrade && modelLocked(id)) {
      locked++;
      continue;
    }
    drafts.set(id, {...target, ...next});
    changed++;
  }
  const templateChanged = upgrade && groupIDs().length > 0 &&
    ($("group_model").value !== astra || $("group_expected").value !== astra);
  const template = templateChanged ? "已更新分组模板。" : "";
  if (templateChanged) {
    $("group_model").value = astra;
    $("group_expected").value = astra;
  }
  if (changed || templateChanged) {
    $("targets").replaceChildren();
    renderAccounts();
    markDirty();
  }
  const skipped = locked ? '跳过 ' + locked + ' 个暂停或待核对账号。' : '';
  message('已修改 ' + changed + ' 个账号。' + template + skipped + (dirty ? '保存后生效。' : ''));
}
$("upgradeTerra").onclick = () => updateSelectedModels(true);
$("applyRecommended").onclick = () => updateSelectedModels(false);
$("intervalPreset").onchange=()=>{if($("intervalPreset").value==="custom"){$("policyPanel").open=true;$("normal_seconds").focus();}else{$("normal_seconds").value=$("intervalPreset").value;markDirty();}};
$("connectAccounts").onclick=async()=>{
  if(busy||manualBusy||batchBusy||!loaded)return;
  for(const key of ["admin_url","admin_key"])if(!$(key).reportValidity())return;
  const desired={admin_url:$("admin_url").value.trim(),admin_key:$("admin_key").value.trim()};
  if(!desired.admin_key){message("请填写有效的管理员访问密钥",true);$("admin_key").focus();return;}
  busy=true;stateEpoch++;updateControls();$("connectionFeedback").textContent="正在保存连接并读取账号…";
  let committed=false;
  try{
    const current=await send("config.load"),config={...(current.config||{}),...desired};
    const saved=await send("config.save",{config});savedConfig=JSON.parse(JSON.stringify(saved.config||config));committed=true;
    configured=new Map((savedConfig.targets||[]).map(t=>[t.account_id,{...t}]));
    $("admin_url").value=savedConfig.admin_url;$("admin_key").value=savedConfig.admin_key;
    dirty=JSON.stringify(readConfig())!==JSON.stringify(savedConfig);
    await testSavedConnection();
    await refresh(true);$("connectionFeedback").textContent="管理端已连接，账号已加载";message("连接已保存。现在选择需要监测的账号。");
    if(onboarding)openStep("accountsSection","accountSearch");
  }catch(e){$("connectionFeedback").textContent=(committed?"连接信息已保存，但尚未连通：":"")+e.message;message($("connectionFeedback").textContent,true);await refresh(true);}
  finally{busy=false;updateControls();}
};
document.addEventListener("visibilitychange",()=>{if(!document.hidden){if(lastRefresh&&Date.now()-lastRefresh>15000)setStale("正在重新同步，暂时显示上次结果");if(!busy)refresh(true);}});
function pollStatus(){
  if(document.hidden||busy)return;
  if(lastRefresh&&Date.now()-lastRefresh>15000&&runtimeReady)setStale("状态同步延迟，正在重新连接");
  refresh();
}
let interval=setInterval(pollStatus,3000);
window.addEventListener("beforeunload",e=>{if(dirty){e.preventDefault();e.returnValue="";}});
window.addEventListener("pagehide",()=>{clearInterval(interval);resizeObserver?.disconnect();for(const p of pending.values()){clearTimeout(p.timer);p.reject(new Error("页面已关闭"));}pending.clear();});
window.addEventListener("pageshow",event=>{if(event.persisted){clearInterval(interval);interval=setInterval(pollStatus,3000);resizeObserver?.observe(document.querySelector("main"));refresh(true);}});
document.addEventListener("keydown",()=>{document.documentElement.dataset.keyboard="true";});
document.addEventListener("pointerdown",()=>{document.documentElement.dataset.keyboard="false";});
for(const details of document.querySelectorAll("details"))details.addEventListener("toggle",()=>{if(details.isConnected&&details.open&&!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches&&document.documentElement.dataset.keyboard!=="true")details.querySelector(".grid")?.animate?.([{opacity:0,transform:"translateY(-4px)"},{opacity:1,transform:"translateY(0)"}],{duration:180,easing:"cubic-bezier(.23,1,.32,1)"});});
let lastHeight=0;
function contentHeight(){return Math.ceil(document.querySelector("main").getBoundingClientRect().height);}
function resize(){const height=contentHeight();if(token&&parent!==window&&height!==lastHeight){lastHeight=height;postHost({source:"sub2api-plugin-ui",bridge_token:token,type:"ui.resize",request_id:crypto.randomUUID(),height});}}
const resizeObserver=typeof ResizeObserver!=="undefined"?new ResizeObserver(resize):null;resizeObserver?.observe(document.querySelector("main"));
async function init(){
  if(token&&parent!==window)postHost({source:"sub2api-plugin-ui",bridge_token:token,type:"sub2api.plugin.ready",request_id:crypto.randomUUID()});
  try{const r=await send("config.load");fill(r.config||{});}catch(e){message(e.message,true);}
  await refresh();
  if(token&&parent!==window)postHost({source:"sub2api-plugin-ui",bridge_token:token,type:"ui.resize",request_id:crypto.randomUUID(),height:contentHeight()});
}
init();
