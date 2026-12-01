package main

import (
	"encoding/json"
	"io/fs"
	"strconv"
	"strings"
	"testing"

	"proxmox-manager/internal/pkgcatalog"
)

func profilesUISource(t *testing.T) string {
	t.Helper()
	roles := settingsJS(t, "// pmgr:auth-ui:begin", "const Auth={")
	return strings.TrimSuffix(roles, "const Auth={\n") +
		settingsJS(t, "function esc(v)", "// Toast:") +
		settingsJS(t, "// pmgr:pkgpicker:begin", "// pmgr:pkgpicker:end") +
		settingsJS(t, "// pmgr:profiles:begin", "// pmgr:profiles:end") +
		settingsJS(t, "// pmgr:provision-packages:begin", "// pmgr:provision-packages:end")
}

// Small DOM fixture: retains checkbox, group, modal and form state used by these modules.
const profilesHarness = `
const assert=require('node:assert/strict'),elements=new Map();
const catalog={systems:['debian-13','ubuntu-24.04','rocky-9'],groups:[{id:'base',title:'Base'}],
 packages:[{id:'git',title:'Git',description:'Versioni',group:'base',available_on:['debian-13','ubuntu-24.04','rocky-9']},
 {id:'slurm',title:'Slurm',description:'Calcolo',group:'base',available_on:['debian-13','ubuntu-24.04']}],
 presets:[{id:'compute',title:'Calcolo',description:'Nodo di calcolo',group:'base',packages:['slurm']}]};
const saved={id:'p1234abcd',name:'Calcolo',description:'Nodo',packages:['slurm'],updated:1700000000};
const listing=()=>({templates:[structuredClone(saved)],max:32,max_packages:80});
function element(){
 const classes=new Set();
 return {value:'',checked:false,disabled:false,hidden:false,open:false,textContent:'',innerHTML:'',children:[],style:{},attrs:{},options:[],
 classList:{contains:c=>classes.has(c),add:c=>classes.add(c),remove:c=>classes.delete(c),toggle(c,on){on?classes.add(c):classes.delete(c);}},
 append(...children){this.children.push(...children);},replaceChildren(...children){this.children=children;this.innerHTML='';},
 setAttribute(k,v){this.attrs[k]=v;},removeAttribute(k){delete this.attrs[k];},add(option){this.options.push(option);},focus(){},
 querySelector:()=>null,querySelectorAll:()=>[],contains:()=>true};
}
function host(){
 const h=element(),count=element(),none=element();
 h.checks=catalog.packages.map(p=>({...element(),value:p.id,matches:s=>s==='input[type="checkbox"]'}));
 h.rows=catalog.packages.map(p=>({...element(),dataset:{package:p.id}}));
 h.groups=[{...element(),querySelector:()=>h.rows.some(row=>!row.hidden)?h.rows[0]:null}];
 h.querySelector=s=>s==='[data-count]'?count:s==='[data-no-results]'?none:null;
 h.querySelectorAll=s=>s==='input[type="checkbox"]'?h.checks:s==='[data-package]'?h.rows:s==='[data-group]'?h.groups:[];
 h.count=count;h.none=none;return h;
}
const get=id=>{if(!elements.has(id))elements.set(id,id==='pv-picker'||id==='profile-picker'?host():element());return elements.get(id);};
global.document={getElementById:get,querySelectorAll:()=>[],createElement:()=>element()};
global.Auth={role:'admin',epoch:1,locked:false,requests:new Set(),csrf:'csrf-test'};
global.App={cur:'profiles'};global.ClusterMgr={current:0};global.Provision={summary(){}};
global.Option=function(text,value){return {text,value};};
const toasts=[];global.toast=(...args)=>toasts.push(args);global.errRow=(n,message)=>'<tr><td>'+esc(message)+'</td></tr>';
global.openModal=id=>get(id).classList.add('open');global.closeModal=id=>get(id).classList.remove('open');
let confirmation;global.askConfirm=(options,ok)=>confirmation={options,ok};
const flush=()=>new Promise(setImmediate);
`

