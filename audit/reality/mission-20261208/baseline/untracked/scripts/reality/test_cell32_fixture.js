#!/usr/bin/env node
'use strict';
// Test-only VM seams replace native binaries and prohibit non-loopback traffic.
// The production downloader still uses real Node streams and local HTTPS.
const assert=require('assert').strict,fs=require('fs'),path=require('path'),os=require('os');
const vm=require('vm'),crypto=require('crypto'),http=require('http'),https=require('https'),net=require('net');
const cp=require('child_process');
const [sourceRoot,scenario,cert,key]=process.argv.slice(2);
const root=fs.mkdtempSync(path.join(os.tmpdir(),'cell32-fixture-'));
const servers=[],sockets=new Set(),children=[],requests=[],binds=[],logs=[];
const digest=b=>crypto.createHash('sha256').update(b).digest('hex');
const artifact=Buffer.alloc(1024*1024,0x32);artifact.write('\x7fELF',0,'binary');
const pin=digest(artifact),state=path.join(root,'state'),pkg=path.join(root,'package');
fs.mkdirSync(state);fs.mkdirSync(path.join(pkg,'bin'),{recursive:true});
const env={PATH:process.env.PATH,HOME:root,FABRIC_STATE_DIR:state,FABRIC_SHA256:pin,FABRIC_SERVER_SHA256:pin,
  FABRIC_STARTUP_TIMEOUT_MS:'700',NODE_EXTRA_CA_CERTS:cert,CELL32_CERT:cert,CELL32_KEY:key};
function track(server){
  servers.push(server);server.on('connection',s=>{sockets.add(s);s.on('close',()=>sockets.delete(s));});return server;
}
async function listen(server){await new Promise((res,rej)=>{server.once('error',rej);server.listen(0,'127.0.0.1',res);});return server.address().port;}
async function freePort(){const s=net.createServer();const p=await listen(s);await new Promise(r=>s.close(r));return p;}
function guardGet(original){return function(url,options,callback){
  // Exact synthetic hostname for the legacy health TLS branch. The socket is
  // still loopback and normal hostname/certificate checks remain in force.
  if(url&&typeof url==='object'&&url.host==='ourproxy.sryze.cc'){
    url={...url,host:'127.0.0.1',servername:'ourproxy.sryze.cc'};
  }else if(url&&typeof url==='object'&&url.hostname==='ourproxy.sryze.cc'){
    url={...url,hostname:'127.0.0.1',servername:'ourproxy.sryze.cc'};
  }
  const host=typeof url==='object'&&!(url instanceof URL)?(url.hostname||url.host):new URL(url).hostname;
  if(!['127.0.0.1','localhost','::1'].includes(host))throw Error('Fixture forbids external network: '+host);
  requests.push(String(url));return original(url,options,callback);
};}
const safeHTTPS={...https,get:guardGet(https.get.bind(https))};
const safeHTTP={...http,get:guardGet(http.get.bind(http)),createServer(...args){
  const s=track(http.createServer(...args)),original=s.listen;
  // Observe requested addresses but never expose even a broken baseline to LAN.
  s.listen=function(port,host,cb){binds.push({port,host});return original.call(s,
    (port===1080||port===1081)?0:port,['0.0.0.0','::'].includes(host)?'127.0.0.1':host,cb);};
  return s;
}};
const fakeProcess={env,argv:['node','fabric'],pid:process.pid,platform:'linux',arch:'x64',exitCode:0,
  stderr:{write:d=>logs.push(String(d))},exit:code=>{throw Error('process.exit('+code+')');}};
