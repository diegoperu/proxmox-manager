package main

import (
	"encoding/json"
	"testing"

	"proxmox-manager/internal/config"
)

func TestRAMLimitsUIValidation(t *testing.T) {
	runSettingsJS(t, settingsJS(t, "// pmgr:network:begin", "// pmgr:network:end")+`
const assert=require('node:assert/strict');
const defaults={mode:'fixed',host_gb:8,percent:12.5,min_gb:2,max_gb:8,per_osd_gb:4,nodes:{}};
assert.deepEqual(validateNetwork({}).ram,defaults);
assert.deepEqual(validateNetwork({ram:null}).ram,defaults);
assert.deepEqual(validateNetwork({ram:defaults}).ram,defaults);
for(const [field,values,label] of [
 ['host_gb',[-1,512.01,Infinity,NaN,'8',true],'fissa'],
 ['percent',[0,0.49,50.01,Infinity,NaN,'12.5'],'percentuale'],
 ['min_gb',[-1,513,NaN],'minimo'],['max_gb',[-1,513,Infinity],'massimo'],
 ['per_osd_gb',[-1,64.01,NaN],'OSD'],['mode',['Percent','dhcp',12],'modalità']
])for(const value of values)assert.throws(()=>validateNetwork({ram:{...defaults,[field]:value}}),e=>e.message.includes(label),field+' '+value);
for(const bad of [false,3,'ram',[]])assert.throws(()=>validateNetwork({ram:bad}),/ram/);
for(const bad of [false,3,'nodes',[]])assert.throws(()=>validateNetwork({ram:{...defaults,nodes:bad}}),/nodes/);
assert.throws(()=>validateNetwork({ram:{...defaults,extra:1}}),/campo ram/);
assert.throws(()=>validateNetwork({ram:{...defaults,mode:'percent',min_gb:9,max_gb:8}}),/massimo.*minimo/);
assert.doesNotThrow(()=>validateNetwork({ram:{...defaults,mode:'fixed',min_gb:9,max_gb:8}}));
for(const name of ['-node','node-','.node','node.','a_b','a/b','a'.repeat(64),'node\n','<script>','__proto__'])assert.throws(()=>validateNetwork({ram:{...defaults,nodes:{[name]:2}}}),/nome di nodo/,name);
for(const name of ['a','A-0.example','a'.repeat(63),'constructor','toString'])assert.doesNotThrow(()=>validateNetwork({ram:{...defaults,nodes:{[name]:0}}}),name);
for(const gb of [-1,512.01,Infinity,NaN,'8',false])assert.throws(()=>validateNetwork({ram:{...defaults,nodes:{node1:gb}}}),/riserva del nodo node1/);
const nodes=Object.fromEntries(Array.from({length:64},(_,i)=>['node'+i,i]));
assert.doesNotThrow(()=>validateNetwork({ram:{...defaults,nodes}}));
assert.throws(()=>validateNetwork({ram:{...defaults,nodes:{...nodes,node64:1}}}),/64 eccezioni/);
const input={...defaults,nodes:{z:512,a:0}};const before=JSON.stringify(input);
const output=validateNetwork({ram:input});output.ram.nodes.z=1;
assert.equal(JSON.stringify(input),before,'validator must not mutate or alias input');
for(const ram of [{...defaults,host_gb:0,per_osd_gb:0},{...defaults,host_gb:512,percent:50,min_gb:512,max_gb:512,per_osd_gb:64},{...defaults,percent:.5,min_gb:0,max_gb:0}])assert.doesNotThrow(()=>validateNetwork({ram}));
`)
}

