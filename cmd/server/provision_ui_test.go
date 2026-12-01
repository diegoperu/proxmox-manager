package main

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func provisionWizardSource(t *testing.T) string {
	t.Helper()
	return settingsJS(t, "function esc(v)", "// Toast:") +
		settingsJS(t, "// pmgr:network:begin", "// pmgr:network:end") +
		settingsJS(t, "// pmgr:vmnet:begin", "// pmgr:vmnet:end") +
		settingsJS(t, "const Groups=", "\n};") +
		settingsJS(t, "const Provision=", "\n})();")
}

const provisionWizardHarness = `
const assert=require('node:assert/strict'),nodes=new Map(),toasts=[],timers=[];
function element(id=''){
 const classes=new Set(),listeners={};
 return {id,value:'',checked:false,disabled:false,hidden:false,textContent:'',innerHTML:'',children:[],style:{},attrs:{},dataset:{},options:[],
  classList:{toggle(name,on){on?classes.add(name):classes.delete(name);},contains:name=>classes.has(name)},
  setAttribute(name,value){this.attrs[name]=String(value);},removeAttribute(name){delete this.attrs[name];},
  append(...children){this.children.push(...children);},replaceChildren(...children){this.children=children;this.innerHTML='';},
  add(option){this.options.push(option);},focus(){document.activeElement=this;},contains(el){return this.children.includes(el);},
  querySelector(selector){return selector==='.pv-step-mark'?(this.mark??=element()):null;},
  closest(selector){return selector==='button'?this:null;},
  addEventListener(type,fn){(listeners[type]??=[]).push(fn);},
  dispatchEvent(event){for(const fn of listeners[event.type]||[])fn(event);return true;}
 };
}
const get=id=>{if(!nodes.has(id))nodes.set(id,element(id));return nodes.get(id);};
global.document={getElementById:get,querySelectorAll:()=>[],createElement:()=>element(),activeElement:null};
global.Option=function(text,value){return {text,value};};
global.ClusterMgr={current:0,currentLabel:()=>'<Cluster>'};
global.toast=message=>toasts.push(message);global.errBox=message=>message;
global._tc={clear(){}};
global.setTimeout=callback=>{timers.push(callback);return timers.length;};global.clearTimeout=()=>{};
global.ProvisionPackages={load(){},summary:()=>'',choice:()=>({}),saveChoice:()=>null,
 refusal:()=>null,submit:payload=>api('/provision/job',{method:'POST',body:JSON.stringify(payload)})};
let confirmation;
global.askConfirm=(options,ok)=>confirmation={options,ok};
const flush=()=>new Promise(setImmediate);
const template={vmid:9000,name:'Ubuntu 24.04',node:'n1',config:{ciuser:'tecnico',virtio0:'local:vm-9000-disk-0,size=32G'}};
const validFields={'pv-name':'mia-vm','pv-cpu':'2','pv-ram':'4','pv-disk':'50','pv-diskdev':'virtio0','pv-vmid':'0',
 'pv-group':'','pv-ip':'10.75.4.50/24','pv-gw':'10.75.4.1','pv-dns':'1.1.1.1 ::1','pv-search':'example.org',
 'pv-user':'tecnico','pv-pass':'','pv-ssh':'ssh-ed25519 AAAA test', 'pv-xuser':'','pv-xkey':'','pv-d2gb':'50','pv-d2mp':'/data'};
const snapshot=(fields={},extra={})=>({fields:{...validFields,...fields},tpl:template,node:'n1',gpu:false,dhcp:false,disk2:false,packages:'',...extra});
async function load(){
 global.api=async path=>path.includes('network-settings')?{networks:[],dns:[],search_domain:''}:[structuredClone(template)];
 Groups.fetch=async()=>{};Provision.target=()=> 'n1';
 await Provision.load();await flush();
 get('tpl-select').value='0';Provision.onSelectTemplate();
 for(const [id,value] of Object.entries(validFields))get(id).value=value;
 get('pv-start').checked=true;Provision.bind();
}
`

