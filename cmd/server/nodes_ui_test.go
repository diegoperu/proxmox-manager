package main

import (
	"io/fs"
	"strings"
	"testing"
)

func TestNodesMergedMarkup(t *testing.T) {
	page, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	nodes := authUISource(t, `id="page-nodes"`, "<!-- ██ VMs ██ -->")
	for _, id := range []string{"ngrid", "nfsel", "ntfsel", "node-operation", "ccmd", "csinfo", "crun", "cdetail", "nsel-area", "nvtbody", "cNcpu", "cNmem"} {
		if strings.Count(nodes, `id="`+id+`"`) != 1 {
			t.Errorf("missing or duplicated nodes control %s", id)
		}
	}
	for _, obsolete := range []string{`id="page-cluster"`, `data-page="cluster"`, "const Cluster={", "Cluster.run(", "Cluster.load("} {
		if strings.Contains(source, obsolete) {
			t.Errorf("obsolete cluster page contract: %s", obsolete)
		}
	}
	for _, required := range []string{
		`data-min-role="admin" id="node-operation"`,
		`data-min-role="admin" class="btn bg2 sm" onclick="Nodes.selAll()"`,
		`data-min-role="admin" class="btn bg2 sm" onclick="Nodes.selNone()"`,
		`id="node-detail-title" aria-live="polite" aria-atomic="true"`,
		`aria-labelledby="node-detail-title"`,
		`.nodes-cols{display:grid;grid-template-columns:minmax(0,340px) minmax(0,1fr)`,
		`@media(max-width:850px){.nodes-cols{grid-template-columns:minmax(0,1fr)}}`,
		`.nodes-cols .ngrid{grid-template-columns:minmax(0,1fr)}`,
		`@media(pointer:coarse){.nc-pick,.nodes-cols .nc-n{min-width:44px;min-height:44px}}`,
		`html:not(.role-admin) [data-min-role="admin"]`,
	} {
		if !strings.Contains(source, required) {
			t.Errorf("missing merged nodes contract: %s", required)
		}
	}
}

const nodesUITestSetup = `
const assert=require('node:assert/strict');
global.Auth={role:'admin',locked:false,epoch:1};
global.ClusterMgr={current:0};global.App={cur:'nodes'};
let allowed=true;
global.AutoRefreshUI={generation:1,canApply:(page,generation,cluster)=>allowed&&page==='nodes'&&generation===AutoRefreshUI.generation&&cluster===ClusterMgr.current};
const elements=new Map();
const get=id=>{if(!elements.has(id))elements.set(id,{innerHTML:'',textContent:'',value:'',hidden:false,disabled:false,querySelectorAll:()=>[],replaceChildren(){this.innerHTML='';}});return elements.get(id);};
global.document={getElementById:get,querySelectorAll:()=>[],activeElement:null};
get('ntfsel').value='hour';get('ntfsel').selectedOptions=[{textContent:'Ultima ora'}];
global.esc=v=>String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
global.js=v=>esc(JSON.stringify(v));
global.pct=(a,b)=>b?a/b*100:0;global.fmtB=v=>String(v||0);
global.nodeState=()=>({cls:'ok',word:'Sereno'});global.meter=label=>label;
global.errBox=(message,retry)=>'<button onclick="'+esc(retry)+'">Riprova</button>'+esc(message);
global.errRow=(count,message,retry)=>errBox(message,retry);
global.IPMI={render(){}};
let vmRows=[],vmSilent=false;global.NodeVMs={setData(rows,silent){vmRows=rows;vmSilent=silent;}};
global._ch={};let charts=[];global.mkChart=(id,config)=>charts.push({id,config});
global.lib=async()=>{};global.ser=()=>({});global.CD={scales:{x:{},y:{}}};
let calls=[],confirmation=null,confirmAction=null,toasts=[];
global.toast=(message,type)=>toasts.push({message,type});
global.askConfirm=(options,action)=>{confirmation=options;confirmAction=action;};
global.api=async(path,options)=>{calls.push({path,options});return [];};
const inventory=[{node:'n10',status:'online',cpu:.2,maxmem:100,mem:30},{node:'n2',status:'offline'}];
const guests=[{node:'n2',vms:[{vmid:102,status:'running',name:'VM2'}],lxcs:[{vmid:101,status:'stopped'}]},{node:'n10',vms:[{vmid:201,status:'running'}]}];
const point=[{time:1700000000,cpu:.25,memused:25,memtotal:100}];
const apiOK=async(path,options)=>{calls.push({path,options});if(path==='/nodes')return inventory;if(path==='/vms')return guests;if(path.includes('/status'))return {status:{pveversion:'<unsafe>',cpuinfo:{model:'<model>',cpus:4},loadavg:[1,2,3],uptime:90000}};if(path.includes('/rrd?'))return point;return {};};
const defer=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return {promise,resolve,reject};};
`