func TestRAMReserveUIParity(t *testing.T) {
	type reserveCase struct {
		RAM     *config.RAMLimits `json:"ram"`
		Node    string            `json:"node"`
		Mem     int64             `json:"mem"`
		OSDs    int               `json:"osds"`
		Reserve int64             `json:"reserve"`
	}
	var cases []reserveCase
	add := func(r *config.RAMLimits, node string, gib int64, osds int) {
		mem := gib << 30
		cases = append(cases, reserveCase{r, node, mem, osds, r.Reserve(node, mem, osds)})
	}
	d := config.DefaultRAMLimits()
	p := d
	p.Mode = config.RAMModePercent
	for _, r := range []*config.RAMLimits{nil, &d, &p} {
		for _, mem := range []int64{0, 4, 16, 1024} {
			for _, osds := range []int{-1, 0, 3} {
				add(r, "node1", mem, osds)
			}
		}
	}
	for _, gb := range []float64{0, 1.125, 512} {
		r := p
		r.Nodes = map[string]float64{"node1": gb}
		add(&r, "node1", 16, 6)
		add(&r, "node2", 16, 6)
	}
	unlimited := p
	unlimited.MinGB = 0
	unlimited.MaxGB = 0
	add(&unlimited, "node1", 1024, 0)
	fraction := d
	fraction.HostGB = 1.0 / 3
	fraction.PerOSDGB = 0.1
	add(&fraction, "node1", 16, 3)
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	runSettingsJS(t, settingsJS(t, "// pmgr:network:begin", "// pmgr:network:end")+`
const assert=require('node:assert/strict'),cases=`+string(data)+`;
for(const c of cases)assert.equal(effectiveRAMReserve(c.ram,c.node,c.mem,c.osds),c.reserve,JSON.stringify(c));
const ram={...defaultRAMLimits(),mode:'percent'};
assert.equal(effectiveRAMReserve(ram,'node',16*2**30),2*2**30);
assert.equal(effectiveRAMReserve(ram,'node',1024*2**30),8*2**30);
assert.equal(effectiveRAMReserve(ram,'node',16*2**30,3),14*2**30);
assert.equal(effectiveRAMReserve({...ram,nodes:{node:1}},'node',16*2**30,3),2**30);
assert.equal(effectiveRAMReserve(ram,'constructor',16*2**30),2*2**30);
`)
}

