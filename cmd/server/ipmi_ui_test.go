package main

import (
	"strings"
	"testing"
)

const ipmiSetup = `const Nodes={down:true,sel:null};

const assert=require('node:assert/strict');
global.Auth={role:'admin',locked:false,epoch:1};global.ClusterMgr={current:0};global.App={cur:'nodes'};
global.canDo=(role,min)=>role==='admin'||min==='operator'&&role==='operator';
const elements=new Map();
const get=id=>{if(!elements.has(id))elements.set(id,{innerHTML:'',textContent:'',value:'',hidden:false,disabled:false,append(){},insertBefore(){},parentNode:null,addEventListener(){},replaceChildren(){this.innerHTML='';}});return elements.get(id);};
global.document={getElementById:get,querySelectorAll:()=>[],createElement:()=>({innerHTML:'',addEventListener(){}})};
global.esc=v=>String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));global.js=v=>esc(JSON.stringify(v));
global.errBox=(s,retry)=>esc(s)+' Riprova '+retry;
let calls=[],confirmation,confirmAction,toasts=[];
global.toast=(s)=>toasts.push(s);global.askConfirm=(o,a)=>{confirmation=o;confirmAction=a;};
global.api=async(path,options)=>{calls.push({path,options});return {};};
const deferred=()=>{let resolve;const promise=new Promise(r=>resolve=r);return {resolve,promise};};
`

