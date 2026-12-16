package main

import (
	"io/fs"
	"strings"
	"testing"
)

func homeHelpersSource(t *testing.T) string {
	t.Helper()
	return settingsJS(t, "// pmgr:home-helpers:begin", "// pmgr:home-helpers:end") +
		settingsJS(t, "// pmgr:sparkline:begin", "// pmgr:sparkline:end")
}

const homeFixture = `
const report=()=>({level:'ok',clusters:[0,1,2].map(index=>({index,label:'Cluster '+index,reachable:true,last_ok:1700000000,level:'ok',
 nodes_online:2,nodes_total:2,nodes:[{name:'n1',state:'ok'},{name:'n2',state:'ok'}],down:[],hot:[],vms_running:3,vms_total:5,ram_assigned_pct:42.5,failed_tasks:0,
 ceph:null,gpu:null,partial:[]}))});
`

func TestHomePureHelpers(t *testing.T) {
	runSettingsJS(t, homeHelpersSource(t)+homeFixture+`
const assert=require('node:assert/strict'),h=HomeHelpers;const esc=s=>String(s).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const a=report().clusters[0],cases=[
 {...a,label:'Cluster 10',level:'warn'}, {...a,label:'Cluster 10',level:'bad'},
 {...a,label:'Cluster 10',level:'ok'}, {...a,label:'Cluster 2',level:'bad'},
 {...a,label:'Cluster 2',level:'warn'}, {...a,label:'Cluster 2',level:'ok'},
 {...a,label:'Cluster 1',reachable:false,level:'ok'}
];
const before=structuredClone(cases),sorted=h.sorted(cases);
assert.deepEqual(cases,before,'sorting must not mutate the response');
assert.deepEqual(sorted.map(c=>[c.label,h.level(c)]),[
 ['Cluster 1','bad'],['Cluster 2','bad'],['Cluster 10','bad'],
 ['Cluster 2','warn'],['Cluster 10','warn'],['Cluster 2','ok'],['Cluster 10','ok']]);
assert.deepEqual(h.general([a,a]),{level:'ok',text:'Sereno · 2 cluster'});
assert.deepEqual(h.general([a,{...a,level:'warn'}]),{level:'warn',text:'Quasi sereno · 1 cluster richiede attenzione'});
assert.deepEqual(h.general([{...a,level:'warn'},{...a,level:'bad'},a]),{level:'bad',text:'Attenzione · 2 cluster richiedono attenzione'});
assert.deepEqual(h.general([{...a,reachable:false},a]),{level:'bad',text:'Attenzione · 1 cluster richiede attenzione'});
assert.equal(h.reasons(a),'Nessuna anomalia rilevata');
assert.equal(h.reasons({...a,reachable:false,last_ok:0}),'non raggiungibile · mai letto');
assert.equal(h.reasons({...a,reachable:false}), 'non raggiungibile · ultimo dato '+new Date(a.last_ok*1000).toLocaleTimeString('it-IT',{hour:'2-digit',minute:'2-digit'}));
assert.equal(h.reasons({...a,down:['node-1']}),'node-1 non risponde');
assert.equal(h.reasons({...a,down:['node-1','node-2']}),'node-1, node-2 non rispondono');
assert.equal(h.reasons({...a,hot:[{node:'node-1',what:'ram',pct:91},{node:'node-2',what:'cpu',pct:85.5}],failed_tasks:2,
 ceph:{level:'bad',health:'HEALTH_ERR',capacity_pct:97},gpu:{total:3,assigned:2,problems:1}}),
 'node-1: RAM al 91% · node-2: CPU al 85.5% · 2 task falliti nelle ultime 24 h · Ceph in errore · capacità al 97% · 1 GPU da correggere');
assert.equal(h.reasons({...a,failed_tasks:1}),'1 task fallito nelle ultime 24 h');
for(const [health,words] of [['HEALTH_WARN','con avvisi'],['HEALTH_OK','operativo'],['UNKNOWN','con stato sconosciuto']])
 assert.equal(h.reasons({...a,ceph:{level:'warn',health,capacity_pct:88}}),'Ceph '+words+' · capacità al 88%');
assert.equal(h.partial([]),'');
assert.equal(h.partial(['tasks','gpu','ceph']),'alcuni dati non disponibili (task, GPU, Ceph)');
assert.deepEqual(h.headline(a),{first:'Nessuna anomalia rilevata',more:0});
assert.deepEqual(h.headline({...a,hot:[{node:'n1',what:'ram',pct:91}],failed_tasks:2,gpu:{total:3,assigned:2,problems:1}}),{first:'n1: RAM al 91%',more:2});
assert.deepEqual(h.nodeSummary({...a,nodes_online:1,nodes:[{name:'n1',state:'hot'},{name:'n2',state:'down'}]}),{text:'1 su 2 nodi in linea',extra:'1 con carico alto'});
assert.deepEqual(h.nodeSummary({...a,nodes_online:1,nodes:[{name:'n1',state:'ok'},{name:'n2',state:'down'}]}),{text:'1 su 2 nodi in linea',extra:'1 non risponde'});
assert.equal((h.nodeBar({...a,reachable:false}).match(/<i /g)||[]).length,3);
assert(h.nodeBar({...a,nodes:[{name:'<b>',state:'hot'}]}).includes('&lt;b&gt;'));
assert(h.nodeBar({...a,nodes:[{name:'n1',state:'ok'}]}).indexOf('title')<0,'a green segment has no hover');
assert(h.nodeBar({...a,nodes:[{name:'n1',state:'hot'}],hot:[{node:'n1',what:'ram',pct:92},{node:'n1',what:'cpu',pct:88.5}]}).includes('title="n1: RAM al 92%, CPU al 88.5%"'));
assert(h.nodeBar({...a,nodes:[{name:'n1',state:'hot'}]}).includes('title="n1: carico alto"'));
assert(h.nodeBar({...a,nodes:[{name:'n2',state:'down'}]}).includes('title="n2 non risponde"'));
assert(h.nodeBar({...a,reachable:false}).indexOf('title')<0);
assert(!h.nodeBar({...a,nodes:[{name:'n1',state:'ok'}]}).includes('class="ok"'));
assert.equal(Sparkline.points([20,40,30]),'0.0,24.0 100.0,2.0 200.0,13.0');
assert.equal(Sparkline.points([42,42]),'0.0,24.0 200.0,24.0');
assert.equal(Sparkline.points([100,0]),'0.0,2.0 200.0,24.0');
for(const bad of [null,undefined,{},[],[42],[NaN,0],[0,Infinity],[0,'42'],Array(4097).fill(1)])assert.equal(Sparkline.points(bad),'');
`)
}

