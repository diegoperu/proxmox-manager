package main

import "testing"

func TestGuestDeleteUI(t *testing.T) {
	runAuthUI(t, `const assert=require('node:assert');
const js=v=>JSON.stringify(v).replace(/"/g,'&quot;'), roleAttrs=r=>'data-min-role="'+r+'"', _tc=new Map();
const ClusterMgr={current:0,clusters:[{label:'A'}]};
let confirmation=null,onOk=null,calls=[],toasts=[],refreshed=0,api;
const askConfirm=(o,f)=>{confirmation=o;onOk=f;}, closeModal=()=>{}, toast=m=>toasts.push(m), App={refresh:()=>refreshed++};
`+authUISource(t, "// pmgr:delete-guest:begin", "// pmgr:delete-guest:end")+`
(async()=>{
 const g={node:'n1',vmid:174,kind:'qemu',name:'web-1',status:'stopped',template:false};
 assert(!GuestDelete.section(g,0).includes('disabled'));assert(GuestDelete.section(g,0).includes('data-min-role="admin"'));
 assert(GuestDelete.section({...g,status:'running'},0).includes('disabled'));
 assert(GuestDelete.section({...g,status:''},0).includes('disabled'));
 assert(GuestDelete.section({...g,template:true},0).includes('disabled'));
 assert(!GuestDelete.section({...g,name:'a"><img>'},0).includes('<img>"'));
 GuestDelete.ask('n1','174','qemu','web-1',0);
 assert.equal(confirmation.typed,'web-1');assert.equal(confirmation.level,'danger');assert.equal(confirmation.minRole,'admin');
 // Cluster changed while the dialog was open: nothing is sent.
 api=async(path,options)=>{calls.push({path,options});return {done:true};};
 ClusterMgr.current=1;await onOk();assert.equal(calls.length,0);ClusterMgr.current=0;
 await onOk();assert.equal(calls.length,1);assert.equal(calls[0].path,'/nodes/n1/qemu/174?cluster=0');
 assert.equal(calls[0].options.method,'DELETE');assert.deepEqual(JSON.parse(calls[0].options.body),{confirm:'web-1'});
 assert(toasts.at(-1).includes('eliminato'));assert.equal(refreshed,1);assert(!GuestDelete.busy);
 api=async()=>{const e=new Error('va spenta');e.status=409;e.body={reason:'not_stopped'};throw e;};
 await onOk();assert(toasts.at(-1).includes('non eliminato'));
 api=async()=>{const e=new Error('x');e.network=true;throw e;};
 await onOk();assert(toasts.at(-1).includes('Esito sconosciuto'));
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}