const output={log:(...a)=>logs.push(a.join(' ')),error:(...a)=>logs.push(a.join(' '))};
function loadInstaller(){
  const source=fs.readFileSync(path.join(sourceRoot,'packages/fabric-cell/install.js'),'utf8')
    .replace(/^install\(\);\s*$/m,''); // Prevent only the legacy unconditional hook in test VM.
  const module={exports:{}};
  const context=vm.createContext({require:n=>n==='https'?safeHTTPS:n==='http'?safeHTTP:require(n),
    module,__dirname:pkg,process:fakeProcess,console:output,Buffer,URL,AbortController,
    setTimeout:(f,ms,...a)=>setTimeout(f,scenario==='download-deadline'&&ms===30000?100:ms,...a),clearTimeout});
  vm.runInContext(source+'\nmodule.exports={dl,install,binName,ensureBinary:typeof ensureBinary==="function"?ensureBinary:undefined};',context);
  return module.exports;
}
let fixtureBinary;
function loadCLI(realInstaller=false){
  const module={exports:{}};
  const installer=loadInstaller();
  const context=vm.createContext({require:n=>{
    if(n==='../install')return realInstaller?installer:{...installer,ensureBinary:async()=>fixtureBinary};
    if(n==='https')return safeHTTPS;if(n==='http')return safeHTTP;
    if(n==='child_process')return{spawn:(file,args,opts)=>{
      assert.equal(file,fixtureBinary,'only test-native child may execute');
      const c=cp.spawn(file,args,opts);children.push(c);return c;
    }};
    return require(n);
  },module,__dirname:path.join(pkg,'bin'),process:fakeProcess,console:output,Buffer,URL,
  setTimeout:(f,ms,...a)=>setTimeout(f,ms===1000?10:ms,...a),clearTimeout,setInterval:()=>0,clearInterval});
  let source=fs.readFileSync(path.join(sourceRoot,'packages/fabric-cell/bin/fabric-cell.js'),'utf8');
  const legacy=!source.includes("require('../install')");
  vm.runInContext(source+'\nmodule.exports={tryHealth,tryElectMaster,startProxy,resolveCore,main,cWS,ensureBinary};',context);
  if(legacy&&!realInstaller)vm.runInContext('ensureBinary=async()=>__fixtureBinary;',Object.assign(context,{__fixtureBinary:fixtureBinary}));
  return{api:module.exports,context};
}
async function cdn(){
  let count=0;
  const s=track(https.createServer({cert:fs.readFileSync(cert),key:fs.readFileSync(key)},(q,r)=>{
    count++;
    if(q.url==='/relative'){r.writeHead(302,{location:'./artifact'});r.end();}
    else if(q.url==='/absolute'){r.writeHead(307,{location:'https://127.0.0.1:'+s.address().port+'/relative'});r.end();}
    else if(q.url==='/loop'){r.writeHead(302,{location:'/loop'});r.end();}
    else if(q.url==='/downgrade'){r.writeHead(302,{location:'http://127.0.0.1:1/artifact'});r.end();}
    else if(q.url==='/missing'){r.writeHead(302);r.end();}
    else if(q.url==='/404'){r.writeHead(404);r.end('not found');}
    else if(q.url==='/short'){r.end(artifact.subarray(0,16));}
    else if(q.url==='/html'){r.end(Buffer.alloc(artifact.length,0x3c));}
    else if(q.url==='/truncated'){r.writeHead(200,{'content-length':artifact.length});r.write(artifact.subarray(0,16));setTimeout(()=>r.destroy(),10);}
    else if(q.url==='/slow'){r.writeHead(200);r.write(artifact.subarray(0,16));}
    else r.end(artifact);
  }));
  const port=await listen(s);return{url:'https://127.0.0.1:'+port,count:()=>count};
}
function noTemps(){assert.deepEqual(fs.readdirSync(path.join(pkg,'bin')).filter(f=>f.includes('.tmp.')),[]);}
async function downloadCase(){
  const a=loadInstaller(),server=await cdn(),dest=path.join(pkg,'bin','native');
  const old=Buffer.from('existing-cache-preserve');fs.writeFileSync(dest,old);
  const routes={'download-relative':'relative','download-absolute':'absolute','download-loop':'loop',
    'download-downgrade':'downgrade','download-missing-location':'missing','download-404':'404',
    'download-short':'short','download-html':'html','download-truncated':'truncated','download-deadline':'slow'};
  let url=server.url+'/'+(routes[scenario]||'artifact'),expected=pin;
  if(scenario==='download-wrong-pin')expected='0'.repeat(64);
  if(scenario==='download-html')expected=digest(Buffer.alloc(artifact.length,0x3c));
  if(scenario==='download-plain-http')url=url.replace('https:','http:');
  if(scenario==='download-untrusted-tls'){
    // This certificate is intentionally not trusted in this child invocation.
    assert(!process.env.NODE_EXTRA_CA_CERTS);env.NODE_TLS_REJECT_UNAUTHORIZED='0';
  }
  if(['download-relative','download-absolute','download-success','download-concurrent'].includes(scenario)){
    if(scenario==='download-concurrent')await Promise.all([
      a.dl(server.url+'/relative',dest,expected,1024*1024),a.dl(server.url+'/absolute',dest,expected,1024*1024)]);
    else await a.dl(url,dest,expected,1024*1024);
    assert.equal(digest(fs.readFileSync(dest)),pin);assert.equal(fs.statSync(dest).mode&0o777,0o755);
  }else{
    await assert.rejects(a.dl(url,dest,expected,1024*1024));
    assert.deepEqual(fs.readFileSync(dest),old);
    if(scenario==='download-loop')assert(server.count()<=6,'redirects bounded');
  }
  noTemps();
}
async function installCase(){
  const a=loadInstaller(),name=a.binName('fabric-sentry'),dest=path.join(pkg,'bin',name),server=await cdn();
  env.FABRIC_CDN=server.url;
  if(scenario==='cache-valid'||scenario==='cache-no-pin'||scenario==='cache-wrong-pin')fs.writeFileSync(dest,artifact);
  if(scenario==='cache-invalid-preserved'){
    fs.writeFileSync(dest,Buffer.alloc(artifact.length,0x56));env.FABRIC_SHA256='0'.repeat(64);
  }
  if(scenario==='cache-repair')fs.writeFileSync(dest,Buffer.alloc(artifact.length,0x56));
  if(scenario==='cache-no-pin')delete env.FABRIC_SHA256;
  if(scenario==='cache-wrong-pin')env.FABRIC_SHA256='0'.repeat(64);
  if(scenario==='cache-symlink'){
    fs.writeFileSync(path.join(root,'keep'),artifact);fs.symlinkSync(path.join(root,'keep'),dest);
  }
  const before=fs.existsSync(dest)?fs.readFileSync(dest):null;
  if(['cache-valid','cache-repair','mirror-runtime','mirror-postinstall'].includes(scenario)){
    if(scenario==='mirror-runtime')await loadCLI(true).api.ensureBinary('fabric-sentry',1);
    else if(a.ensureBinary&&scenario!=='mirror-postinstall')await a.ensureBinary('fabric-sentry',1);
    else await a.install();
    assert.equal(digest(fs.readFileSync(dest)),pin);
    assert.equal(server.count(),scenario==='cache-valid'?0:1);
  }else{
    await assert.rejects(a.ensureBinary?a.ensureBinary('fabric-sentry',1):a.install());
    if(before)assert.deepEqual(fs.readFileSync(dest),before);
    if(scenario==='cache-no-pin'||scenario==='cache-symlink')assert.equal(server.count(),0);
  }
  noTemps();
}
function nativeFixture(){
  fixtureBinary=path.join(root,'native-fixture');
  fs.writeFileSync(fixtureBinary,'#!'+process.execPath+'\n'+String.raw`
const fs=require('fs'),https=require('https');
fs.writeFileSync(process.env.CELL32_ENV,JSON.stringify(process.env));
if(process.env.CELL32_MODE==='exit')process.exit(9);
if(process.env.CELL32_MODE==='idle')setInterval(()=>{},1000);
else https.createServer({cert:fs.readFileSync(process.env.CELL32_CERT),key:fs.readFileSync(process.env.CELL32_KEY)},(q,r)=>{
  r.setHeader('content-type','application/json');
  r.end(JSON.stringify({status:'ok',nexus_id:process.env.CELL32_MODE==='wrong-id'?'unrelated':process.env.NEXUS_ID}));
}).listen(Number(process.env.NEXUS_PORT),'127.0.0.1');
`,{mode:0o755});
  env.CELL32_ENV=path.join(root,'child-env.json');env.TLS_CERT_PATH=cert;
}
async function electionCase(){
  nativeFixture();
  if(scenario==='election-spawn-error')fixtureBinary=path.join(root,'missing-native-fixture');
  const {api}=loadCLI(),port=await freePort();
  const sentinel=JSON.stringify({note:'existing-state',token:'preserve-private-token'});
  const stateFile=path.join(state,'core-state.json');fs.writeFileSync(stateFile,sentinel);
  if(scenario==='election-opt-out'){env.NEXUS_DISABLE_TLS='true';env.FABRIC_ALLOW_INSECURE_CORE='true';}
  if(scenario==='election-exit')env.CELL32_MODE='exit';
  if(scenario==='election-timeout')env.CELL32_MODE='idle';
  if(scenario==='election-wrong-id')env.CELL32_MODE='wrong-id';
  if(scenario==='election-port-busy'){const s=track(http.createServer((q,r)=>r.end('{"status":"ok","nexus_id":"nexus-'+port+'"}')));await new Promise(r=>s.listen(port,'127.0.0.1',r));}
  if(scenario==='election-success'){
    const m=await api.tryElectMaster(port,'owner-secret');
    assert.equal(m.owned,true);assert(m.child.pid>0);assert.equal(m.child.exitCode,null);
    const childEnv=JSON.parse(fs.readFileSync(env.CELL32_ENV));
    assert.notEqual(childEnv.NEXUS_DISABLE_TLS,'true');assert.notEqual(childEnv.FABRIC_ALLOW_INSECURE_CORE,'true');
    const saved=JSON.parse(fs.readFileSync(stateFile));assert.equal(saved.from,m.child.pid);
    assert.equal(saved.token,'preserve-private-token');assert.equal(fs.statSync(stateFile).mode&0o777,0o600);
  }else{
    await assert.rejects(api.tryElectMaster(port,'owner-secret'));
    assert.equal(fs.readFileSync(stateFile,'utf8'),sentinel);
    if(scenario==='election-opt-out'||scenario==='election-port-busy')assert.equal(children.length,0);
    if(children.length)assert(children[0].exitCode!==null||children[0].signalCode!==null,'failed startup child reaped');
  }
}
async function healthCase(){
  const {api}=loadCLI();let status=200,body='{"status":"ok","nexus_id":"expected"}';
  if(scenario==='health-status')status=503;
  if(scenario==='health-substring')body='not ok';
  if(scenario==='health-wrong-id')body='{"status":"ok","nexus_id":"other"}';
  const handler=(q,r)=>{r.writeHead(status);r.end(body);};
  const untrusted=scenario==='health-untrusted';
  const s=track(untrusted?https.createServer({cert:fs.readFileSync(cert),key:fs.readFileSync(key)},handler):http.createServer(handler));
  const port=await listen(s);
  if(!untrusted)env.FABRIC_TLS='false';
  const result=await api.tryHealth((untrusted?'ourproxy.sryze.cc':'127.0.0.1')+':'+port,{expectedId:'expected'});
  assert.equal(result,scenario==='health-valid');
}
async function mainCase(){
  const {api,context}=loadCLI();
  const device=scenario.replace('capacity-','');
  const info={type:device,canMaster:false,desc:'fixture',ramMB:65536,cpuCount:4};
  context.__info=info;context.__joined=[];
  vm.runInContext('detectPlatform=()=>__info;tryHealth=async()=>true;joinCore=async(...args)=>__joined.push(args);',context);
  fakeProcess.argv=['node','fabric','https://localhost:1234','PRIVATE-CORE-CREDENTIAL'];
  await api.main();
  assert.equal(context.__joined.length,1);
  const offer=context.__joined[0][4];
  assert(!/(?:^|,)(bw|disk)=/.test(offer.SENTRY_OFFERING),'unmeasured offers omitted');
  assert.equal(offer.SENTRY_DISABLE_STORAGE,'true');
  assert(offer.SENTRY_CAPACITY_STATUS.includes('disk=unavailable,bw=unavailable'));
  assert(!logs.join('\n').includes('PRIVATE-CORE-CRE'),'credential never logged');
}
async function phoneMainCase(){
  const {api,context}=loadCLI();context.__proxy=[];
  vm.runInContext('detectPlatform=()=>({type:"phone",canMaster:false,desc:"fixture"});startProxy=async(...args)=>__proxy.push(args);',context);
  fakeProcess.argv=['node','fabric','https://localhost:1234','PRIVATE-CORE-CREDENTIAL'];
  await api.main();assert.equal(context.__proxy.length,1);
  const opts=context.__proxy[0][2];
  assert.equal(opts.listen||'127.0.0.1:1080','127.0.0.1:1080');
  assert.equal(opts.pac||(opts.phone?'0.0.0.0:1081':'127.0.0.1:1081'),'127.0.0.1:1081');
  assert(!logs.join('\n').includes('PRIVATE-CORE-CRE'));
}
async function proxyCase(){
  const {api}=loadCLI();let calls=0;
  // Core is a real local HTTP WebSocket-upgrade endpoint; only loopback sockets.
  const core=track(http.createServer());core.on('upgrade',(q,s)=>{
    calls++;assert.equal(q.headers.authorization,'Bearer CORE-OWNER-SECRET');
    s.write('HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n');
  });
  const corePort=await listen(core);
  const opts={};let result;
  if(scenario==='proxy-remote-no-optin')opts.listen='0.0.0.0:1080';
  if(scenario==='proxy-remote-no-auth'){opts.listen='0.0.0.0:1080';opts.allowRemote=true;}
  if(scenario==='proxy-reuse-core-token'){opts.listen='0.0.0.0:1080';opts.allowRemote=true;opts.authToken='CORE-OWNER-SECRET';}
  if(['proxy-remote-no-optin','proxy-remote-no-auth','proxy-reuse-core-token'].includes(scenario)){
    await assert.rejects(Promise.resolve().then(()=>api.startProxy('http://127.0.0.1:'+corePort,'CORE-OWNER-SECRET',opts)));
    assert.equal(binds.length,0);return;
  }
  if(scenario==='proxy-remote-auth'){opts.listen='0.0.0.0:1080';opts.allowRemote=true;opts.authToken='separate-proxy-secret';}
  if(scenario==='proxy-bind-failure'){
    const occupied=track(net.createServer()),busyPort=await listen(occupied),unusedPort=await freePort();
    opts.listen='127.0.0.1:'+unusedPort;opts.pac='127.0.0.1:'+busyPort;
    await assert.rejects(api.startProxy('http://127.0.0.1:'+corePort,'CORE-OWNER-SECRET',opts));
    const probe=track(net.createServer());
    await new Promise((resolve,reject)=>{probe.once('error',reject);probe.listen(unusedPort,'127.0.0.1',resolve);});
    return;
  }
  result=await api.startProxy('http://127.0.0.1:'+corePort,'CORE-OWNER-SECRET',opts);
  assert(result&&result.server,'listeners returned for lifecycle management');
  assert.equal(binds[0].host,opts.listen?'0.0.0.0':'127.0.0.1');assert.equal(binds[1].host,'127.0.0.1');
  if(scenario==='proxy-remote-auth'){
    const request=auth=>new Promise((resolve,reject)=>{
      const s=net.connect(result.server.address().port,'127.0.0.1');s.on('error',reject);
      s.on('connect',()=>s.write('CONNECT example.invalid:443 HTTP/1.1\r\nHost: example.invalid:443\r\n'+(auth?'Proxy-Authorization: Basic '+Buffer.from('fabric:'+auth).toString('base64')+'\r\n':'')+'\r\n'));
      s.once('data',b=>{s.destroy();resolve(b.toString());});
    });
    assert((await request()).startsWith('HTTP/1.1 407'));assert.equal(calls,0);
    assert((await request('wrong-password')).startsWith('HTTP/1.1 407'));assert.equal(calls,0);
    assert((await request(opts.authToken)).startsWith('HTTP/1.1 200'));assert.equal(calls,1);
  }
  assert(!logs.join('\n').includes('CORE-OWNER-SECRET'));assert(!logs.join('\n').includes('separate-proxy-secret'));
}
async function helpCase(){
  const {api}=loadCLI();fakeProcess.argv=['node','fabric','--help'];await api.main();
  const help=logs.join('\n');assert(help.includes('npm install -g @fancide/fabric'));
  assert(help.includes('FABRIC_SHA256'));assert(help.includes('FABRIC_SERVER_SHA256'));
  assert(help.includes('no local proxy'));assert(help.includes('no sentry'));assert(help.includes('unavailable'));
  assert.equal(fs.readdirSync(state).length,0,'help does not initialize credentials');
}
(async()=>{
  try{
    if(scenario.startsWith('download-'))await downloadCase();
    else if(scenario.startsWith('cache-')||scenario.startsWith('mirror-'))await installCase();
    else if(scenario.startsWith('election-'))await electionCase();
    else if(scenario.startsWith('health-'))await healthCase();
    else if(scenario.startsWith('capacity-'))await mainCase();
    else if(scenario==='phone-main-default')await phoneMainCase();
    else if(scenario.startsWith('proxy-'))await proxyCase();
    else if(scenario==='help')await helpCase();
    else throw Error('Unknown fixture scenario');
    console.log(JSON.stringify({scenario,passed:true}));
  }catch(e){process.exitCode=1;console.error(e.stack);}
  finally{
    for(const c of children)if(c.exitCode===null&&c.signalCode===null)c.kill('SIGKILL');
    for(const s of sockets)s.destroy();for(const s of servers)s.close();
    fs.rmSync(root,{recursive:true,force:true});
  }
})().then(()=>process.exit(process.exitCode||0));
