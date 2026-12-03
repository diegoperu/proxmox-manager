package main

import (
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

func TestAnsibleInventory(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not in PATH")
	}
	page, err := fs.ReadFile(staticFiles, "web/templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	const begin = "// pmgr:ansible-inventory:begin"
	const end = "// pmgr:ansible-inventory:end"
	text := string(page)
	if strings.Count(text, begin) != 1 || strings.Count(text, end) != 1 {
		t.Fatal("inventory markers missing or duplicated")
	}
	start, finish := strings.Index(text, begin)+len(begin), strings.Index(text, end)
	if start >= finish {
		t.Fatal("inventory markers out of order")
	}
	driver := `
const assert = require('assert');
const labels=[{idx:0,label:'Calcolo'},{idx:1,label:'calcolo!'}];
assert.equal(AnsibleInv.slug(' -- Hello World! '),'hello-world');
assert.equal(AnsibleInv.slug('x'.repeat(45)),'x'.repeat(40));
assert.equal(AnsibleInv.fileName('Calcolo',0,labels),'inventory-calcolo-0.yml');
assert.equal(AnsibleInv.fileName('calcolo!',1,labels),'inventory-calcolo-1.yml');
assert.equal(AnsibleInv.fileName('!!!',2,[{idx:2,label:'!!!'}]),'inventory-cluster2.yml');
const vm=(vmid,name,extra={})=>({vmid,name,node:'node-1',type:'qemu',status:'running',ip:'10.0.0.1',grp:{source:'tag',groups:['z','a']},...extra});
const data=[vm(2,'dup'),vm(1,'dup',{type:'lxc',grp:{source:'name',groups:['a','bad-group','UPPER','x'.repeat(33)]}}),vm(3,'a\nb: c'),vm(4,'x"y'),vm(5,"{{ lookup('pipe','id') }}"),vm(6,'é'),vm(7,''),vm(8,'missing',{ip:''}),vm(9,'invalid',{ip:'10.0.0.256'}),vm(10,'space',{ip:' 10.0.0.1'}),vm(11,'cidr',{ip:'10.0.0.1/24'}),vm(12,'badnode',{node:'node\nfoo'}),vm(13,'badid',{vmid:0}),vm(14,'off',{status:'stopped'}),vm(15,'template',{template:1}),vm(16,'other-template')];
const opts={label:'Safe\nInjected: evil\u0000',idx:0,slug:'calcolo-0',now:new Date('2026-01-02T03:04:05Z')};
const result=AnsibleInv.build(data,opts);
assert.equal(result.exported,7); assert.equal(result.skipped,6);
assert.equal(result.yaml,AnsibleInv.build([...data].reverse(),opts).yaml);
const lines=result.yaml.split('\n');
assert.deepEqual(lines.slice(0,5),['# Inventory Ansible generato da ProxmoxManager','# Cluster: SafeInjected: evil','# Solo VM e container in esecuzione, generato il 2026-01-02T03:04:05.000Z','all:','  hosts:']);
assert.deepEqual(lines.filter(s=>/^    ".*":$/.test(s)),['    "_":','    "___lookup__pipe___id_____":','    "a_b__c":','    "dup-1":','    "dup-2":','    "vm7":','    "x_y":']);
assert(lines.includes('      pmgr_type: lxc'));
assert(lines.includes('      pmgr_node: "node-1"'));
assert(lines.includes('      pmgr_cluster: "calcolo-0"'));
assert(lines.includes('    cluster_calcolo_0:'));
assert(lines.includes('    gruppo_a:')); assert(lines.includes('    gruppo_z:'));
assert(!lines.some(s=>s.includes('bad-group')||s.includes('UPPER')||s.includes('Injected: evil:')));
assert(lines.indexOf('    gruppo_a:')<lines.indexOf('    gruppo_z:'));
const empty=AnsibleInv.build([vm(1,'x',{ip:'1.2.3'})],opts);
assert.equal(empty.exported,0); assert.equal(empty.skipped,1); assert(!empty.yaml.includes('  children:'));
const collision=AnsibleInv.build([vm(1,'a'),vm(2,'a'),vm(3,'a-1')],opts);
assert.equal(new Set(collision.yaml.split('\n').filter(s=>/^    ".*":$/.test(s))).size,3);
const storageOpts={...opts,storages:[{storage:'Shared.Store',shared:1},{storage:'local-lvm',shared:0},{storage:'constructor',shared:true},{storage:'__proto__',shared:1},null,{storage:'bad \"\n'}]};
const storageData=[vm(101,'shared',{boot_storage:'Shared.Store'}),vm(102,'local',{boot_storage:'local-lvm',node:'NODE_1'}),vm(103,'container',{type:'lxc',boot_storage:'local-lvm'}),vm(104,'missing'),vm(105,'unlisted',{boot_storage:'absent'}),vm(106,'proto',{boot_storage:'__proto__'}),vm(107,'constructor',{boot_storage:'constructor'}),vm(108,'invalid',{boot_storage:'bad \"\n'})];
const storageResult=AnsibleInv.build(storageData,storageOpts);
assert.equal(storageResult.exported,8); assert.equal(storageResult.unknownStorage,4);
const hostBlock=(yaml,name)=>yaml.split('    "'+name+'":\n')[1].split('    "')[0].split('  children:')[0];
assert(hostBlock(storageResult.yaml,'shared').includes('      pmgr_storage: "shared.store"\n      pmgr_storage_shared: true\n      infra_storage_domain: "calcolo-0-shared.store"\n      infra_host_kind: vm\n      infra_site: "calcolo-0"'));
assert(hostBlock(storageResult.yaml,'local').includes('infra_storage_domain: "calcolo-0-node_1"'));
assert(hostBlock(storageResult.yaml,'container').includes('infra_host_kind: lxc'));
assert(hostBlock(storageResult.yaml,'constructor').includes('pmgr_storage_shared: true'));
assert(hostBlock(storageResult.yaml,'proto').includes('pmgr_storage: "unknown"'));
assert.equal(AnsibleInv.build(storageData,{...storageOpts,storages:null}).unknownStorage,8);
const longSlug='a'.repeat(40)+'-12345';
const longOpts={...opts,slug:longSlug,storages:[{storage:'a'.repeat(63),shared:true},{storage:'a'.repeat(62)+'b',shared:true}]};
const longResult=AnsibleInv.build([vm(201,'long1',{boot_storage:'a'.repeat(63)}),vm(202,'long2',{boot_storage:'a'.repeat(62)+'b'})],longOpts);
const domains=[...longResult.yaml.matchAll(/infra_storage_domain: "([^"\n]+)"/g)].map(m=>m[1]);
assert.equal(domains.length,2);assert.notEqual(domains[0],domains[1]);assert.equal(longResult.yaml,AnsibleInv.build([vm(201,'long1',{boot_storage:'a'.repeat(63)}),vm(202,'long2',{boot_storage:'a'.repeat(62)+'b'})],longOpts).yaml);
assert(longResult.yaml.includes('infra_site: "'+AnsibleInv.limit(longSlug,40)+'"'));
for(const yaml of [storageResult.yaml,longResult.yaml,AnsibleInv.build(storageData,{...opts,storages:null}).yaml]){
  for(const line of yaml.split('\n')){
    let m=line.match(/^      (pmgr_storage|infra_storage_domain): "(.*)"$/);if(m)assert.match(m[2],/^[a-z0-9][a-z0-9._-]{0,62}$/);
    m=line.match(/^      infra_site: "(.*)"$/);if(m)assert.match(m[1],/^[a-z0-9][a-z0-9-]{0,39}$/);
    if(line.includes('infra_host_kind:'))assert.match(line,/^      infra_host_kind: (vm|lxc)$/);
    if(line.includes('pmgr_storage_shared:'))assert.match(line,/^      pmgr_storage_shared: (true|false)$/);
  }
}

`
	cmd := exec.Command(node, "-e", text[start:finish]+driver)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("inventory JavaScript: %v\n%s", err, out)
	}
}