func TestPkgPickerPureHelpers(t *testing.T) {
	runSettingsJS(t, profilesHarness+profilesUISource(t)+`
assert.equal(PkgPicker.validateCatalog(catalog),catalog);assert.deepEqual(PkgPicker.validateList(listing(),catalog),[saved]);
const before=JSON.stringify(catalog);assert.deepEqual(PkgPicker.applyPreset({packages:['slurm','slurm']}),['slurm']);
assert.deepEqual(PkgPicker.filter(catalog.packages,'  cALCOLO  ').map(p=>p.id),['slurm']);
assert.equal(PkgPicker.filter(catalog.packages,'nessuno').length,0);assert.equal(PkgPicker.filter(catalog.packages,'').length,2);
assert.equal(PkgPicker.summary(catalog,['slurm','git']),'Slurm, Git');assert.equal(JSON.stringify(catalog),before);
assert.equal(PkgPicker.familyLabel(catalog.packages[0].available_on,catalog.systems),'');
assert.equal(PkgPicker.familyLabel(catalog.packages[1].available_on,catalog.systems),'solo Debian/Ubuntu');
assert.equal(PkgPicker.familyLabel(['rocky-9'],catalog.systems),'solo Rocky');
assert.equal(PkgPicker.familyLabel(['debian-13'],['debian-12','debian-13','rocky-9']),'solo Debian (alcune release)');
assert.equal(PkgPicker.familyLabel([],catalog.systems),'non disponibile');
for(const name of ['', ' ', '_abc', '<img>', 'a'.repeat(49),'abc\n'])assert.throws(()=>PkgPicker.validateTemplate({...saved,name},catalog),/Nome non valido/);
for(const name of ['A','1._ -','a'.repeat(48)])assert.doesNotThrow(()=>PkgPicker.validateTemplate({...saved,name},catalog));
for(const description of ['<','>','&',"'",'"','\n','é'.repeat(81)])assert.throws(()=>PkgPicker.validateTemplate({...saved,description},catalog),/Descrizione non valida/);
assert.doesNotThrow(()=>PkgPicker.validateTemplate({...saved,description:'é'.repeat(80)},catalog));
for(const packages of [[],['unknown'],['git','git'],['../git'],Array(81).fill('git'),null])assert.throws(()=>PkgPicker.validateTemplate({...saved,packages},catalog));
for(const bad of [null,{}, {...catalog,systems:['<os>']},{...catalog,groups:[catalog.groups[0],catalog.groups[0]]},
 {...catalog,packages:[{...catalog.packages[0],available_on:['unknown']}]},{...catalog,presets:[{...catalog.presets[0],packages:['unknown']}]},
 {...catalog,packages:[{...catalog.packages[0],group:'unknown'}]}])assert.throws(()=>PkgPicker.validateCatalog(bad));
for(const bad of [{...listing(),max:100},{...listing(),templates:[saved,saved]},{...listing(),templates:[{...saved,id:'../id'}]},
 {...listing(),templates:[{...saved,packages:['unknown']}]},{...listing(),templates:[{...saved,updated:'yesterday'}]}])assert.throws(()=>PkgPicker.validateList(bad,catalog));
`)
}

func TestPkgPickerRealCatalog(t *testing.T) {
	c, err := pkgcatalog.Get()
	if err != nil {
		t.Fatal(err)
	}
	var systems []string
	for id := range pkgcatalog.Family {
		systems = append(systems, id)
	}
	var packages []map[string]interface{}
	for _, p := range c.Packages {
		available := []string{}
		for _, id := range systems {
			if len(p.Available(id)) > 0 {
				available = append(available, id)
			}
		}
		packages = append(packages, map[string]interface{}{"id": p.ID, "title": p.Title, "description": p.Description, "group": p.Group, "available_on": available})
	}
	data, err := json.Marshal(map[string]interface{}{"groups": c.Groups, "packages": packages, "presets": c.Presets, "systems": systems})
	if err != nil {
		t.Fatal(err)
	}
	runSettingsJS(t, profilesHarness+profilesUISource(t)+`const actual=`+string(data)+`;assert.equal(PkgPicker.validateCatalog(actual),actual);`)
}

