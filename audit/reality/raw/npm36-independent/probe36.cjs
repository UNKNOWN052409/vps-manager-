'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const {spawnSync, spawn} = require('node:child_process');
const entries = ['fabric','download','artifacts','child','connect','server','agent'];
const envKeys = ['NEXUS_ADDR','SENTRY_CORE_URL','NEXUS_AUTH_TOKEN','FABRIC_AUTH_TOKEN','OMEGAVPS_TOKEN','SENTRY_NODE_ID','SENTRY_DISABLE_STORAGE','SENTRY_OFFERING'];
function fixture(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(),'npm36-probe-'));
  t.after(() => fs.rmSync(dir,{recursive:true,force:true}));
  for (const name of entries) fs.copyFileSync(path.join(__dirname,'npm-package/bin',name+'.js'),path.join(dir,name+'.js'));
  const record = path.join(dir,'record.json');
  const script = '#!'+process.execPath+'\n'+
    'const fs=require("node:fs"); const keys='+JSON.stringify(envKeys)+';'+
    'fs.writeFileSync(process.env.RECORD36,JSON.stringify({args:process.argv.slice(2),env:Object.fromEntries(keys.map(k=>[k,process.env[k]??null]))}));'+
    'if(process.env.SIGNAL36){process.kill(process.pid,"SIGTERM")}else if(process.env.WAIT36){console.log("READY36");setInterval(()=>{},1000)}else{process.exit(Number(process.env.EXIT36||0))}\n';
  for (const name of ['fabric-client-linux-amd64','fabric-server-linux-amd64','fabric-sentry-linux-amd64']) fs.writeFileSync(path.join(dir,name),script,{mode:0o755});
  const clean = {...process.env, RECORD36:record};
  for (const key of [...envKeys,'NODE_OPTIONS','NODE_PATH','EXIT36','SIGNAL36','WAIT36']) delete clean[key];
  function run(args, extra={}, entry='fabric') {
    try {fs.unlinkSync(record)} catch(e) {if(e.code!=='ENOENT')throw e}
    const r=spawnSync(process.execPath,[path.join(dir,entry+'.js'),...args],{env:{...clean,...extra},encoding:'utf8',timeout:5000});
    assert.ifError(r.error);
    return {...r,record:fs.existsSync(record)?JSON.parse(fs.readFileSync(record,'utf8')):null};
  }
  return {dir,record,clean,run};
}
test('actual pass-through preserves argument boundaries and auth environment', t=>{
  const f=fixture(t), args=['status','one argument','literal;$(not-a-shell)'];
  const r=f.run(args,{FABRIC_AUTH_TOKEN:'synthetic-fabric',OMEGAVPS_TOKEN:'synthetic-omega',NEXUS_AUTH_TOKEN:'synthetic-nexus'});
  assert.equal(r.status,0);assert.deepEqual(r.record.args,args);
  assert.equal(r.record.env.FABRIC_AUTH_TOKEN,'synthetic-fabric');assert.equal(r.record.env.OMEGAVPS_TOKEN,'synthetic-omega');
});
test('actual connect delegates tunnel arguments without shell interpretation', t=>{
  const f=fixture(t),r=f.run(['connect','node one','--core','wss://fixture.invalid','--token','synthetic']);
  assert.equal(r.status,0);assert.deepEqual(r.record.args,['tunnel','node one','--core','wss://fixture.invalid','--token','synthetic']);
});
test('actual agent explicit token overrides inherited token and stays out of native argv', t=>{
  const r=fixture(t).run(['agent','--name','fixture','--server','https://fixture.invalid','--token','synthetic-explicit'],{NEXUS_AUTH_TOKEN:'synthetic-env'});
  assert.equal(r.status,0);assert.deepEqual(r.record.args,[]);assert.equal(r.record.env.NEXUS_AUTH_TOKEN,'synthetic-explicit');
  assert.doesNotMatch(r.stdout+r.stderr,/synthetic-explicit|synthetic-env/);
});
test('actual agent accepts supplied environment credential and fails when absent', t=>{
  const f=fixture(t);let r=f.run(['agent'],{NEXUS_AUTH_TOKEN:'synthetic-env'});
  assert.equal(r.status,0);assert.equal(r.record.env.NEXUS_AUTH_TOKEN,'synthetic-env');
  r=f.run(['agent']);assert.equal(r.status,1);assert.equal(r.record,null);
});
test('records native destination contract mismatch without contacting network', t=>{
  const r=fixture(t).run(['agent','--server','https://requested.invalid','--token','synthetic'],{NEXUS_ADDR:'inherited.invalid:9090'});
  assert.equal(r.status,0);assert.equal(r.record.env.SENTRY_CORE_URL,'https://requested.invalid');
  assert.equal(r.record.env.NEXUS_ADDR,'inherited.invalid:9090');
  const context=JSON.parse(fs.readFileSync(path.join(__dirname,'native-context.json'),'utf8'));
  assert.equal(context.no_SENTRY_CORE_URL_reference,true);
  assert.ok(context.source_lines.some(x=>x.text.includes('nexusAddr := os.Getenv("NEXUS_ADDR")')));
});
test('actual computer enrollment disables storage and does not advertise invented bandwidth', t=>{
  const r=fixture(t).run(['connect-computer','https://fixture.invalid','synthetic']);
  assert.equal(r.status,0);assert.equal(r.record.env.SENTRY_DISABLE_STORAGE,'true');
  assert.equal(r.record.env.NEXUS_AUTH_TOKEN,'synthetic');assert.doesNotMatch(r.record.env.SENTRY_OFFERING,/bw=|bandwidth=/);
});
test('actual native nonzero exit survives direct and all three shortcut paths', t=>{
  const f=fixture(t);assert.equal(f.run(['status'],{EXIT36:'23'}).status,23);
  for(const [entry,args] of [['connect',['node one']],['server',['--port','2345']],['agent',['--token','synthetic']]]) {
    const r=f.run(args,{EXIT36:'23'},entry);assert.equal(r.status,23,entry);
    if(entry==='connect')assert.deepEqual(r.record.args,['tunnel','node one']);
    if(entry==='server')assert.deepEqual(r.record.args,['--port','2345']);
  }
});
test('actual native SIGTERM remains nonzero through direct and nested shortcut', t=>{
  const f=fixture(t);assert.equal(f.run(['status'],{SIGNAL36:'1'}).status,143);
  assert.equal(f.run(['node'],{SIGNAL36:'1'},'connect').status,143);
});
test('actual EACCES launch failure produces visible nonzero exit', t=>{
  const f=fixture(t);fs.chmodSync(path.join(f.dir,'fabric-client-linux-amd64'),0o644);
  const r=f.run(['status']);assert.equal(r.status,1);assert.match(r.stderr,/Failed to start.*EACCES/);assert.equal(r.record,null);
});
test('actual forwarded SIGTERM terminates owned native child and reports 143', async t=>{
  const f=fixture(t), p=spawn(process.execPath,[path.join(f.dir,'fabric.js'),'status'],{env:{...f.clean,WAIT36:'1'},stdio:['ignore','pipe','pipe']});
  let output='',err='';const timeout=setTimeout(()=>p.kill('SIGKILL'),4000);
  p.stderr.on('data',b=>{err+=b});p.stdout.on('data',b=>{output+=b;if(output.includes('READY36'))p.kill('SIGTERM')});
  const result=await new Promise((resolve,reject)=>{p.once('error',reject);p.once('exit',(code,signal)=>resolve({code,signal}))});
  clearTimeout(timeout);assert.match(output,/READY36/);assert.equal(result.code,143,err);assert.equal(result.signal,null);
});
test('actual postinstall fails on absent required sentry without a success claim', t=>{
  const f=fixture(t);fs.unlinkSync(path.join(f.dir,'fabric-sentry-linux-amd64'));
  const r=f.run([], {}, 'download');assert.equal(r.status,1);assert.match(r.stderr,/Missing sentry/);assert.doesNotMatch(r.stdout,/check complete/);
});