func TestNodesPureAndRoleGating(t *testing.T) {
	source := authUISource(t, "// pmgr:auth-ui:begin", "// pmgr:auth-ui:end") + authUISource(t, "// pmgr:nodes-ui:begin", "// pmgr:nodes-ui:end")
	runAuthUI(t, nodesUITestSetup+source+`
(async()=>{
 for(const name of ['n2','node-1','node.example','node_1'])assert(Nodes.validNode(name));
 for(const name of ['',null,1,'.','..','../node','node/x','<script>','x'.repeat(65)])assert(!Nodes.validNode(name));
 const list=Nodes.vmList(guests,'n2');assert.deepEqual(list.map(v=>[v.vmid,v.type,v.node]),[[101,'lxc','n2'],[102,'qemu','n2']]);
 assert.deepEqual(Nodes.vmList([], 'missing'),[]);assert.equal(guests[0].vms[0].type,undefined);
 for(const role of ['reader','operator','admin']){
  Auth.role=role;Nodes.data=inventory;Nodes.checked.clear();Nodes.render();
  const html=get('ngrid').innerHTML;
  assert.equal(html.includes('type="checkbox"'),role==='admin');
  assert(html.includes('<button type="button" class="nc-n"')); // Native Enter/Space activation bubbles to the card.
  assert(html.includes('onclick="Nodes.selNode('));
  if(role==='admin'){
   assert(html.includes('data-min-role="admin" type="checkbox"'));
   assert(html.includes('aria-label="Seleziona nodo n2"'));
   assert(html.includes('onclick="event.stopPropagation()"'));
  }
  Nodes.onCheck({target:{checked:true}},'n2');assert.equal(Nodes.checked.size,role==='admin'?1:0);
  Nodes.selAll();assert.equal(Nodes.checked.size,role==='admin'?2:0);
  if(role!=='admin'){await Nodes.run();await Nodes.exec('reboot','Riavvia',['n2']);assert.equal(calls.length,0);assert.equal(confirmation,null);}
  Nodes.selNone();assert.equal(Nodes.checked.size,0);
 }
 let focused=false;const card={dataset:{node:'n2'},querySelector:selector=>{assert.equal(selector,'button');return {focus(options){assert(options.preventScroll);focused=true;}};}};
 document.activeElement={closest:()=>card,matches:()=>false};get('ngrid').querySelectorAll=()=>[card];Nodes.render();assert(focused);document.activeElement=null;get('ngrid').querySelectorAll=()=>[];
 Auth.role='admin';Nodes.renderGrid([{node:'<img onerror="x">',status:'online'}]);assert(!get('ngrid').innerHTML.includes('<img'));assert(get('ngrid').innerHTML.includes('&lt;img'));
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestNodesLoadDetailAndRefresh(t *testing.T) {
	runAuthUI(t, nodesUITestSetup+authUISource(t, "// pmgr:nodes-ui:begin", "// pmgr:nodes-ui:end")+`
global.canDo=(role,required)=>role==='admin'||role===required;
(async()=>{
 api=apiOK;await Nodes.load();assert.deepEqual(Nodes.data.map(n=>n.node),['n2','n10']);
 assert.equal(calls.length,1);assert.equal(Nodes.sel,null);
 Nodes.checked.add('n10');await Nodes.selNode('n2');
 assert.equal(get('nfsel').value,''); // Detail selection leaves the filter independent.
 assert.equal(get('node-detail-title').textContent,'Dettaglio nodo — n2');
 assert(get('cdetail').innerHTML.includes('&lt;unsafe&gt;'));assert(!get('cdetail').innerHTML.includes('<model>'));
 assert.deepEqual(vmRows.map(v=>v.vmid),[101,102]);
 assert.equal(charts.length,2);assert.equal(charts[0].config.data.datasets[0].data[0],'25.00');assert.equal(charts[1].config.data.datasets[0].data[0],'25.00');
 assert.equal(get('ncpuT').textContent,'CPU — n2 (Ultima ora)');
 get('nfsel').value='n10';await Nodes.load(true);
 assert.equal(Nodes.sel,'n2');assert.equal(get('nfsel').value,'n10');assert(Nodes.checked.has('n10'));assert(vmSilent);
 assert(get('ngrid').innerHTML.includes('data-node="n10"'));assert(!get('ngrid').innerHTML.includes('data-node="n2"'));
 const before=get('ngrid').innerHTML,detail=get('cdetail').innerHTML,rows=vmRows;
 api=async()=>{throw new Error('offline');};await Nodes.load(true);assert.equal(get('ngrid').innerHTML,before);
 await Nodes.selNode('n2',true);assert.equal(get('cdetail').innerHTML,detail);assert.equal(vmRows,rows);
 await Nodes.load();assert(get('ngrid').innerHTML.includes('Riprova'));
 await Nodes.selNode('n2');assert(get('cdetail').innerHTML.includes('Riprova'));assert(get('nvtbody').innerHTML.includes('Riprova'));assert(get('nrrd-state').innerHTML.includes('Riprova'));
 api=apiOK;get('ntfsel').value='week';get('ntfsel').selectedOptions=[{textContent:'Ultima settimana'}];await Nodes.loadRRD();assert.equal(calls.at(-1).path,'/nodes/n2/rrd?timeframe=week');
 const count=calls.length;get('ntfsel').value='constructor';await Nodes.loadRRD();assert.equal(calls.length,count);get('ntfsel').value='hour';
 api=async()=>[];await Nodes.loadRRD();assert.equal(get('nrrd-state').textContent,'Nessun dato di utilizzo disponibile.');
 allowed=false;api=apiOK;const data=Nodes.data;await Nodes.load(true);assert.equal(Nodes.data,data);allowed=true;
 Nodes.pending='n10';await Nodes.load();assert.equal(Nodes.sel,'n10');assert.equal(Nodes.pending,null);
 api=async path=>path==='/nodes'?[inventory[1]]:[];await Nodes.load(true);assert.equal(Nodes.sel,null);assert.equal(Nodes.checked.size,0);assert(get('nsel-area').hidden);
 Nodes.checked.add('n2');Nodes.clearCache();assert.equal(Nodes.checked.size,0);assert.equal(Nodes.data.length,0);assert.equal(Nodes.sel,null);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestNodesDiscardStaleResponses(t *testing.T) {
	runAuthUI(t, nodesUITestSetup+authUISource(t, "// pmgr:nodes-ui:begin", "// pmgr:nodes-ui:end")+`
global.canDo=(role,required)=>role==='admin'||role===required;
(async()=>{
 api=apiOK;await Nodes.load();
 let delayed=[];api=(path,options)=>{const d=defer();delayed.push({path,...d});return d.promise;};
 const first=Nodes.selNode('n2');const second=Nodes.selNode('n10');
 for(const r of delayed.slice(3))r.resolve(r.path.includes('/status')?{status:{pveversion:'NEW'}}:r.path==='/vms'?guests:point);
 await second;
 for(const r of delayed.slice(0,3))r.resolve(r.path.includes('/status')?{status:{pveversion:'OLD'}}:r.path==='/vms'?guests:point);
 await first;assert(get('cdetail').innerHTML.includes('NEW'));assert(!get('cdetail').innerHTML.includes('OLD'));assert.deepEqual(vmRows.map(v=>v.vmid),[201]);assert.equal(charts.length,2);
 const old=defer();api=()=>old.promise;const loading=Nodes.load();ClusterMgr.current=1;Nodes.clearCache();old.resolve(inventory);await loading;assert.equal(Nodes.data.length,0);
 ClusterMgr.current=0;api=apiOK;await Nodes.load();await Nodes.selNode('n2');
 for(const change of [()=>{ClusterMgr.current++;},()=>{Auth.epoch++;},()=>{App.cur='vms';},()=>{Auth.locked=true;}]){
  const before=get('cdetail').innerHTML;const wait=defer();api=()=>wait.promise;const stale=Nodes.selNode('n2');change();wait.resolve({status:{pveversion:'STALE'}});await stale;assert.equal(get('cdetail').innerHTML,before);
  Auth.locked=false;ClusterMgr.current=0;App.cur='nodes';
 }
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestNodesOperationContract(t *testing.T) {
	runAuthUI(t, nodesUITestSetup+authUISource(t, "// pmgr:nodes-ui:begin", "// pmgr:nodes-ui:end")+`
global.canDo=(role,required)=>role==='admin'||role===required;
(async()=>{
 api=apiOK;Nodes.data=inventory;
 for(const cmd of ['reboot','shutdown'])for(const selected of [['n2'],['n2','n10']]){
  Nodes.checked=new Set(selected);get('ccmd').value=cmd;confirmation=null;calls=[];
  await Nodes.run();assert.equal(confirmation.minRole,'admin');assert.equal(confirmation.level,'danger');
  assert.equal(confirmation.typed,selected.length===1?'n2':'2');assert(confirmation.consequence.includes('VM'));
  assert(confirmation.lines[0].endsWith(String(selected.length)));assert.equal(confirmation.items.length,selected.length);
  assert(!calls.some(c=>c.options.method==='POST'));await confirmAction();
  const writes=calls.filter(c=>c.options.method==='POST');assert.equal(writes.length,1,'one request, one TOTP code');assert.equal(writes[0].path,'/node-commands?cluster=0');
  assert.deepEqual(JSON.parse(writes[0].options.body),{command:cmd,nodes:selected});assert(writes[0].options.isCurrent());assert(!get('crun').disabled);
 }
 const count=calls.length;get('ccmd').value='constructor';await Nodes.run();assert.equal(calls.length,count);
 await Nodes.exec('constructor','Invalid',['n2']);await Nodes.exec('reboot','Riavvia',['../bad']);assert.equal(calls.length,count);
 get('ccmd').value='shutdown';api=async()=>{throw new Error('offline');};await Nodes.run();assert(confirmation.lines[0].includes('non disponibile'));
 api=apiOK;await Nodes.run();ClusterMgr.current++;calls=[];await confirmAction();assert.equal(calls.length,0);ClusterMgr.current=0;
 let delayed=defer();api=()=>delayed.promise;confirmation=null;const pending=Nodes.run();Auth.epoch++;delayed.resolve(guests);await pending;assert.equal(confirmation,null);assert(!get('crun').disabled);
 api=async(path,options)=>{calls.push({path,options});return {results:[{node:'n2',status:'refused',message:'rifiutato'},{node:'n10',status:'ok',message:''}]};};calls=[];toasts=[];
 await Nodes.exec('reboot','Riavvia',['n2','n10']);assert.equal(calls.length,1);assert(toasts.some(t=>t.message.includes('n2: rifiutato')&&t.type==='err'));assert(toasts.some(t=>t.message.includes('1 di 2')&&t.type==='err'));assert(!get('crun').disabled);
 api=async()=>{const e=new Error('Proxy non raggiungibile');e.network=true;throw e;};toasts=[];await Nodes.exec('reboot','Riavvia',['n2']);assert(toasts[0].message.includes('potrebbe essere partito'));
 api=async()=>{throw new Error('Azione annullata');};toasts=[];await Nodes.exec('reboot','Riavvia',['n2']);assert(toasts[0].message.includes('Azione annullata'));assert(!get('crun').disabled);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}
