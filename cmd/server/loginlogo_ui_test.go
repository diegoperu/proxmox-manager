package main

import (
	"io/fs"
	"strings"
	"testing"
)

func loginLogoUISource(t *testing.T) string {
	t.Helper()
	return settingsJS(t, "// pmgr:auth-ui:begin", "// pmgr:auth-ui:end") +
		settingsJS(t, "function esc(v)", "// Toast:") +
		settingsJS(t, "// pmgr:login-brand:begin", "// pmgr:login-brand:end") +
		settingsJS(t, "// pmgr:login-logo:begin", "// pmgr:login-logo:end")
}

const loginLogoHarness = `
const assert=require('node:assert/strict'),nodes=new Map(),toasts=[],calls=[],replies=[];
function element(){return {innerHTML:'',textContent:'',value:'',disabled:false,dataset:{},attrs:{},classList:{toggle(){}},setAttribute(k,v){this.attrs[k]=v;}};}
const get=id=>{if(!nodes.has(id))nodes.set(id,element());return nodes.get(id);};
const modes=['beside','replace'].map(mode=>({...element(),dataset:{logoMode:mode}}));
global.document={documentElement:{dataset:{}},getElementById:get,querySelectorAll:s=>s==='[data-logo-mode]'?modes:[]};
global.Auth={role:'admin',locked:false,epoch:1};
global.toast=(...args)=>toasts.push(args);
let confirmation;global.askConfirm=(options,ok)=>confirmation={options,ok};
global.api=async(path,options)=>{calls.push({path,...options});assert(replies.length,'unexpected '+path);const reply=replies.shift();if(reply instanceof Error)throw reply;return typeof reply==='function'?reply():reply;};
const current={mode:'beside',version:123},png='data:image/png;base64,aGVsbG8=',jpeg='data:image/jpeg;base64,aGVsbG8=';
const flush=()=>new Promise(setImmediate);
`