func TestPkgPickerInteractionAndEscaping(t *testing.T) {
	runSettingsJS(t, profilesHarness+profilesUISource(t)+`
const h=host(),changes=[],picker=PkgPicker.mount(h,catalog,{onChange:ids=>changes.push(ids)});
assert.deepEqual(picker.ids(),[]);assert(h.checks.every(c=>!c.checked));assert.equal(h.count.textContent,'0 pacchetti selezionati');
assert(h.innerHTML.includes('<details data-group="base">'));assert(!h.innerHTML.includes('<details open'));
assert(h.innerHTML.includes('Nodo di calcolo'));assert(h.innerHTML.includes('solo Debian/Ubuntu'));
h.checks[0].checked=true;h.onchange({target:h.checks[0]});assert.deepEqual(picker.ids(),['git']);
const button={dataset:{preset:'compute'},hasAttribute:()=>false};h.onclick({target:{closest:()=>button}});
assert.deepEqual(picker.ids(),['slurm'],'preset replaces selection');assert.equal(h.count.textContent,'1 pacchetti selezionati');
const search=value=>h.oninput({target:{matches:()=>true,value}});
search('git');assert(!h.rows[0].hidden);assert(h.rows[1].hidden);assert.deepEqual(picker.ids(),['slurm'],'search preserves hidden selection');
search('unknown');assert(h.groups[0].hidden);assert(!h.none.hidden);search('');assert(h.rows.every(r=>!r.hidden));
Auth.role='reader';h.onclick({target:{closest:()=>button}});h.checks[0].checked=true;h.onchange({target:h.checks[0]});assert.deepEqual(picker.ids(),['slurm']);
Auth.role='admin';button.hasAttribute=()=>true;h.onclick({target:{closest:()=>button}});assert.deepEqual(picker.ids(),[]);
const unsafe='<img src=x onerror="alert(1)"> & \'quoted\'';
const hostile=structuredClone(catalog);hostile.groups[0].title=unsafe;hostile.packages[0].title=unsafe;hostile.packages[0].description=unsafe;hostile.presets[0].title=unsafe;hostile.presets[0].description=unsafe;
PkgPicker.mount(h,hostile);assert(!h.innerHTML.includes('<img'));assert(h.innerHTML.includes(esc(unsafe)));
assert(!PkgPicker.packageList(hostile,['git']).includes('<img'));assert(PkgPicker.packageList(hostile,['git']).includes(esc(unsafe)));
Profiles.catalog=hostile;Profiles.templates=[{...saved,name:unsafe,description:unsafe}];Profiles.paint();
assert(!get('profiles-body').innerHTML.includes('<img'));assert(get('profiles-body').innerHTML.includes(esc(unsafe)));
`)
}