func TestRAMSettingsUIPreviewAndInventory(t *testing.T) {
	source := settingsJS(t, "// pmgr:network:begin", "// pmgr:network:end") + settingsJS(t, "const NetworkSettingsUI={", "\n};")
	runSettingsJS(t, `
const assert=require('node:assert/strict'),elements=new Map();
const esc=value=>String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
function get(id){if(!elements.has(id))elements.set(id,{value:'',textContent:'',innerHTML:''});return elements.get(id);}
let inputs=[];
global.document={getElementById:get,querySelectorAll:selector=>selector==='#ns-ram-nodes [data-ram-node]'?inputs:inputs.flatMap(i=>Object.values(i.cells))};
global.RoleUI={readonly(){}};global.ClusterMgr={current:0};
`+source+`
const ui=NetworkSettingsUI;
function fields(ram){get('ns-ram-mode').value=ram.mode;for(const key of ['host_gb','percent','min_gb','max_gb','per_osd_gb'])get('ns-ram-'+key).value=String(ram[key]);ui.ramExceptions={...ram.nodes};}
function nodeInput(name,value=''){
 const cells={'[data-ram-reserve]':{textContent:''},'[data-ram-assignable]':{textContent:''}};
 return {dataset:{ramNode:name},value,cells,closest:()=>({querySelector:selector=>cells[selector]})};
}
const text=(i,key)=>inputs[i].cells['[data-ram-'+key+']'].textContent;
(async()=>{
 fields({...defaultRAMLimits(),mode:'percent'});
 ui.ramNodes=[{name:'small',mem:16*2**30},{name:'large',mem:1024*2**30},{name:'constructor',mem:16*2**30}];ui.ramOSDs=Object.assign(Object.create(null),{small:3});
 inputs=[nodeInput('small'),nodeInput('large'),nodeInput('constructor')];
 ui.previewRAM();assert.equal(text(0,'reserve'),'riserva: 14 GiB (87,5%)');assert.equal(text(0,'assignable'),'2 GiB');
 assert.equal(text(1,'reserve'),'riserva: 8 GiB (0,78%)');assert.equal(text(1,'assignable'),ui.ramNumber(1016)+' GiB');
 assert.equal(text(2,'reserve'),'riserva: 2 GiB (12,5%)');
 inputs[0].value='1';ui.previewRAM();assert.equal(text(0,'reserve'),'riserva: 1 GiB (6,25%)');assert.equal(text(0,'assignable'),'15 GiB');
 inputs[0].value='0';ui.previewRAM();assert.equal(text(0,'assignable'),'16 GiB');
 inputs[0].value='512';ui.previewRAM();assert.equal(text(0,'assignable'),'0 GiB');
 ui.ramOSDs=null;inputs[0].value='1';ui.previewRAM();assert.equal(text(0,'assignable'),'15 GiB');assert.equal(text(1,'reserve'),'riserva: n/d');
 assert(get('ns-ram-preview-note').textContent.includes('Conteggio OSD non disponibile'));
 get('ns-ram-per_osd_gb').value='0';ui.previewRAM();assert.equal(text(1,'assignable'),ui.ramNumber(1016)+' GiB');
 inputs[0].value='';assert(!Object.hasOwn(ui.readRAM().nodes,'small'));ui.previewRAM();assert.equal(text(0,'assignable'),'14 GiB');
 get('ns-ram-percent').value='51';ui.previewRAM();assert(get('ns-ram-preview-note').textContent.includes('percentuale'));assert.equal(text(0,'reserve'),'n/d');
 get('ns-ram-percent').value='';assert.throws(()=>validateRAMLimits(ui.readRAM()),/percentuale/);
 // The asynchronous inventory must leave a pending settings edit intact and pin both reads to its cluster.
 inputs=[];fields(defaultRAMLimits());ui.generation=3;let renders=0;
 const render=ui.renderRAMNodes.bind(ui);ui.renderRAMNodes=()=>{renders++;};
 const calls=[];let finishNodes,finishCeph;
 global.apiCached=(path,ttl,opts)=>{calls.push({path,ttl,opts});return new Promise(done=>{if(path.startsWith('/nodes'))finishNodes=done;else finishCeph=done;});};
 const pending=ui.loadRAMNodes(0,3);get('ns-ram-host_gb').value='9';
 finishNodes([{node:'small',maxmem:16*2**30},{node:'bad\n',maxmem:2**30},{node:'large',maxmem:'invalid'}]);
 finishCeph({available:true,partial:[],osds:[{host:'small'},{host:'small',status:'down'}]});await pending;
 assert.equal(renders,1);assert.equal(get('ns-ram-host_gb').value,'9');assert.equal(ui.ramOSDs.small,2,'down OSDs also count');assert.deepEqual(ui.ramNodes,[{name:'small',mem:16*2**30},{name:'large',mem:null}]);
 assert.deepEqual(calls.map(c=>c.path),['/nodes?cluster=0','/ceph?cluster=0']);assert(calls.every(c=>c.ttl===30000&&c.opts.timeoutMs===15000));
 const stale=ui.loadRAMNodes(0,3);ClusterMgr.current=1;finishNodes([{node:'other',maxmem:2**30}]);finishCeph({available:false,reason:'not_configured'});await stale;assert.equal(renders,1);assert.equal(ui.ramOSDs.small,2);
 ClusterMgr.current=0;
 global.apiCached=async path=>{if(path.startsWith('/nodes'))throw new Error('private upstream details');return {available:false,reason:'forbidden'};};
 await ui.loadRAMNodes(0,3);assert.equal(ui.ramOSDs,null);assert(ui.ramNodeError.includes('Impossibile leggere'));assert(!ui.ramNodeError.includes('private'));
 global.apiCached=async path=>path.startsWith('/nodes')?[]:{available:false,reason:'not_configured'};
 await ui.loadRAMNodes(0,3);assert.equal(ui.ramOSDs.constructor,undefined);assert.equal(ui.ramNodeError,'');
 global.apiCached=async path=>path.startsWith('/nodes')?[]:{available:true,partial:['osd'],osds:[]};await ui.loadRAMNodes(0,3);assert.equal(ui.ramOSDs,null);
 // Exceptions for missing nodes remain editable and survive the table refresh.
 fields({...defaultRAMLimits(),nodes:{missing:3}});ui.ramNodes=[{name:'constructor',mem:16*2**30}];ui.previewRAM=()=>{};
 render();const markup=get('ns-ram-nodes').innerHTML;
 assert(markup.includes('data-ram-node="missing" value="3"'));assert(markup.includes('data-ram-node="constructor" value=""'));
 assert.deepEqual(ui.ramExceptions,{missing:3});
 assert(!ui.ramField('host_gb','<script>',0,512,'" onfocus="bad').includes('<script>'));
})().catch(err=>{console.error(err);process.exitCode=1;});
`)
}