const homeDOM = `
const assert=require('node:assert/strict'),controls=new Map();
global.esc=v=>String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
function element(tag='div'){
 return {tag,children:[],attrs:{},events:{},_html:'',textContent:'',hidden:false,
  set id(value){this._id=value;controls.set(value,this);},get id(){return this._id;},
  set innerHTML(value){this._html=value;for(const child of this.children)controls.delete(child.id);this.children=[];},get innerHTML(){return this._html;},
  setAttribute(k,v){this.attrs[k]=String(v);},addEventListener(k,fn){this.events[k]=fn;},
  insertBefore(child,before){
   if(child.parentElement)child.parentElement.children=child.parentElement.children.filter(c=>c!==child);
   const i=this.children.indexOf(before);this.children.splice(i<0?this.children.length:i,0,child);child.parentElement=this;
  },
  remove(){if(this.parentElement)this.parentElement.children=this.parentElement.children.filter(c=>c!==this);controls.delete(this.id);},
  focus(){document.activeElement=this;}
 };
}
const host=element(),condition=element();controls.set('home-cards',host);controls.set('home-cond',condition);
global.document={activeElement:null,getElementById:id=>controls.get(id)||null,createElement:element};
global.Auth={locked:false,epoch:1};global.App={cur:'home'};
global.ClusterMgr={current:0,clusters:[0,1,2].map(idx=>({idx})),switchTo(...args){this.switched=args;}};
global.AutoRefreshUI={generation:1,canApply:(p,g,c)=>p===App.cur&&g===AutoRefreshUI.generation&&c===ClusterMgr.current};
global.ArchUI={paint(){}};
global.Dashboard={ICONS:{ok:'<circle/>',warn:'<path/>',bad:'<path/>'},spark(points){const d=Sparkline.points(points);return d?'<svg><polyline points="'+d+'"/></svg>':'';}};
global.errBox=(message,retry)=>{assert.equal(retry,'Home.load()');return '<button>Riprova</button>'+esc(message);};
`

