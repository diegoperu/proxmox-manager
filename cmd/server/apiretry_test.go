package main

import "testing"

func TestApiRetryRetriesOnlyOnceAndOnlyOn429(t *testing.T) {
	runSettingsJS(t, settingsJS(t, "// pmgr:apiretry:begin", "// pmgr:apiretry:end")+`
const assert=require('node:assert/strict');
let calls=0,mode;
global.api=async()=>{calls++;if(mode==='ok')return {ok:true};if(mode==='429once'&&calls>1)return {ok:'second'};const e=new Error('x');e.status=mode==='500'?500:429;throw e;};
(async()=>{
 mode='ok';calls=0;assert.deepEqual(await apiRetry('/x',{},1),{ok:true});assert.equal(calls,1);
 mode='429once';calls=0;assert.deepEqual(await apiRetry('/x',{},1),{ok:'second'});assert.equal(calls,2);
 mode='429';calls=0;await assert.rejects(()=>apiRetry('/x',{},1),e=>e.status===429);assert.equal(calls,2,'a second 429 is not retried again');
 mode='500';calls=0;await assert.rejects(()=>apiRetry('/x',{},1),e=>e.status===500);assert.equal(calls,1,'other errors are never retried');
 global.api=async()=>{throw null;};await assert.rejects(()=>apiRetry('/x',{},1));
})().catch(e=>{console.error(e);process.exitCode=1;});
`)
}