func TestProvisionWizardStepState(t *testing.T) {
	runSettingsJS(t, provisionWizardHarness+provisionWizardSource(t)+`
let state=Provision.stepState(snapshot());
assert.deepEqual(state.errors,[]);assert(state.steps.every(s=>s.complete));
assert.deepEqual(state.steps.map(s=>s.title),['Template','Risorse','Nodo e GPU','Rete','Accesso','Extra','Crea']);
assert.deepEqual(state.steps.map(s=>s.summary),['Ubuntu 24.04 · mia-vm','2 core · 4 GB · 50 GB','n1 · senza GPU','10.75.4.50/24','tecnico · chiave SSH','nessuno','Pronta']);
state=Provision.stepState(snapshot({'pv-xuser':'mario','pv-pass':'DO-NOT-EXPOSE'},{disk2:true,packages:'Git',gpu:true,card:{name:'A100'},dhcp:true}));
assert.equal(state.steps[2].summary,'n1 · A100');assert.equal(state.steps[3].summary,'DHCP');
assert.equal(state.steps[5].summary,'utente, disco, pacchetti');assert(!JSON.stringify(state).includes('DO-NOT-EXPOSE'));
state=Provision.stepState(snapshot({'pv-name':'','pv-ip':'','pv-gw':''},{tpl:null,node:''}));
assert.deepEqual(state.steps.map(s=>s.complete),[false,true,false,true,true,true,false]);
assert(!state.steps[0].invalid,'missing values have a separate incomplete state before submission');
// Optional values and existing defaults remain accepted, including bare IPv4 and leaving template networking unchanged.
for(const fields of [{'pv-ip':'10.75.4.50'},{'pv-ip':'','pv-gw':''},{'pv-cpu':'','pv-ram':'','pv-disk':'','pv-vmid':'','pv-diskdev':''},{'pv-user':'','pv-pass':'','pv-ssh':''}])
 assert.deepEqual(Provision.stepState(snapshot(fields)).errors,[]);
for(const [id,value,step] of [
 ['pv-name','bad!',1],['pv-name','x'.repeat(64),1],['pv-cpu','2x',2],['pv-cpu','-1',2],['pv-cpu','1025',2],
 ['pv-ram','Infinity',2],['pv-ram','0.1',2],['pv-disk','1.5',2],['pv-diskdev','virtio0;bad',2],['pv-vmid','99',2],
 ['pv-group','uno due',2],['pv-group','<img>',2],['pv-ip','10.0.0.300/24',4],['pv-ip','10.0.0.1/0',4],
 ['pv-gw','bad',4],['pv-dns','1.1.1.1 8.8.8.8 ::1 ::2',4],['pv-dns','bad',4],['pv-search','bad_domain',4],
 ['pv-user','Root!',5],['pv-pass','a\nb',5],['pv-ssh','not a key',5],['pv-ssh',Array(9).fill('ssh-ed25519 AAAA').join('\n'),5],
 ['pv-xuser','tecnico',6],['pv-xuser','Bad!',6]
]){
 state=Provision.stepState(snapshot({[id]:value}));
 assert(state.errors.some(e=>e.id===id&&e.step===step),id+' '+value);assert(state.steps[step-1].invalid);assert(!state.steps[step-1].complete);
}
for(const fields of [{'pv-d2gb':'0'},{'pv-d2mp':'/etc/ssh'},{'pv-d2mp':'/data/../etc'},{'pv-d2mp':'/data//files'}])
 assert(Provision.stepState(snapshot(fields,{disk2:true})).errors.some(e=>e.step===6));
assert(Provision.stepState(snapshot({'pv-d2mp':'/opt/data'},{disk2:false})).steps[5].complete,'disabled addons ignore stale fields');
assert(Provision.stepState(snapshot({'pv-ip':'bad','pv-gw':'bad'},{dhcp:true})).steps[3].complete,'DHCP ignores static fields');
state=Provision.stepState(snapshot({}, {packageError:'Nome del template non valido'}));
assert(state.errors.some(e=>e.step===6));assert(!state.steps[5].complete);
`)
}

