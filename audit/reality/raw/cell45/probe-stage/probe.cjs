'use strict';
const fs=require('fs'),path=require('path'),os=require('os'),vm=require('vm'),net=require('net'),https=require('https'),http=require('http'),tls=require('tls'),cp=require('child_process'),assert=require('assert').strict;
const source=fs.readFileSync(path.join(__dirname,'fabric-cell.js'),'utf8');
const scratch=fs.mkdtempSync(path.join(os.tmpdir(),'cell45-probe-'));
const children=[],servers=[],sockets=new Set(),outcomes=[];
const cert=path.join(scratch,'cert.pem'),key=path.join(scratch,'key.pem');
const fixture=path.join(scratch,'synthetic-child');
const delay=ms=>new Promise(r=>setTimeout(r,ms));
function track(s){servers.push(s);s.on('connection',c=>{sockets.add(c);c.on('close',()=>sockets.delete(c));});return s;}
async function listen(s){await new Promise((r,j)=>{s.once('error',j);s.listen(0,'127.0.0.1',r);});return s.address().port;}
async function freePort(){const s=net.createServer();const p=await listen(s);await new Promise(r=>s.close(r));return p;}
function checkHost(h){assert(['127.0.0.1','localhost','::1'].includes(h),'external network forbidden');}
function getGuard(original){return (u,opts,cb)=>{checkHost(typeof u==='object'&&!(u instanceof URL)?u.hostname||u.host:new URL(u).hostname);return original(u,opts,cb);};}
function load(mode,timeout=800){
 const state=path.join(scratch,mode);fs.mkdirSync(state);
 const env={PATH:process.env.PATH,HOME:scratch,FABRIC_STATE_DIR:state,TLS_CERT_PATH:cert,FABRIC_STARTUP_TIMEOUT_MS:String(timeout),CELL45_MODE:mode,CELL45_CERT:cert,CELL45_KEY:key};
 const fake={env,pid:process.pid,platform:'linux',arch:'x64',argv:['node','fabric'],stderr:{write(){}},exitCode:0};
 const logs=[],module={exports:{}};
 const context=vm.createContext({module,__dirname:path.join(scratch,'package','bin'),process:fake,console:{log(...x){logs.push(x.join(' '));},error(...x){logs.push(x.join(' '));}},Buffer,URL,setTimeout,clearTimeout,setInterval,clearInterval,require:n=>{
  if(n==='../install')return {ensureBinary:async(prefix,min)=>{assert.equal(prefix,'fabric-server');assert.equal(min,5);return fixture;}};
  if(n==='child_process')return{spawn:(file,args,opts)=>{assert.equal(file,fixture);assert.deepEqual(Array.from(args),[]);assert.notEqual(opts.env.NEXUS_DISABLE_TLS,'true');assert.notEqual(opts.env.FABRIC_ALLOW_INSECURE_CORE,'true');const c=cp.spawn(file,args,opts);children.push(c);return c;}};
  if(n==='https')return{...https,get:getGuard(https.get.bind(https))};
  if(n==='http')return{...http,get:getGuard(http.get.bind(http))};
  if(n==='net')return{...net,connect:opts=>{checkHost(opts.host);return net.connect(opts);}};
  if(n==='tls')return{...tls,connect:opts=>{checkHost(opts.host);return tls.connect(opts);}};
  return require(n);
 }});
 vm.runInContext(source+'\nmodule.exports={tryElectMaster,cWS};',context,{filename:'fabric-cell.js'});
 return {api:module.exports,env,state,logs};
}
async function reap(child){
 if(child.exitCode===null&&child.signalCode===null){const exited=new Promise(r=>child.once('exit',r));child.kill('SIGKILL');await Promise.race([exited,delay(1000)]);}
 assert(child.exitCode!==null||child.signalCode!==null,'child must be reaped');
}
async function election(mode,expectOwned){
 const loaded=load(mode),port=await freePort(),started=Date.now();let result,error;
 try{result=await loaded.api.tryElectMaster(port,'synthetic-owner');}catch(e){error=e.message;}
 const elapsedMs=Date.now()-started,child=children.at(-1),stateExists=fs.existsSync(path.join(loaded.state,'core-state.json'));
 if(expectOwned){assert.equal(result?.owned,true);assert.equal(stateExists,true);}else{assert.equal(result,undefined);assert.equal(stateExists,false);assert(error);}
 if(mode==='late-health')assert(elapsedMs>800,'late valid response must actually exceed deadline');
 await reap(child);
 return {case:mode,configuredDeadlineMs:800,elapsedMs,owned:result?.owned||false,error,stateExists,childExitCode:child.exitCode,childSignalCode:child.signalCode,childReaped:true,logs:loaded.logs};
}
async function ws(mode){
 const loaded=load(mode);let closed=false;
 const server=track(net.createServer(socket=>{socket.once('data',()=>{if(mode==='ws-early-close'){socket.end();closed=true;}else socket.write('HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n');});}));
 const port=await listen(server);let settled=false;
 const attempt=loaded.api.cWS('http://127.0.0.1:'+port,'synthetic-core-token','example.invalid:443').then(api=>{settled=true;return {kind:'resolved',api};},e=>{settled=true;return{kind:'rejected',message:e.message};});
 const result=await Promise.race([attempt,delay(350).then(()=>({kind:'pending'}))]);
 if(mode==='ws-upgrade-control'){assert.equal(result.kind,'resolved');result.api.socket.destroy();}else{assert.equal(closed,true);assert.equal(result.kind,'pending');}
 return {case:mode,observationWindowMs:350,peerClosed:closed,outcome:result.kind,promiseSettled:settled};
}
(async()=>{
 let ok=true,cleanup={};
 try{
  const p=cp.spawnSync('openssl',['req','-x509','-newkey','rsa:2048','-nodes','-days','1','-subj','/CN=localhost','-addext','subjectAltName=DNS:localhost,IP:127.0.0.1','-keyout',key,'-out',cert],{encoding:'utf8',timeout:15000});assert.equal(p.status,0,p.stderr);
  fs.writeFileSync(fixture,'#!'+process.execPath+'\n'+String.raw`
const fs=require('fs'),https=require('https');
if(process.env.CELL45_MODE==='child-exits')process.exit(9);
https.createServer({cert:fs.readFileSync(process.env.CELL45_CERT),key:fs.readFileSync(process.env.CELL45_KEY)},(q,r)=>{
 r.writeHead(200,{'content-type':'application/json'});r.flushHeaders();
 setTimeout(()=>r.end(JSON.stringify({status:'ok',nexus_id:process.env.NEXUS_ID})),process.env.CELL45_MODE==='late-health'?900:0);
}).listen(Number(process.env.NEXUS_PORT),'127.0.0.1');
`,{mode:0o755});
  for(const [mode,owned] of [['normal-health',true],['late-health',true],['child-exits',false]])outcomes.push(await election(mode,owned));
  outcomes.push(await ws('ws-upgrade-control'));outcomes.push(await ws('ws-early-close'));
 }catch(e){ok=false;outcomes.push({harnessError:e.stack});}
 finally{
  for(const c of children)await reap(c);
  for(const s of sockets)s.destroy();
  await Promise.all(servers.map(s=>new Promise(r=>s.listening?s.close(r):r())));
  cleanup={children:children.map(c=>({pid:c.pid,exitCode:c.exitCode,signalCode:c.signalCode})),allChildrenReaped:children.every(c=>c.exitCode!==null||c.signalCode!==null),openFixtureSockets:sockets.size};
  fs.rmSync(scratch,{recursive:true,force:true});cleanup.scratchRemoved=!fs.existsSync(scratch);
 }
 console.log(JSON.stringify({schema:'cell45.lifecycle-probe.v1',ok,outcomes,cleanup,limits:{jobs:1,cpuAffinity:'driver-enforced two CPUs',publicNetwork:false,nativeRelease:false,syntheticChild:true}},null,2));
 process.exitCode=ok&&cleanup.allChildrenReaped&&cleanup.scratchRemoved?0:1;
})();