func TestProfilesCRUDAndConflicts(t *testing.T) {
	runSettingsJS(t, profilesHarness+profilesUISource(t)+`
const calls=[],replies=[];global.api=async(path,options)=>{calls.push({path,...options});assert(replies.length,'unexpected '+path);const r=replies.shift();if(r instanceof Error)throw r;return r;};
(async()=>{
 replies.push(catalog,listing());await Profiles.load();assert.equal(Profiles.templates.length,1);assert(!get('profiles-new').disabled);
 for(const role of ['reader','operator']){Auth.role=role;Profiles.newProfile();Profiles.edit(saved.id);Profiles.remove(saved.id);await Profiles.save();}
 assert.equal(calls.length,2);Auth.role='admin';Profiles.newProfile();assert(get('mprofile').classList.contains('open'));assert.deepEqual(Profiles.picker.ids(),[]);
 get('profile-name').value='New';get('profile-description').value='Description';await Profiles.save();assert.equal(calls.length,2);assert(get('profile-error').textContent.includes('1 a 80'));
 Profiles.picker.set(['git']);get('profile-name').value='<bad>';await Profiles.save();assert.equal(calls.length,2);assert(get('profile-error').textContent.includes('Nome non valido'));
 get('profile-name').value='New';get('profile-description').value='"bad"';await Profiles.save();assert.equal(calls.length,2);
 get('profile-description').value='Description';
 for(const message of ["esiste gia' un template avanzato con questo nome",'troppi template avanzati']){
  const conflict=new Error(message);conflict.status=409;replies.push(conflict);await Profiles.save();
  assert.equal(get('profile-error').textContent,message);assert(get('mprofile').classList.contains('open'));assert(!get('profile-save').disabled);assert.deepEqual(Profiles.picker.ids(),['git']);
 }
 replies.push({...saved,name:'New'},catalog,listing());await Profiles.save();assert(!get('mprofile').classList.contains('open'));
 let write=calls.find(c=>c.method==='POST');assert.equal(write.path,'/soft-templates');assert.deepEqual(JSON.parse(write.body),{name:'New',description:'Description',packages:['git']});
 Profiles.edit(saved.id);assert.deepEqual(Profiles.picker.ids(),saved.packages);assert.equal(get('profile-name').value,saved.name);
 replies.push(saved,catalog,listing());await Profiles.save();write=calls.find(c=>c.method==='PUT');assert.equal(write.path,'/soft-templates/'+saved.id);
 let n=calls.length;Profiles.remove(saved.id);assert.equal(calls.length,n);assert.equal(confirmation.options.level,'danger');assert.equal(confirmation.options.minRole,'admin');assert(confirmation.options.title.includes(saved.name));
 replies.push({ok:true},catalog,{...listing(),templates:[]});await confirmation.ok();assert.equal(calls[n].method,'DELETE');assert.equal(calls[n].path,'/soft-templates/'+saved.id);
 assert.equal(Profiles.templates.length,0);
 Profiles.templates=[saved];Profiles.remove(saved.id);n=calls.length;Auth.epoch++;await confirmation.ok();assert.equal(calls.length,n);
 Profiles.remove(saved.id);Auth.role='reader';await confirmation.ok();assert.equal(calls.length,n);
 Auth.role='admin';Profiles.remove(saved.id);Profiles.seq++;await confirmation.ok();assert.equal(calls.length,n);
 Profiles.remove(saved.id);App.cur='vms';await confirmation.ok();assert.equal(calls.length,n);
 assert.equal(replies.length,0);
 // A late list cannot overwrite a newer page or another session.
 App.cur='profiles';const pending=[];global.api=()=>new Promise(done=>pending.push(done));
 const first=Profiles.load(),second=Profiles.load();pending[2](catalog);pending[3]({...listing(),templates:[]});await second;
 pending[0](catalog);pending[1](listing());await first;assert.equal(Profiles.templates.length,0);
 const third=Profiles.load();Auth.epoch++;pending[4](catalog);pending[5](listing());await third;assert.equal(Profiles.templates.length,0);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestProvisionPackagesChoicesAndOrder(t *testing.T) {
	runSettingsJS(t, profilesHarness+profilesUISource(t)+`
const ui=ProvisionPackages,calls=[];global.api=async(path,options)=>{calls.push({path,...options});return path==='/package-catalog'?catalog:path==='/soft-templates'&&!options.method?listing():{job:'job',vmid:123};};
(async()=>{
 App.cur='provision';await ui.load();assert.equal(get('pv-profile').value,'');assert(!get('pv-packages-panel').open);assert.deepEqual(ui.picker.ids(),[]);assert.deepEqual(ui.choice(),{});
 assert(ui.saveFields('admin').includes('data-min-role="admin"'));assert(!ui.saveFields('admin').includes('checked'));assert(ui.saveFields('admin').includes('fieldset id="pv-save-fields" disabled'));
 for(const role of ['reader','operator']){assert.equal(ui.saveFields(role),'');Auth.role=role;get('pv-save-profile').checked=true;assert.equal(ui.saveChoice({packages:['git']}),null);}
 Auth.role='admin';get('pv-save-profile').checked=false;ui.picker.set(['git']);assert.deepEqual(ui.choice(),{packages:['git']});assert.equal(ui.saveChoice(ui.choice()),null);
 get('pv-profile-name').value='One-off saved';get('pv-profile-description').value='Packages';get('pv-save-profile').checked=true;
 const choice=ui.choice(),save=ui.saveChoice(choice);let savedCount=0;calls.length=0;
 const result=await ui.submit({name:'vm',...choice},save,()=>{savedCount++;assert.equal(calls.length,1);});
 assert.equal(result.job,'job');assert.equal(savedCount,1);assert.deepEqual(calls.map(c=>[c.path,c.method]),[['/soft-templates','POST'],['/provision/job?cluster=0','POST']]);
 assert.deepEqual(JSON.parse(calls[0].body),{name:'One-off saved',description:'Packages',packages:['git']});assert.deepEqual(JSON.parse(calls[1].body),{name:'vm',packages:['git']});
 get('pv-profile').value=saved.id;ui.change();assert(get('pv-packages-panel').hidden);assert.deepEqual(ui.choice(),{profile:saved.id});assert.equal(ui.saveChoice(ui.choice()),null);
 assert(get('pv-profile-summary').innerHTML.includes('Slurm'));assert(get('pv-profile-summary').innerHTML.includes('Preparazione nodi'));assert(ui.summary().includes('Slurm'));assert(ui.summary().includes(saved.name));
 calls.length=0;await ui.submit({name:'vm',...ui.choice()},null);assert.deepEqual(JSON.parse(calls[0].body),{name:'vm',profile:saved.id});
 await assert.rejects(ui.submit({profile:saved.id,packages:['git']},null),/oppure/);
 await assert.rejects(ui.submit({profile:'',packages:['git']},null),/oppure/);
 get('pv-profile').value='p00000000';assert.throws(()=>ui.choice(),/non disponibile/);get('pv-profile').value='';
 ui.picker.set([]);assert.deepEqual(ui.choice(),{});
 // Failure saving a template stops before provisioning, preserving the original error.
 let writes=0;global.api=async(path)=>{writes++;assert.equal(path,'/soft-templates');throw new Error('nome già usato');};
 await assert.rejects(ui.submit({packages:['git']},save),/nome già usato/);assert.equal(writes,1);
 // Cluster/session/role changes during save cannot trigger a later VM creation.
 for(const change of [()=>ClusterMgr.current++,()=>Auth.epoch++,()=>Auth.role='reader']){
  ClusterMgr.current=0;Auth.role='admin';let finish;writes=0;global.api=()=>{writes++;return new Promise(done=>finish=done);};
  const pending=ui.submit({packages:['git']},save);change();finish(saved);await assert.rejects(pending,/cambiat/);assert.equal(writes,1);
 }
 for(const reason of ['profile_not_synced','profile_unknown','profile_template','profile_unavailable','profile_node','profile_delivery','profile_empty','profile_invalid','busy'])assert.equal(ui.refusal({body:{reason,error:'testo del server'}}),'testo del server');
 assert.equal(ui.refusal({body:{reason:'unknown',error:'testo'}}),null);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestProfilesCSRFStepUpAndNoCluster(t *testing.T) {
	runSettingsJS(t, profilesHarness+profilesUISource(t)+settingsJS(t, "async function api(", "// Librerie incorporate")+`
global.classifyApiError=(status,body)=>status===403&&body.reason==='step_up'?'step_up':'other';
Auth.errorText=e=>e.message;let prompts=0;Auth.promptStep=async()=>{prompts++;return '123456';};
const calls=[],replies=[];global.fetch=async(url,options)=>{
 calls.push({url,...options,headers:new Headers(options.headers)});assert(replies.length);const [status,body]=replies.shift();
 return {status,ok:status<300,headers:new Headers(),json:async()=>body};
};
(async()=>{
 ClusterMgr.current=7;Profiles.catalog=catalog;Profiles.templates=[saved];Profiles.edit(saved.id);
 replies.push([403,{reason:'step_up'}],[200,saved],[200,catalog],[200,listing()]);await Profiles.save();
 assert.equal(prompts,1);assert.equal(calls[0].url,'/api/soft-templates/'+saved.id);assert.equal(calls[1].url,calls[0].url);assert.equal(calls[1].body,calls[0].body);
 assert.equal(calls[1].headers.get('X-CSRF-Token'),'csrf-test');assert.equal(calls[1].headers.get('X-TOTP-Code'),'123456');assert.equal(calls[1].method,'PUT');
 assert.deepEqual(calls.slice(2).map(c=>c.url),['/api/package-catalog','/api/soft-templates']);
 Profiles.remove(saved.id);replies.push([403,{reason:'step_up'}],[200,{ok:true}],[200,catalog],[200,{...listing(),templates:[]}]);await confirmation.ok();
 assert.equal(prompts,2);const deletion=calls.filter(c=>c.method==='DELETE');assert.equal(deletion.length,2);assert.equal(deletion[1].headers.get('X-TOTP-Code'),'123456');assert.equal(deletion[1].headers.get('X-CSRF-Token'),'csrf-test');assert.equal(deletion[1].url,deletion[0].url);
 assert.equal(replies.length,0);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestProvisionRunPackageRequests(t *testing.T) {
	for _, mode := range []string{"none", "packages", "profile", "save", "save-fails", "refused"} {
		t.Run(mode, func(t *testing.T) {
			source := profilesUISource(t) +
				settingsJS(t, "// pmgr:network:begin", "// pmgr:network:end") +
				settingsJS(t, "// pmgr:vmnet:begin", "// pmgr:vmnet:end") +
				settingsJS(t, "const Provision=", "\n})();")
			runSettingsJS(t, profilesHarness+source+`
const mode=`+strconv.Quote(mode)+`;
global.Groups={fetch:async()=>{},parse:()=>({ok:true,groups:[]}),existing:()=>new Set()};
global.errBox=message=>esc(message);ClusterMgr.currentLabel=()=> 'Test';global._tc={clear(){}};
const template={vmid:9000,node:'n1',name:'Debian',config:{}};
const calls=[];let polls=0;Provision.target=()=> 'n1';Provision.pollJob=()=>polls++;Provision.advice=()=>{};
global.api=async(path,options={})=>{
 if(!options.method)return path==='/package-catalog'?catalog:path==='/soft-templates'?listing():path.includes('network-settings')?{}:[template];
 calls.push({path,...options});
 if(path==='/soft-templates'&&mode==='save-fails')throw new Error('impossibile salvare il template avanzato');
 if(path.startsWith('/provision/job')&&mode==='refused'){const e=new Error('fallback');e.body={reason:'profile_delivery',error:'Consegna snippet non riuscita <nodo>'};throw e;}
 return path==='/soft-templates'?saved:{job:'job',vmid:101};
};
(async()=>{
 App.cur='provision';await Provision.load();await flush();
 get('tpl-select').value='0';get('pv-name').value='vm-new';get('pv-cpu').value='2';get('pv-ram').value='4';get('pv-start').checked=true;
 if(mode==='profile'){get('pv-profile').value=saved.id;ProvisionPackages.change();}
 else if(mode!=='none')ProvisionPackages.picker.set(['git']);
 if(mode==='save'||mode==='save-fails'){
  get('pv-save-profile').checked=true;get('pv-profile-name').value='Saved';get('pv-profile-description').value='Packages';
 }
 Provision.summary();const summary=get('pv-summary').children.map(c=>c.textContent).join('\n');
 if(mode!=='none')assert(summary.includes(mode==='profile'?'Slurm':'Git'));
 await Provision.run();
 if(mode==='save-fails'){
  assert.equal(calls.length,1);assert.equal(calls[0].path,'/soft-templates');assert.equal(polls,0);
  assert(get('pv-log').children.some(c=>c.textContent.includes('impossibile salvare')));assert(!get('pv-btn').disabled);return;
 }
 assert.equal(calls.length,mode==='save'?2:1);const request=calls.at(-1),body=JSON.parse(request.body);
 assert.equal(request.path,'/provision/job?cluster=0');assert.equal(body.name,'vm-new');
 assert(!(Object.hasOwn(body,'profile')&&Object.hasOwn(body,'packages')));
 if(mode==='profile'){assert.equal(body.profile,saved.id);assert(!Object.hasOwn(body,'packages'));}
 else if(mode==='none'){assert(!Object.hasOwn(body,'profile'));assert(!Object.hasOwn(body,'packages'));}
 else assert.deepEqual(body.packages,['git']);
 if(mode==='save'){
  assert.equal(calls[0].path,'/soft-templates');assert.equal(JSON.parse(calls[0].body).name,'Saved');
  assert(get('pv-log').children.some(c=>c.textContent.includes('Template avanzato salvato')));
  assert(get('pv-packages-status').textContent.includes('Sincronizza'));assert(!get('pv-save-profile').checked);
 }
 if(mode==='refused'){
  assert.equal(polls,0);assert(get('pv-log').children.some(c=>c.textContent==='✗ Consegna snippet non riuscita <nodo>'));
  assert(!get('pv-log').innerHTML.includes('<nodo>'));assert(!get('pv-btn').disabled);
 }else assert.equal(polls,1);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
		})
	}
}

func TestProfilesMarkupAndRouting(t *testing.T) {
	page, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, fragment := range []string{`data-page="profiles"`, `id="page-profiles"`, `id="pv-profile"`, `<option value="">Nessuno</option>`, `id="pv-packages-panel"`, `if(p==='profiles')  Profiles.load();`, `profiles:'Template avanzati'`, `profiles:'template avanzati profili pacchetti catalogo preset software'`, `ProvisionPackages.choice()`, `ProvisionPackages.saveChoice(payload)`, `ProvisionPackages.submit(payload,saveTemplate`, `ProvisionPackages.refusal(e)`, `const packagesSummary=ProvisionPackages.summary()`} {
		if !strings.Contains(source, fragment) {
			t.Errorf("missing integration: %s", fragment)
		}
	}
	if strings.Index(source, `id="pv-profile"`) >= strings.Index(source, `id="pv-btn"`) {
		t.Fatal("package section must precede the create button")
	}
	if strings.Contains(source, `<details id="pv-packages-panel" open`) {
		t.Fatal("package panel must start collapsed")
	}
	runSettingsJS(t, profilesHarness+profilesUISource(t)+`
global.window={addEventListener(){}};global.Ceph={isAvail:()=>true};global.Gpu={isAvail:()=>true};ClusterMgr.clusters=[];
`+settingsJS(t, "const PMETA=", "// pmgr:autorefresh:begin")+settingsJS(t, "const Palette={", "// DASHBOARD")+`
assert.deepEqual(Route.parse('#/profiles'),{page:'profiles'});assert.equal(Route.parse('#/profiles/unknown'),null);
for(const role of ['reader','operator','admin']){
 Auth.role=role;assert(RoleUI.canPage('profiles'));assert.equal(PMETA.profiles,'Template avanzati');
 const entry=Palette.base().find(p=>p.label==='Template avanzati');assert(entry);assert(entry.kw.includes('pacchetti'));assert.equal(entry.minRole,'reader');
 let page;App.nav=p=>page=p;entry.run();assert.equal(page,'profiles');
}
`)
}