func TestProvisionWizardNavigationAndValidation(t *testing.T) {
	runSettingsJS(t, provisionWizardHarness+provisionWizardSource(t)+`
(async()=>{
 await load();assert.equal(document.activeElement,null,'initial bind does not steal focus');
 const original=get('pv-name');
 for(let n=1;n<=7;n++){
  Provision.goto(n);assert.equal(document.activeElement,get('pv-heading-'+n));
  for(let i=1;i<=7;i++){assert.equal(get('pv-panel-'+i).hidden,i!==n);assert.equal(get('pv-rail-'+i).attrs['aria-current'],i===n?'step':undefined);}
  assert.equal(get('pv-step-count').textContent,'Passo '+n+' di 7');assert.equal(get('pv-next').hidden,n===7);assert.equal(get('pv-btn').hidden,n!==7);
 }
 assert.equal(get('pv-name'),original);assert.equal(original.value,'mia-vm');
 Provision.goto(0);Provision.goto('4');Provision.move(1);assert.equal(document.activeElement,get('pv-heading-7'));
 Provision.move(-1);assert.equal(document.activeElement,get('pv-heading-6'));
 for(const [key,n,expected] of [['ArrowDown',2,3],['ArrowUp',4,3],['ArrowRight',1,2],['ArrowLeft',3,2],['Home',6,1],['End',2,7]]){
  let prevented=false;Provision.railKey({key,target:get('pv-rail-'+n),preventDefault(){prevented=true;}});
  assert(prevented);assert.equal(document.activeElement,get('pv-heading-'+expected));
 }
 Provision.toggleRail();assert.equal(get('pv-step-toggle').attrs['aria-expanded'],'true');
 Provision.railKey({key:'Escape',target:get('pv-rail-7'),preventDefault(){}});
 assert.equal(get('pv-step-toggle').attrs['aria-expanded'],'false');assert.equal(document.activeElement,get('pv-step-toggle'));
 Provision.railKey({key:'ArrowDown',target:get('pv-step-toggle'),preventDefault(){}});
 assert.equal(document.activeElement,get('pv-rail-7'));Provision.goto(2);assert(!get('pv-rail').classList.contains('open'));
 // Multiple errors stay on Crea as links; no request, secret or unescaped hostile group enters the list.
 get('pv-name').value='';get('pv-group').value='<img src=x>';get('pv-search').value='bad_domain';get('pv-pass').value='PRIVATE\nPASSWORD';
 global.api=()=>assert.fail('invalid create must not make requests');await Provision.run();
 assert.equal(document.activeElement,get('pv-heading-7'));assert(!get('pv-errors').hidden);
 for(const step of [1,2,4,5])assert(get('pv-errors').innerHTML.includes('Vai al passo '+step));
 assert(!get('pv-errors').innerHTML.includes('<img'));assert(!get('pv-errors').innerHTML.includes('PRIVATE'));
 assert.equal(get('pv-rail-2').mark.textContent,'!');assert(get('pv-step-summary-2').textContent.startsWith('Da correggere'));
 for(const [id,value] of Object.entries(validFields))get(id).value=value;
 Provision.summary();assert(get('pv-errors').hidden);assert.equal(get('pv-rail-1').mark.textContent,'✓');
 assert.deepEqual(get('pv-final-summary').children.map(c=>c.textContent),get('pv-summary').children.map(c=>c.textContent));
 // New-group confirmation retains its original message and single-group payload.
 get('pv-group').value='nuovo';await Provision.run();assert(confirmation.options.title.includes('Nuovo gruppo: nuovo'));
 assert(confirmation.options.consequence.includes('refuso'));assert(!get('pv-btn').disabled);
 let payload,finishPoll;
 global.api=async(path,options)=>{
  if(options?.method==='POST'){payload=JSON.parse(options.body);return {job:'job',vmid:200};}
  assert.equal(path,'/provision/job?id=job');return new Promise(done=>finishPoll=done);
 };
 await confirmation.ok();await flush();assert.equal(payload.group,'nuovo');assert.equal(payload.group_new,true);
 assert(get('pv-btn').disabled);Provision.goto(1);assert.equal(get('pv-name').value,'mia-vm');
 finishPoll({vmid:200,name:'mia-vm',node:'n1',phase:'done',result:'ok',vm_created:true,steps:[],warnings:[]});await flush();
 assert(!get('pv-btn').disabled);assert(!get('pv-panel-1').hidden,'finishing a job does not change the active step');
 const log=get('pv-log');assert(log.children.some(c=>c.textContent.includes('pronta')));
 Provision.goto(7);assert.equal(get('pv-log'),log);assert(!get('pv-log').hidden);assert(!get('pv-panel-7').hidden);
})().catch(err=>{console.error(err);process.exitCode=1;});
`)
}