func homeUISource(t *testing.T) string {
	t.Helper()
	return homeHelpersSource(t) + settingsJS(t, "// pmgr:home-ui:begin", "// pmgr:home-ui:end")
}

func TestHomeResponseValidation(t *testing.T) {
	runSettingsJS(t, homeUISource(t)+homeDOM+homeFixture+`
const good=report();assert.equal(Home.validate(good),good);
for(const bad of [null,{},[],{...good,level:'constructor'},{...good,clusters:[]},
 {...good,clusters:[good.clusters[0],good.clusters[0],good.clusters[2]]}])assert.throws(()=>Home.validate(bad),/non valida/);
for(const patch of [
 {index:-1},{index:3},{index:'0'},{label:{}},{label:'x'.repeat(1025)}, {reachable:1},{level:'__proto__'},
 {last_ok:-1},{last_ok:8640000000001},{nodes_online:3},{nodes_total:NaN},{vms_running:6},{failed_tasks:-1},
 {ram_assigned_pct:Infinity},{down:null},{down:[{}]}, {hot:[{node:'n',what:'disk',pct:99}]},
 {hot:[{node:'n',what:'ram',pct:'99'}]}, {nodes:[{name:'n',state:'weird'}]},{nodes:[{name:5,state:'ok'}]},{nodes:Array(65).fill({name:'n',state:'ok'})},{nodes:null},{partial:['spark']},
 {partial:['unknown']},{partial:['tasks','tasks','tasks','tasks','tasks']},
 {ceph:{}},{ceph:{level:'bad',health:{},capacity_pct:1}}, {gpu:{total:2,assigned:3,problems:0}},
 {gpu:{total:2,assigned:1,problems:-1}}
]){const d=report();Object.assign(d.clusters[0],patch);assert.throws(()=>Home.validate(d),/non valida/,JSON.stringify(patch));}
const assigned=report();assigned.clusters[0].ram_assigned_pct=150;assert.equal(Home.validate(assigned),assigned);
`)
}