func TestIPMISettingsBodiesAndGuards(t *testing.T) {
	runAuthUI(t, ipmiSetup+authUISource(t, "// pmgr:ipmi-ui:begin", "// pmgr:ipmi-ui:end")+`
(async()=>{
 const rows=[{node:'n1',address:' 192.0.2.11 ',serial:' SERIAL-1 ',user:' nodeuser ',password:'untouched '},{node:'n2',address:'',serial:'',user:'',password:''}];
 const body=IPMISettingsUI.body(' operator ','',rows,['n1']);
 assert.deepEqual(body,{user:'operator',password:'',nodes:[{node:'n1',address:'192.0.2.11',serial:'SERIAL-1',user:'nodeuser',password:'untouched '}],accept_unreachable:['n1']});
 IPMISettingsUI.validate(body);
 for(const change of [{user:'<script>'},{password:'é'},{nodes:[{...body.nodes[0],address:'x/../y'}]},{nodes:[{...body.nodes[0],serial:'<bad>'}]}])assert.throws(()=>IPMISettingsUI.validate({...body,...change}));
 assert(!IPMISettingsUI.field('test','Password','secret',true,true).includes('secret'));assert(IPMISettingsUI.field('test','Password','',true,true).includes('autocomplete="new-password"'));assert(IPMISettingsUI.field('test','Password','',true,true).includes('invariata'));
 assert(IPMISettingsUI.warning({user:'x',password_set:false}).includes('nuovamente'));
 App.cur='settings';IPMISettingsUI.idx=0;IPMISettingsUI.nodes=[];
 get('ipmi-user').value='';get('ipmi-password').value='';IPMISettingsUI.save();assert.equal(confirmation.level,'danger');
 ClusterMgr.current=1;await confirmAction();assert.equal(calls.length,0);ClusterMgr.current=0;
 let pending=deferred();api=(path,options)=>{calls.push({path,options});return pending.promise;};
 const c=IPMI.context('settings'),generation=IPMISettingsUI.generation;
 const saving=IPMISettingsUI.submit(body,c,generation);await IPMISettingsUI.submit(body,c,generation);assert.equal(calls.length,1);
 assert.equal(calls[0].path,'/clusters/0/ipmi');assert.equal(calls[0].options.timeoutMs,130000);assert.deepEqual(JSON.parse(calls[0].options.body),body);
 ClusterMgr.current=1;assert(!calls[0].options.isCurrent());pending.resolve({settings:{}});await saving;assert(!IPMISettingsUI.saving);
 for(const role of ['reader','operator']){Auth.role=role;calls=[];await IPMISettingsUI.load();assert.equal(calls.length,0);assert(get('ipmi-settings').hidden);}
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestIPMIStatusEscapingRolesAndStale(t *testing.T) {
	runAuthUI(t, ipmiSetup+authUISource(t, "// pmgr:ipmi-ui:begin", "// pmgr:ipmi-ui:end")+`
(async()=>{
 assert.equal(IPMI.reading({status:'ok',value:null,text:'Presence detected'}),'Presence detected · regolare');
 assert.equal(IPMI.reading({status:'none',value:null,text:'No Reading'}),'non leggibile');
 assert.equal(IPMI.reading({status:'ok',value:0,unit:'RPM'}),'0 RPM · regolare');
 const data={confirmed:true,identity:'ok',model:'<img onerror="x">',power:{on:false,restore_policy:'always-off'},sensors:[{kind:'fan',name:'<script>',value:null,status:'none'}],events:[{sensor:'<img>',event:'<script>'}],partial:['<identity>']};
 const html=IPMI.statusHTML(data);assert(!html.includes('<img'));assert(!html.includes('<script>'));assert(html.includes('non leggibile'));assert(html.includes('resta spento'));assert(html.includes('&lt;script&gt;'));
 for(const role of ['reader','operator','admin']){
  Auth.role=role;calls=[];api=async(path,options)=>{calls.push({path,options});return {installed:true,nodes:[{node:'<img>',confirmed:true}]};};await IPMI.load();assert.equal(calls.length,role==='reader'?0:1);assert.equal(get('ipmi-power').hidden,role==='reader');
  IPMI.states.set('0/<img>',{data});IPMI.render();assert(!get('ipmi-power').innerHTML.includes('<img>'));
  if(role!=='reader')assert.equal(get('ipmi-power').innerHTML.includes('Accendi'),role==='admin');
 }
 Auth.role='admin';const d=deferred();api=(path,options)=>{calls.push({path,options});return d.promise;};const reading=IPMI.read('n1');const before=calls.length;await IPMI.read('n1');assert.equal(calls.length,before);assert.equal(calls.at(-1).path,'/nodes/n1/ipmi?cluster=0');
 ClusterMgr.current=1;d.resolve(data);await reading;assert(!IPMI.states.has('0/n1'));
 ClusterMgr.current=0;IPMI.states.set('0/n1',{data});IPMI.lists.set(0,{installed:true,nodes:[{node:'n1',confirmed:true}]});
 IPMI.render();const rendered=get('ipmi-power').innerHTML;IPMI.render();assert.equal(get('ipmi-power').innerHTML,rendered);
 for(const identity of ['mismatch','unknown','unconfirmed']){IPMI.states.set('0/n1',{data:{...data,identity}});assert(!IPMI.eligible('n1'));}
 IPMI.states.set('0/n1',{data});await IPMI.on('n1');ClusterMgr.current=1;calls=[];await confirmAction();assert.equal(calls.length,0);
 const warnings=[{code:'quorum_lost'},{code:'ceph_at_risk'}];assert(!IPMI.canConfirm('n1','',warnings,[]));assert(!IPMI.canConfirm('n1','n1',warnings,['quorum_lost']));assert(IPMI.canConfirm('n1','n1',warnings,['quorum_lost','ceph_at_risk']));assert(IPMI.canConfirm('n1','n1',[],[]));
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestIPMIPowerReasonsAndReconfirmation(t *testing.T) {
	runAuthUI(t, ipmiSetup+authUISource(t, "// pmgr:ipmi-ui:begin", "// pmgr:ipmi-ui:end")+`
(async()=>{
 const data={confirmed:true,identity:'ok',power:{on:true}};IPMI.states.set('0/n1',{data});
 let impact={guests:[{vmid:1,type:'qemu',name:'<hostile>',ha:true}],contact:true,unknown:['ceph'],warnings:[{code:'impact_unknown',text:'Unknown <text>'}]};
 let wrap,typedChanged;document.createElement=()=>wrap={innerHTML:'',events:{},addEventListener(name,fn){this.events[name]=fn;}};get('mconfType').addEventListener=(name,fn)=>{typedChanged=fn;};
 IPMI.confirmOff('n1',impact,IPMI.context('nodes'));assert(wrap.innerHTML.includes('HA'));assert(wrap.innerHTML.includes('&lt;hostile&gt;'));assert(!wrap.innerHTML.includes('<hostile>'));assert(confirmation.lines.some(x=>x.includes('non sarà leggibile')));assert(confirmation.lines.some(x=>x.includes('ceph osd unset noout')));assert(get('mconfOk').disabled);
 get('mconfType').value='n1';typedChanged();assert(get('mconfOk').disabled);document.querySelectorAll=()=>[{value:'impact_unknown'}];wrap.events.change();assert(!get('mconfOk').disabled);get('mconfType').value='wrong';typedChanged();assert(get('mconfOk').disabled);document.querySelectorAll=()=>[];get('mconfType').value='';
 for(const reason of ['busy','already_off','already_on','identity_changed','not_confirmed','not_member','not_configured','not_installed','password_unreadable','unreachable','unknown_outcome','bmc_error']){
  assert.notEqual(IPMI.message({body:{reason}}),'Errore IPMI');
 }
 calls=[];api=async(path,options)=>{calls.push({path,options});const e=new Error('changed');e.status=409;e.body={reason:'impact_changed',impact};throw e;};
 await IPMI.send('n1','off',{confirm:'n1',ack:[]},IPMI.context('nodes'));assert.equal(calls.length,1);assert(get('mconfOk').disabled);assert.equal(calls[0].options.timeoutMs,130000);
 api=async(path,options)=>{calls.push({path,options});const e=new Error('Cluster non leggibile');e.status=409;e.body={reason:'ack_required'};throw e;};
 await IPMI.send('n1','on',{ack:[]},IPMI.context('nodes'));assert.deepEqual(confirmation.lines,['Cluster non leggibile']);assert.equal(confirmation.level,'warn');
 api=async(path,options)=>{calls.push({path,options});return {reached:false};};await confirmAction();assert.deepEqual(JSON.parse(calls.at(-1).options.body),{ack:['cluster_unreadable']});assert(toasts.at(-1).includes('stato non ancora cambiato'));
 IPMI.states.set('0/n1',{data});calls=[];api=async(path,options)=>{calls.push({path,options});const e=new Error('unknown');e.body={reason:'unknown_outcome'};throw e;};await IPMI.send('n1','off',{confirm:'n1',ack:[]},IPMI.context('nodes'));assert.equal(calls.length,1);assert(toasts.at(-1).includes('Leggi nuovamente'));
 const fail=async(props,message)=>{IPMI.states.set('0/n1',{data});api=async()=>{const e=new Error(message);Object.assign(e,props);throw e;};await IPMI.send('n1','off',{confirm:'n1',ack:[]},IPMI.context('nodes'));return toasts.at(-1);};
 // Nothing was sent: the text of the error, not "unknown outcome".
 assert.equal(await fail({},'Azione annullata: codice di autenticazione non fornito.'),'Azione annullata: codice di autenticazione non fornito.');
 assert.equal(await fail({status:403},'Codice non valido o già usato'),'Codice non valido o già usato');
 // Lost on the way, or answered by a proxy instead of the manager.
 assert((await fail({network:true},'Proxy non raggiungibile')).includes('Esito sconosciuto'));
 assert((await fail({status:504},'Gateway Timeout')).includes('Esito sconosciuto'));
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestIPMIIntegrationMarkup(t *testing.T) {
	page := authUISource(t, "<!DOCTYPE html>", "</html>")
	for _, required := range []string{`id="ipmi-settings" hidden data-min-role="admin"`, `id="ipmi-power" hidden`, "IPMI.load();Nodes.load();", "isCurrent&&!isCurrent()", "IPMISettingsUI.load();"} {
		if !strings.Contains(page, required) {
			t.Errorf("missing integration %s", required)
		}
	}
	guard := authUISource(t, "// pmgr:settings-guard:begin", "// pmgr:settings-guard:end")
	if !strings.Contains(guard, "ui:IPMISettingsUI") {
		t.Fatal("IPMI omitted from unsaved guard")
	}
}

func TestIPMIFormDraftProbeAcceptance(t *testing.T) {
	runAuthUI(t, ipmiSetup+authUISource(t, "// pmgr:ipmi-ui:begin", "// pmgr:ipmi-ui:end")+`
(async()=>{
 App.cur='settings';IPMISettingsUI.idx=0;IPMISettingsUI.nodes=['n1','n2'];
 for(const [id,value] of Object.entries({'ipmi-user':'operator','ipmi-password':'','ipmi-address-0':'192.0.2.11','ipmi-serial-0':'SERIAL-1','ipmi-user-0':'','ipmi-password-0':'','ipmi-address-1':'','ipmi-serial-1':'','ipmi-user-1':'','ipmi-password-1':''}))get(id).value=value;
 IPMISettingsUI.baseline=JSON.stringify(IPMISettingsUI.draft());assert(!IPMISettingsUI.isDirty());get('ipmi-serial-1').value='SERIAL-2';assert(IPMISettingsUI.isDirty(),'edits on a node without address still trigger guard');
 let sent;api=async(path,options)=>{sent={path,options};const e=new Error('prova fallita');e.body={reason:'probe_failed',probes:[{node:'n1',status:'unreachable',message:'<unsafe>'},{node:'n2',status:'serial_mismatch',message:'seriale diverso'}]};throw e;};
 await IPMISettingsUI.save();await new Promise(r=>setImmediate(r));
 assert(get('ipmi-probes').innerHTML.includes('&lt;unsafe&gt;'));assert(!get('ipmi-probes').innerHTML.includes('<unsafe>'));
 assert.equal((get('ipmi-probes').innerHTML.match(/type="checkbox"/g)||[]).length,1);
 document.querySelectorAll=()=>[{value:'n1'},{value:'n2'}];
 await IPMISettingsUI.save();await new Promise(r=>setImmediate(r));
 assert.deepEqual(JSON.parse(sent.options.body).accept_unreachable,['n1']);assert.equal(JSON.parse(sent.options.body).nodes.length,1);
 assert.equal(get('ipmi-password').value,'');
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestIPMIAPIPinningDuringTOTP(t *testing.T) {
	runAuthUI(t, `
const assert=require('node:assert/strict');
global.ClusterMgr={current:0};global.toast=()=>{};
let requests=[],valid=true;
global.Auth={locked:false,credentialsPending:false,epoch:1,csrf:'test',requests:new Set(),errorText:e=>e.message,promptStep:async()=>{ClusterMgr.current=1;valid=false;return '123456';}};
global.classifyApiError=(status)=>status===428?'step_up':'';
global.fetch=async(path,options)=>{requests.push({path,options});return {status:428,ok:false,json:async()=>({}),headers:new Headers()};};
`+authUISource(t, "async function api(", "// pmgr:apiretry:begin")+`
(async()=>{
 await assert.rejects(api('/nodes/n1/ipmi/on?cluster=0',{method:'POST',body:'{"ack":[]}',quiet:true,isCurrent:()=>valid}),/annullata/);
 assert.equal(requests.length,1);assert.equal(requests[0].path,'/api/nodes/n1/ipmi/on?cluster=0');
 requests=[];valid=true;ClusterMgr.current=0;Auth.promptStep=async()=> '123456';let n=0;
 fetch=async(path,options)=>{requests.push({path,body:options.body});return {status:++n===1?428:200,ok:n>1,json:async()=>({reached:true}),headers:new Headers()};};
 await api('/nodes/n1/ipmi/on?cluster=0',{method:'POST',body:'{"ack":[]}',quiet:true,isCurrent:()=>valid});
 assert.equal(requests.length,2);assert.deepEqual(requests[0],requests[1]);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestIPMIOnAllUI(t *testing.T) {
	runAuthUI(t, ipmiSetup+authUISource(t, "// pmgr:ipmi-ui:begin", "// pmgr:ipmi-ui:end")+`
(async()=>{
 const list={installed:true,nodes:[{node:'n1',confirmed:true},{node:'n2',confirmed:true},{node:'n3',confirmed:false}]};
 for(const role of ['operator','admin']){Auth.role=role;IPMI.lists.set(0,list);get('ipmi-power')._html='';get('ipmi-all')._html=undefined;IPMI.render();assert.equal(get('ipmi-all').innerHTML.includes('Accendi tutti'),role==='admin');}
 Auth.role='operator';confirmation=null;await IPMI.onAll();assert.equal(confirmation,null);Auth.role='admin';
 await IPMI.onAll();assert.equal(confirmation.level,'safe');assert(confirmation.lines.includes('n2'));assert(!confirmation.lines.includes('n3'));assert(confirmation.lines.some(x=>x.includes('Esclusi')));
 // Cluster changed after the dialog opened: nothing is sent.
 ClusterMgr.current=1;calls=[];await confirmAction();assert.equal(calls.length,0);ClusterMgr.current=0;
 api=async(path,options)=>{calls.push({path,options});if(!options.method)return [];const e=new Error('Cluster muto');e.status=409;e.body={reason:'ack_required'};throw e;};
 await IPMI.onAll();calls=[];await confirmAction();assert.equal(calls.length,1);assert.equal(calls[0].path,'/ipmi/on?cluster=0');assert.deepEqual(JSON.parse(calls[0].options.body),{nodes:['n1','n2'],ack:[]});
 assert.equal(confirmation.level,'warn');assert(confirmation.lines.includes('Cluster muto'));
 IPMI.states.set('0/n1',{data:{power:{on:false},identity:'ok'}});
 api=async(path,options)=>{calls.push({path,options});return {results:[{node:'n1',status:'on',message:''},{node:'n2',status:'identity_changed',message:''}]};};
 await confirmAction();assert.deepEqual(JSON.parse(calls.at(-1).options.body).ack,['cluster_unreadable']);
 assert(toasts.at(-1).includes('1 avviati')&&toasts.at(-1).includes('n2'));assert(!IPMI.states.has('0/n1'));assert(IPMI.states.get('0/n2').error.includes('altro server'));assert(!IPMI.pending.size);
 api=async(path,options)=>{if(!options.method)return [];const e=new Error('x');e.network=true;throw e;};await IPMI.onAll();await confirmAction();assert(toasts.at(-1).includes('Esito sconosciuto'));
 // Cluster off: known before the dialog, so one request and one TOTP code.
 api=async(path,options)=>{calls.push({path,options});if(!options.method)throw new Error('Proxy non raggiungibile');return {results:[]};};
 calls=[];await IPMI.onAll();assert.equal(confirmation.level,'warn');assert(confirmation.lines[0].includes('non risponde'));assert(!IPMI.pending.size);
 await confirmAction();const posts=calls.filter(x=>x.options.method==='POST');assert.equal(posts.length,1);assert.deepEqual(JSON.parse(posts[0].options.body).ack,['cluster_unreadable']);
 IPMI.states.set('0/n1',{data:{confirmed:true,identity:'ok',power:{on:false}}});calls=[];await IPMI.on('n1');assert.equal(confirmation.level,'warn');await confirmAction();await new Promise(r=>setImmediate(r));
 assert.deepEqual(JSON.parse(calls.filter(x=>x.options.method==='POST')[0].options.body),{ack:['cluster_unreadable']});
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestIPMIFollowsTheSelectedNode(t *testing.T) {
	runAuthUI(t, ipmiSetup+authUISource(t, "// pmgr:ipmi-ui:begin", "// pmgr:ipmi-ui:end")+`
(async()=>{
 Auth.role='admin';IPMI.lists.set(0,{installed:true,nodes:[{node:'n1',confirmed:true},{node:'n2',confirmed:true}]});
 const box=get('ipmi-power'),show=()=>{box._html='';box.innerHTML='';IPMI.render();return box.innerHTML;};
 // Proxmox answers: only the selected node, no box without a selection; "Accendi tutti" stays in the toolbar.
 Nodes.down=false;Nodes.sel=null;show();assert(box.hidden);assert(get('ipmi-all').innerHTML.includes('Accendi tutti'));
 Nodes.sel='n2';const one=show();assert(!box.hidden);assert(one.includes('IPMI.read(&quot;n2&quot;)')||one.includes('n2'));assert(!one.includes('n1'));
 Nodes.sel='n9';show();assert(box.hidden);
 // Proxmox silent: every node with a BMC.
 Nodes.down=true;Nodes.sel=null;const every=show();assert(every.includes('n1')&&every.includes('n2'));
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}