func TestProvisionGroupChips(t *testing.T) {
	runSettingsJS(t, provisionWizardHarness+provisionWizardSource(t)+`
const groups=Array.from({length:12},(_,i)=>({name:'gruppo'+String(i).padStart(2,'0'),vms:i}));
const data={groups},before=JSON.stringify(data);
let state=Groups.chipState(data,'');assert.equal(state.visible.length,8);assert.equal(state.more,4);assert(!state.create);
assert.deepEqual(state.visible.map(g=>g.count),[11,10,9,8,7,6,5,4]);assert.equal(JSON.stringify(data),before);
assert.equal(Groups.chipState(data,'',true).visible.length,12);assert.equal(Groups.chipState(data,'',true).more,0);
assert.deepEqual(Groups.chipState(data,' GRUPPO11 ').visible,[{name:'gruppo11',count:11}]);assert(!Groups.chipState(data,' GRUPPO11 ').create);
assert(Groups.chipState(data,'nuovo').create);assert.equal(Groups.chipState(data,'nuovo').visible.length,0);
assert.deepEqual(Groups.chipState({groups:[{name:'b',vms:2},{name:'a',vms:2}]},'').visible.map(g=>g.name),['a','b']);
assert.equal(Groups.chipState({groups:[{name:'a'}]},'').visible[0].count,0);
assert.equal(Groups.chipState(null,'').visible.length,0);
Groups.d=data;Groups.chips();const box=get('pv-group-chips');assert.equal(box.children.length,9);
assert.equal(box.children[8].textContent,'+4 altri');box.children[8].onclick();assert.equal(box.children.length,12);
assert.equal(document.activeElement,box.children[8]);
let inputs=0;get('pv-group').addEventListener('input',()=>{inputs++;Groups.filterChips();});
box.children[0].onclick();assert.equal(get('pv-group').value,'gruppo11');assert.equal(box.children[0].attrs['aria-pressed'],'true');
assert(box.children[0].innerHTML.startsWith('✓ '),'selection has a visible non-colour marker');
box.children[0].onclick();assert.equal(get('pv-group').value,'');assert.equal(inputs,2);assert.equal(box.children.length,9);
get('pv-group').value='GRUPPO10';Groups.syncChips();assert.equal(box.children.length,1);assert.equal(box.children[0].attrs['aria-pressed'],'true');
get('pv-group').value='nuovo';Groups.filterChips();assert.equal(box.children.length,1);assert(box.children[0].innerHTML.includes('+ Crea «nuovo»'));
assert(!get('pv-group-new').hidden);assert(get('pv-group-new').textContent.includes("Alla creazione ti chiedero' di confermarlo."));
box.children[0].onclick();assert.equal(get('pv-group').value,'nuovo');assert.equal(document.activeElement,get('pv-group'));
const hostile='<img src=x onerror="boom">&\'';
Groups.d={groups:[{name:hostile,vms:1}]};get('pv-group').value='';Groups.chips();
assert(!box.children[0].innerHTML.includes('<img'));assert(box.children[0].innerHTML.includes(esc(hostile)));
get('pv-group').value=hostile;Groups.syncChips();assert.equal(box.children.length,1);assert.equal(box.children[0].attrs['aria-pressed'],'true');
get('pv-group').value=hostile+'new';Groups.filterChips();assert(!box.children.at(-1).innerHTML.includes('<img'));assert(box.children.at(-1).innerHTML.includes(esc(hostile+'new')));
`)
}

func TestProvisionWizardServerRefusal(t *testing.T) {
	runSettingsJS(t, provisionWizardHarness+provisionWizardSource(t)+`
(async()=>{
 await load();Provision.advice=()=>{};
 global.api=async()=>{const error=new Error('VMID già in uso <nodo>');error.status=409;error.body={reason:'vmid_taken'};throw error;};
 await Provision.run();Provision.summary();
 assert(!get('pv-btn').disabled);assert(get('pv-errors').innerHTML.includes('Vai al passo 2'));
 assert(!get('pv-errors').innerHTML.includes('<nodo>'));assert.equal(get('pv-rail-2').mark.textContent,'!');
 assert.equal(get('pv-step-summary-7').textContent,'Da completare');
 get('page-provision').dispatchEvent({type:'input',target:get('pv-vmid')});
 assert(get('pv-errors').hidden);assert.equal(get('pv-rail-2').mark.textContent,'✓');
 // A validation failure after confirming a new group consumes the confirmation, as before.
 get('pv-group').value='nuovo';await Provision.run();const first=confirmation;
 get('pv-search').value='bad_domain';await first.ok();assert.equal(Provision._grpOk,false);
 get('pv-search').value='example.org';await Provision.run();assert.notEqual(confirmation,first);
})().catch(err=>{console.error(err);process.exitCode=1;});
`)
}