func TestLoginLogoPureHelpers(t *testing.T) {
	runSettingsJS(t, loginLogoHarness+loginLogoUISource(t)+`
const text='<div class="brand">Proxmox<span>Manager</span></div>';
assert.equal(LoginBrand.html(),text);assert.equal(LoginBrand.html(null),text);
for(const mode of ['beside','replace']){
 const html=LoginBrand.html({loginLogo:mode,loginLogoV:'123'});
 assert(html.includes('src="/api/auth/logo?v=123"'));assert(html.includes('class="logo-plate"'));assert(html.includes('onerror="LoginBrand.fallback(this)"'));
 assert.equal(html.includes(text),mode==='beside');assert(html.includes('alt="'+(mode==='beside'?'Logo':'ProxmoxManager')+'"'));
 assert.equal(html.includes('<span class="sr">ProxmoxManager</span>'),mode==='replace');
}
for(const mode of ['',undefined,null,'BESIDE','toString','beside" onerror="alert(1)','<img src=x>',{},['beside']]){
 assert.equal(LoginBrand.html({loginLogo:mode,loginLogoV:'12'}),text);
}
for(const version of ['',undefined,null,12,{},['12'],'-1','1.2','1e3','1&x=2','1" onerror="bad','1\n','１２','1/../../x','1'.repeat(21)]){
 assert.equal(LoginBrand.html({loginLogo:'beside',loginLogoV:version}),text);
}
assert(LoginBrand.html({loginLogo:'beside',loginLogoV:'1790000000123456789'}).includes('v=1790000000123456789'));
for(const bad of [null,{}, {mode:'beside',version:Infinity},{mode:'beside',version:-1},{mode:'replace',version:'1"'},{mode:'other',version:1}])assert.equal(LoginBrand.fromConfig(bad),null);
assert.deepEqual(LoginBrand.fromConfig(current),{mode:'beside',version:'123'});
// Go's nanosecond versions exceed Number.MAX_SAFE_INTEGER; they must still produce a digit-only URL.
assert(LoginBrand.fromConfig({mode:'beside',version:1790000000123456789}));
const host={innerHTML:'broken'};LoginBrand.fallback({parentElement:{parentElement:host}});assert.equal(host.innerHTML,text);
LoginBrand.update({mode:'replace',version:'456'});assert.equal(document.documentElement.dataset.loginLogo,'replace');assert(get('auth-brand').innerHTML.includes('v=456'));
LoginBrand.update(null);assert.deepEqual(document.documentElement.dataset,{});assert.equal(get('auth-brand').innerHTML,text);
for(const type of ['image/png','image/jpeg']){
 for(const size of [1,1048576])assert.equal(LoginLogoUI.fileCheck({type,size}),'');
 assert.match(LoginLogoUI.fileCheck({type,size:1048577}),/1 MiB/);
}
for(const type of ['',undefined,'image/svg+xml','image/gif','image/jpg','image/png;evil'])assert.match(LoginLogoUI.fileCheck({type,size:10}),/PNG o JPEG/);
for(const size of [0,-1,NaN,Infinity,'10',1.5])assert.match(LoginLogoUI.fileCheck({type:'image/png',size}),/vuoto o non leggibile/);
assert.match(LoginLogoUI.fileCheck(null),/PNG o JPEG/);
assert.deepEqual(LoginLogoUI.requestBody('beside',png),{mode:'beside',image:png});
assert.deepEqual(LoginLogoUI.requestBody('replace',jpeg),{mode:'replace',image:jpeg});
assert.deepEqual(LoginLogoUI.requestBody('replace'),{mode:'replace'});
assert.deepEqual(LoginLogoUI.requestBody('beside','',true),{remove:true});
assert.throws(()=>LoginLogoUI.requestBody('<mode>'),/Modalità/);
for(const image of [null,0,{},'javascript:alert(1)','data:image/svg+xml;base64,aGVsbG8=','data:image/png;base64,aGVsbG8=\n',png+'" onerror="bad',png+'A'.repeat(1398127)])assert.throws(()=>LoginLogoUI.requestBody('beside',image),/Immagine non valida/);
const hostile='<img src=x onerror="bad"> & \'quoted\'';
const preview=LoginLogoUI.previewHTML(hostile,hostile);assert(!preview.includes(hostile));assert(preview.includes(esc(hostile)));
LoginLogoUI.receive({mode:hostile,version:hostile},LoginLogoUI.revision);assert.equal(get('login-logo-current').innerHTML,'Nessun logo personalizzato');
`)
}