func TestHomeLoadsAndDiscardsStaleResponses(t *testing.T) {
	runSettingsJS(t, homeUISource(t)+homeDOM+homeFixture+`
const pending=[],paints=[];global.api=(path,options)=>new Promise((resolve,reject)=>{
 assert.equal(path,'/overview');assert.equal(options.quiet,true);assert.equal(options.timeoutMs,15000);pending.push({resolve,reject});
});
Home.paint=d=>{paints.push(d);host.innerHTML='last good report';};
(async()=>{
 const first=Home.load(),second=Home.load();assert.equal(pending.length,2);assert.equal(host.attrs['aria-busy'],'true');assert(host.innerHTML.includes('Lettura'));
 pending[1].resolve(report());await second;assert.equal(paints.length,1);assert.equal(host.attrs['aria-busy'],'false');
 pending[0].resolve(report());await first;assert.equal(paints.length,1);
 const silent=Home.load(true);assert.equal(host.innerHTML,'last good report');pending.at(-1).reject(new Error('offline'));await silent;assert.equal(host.innerHTML,'last good report');
 const failed=Home.load();pending.at(-1).reject(new Error('<unsafe error>'));await failed;
 assert(host.innerHTML.includes('Riprova'));assert(host.innerHTML.includes('&lt;unsafe error&gt;'));assert(!host.innerHTML.includes('<unsafe error>'));
 for(const change of [()=>Home.leave(),()=>App.cur='nodes',()=>Auth.epoch++,()=>Auth.locked=true]){
  App.cur='home';Auth.locked=false;const old=Home.load();change();pending.at(-1).resolve(report());await old;assert.equal(paints.length,1);
 }
 App.cur='home';Auth.locked=false;
 for(const change of [()=>AutoRefreshUI.generation++,()=>ClusterMgr.current++]){
  const old=Home.load(true);change();pending.at(-1).resolve(report());await old;assert.equal(paints.length,1);
 }
 const old=Home.load(),newer=Home.load();pending.at(-1).resolve(report());await newer;
 pending.at(-2).reject(new Error('old error'));await old;assert.equal(paints.length,2);assert.equal(host.innerHTML,'last good report');
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestHomeCardsAreSafeAndAccessible(t *testing.T) {
	runSettingsJS(t, homeUISource(t)+homeDOM+homeFixture+`
const unsafe='<img src=x onerror="alert(1)"> & \'quoted\'',d=report();
Object.assign(d.clusters[0],{label:unsafe,level:'warn',hot:[{node:unsafe,what:'ram',pct:91}],gpu:{total:3,assigned:2,problems:1},partial:['tasks','ceph']});
Object.assign(d.clusters[1],{reachable:false,last_ok:0});
Object.assign(d.clusters[2],{nodes:[{name:'n1',state:'ok'},{name:'n2',state:'down'}],nodes_online:1});
Home.paint(d);
assert(condition.innerHTML.includes('Attenzione · 2 cluster richiedono attenzione'));
assert.deepEqual(host.children.map(c=>c.id),['home-cluster-1','home-cluster-0','home-cluster-2']);
const [offline,warn,ok]=host.children;
for(const button of host.children){assert.equal(button.tag,'button');assert.equal(button.type,'button');assert(button.attrs['aria-label'].includes('Apri la panoramica'));assert(!button.innerHTML.includes('data-min-role'));}
assert(warn.innerHTML.includes(esc(unsafe)));assert(!warn.innerHTML.includes('<img'));assert(warn.innerHTML.includes('RAM al 91%'));
assert(warn.attrs['aria-label'].includes(unsafe));assert(warn.attrs['aria-label'].includes('Quasi sereno'));
assert(warn.innerHTML.includes('2 su 2 nodi in linea'));assert(warn.innerHTML.includes('<b>3 / 5</b>'));
assert(warn.innerHTML.includes('<b>42.5%</b>'));assert(warn.innerHTML.includes('<b>2 / 3</b>'));
assert(warn.innerHTML.includes('home-band warn'));assert(warn.innerHTML.includes('home-bar'));
assert(warn.innerHTML.includes('alcuni dati non disponibili (task, Ceph)'));
assert(offline.innerHTML.includes('non raggiungibile · mai letto'));assert(offline.attrs['aria-label'].includes('Attenzione'));
assert(offline.innerHTML.includes('home-band bad'));assert(offline.innerHTML.includes('nodi non leggibili'));assert(!offline.innerHTML.includes('<b>3 / 5</b>'));
assert(ok.innerHTML.includes('<b>nessuna</b>'));assert(ok.innerHTML.includes('1 non risponde'));assert(ok.innerHTML.includes('<i class="down"'));
warn.events.click();assert.deepEqual(ClusterMgr.switched,[0,true]);
ClusterMgr.switched=null;Auth.locked=true;warn.events.click();assert.equal(ClusterMgr.switched,null);Auth.locked=false;
warn.focus();d.clusters[0].level='bad';d.clusters[1].reachable=true;Home.paint(d);
assert.equal(host.children[0],warn,'refresh keeps the existing button');assert.equal(document.activeElement,warn);
const fewer={...d,clusters:d.clusters.slice(0,2)};Home.paint(fewer);assert.equal(host.children.length,2);
`)
}

func TestHomeAPIHasNoClusterQuery(t *testing.T) {
	runSettingsJS(t, settingsJS(t, "async function api(", "// Librerie incorporate")+`
const assert=require('node:assert/strict');
global.Auth={locked:false,credentialsPending:false,epoch:1,requests:new Set()};
global.ClusterMgr={current:7};global.classifyApiError=()=>'';
global.fetch=async url=>{assert.equal(url,'/api/overview');return {status:200,ok:true,json:async()=>({level:'ok',clusters:[]})};};
(async()=>{assert.equal((await api('/overview',{quiet:true})).level,'ok');})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestHomeRoutingPaletteAndRoles(t *testing.T) {
	source := authUISource(t, "// pmgr:auth-ui:begin", "const Auth={") +
		settingsJS(t, "const PMETA=", "// pmgr:autorefresh:begin") +
		settingsJS(t, "const App={", "\n};") + settingsJS(t, "const Palette={", "// DASHBOARD")
	runSettingsJS(t, `
const assert=require('node:assert/strict');
global.Auth={role:'reader',locked:false};global._IS_CONSOLE=false;global.window={addEventListener(){}};
global.location={hash:''};global.history={replaceState(a,b,h){location.hash=h;},pushState(a,b,h){location.hash=h;}};
global.SettingsGuard={dirtyForm:()=>null};global.Settings={tab:'general',hash:()=>"#/settings"};
global.Ceph={stop(){},isAvail:()=>true};global.Gpu={isAvail:()=>true};global.ClusterMgr={current:0,clusters:[]};
global.AutoRefreshUI={reset(){}};global.Home={leaves:0,leave(){this.leaves++;}};
global.document={getElementById:()=>({textContent:'',classList:{contains:()=>false},setAttribute(){}}),querySelectorAll:()=>[]};
`+source+`
App.refresh=()=>{};
assert.deepEqual(Route.parse('#/home'),{page:'home'});
for(const bad of ['#/home/','#/home?cluster=1','#/HOME','#/%68ome','#/home<script>'])assert.equal(Route.parse(bad),null);
for(const role of ['reader','operator','admin'])for(const count of [1,3]){
 Auth.role=role;ClusterMgr.clusters=Array.from({length:count},(_,idx)=>({idx,label:'Cluster '+idx}));
 for(const hash of ['', '#/unknown', '#/home']){location.hash=hash;Route.apply();assert.equal(App.cur,count>1?'home':'dashboard');assert.equal(location.hash,'#/'+App.cur);}
 App.nav('home');assert.equal(App.cur,count>1?'home':'dashboard');
 const pages=Palette.base().filter(i=>i.group==='Pagine');assert.equal(pages.some(i=>i.label==='Tutti i cluster'),count>1);
 if(count>1){assert.equal(pages[0].label,'Tutti i cluster');pages[0].run();assert.equal(App.cur,'home');}
 location.hash='#/dashboard';Route.apply();assert.equal(App.cur,'dashboard','an explicit dashboard route is preserved');
}
assert(Home.leaves>0);
`)
}

func TestHomeAutomaticRefreshUsesCommonGuards(t *testing.T) {
	source := settingsJS(t, "// pmgr:autorefresh:begin", "// pmgr:autorefresh:end") +
		settingsJS(t, "const AutoRefreshUI={", "\n};")
	runSettingsJS(t, source+`
const assert=require('node:assert/strict');
const base={page:'home',hidden:false,modalOpen:false,busy:false,typing:false,blocked:false,unsaved:false,now:200000,busySince:100000};
assert(AutoRefresh.shouldRun(base));
for(const field of ['hidden','modalOpen','typing','blocked','unsaved','busy'])assert(!AutoRefresh.shouldRun({...base,[field]:true}),field);
assert(AutoRefresh.shouldRun({...base,busy:true,busySince:80000}));
global.Auth={locked:false};global.App={cur:'home'};global.ClusterMgr={current:0};let loads=0,marks=0;
global.Home={async load(silent){assert.equal(silent,true);loads++;}};
global.setTimeout=()=>1;global.clearTimeout=()=>{};
AutoRefreshUI.state=()=>base;AutoRefreshUI.canApply=()=>true;AutoRefreshUI.mark=()=>marks++;
(async()=>{
 AutoRefreshUI.started=true;await AutoRefreshUI.tick();assert.equal(loads,1);assert.equal(marks,1);assert(!AutoRefreshUI.busy);
 base.hidden=true;await AutoRefreshUI.tick();assert.equal(loads,1);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestHomeClusterNavigationAndVisibility(t *testing.T) {
	runSettingsJS(t, settingsJS(t, "const ClusterMgr={", "\n};")+`
const assert=require('node:assert/strict'),calls=[],controls=new Map();
global.esc=v=>String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const get=id=>{if(!controls.has(id))controls.set(id,{style:{},value:'',innerHTML:'',hidden:true});return controls.get(id);};
global.document={getElementById:get};
global.ArchUI={of:()=>'',shouldShow:()=>false,optionText:v=>v,paint(){calls.push('arch');}};
global.IPMI={seq:0,invalidate(){},load(){}};
global.SettingsGuard={guardLeave:()=>false};global.Provision={resetNetwork(){calls.push('network');}};
global.VMs={clearCache(){calls.push('vms');}};global.Nodes={clearCache(){calls.push('nodes');}};global.Batch={clearCache(){calls.push('batch');}};
global.AutoRefreshUI={reset(){calls.push('reset');}};
global.App={nav(page){calls.push('nav:'+page);},refresh(){calls.push('refresh');}};
let clusters=[{idx:0,label:'First',default:true},{idx:1,label:'Second'}];global.api=async()=>clusters;
(async()=>{
 await ClusterMgr.load();assert(!get('home-nav').hidden);assert.equal(get('cluster-select').style.display,'');
 calls.length=0;ClusterMgr.switchTo(1,true);assert.equal(ClusterMgr.current,1);assert.equal(get('cluster-select').value,1);
 assert.deepEqual(calls,['arch','network','vms','nodes','batch','nav:dashboard','reset']);
 calls.length=0;ClusterMgr.switchTo(1,true);assert.deepEqual(calls,['nav:dashboard'],'the selected card also opens its dashboard');
 calls.length=0;ClusterMgr.switchTo(0);assert(calls.includes('refresh'),'selector retains current-page behavior');
 calls.length=0;for(const invalid of [-1,3,'invalid'])ClusterMgr.switchTo(invalid,true);assert.deepEqual(calls,[]);
 clusters=clusters.slice(0,1);await ClusterMgr.load();assert(get('home-nav').hidden);assert.equal(get('cluster-select').style.display,'none');
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
	runSettingsJS(t, settingsJS(t, "const App={", "\n};")+`
const assert=require('node:assert/strict');let loads=0,marks=0;
global.Auth={locked:false};global.AutoRefreshUI={mark(){marks++;}};global.Home={load(){loads++;}};
App.cur='home';App.crumb=()=>{};App.refresh();assert.equal(loads,1);assert.equal(marks,1);
`)
}

func TestHomeArchitectureChipsFollowArchUIRules(t *testing.T) {
	runSettingsJS(t, archUISource(t)+archUIDOM+`
(async()=>{
 const first=ArchUI.load();pending.at(-1).resolve(report());await first;
 assert(!get('home-arch-0').hidden);assert.equal(get('home-arch-0').textContent,'x86-64');
 assert(!get('home-arch-3').hidden);assert.equal(get('home-arch-3').textContent,'ARM64');assert(get('home-arch-7').hidden);
 const same=ArchUI.load();pending.at(-1).resolve(report('amd64','amd64'));await same;
 assert(get('home-arch-0').hidden);assert(get('home-arch-3').hidden);
 ArchUI.by.set(0,'mixed');ArchUI.paint();assert(!get('home-arch-0').hidden);assert.equal(get('home-arch-0').textContent,'misto');
 assert(get('home-arch-0').classList.contains('warn'));
 ArchUI.clear();for(const id of [0,3,7])assert(get('home-arch-'+id).hidden);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestHomeMarkupAndDashboardSparkReuse(t *testing.T) {
	page, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, marker := range []string{"home-nav", "page-home", "home-cond", "home-cards"} {
		if strings.Count(source, `id="`+marker+`"`) != 1 {
			t.Errorf("missing or duplicated %s", marker)
		}
	}
	if !strings.Contains(source, `<button type="button" class="ni" id="home-nav" data-page="home" hidden>`) {
		t.Error("home navigation must start hidden and have no role restriction")
	}
	if strings.Index(source, `data-page="home"`) > strings.Index(source, `data-page="dashboard"`) {
		t.Error("home must be the first navigation item")
	}
	if !strings.Contains(source, `document.getElementById('home-nav').hidden=this.clusters.length<=1`) {
		t.Error("home visibility must follow configured cluster count")
	}
	runSettingsJS(t, homeHelpersSource(t)+settingsJS(t, "const Dashboard={", "\n};")+`
const assert=require('node:assert/strict');
assert.equal(Dashboard.spark([]),'');assert.equal(Dashboard.spark([1]),'');
const svg=Dashboard.spark([20,40,30]);assert(svg.includes('points="'+Sparkline.points([20,40,30])+'"'));
assert(svg.includes('aria-hidden="true"'));assert(svg.includes('viewBox="0 0 200 28"'));
`)
}