func TestProvisionWizardThemeContrast(t *testing.T) {
	page, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	palette := strings.Join(regexp.MustCompile(`(?s)(?::root|html\.(?:light|eva01|catppuccino|spiderman))\{.*?\}`).FindAllString(string(page), -1), "\n")
	runSettingsJS(t, `
const assert=require('node:assert/strict'),page=`+strconv.Quote(palette)+`;
const declarations=block=>Object.fromEntries([...block.matchAll(/(--[\w-]+):([^;\n}]+)/g)].map(m=>[m[1],m[2]]));
const base=declarations(page.match(/:root\{([\s\S]*?)\}/)[1]);
const rgb=text=>text.startsWith('#')?[1,3,5].map(i=>parseInt(text.slice(i,i+2),16)):text.match(/[\d.]+/g).map(Number);
const blend=(a,b)=>a.slice(0,3).map((value,i)=>value*a[3]+b[i]*(1-a[3]));
const luminance=c=>c.map(x=>x/255).map(x=>x<=0.04045?x/12.92:((x+0.055)/1.055)**2.4).reduce((sum,x,i)=>sum+x*[0.2126,0.7152,0.0722][i],0);
const contrast=(a,b)=>{const [low,high]=[luminance(a),luminance(b)].sort((a,b)=>a-b);return (high+0.05)/(low+0.05);};
for(const name of ['dark','light','eva01','catppuccino','spiderman']){
 const tokens={...base,...(name==='dark'?{}:declarations(page.match(new RegExp('html\\.'+name+'\\{([\\s\\S]*?)\\}'))[1]))};
 const bg2=rgb(tokens['--bg2']),bg3=rgb(tokens['--bg3']),selected=blend(rgb(tokens['--accent-dim']),bg2);
 const pairs=[...['--text','--text2'].flatMap(text=>[bg2,bg3,selected].map(bg=>[text,bg])),
  ['--text3',bg2],['--text3',bg3],...['--green','--warn','--red','--accent'].flatMap(text=>[bg2,bg3].map(bg=>[text,bg])),['--accent',selected]];
 for(const [text,bg] of pairs)assert(contrast(rgb(tokens[text]),bg)>=4.5,name+' '+text+' contrast '+contrast(rgb(tokens[text]),bg));
}
`)
}

func TestProvisionWizardFieldPlacement(t *testing.T) {
	page, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	fields := [][]string{
		{"tpl-select", "tpl-info", "pv-name"},
		{"pv-cpu", "pv-ram", "pv-disk", "pv-disk-hint", "pv-diskdev", "pv-vmid", "pv-group", "pv-group-chips"},
		{"pv-gpu", "pv-where"},
		{"pv-address-choice", "pv-ip", "pv-gw", "pv-dns", "pv-search", "pv-net-warning", "pv-net-hint", "pv-dhcp-note"},
		{"pv-user", "pv-pass", "pv-ssh"},
		{"pv-xuser", "pv-xkey", "pv-xhint", "pv-d2on", "pv-d2", "pv-d2gb", "pv-d2st", "pv-d2mp", "pv-d2sticky", "pv-d2hint", "pv-profile", "pv-packages-panel", "pv-picker", "pv-save-template"},
		{"pv-start", "pv-log", "pv-final-summary", "pv-errors"},
	}
	sections := strings.Split(source, `<section id="pv-panel-`)
	if len(sections) != 8 {
		t.Fatalf("expected seven wizard sections, got %d", len(sections)-1)
	}
	for i, ids := range fields {
		body := strings.SplitN(sections[i+1], "</section>", 2)[0]
		for _, id := range ids {
			attribute := `id="` + id + `"`
			if !strings.Contains(body, attribute) || strings.Count(source, attribute) != 1 {
				t.Errorf("%s must occur exactly once in step %d", id, i+1)
			}
		}
	}
	for _, obsolete := range []string{`id="pv-steps"`, `Provision.steps(`} {
		if strings.Contains(source, obsolete) {
			t.Errorf("obsolete pills remain: %s", obsolete)
		}
	}
}