func TestLoginLogoRolesAndMutations(t *testing.T) {
	runSettingsJS(t, loginLogoHarness+loginLogoUISource(t)+`
(async()=>{
 for(const role of ['reader','operator']){
  Auth.role=role;LoginLogoUI.receive(current,LoginLogoUI.revision);
  assert(get('login-logo-current').innerHTML.includes('/api/auth/logo?v=123'));assert.equal(get('login-logo-controls').innerHTML,'');
  LoginLogoUI.pickMode('replace');await LoginLogoUI.choose({files:[{type:'image/png',size:10}]});await LoginLogoUI.save();LoginLogoUI.remove();
  await LoginLogoUI.write({remove:true},true);assert.equal(calls.length,0);assert.equal(confirmation,undefined);
 }
 Auth.role='admin';LoginLogoUI.receive(current,LoginLogoUI.revision);
 const controls=get('login-logo-controls').innerHTML;
 for(const name of ['choose','pickMode','save','remove'])assert(controls.includes('LoginLogoUI.'+name+'('));
 for(const tag of controls.match(/<(?:input|button)\b[^>]*>/g))assert(tag.includes('data-min-role="admin"'));
 assert(controls.includes('accept="image/png,image/jpeg"'));assert(get('login-logo-save').disabled);assert(!get('login-logo-remove').disabled);
 assert.equal(modes[0].attrs['aria-pressed'],'true');assert.equal(modes[1].attrs['aria-pressed'],'false');
 LoginLogoUI.pickMode('replace');assert(!get('login-logo-save').disabled);
 assert.equal(modes[1].attrs['aria-pressed'],'true');
 replies.push({...current,mode:'replace',has_logo:true});await LoginLogoUI.save();
 assert.equal(calls[0].path,'/branding/login-logo');assert.equal(calls[0].method,'PUT');assert.deepEqual(JSON.parse(calls[0].body),{mode:'replace'});
 assert.equal(document.documentElement.dataset.loginLogo,'replace');assert(get('auth-brand').innerHTML.includes('class="sr"'));assert(get('login-logo-save').disabled);
 assert.deepEqual(toasts.at(-1),['Logo salvato','ok']);
 LoginLogoUI.image=png;LoginLogoUI.sync();assert(!get('login-logo-save').disabled);
 const message='<img src=x onerror="bad"> immagine non valida';replies.push(new Error(message));await LoginLogoUI.save();
 assert.equal(get('login-logo-error').textContent,message);assert.equal(LoginLogoUI.image,png);assert(!get('login-logo-save').disabled);
 replies.push({mode:'replace',version:456,has_logo:true});await LoginLogoUI.save();
 assert.deepEqual(JSON.parse(calls.at(-1).body),{mode:'replace',image:png});assert.equal(LoginLogoUI.image,'');
 assert.equal(document.documentElement.dataset.loginLogoV,'456');assert(get('login-logo-current').innerHTML.includes('v=456'));
 LoginLogoUI.remove();assert.equal(confirmation.options.level,'warn');assert.equal(confirmation.options.minRole,'admin');assert.equal(calls.length,3);
 replies.push({mode:'beside',version:0,has_logo:false});await confirmation.ok();
 assert.deepEqual(JSON.parse(calls.at(-1).body),{remove:true});assert.deepEqual(document.documentElement.dataset,{});
 assert.equal(get('auth-brand').innerHTML,LoginBrand.text);assert.equal(get('login-logo-current').innerHTML,'Nessun logo personalizzato');
 assert.deepEqual(toasts.at(-1),['Logo rimosso','ok']);assert(get('login-logo-save').disabled);assert(get('login-logo-remove').disabled);
 assert.equal(LoginLogoUI.mode,'beside');assert.equal(replies.length,0);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestLoginLogoFileReadingAndRaces(t *testing.T) {
	runSettingsJS(t, loginLogoHarness+loginLogoUISource(t)+`
const readers=[],images=[];let readThrows=false;
global.FileReader=class{constructor(){readers.push(this);}readAsDataURL(file){if(readThrows)throw new Error('native read error');this.file=file;}};
global.Image=class{constructor(){this.naturalWidth=64;this.naturalHeight=64;images.push(this);}};
const file={type:'image/png',size:100},input={files:[file],value:'chosen.png'};
(async()=>{
 LoginLogoUI.receive(null,LoginLogoUI.revision);
 for(const bad of [{type:'image/svg+xml',size:100},{type:'image/png',size:1048577},{type:'image/png',size:0}]){
  await LoginLogoUI.choose({files:[bad],value:'bad'});assert(get('login-logo-error').textContent);assert(get('login-logo-save').disabled);
 }
 assert.equal(readers.length,0,'invalid files rejected before FileReader');assert.equal(calls.length,0);
 readThrows=true;await LoginLogoUI.choose(input);assert.match(get('login-logo-error').textContent,/Impossibile leggere/);assert(get('login-logo-save').disabled);readThrows=false;
 let pending=LoginLogoUI.choose(input);assert(get('login-logo-save').disabled);assert(get('login-logo-chosen').innerHTML.includes('Lettura'));
 readers.at(-1).result=png;readers.at(-1).onload();images.at(-1).onload();await pending;
 assert.equal(LoginLogoUI.image,png);assert(get('login-logo-chosen').innerHTML.includes(esc(png)));assert(!get('login-logo-save').disabled);
 LoginLogoUI.receive(current,LoginLogoUI.revision);assert.equal(LoginLogoUI.image,png,'settings reload preserves chosen file');
 pending=LoginLogoUI.choose(input);readers.at(-1).onerror();await pending;
 assert.match(get('login-logo-error').textContent,/Impossibile leggere/);assert(get('login-logo-save').disabled);assert.equal(input.value,'');
 pending=LoginLogoUI.choose(input);readers.at(-1).onabort();await pending;assert.match(get('login-logo-error').textContent,/interrotta/);
 pending=LoginLogoUI.choose(input);readers.at(-1).result=png;readers.at(-1).onload();images.at(-1).onerror();await pending;
 assert.match(get('login-logo-error').textContent,/leggibile/);assert.equal(calls.length,0);
 pending=LoginLogoUI.choose(input);readers.at(-1).result='data:image/svg+xml;base64,aGVsbG8=';readers.at(-1).onload();await pending;
 assert.match(get('login-logo-error').textContent,/non valida/);
 for(const side of [15,1601]){
  pending=LoginLogoUI.choose(input);readers.at(-1).result=png;readers.at(-1).onload();images.at(-1).naturalWidth=side;images.at(-1).onload();await pending;
  assert.match(get('login-logo-error').textContent,/16 a 1600/);
 }
 const first=LoginLogoUI.choose(input),oldReader=readers.at(-1),second=LoginLogoUI.choose(input),newReader=readers.at(-1);
 newReader.result=jpeg;newReader.onload();images.at(-1).onload();await second;
 oldReader.result=png;oldReader.onload();images.at(-1).onload();await first;
 assert.equal(LoginLogoUI.image,jpeg,'older read cannot replace the last chosen file');
 await LoginLogoUI.choose({files:[]});assert.equal(LoginLogoUI.image,'');assert(get('login-logo-save').disabled);
 pending=LoginLogoUI.choose(input);Auth.epoch++;readers.at(-1).result=png;readers.at(-1).onload();images.at(-1).onload();await pending;
 assert.equal(LoginLogoUI.image,'','old session cannot retain the chosen image');
 LoginLogoUI.receive(current,LoginLogoUI.revision);assert(!LoginLogoUI.reading);
 let release;LoginLogoUI.pickMode('replace');const revision=LoginLogoUI.revision;
 replies.push(()=>new Promise(resolve=>release=resolve));pending=LoginLogoUI.save();await flush();assert(get('login-logo-file').disabled);
 LoginLogoUI.receive(null,revision);assert(LoginLogoUI.current,'reload during save cannot overwrite current state');
 release({mode:'replace',version:789,has_logo:true});await pending;
 LoginLogoUI.receive(null,revision);assert.equal(LoginLogoUI.current.version,'789','config fetched before save is obsolete');
 LoginLogoUI.remove();const count=calls.length;Auth.epoch++;await confirmation.ok();assert.equal(calls.length,count,'confirmation cannot cross sessions');
 LoginLogoUI.receive(current,LoginLogoUI.revision);LoginLogoUI.pickMode('replace');
 replies.push(()=>new Promise(resolve=>release=resolve));pending=LoginLogoUI.save();await flush();const dataset={...document.documentElement.dataset},toastCount=toasts.length;
 Auth.locked=true;Auth.epoch++;release({mode:'replace',version:999,has_logo:true});await pending;
 assert.deepEqual(document.documentElement.dataset,dataset);assert.equal(toasts.length,toastCount);
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestLoginLogoUsesAuthenticatedGlobalAPI(t *testing.T) {
	source := loginLogoUISource(t) + authUISource(t, "async function api(", "// pmgr:apiretry:begin")
	harness := strings.Replace(loginLogoHarness, "global.api=", "const unusedAPI=", 1)
	runSettingsJS(t, harness+source+`
global.ClusterMgr={current:42};Auth.csrf='test-csrf';Auth.requests=new Set();
global.fetch=async(url,options)=>{
 assert.equal(url,'/api/branding/login-logo');assert.equal(options.method,'PUT');assert.equal(options.credentials,'same-origin');
 assert.equal(options.headers.get('X-CSRF-Token'),'test-csrf');assert.equal(options.headers.get('Content-Type'),'application/json');
 assert.deepEqual(JSON.parse(options.body),{mode:'beside',image:png});
 return {ok:true,status:200,json:async()=>({...current,has_logo:true})};
};
(async()=>{LoginLogoUI.receive(null,LoginLogoUI.revision);LoginLogoUI.image=png;await LoginLogoUI.save();assert.deepEqual(toasts.at(-1),['Logo salvato','ok']);})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestLoginLogoSettingsReload(t *testing.T) {
	source := loginLogoUISource(t) + settingsJS(t, "const Settings={", "\n};")
	runSettingsJS(t, loginLogoHarness+source+`
global.SettingsGuard={isDirty:()=>false};global.UpdateUI={load(){}};
global.ReportSettingsUI={clear(){},heading(){}};global.NetworkSettingsUI={clear(){},heading(){}};
global.IPMISettingsUI={isDirty:()=>false,clear(){},heading(){},load(){}};global.IPMI={seq:0,invalidate(){},load(){}};
global.ClusterMgr={renderList:async()=>{}};global.AutoRefreshUI={configure(){}};
global.applyTheme=()=>{};global.applyDensity=()=>{};
(async()=>{
 replies.push({login_logo:current});await Settings.load();
 assert.equal(calls.length,1);assert.equal(calls[0].path,'/config');assert(get('login-logo-current').innerHTML.includes('v=123'));
 LoginLogoUI.pickMode('replace');replies.push({login_logo:current});await Settings.load();
 assert.equal(LoginLogoUI.mode,'replace','reload preserves unsaved mode');assert(!get('login-logo-save').disabled);
 LoginLogoUI.image=png;replies.push({login_logo:current});await Settings.load();assert.equal(LoginLogoUI.image,png);
 let release;replies.push(()=>new Promise(resolve=>release=resolve));const pending=Settings.load();await flush();
 replies.push({mode:'replace',version:999,has_logo:true});await LoginLogoUI.save();
 release({login_logo:current});await pending;assert.equal(document.documentElement.dataset.loginLogoV,'999');
 assert.equal(LoginLogoUI.current.version,'999','config pending before save cannot restore the old logo');
 replies.push({login_logo:null});await Settings.load();assert.equal(LoginLogoUI.current,null);assert(get('login-logo-save').disabled);
 LoginLogoUI.pickMode('replace');replies.push({login_logo:null});await Settings.load();assert.equal(LoginLogoUI.mode,'replace','mode choice without a file survives reload');
 replies.push(()=>new Promise(resolve=>release=resolve));const stale=Settings.load();await flush();
 Auth.epoch++;Auth.locked=true;release({login_logo:current});await stale;assert.deepEqual(document.documentElement.dataset,{});
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}

func TestLoginLogoLayoutContract(t *testing.T) {
	page, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	source := string(page)
	for _, fragment := range []string{
		`.login-brand{display:flex;align-items:center;justify-content:center;gap:14px;flex-wrap:wrap;min-width:0;max-width:100%;margin-bottom:8px}`, // centered
		`max-width:100%;max-height:72px;object-fit:contain`,
		`.login-brand-replace .logo-plate img{max-height:96px}`,
		`Solo gli amministratori possono cambiare il logo della pagina di accesso.`,
		`massimo 1 MiB, da 16 a 1600 pixel per lato. Uno sfondo trasparente funziona meglio.`,
	} {
		if !strings.Contains(source, fragment) {
			t.Errorf("missing layout/accessibility contract: %s", fragment)
		}
	}
	if strings.Contains(source, `padding:6px 10px;border-radius:10px;background:#fff`) {
		t.Error("the white plate around the login logo must stay removed")
	}
	login := settingsJS(t, `<section id="auth-screen"`, `</section>`)
	if strings.Index(login, `id="auth-brand"`) > strings.Index(login, `id="auth-body"`) {
		t.Fatal("login logo must precede the form")
	}
	guard := settingsJS(t, "// pmgr:settings-guard:begin", "// pmgr:settings-guard:end")
	if strings.Contains(guard, "LoginLogoUI") {
		t.Fatal("logo must remain independent of report/network dirty guard")
	}
}
