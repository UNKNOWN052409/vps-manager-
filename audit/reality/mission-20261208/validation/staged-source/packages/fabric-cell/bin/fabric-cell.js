#!/usr/bin/env node
/**
 * Fabric v4.0.0 — Universal Compute OS
 * Zero Go. Zero git. One npm install.
 *
 * USAGE:
 *   npm install -g @fancide/fabric
 *   fabric [<stable-cf-url>] [<token>]
 *
 * Auto-Detection & Decision:
 *   • Modal (Zo)  → Cell (cannot be master, ephemeral)
 *   • Real VPS    → tries to be master, else Cell
 *   • Laptop      → Cell
 *   • Phone       → Local HTTP CONNECT/PAC (no sentry)
 *
 * Each node keeps its own token (~/.fabric/token); joining requires a Core-issued token.
 * First capable node claims master automatically.
 * Phone proxy requires access to the configured Core.
 */

const {spawn}=require('child_process');
const https=require('https'),http=require('http');
const net=require('net'),tls=require('tls'),crypto=require('crypto');
const path=require('path'),fs=require('fs'),os=require('os');

const {ensureBinary}=require('../install');
const STATE_DIR=process.env.FABRIC_STATE_DIR||path.join(os.homedir(),'.fabric');

// ═══════════════════════════════════════════════════════
// UTILITY FUNCTIONS
// ═══════════════════════════════════════════════════════

function getLocalIP(){for(const l of Object.values(os.networkInterfaces()))for(const n of l||[])if(n.family==='IPv4'&&!n.internal)return n.address;return'127.0.0.1';}

// ═════════════════════════════════════════════════════════
// PLATFORM DETECTION
// ═════════════════════════════════════════════════════════

function detectPlatform(){
  const p=process.platform;
  const h=os.hostname().toLowerCase();
  const hasModal=!!(process.env.MODAL_CONTAINER_ID||process.env.ZO_COMPUTER);
  const isPhone=!!(p==='android'||process.env.TERMUX_VERSION||(p==='linux'&&!fs.existsSync('/proc/1/stat')));

  if(isPhone||p==='android')return{type:'phone',canMaster:false,desc:'📱 Phone'};
  if(hasModal||h.includes('modal')||h.includes('sandbox'))return{type:'modal',canMaster:false,desc:'☁️ Modal (Zo)'};
  if(p==='win32')return{type:'laptop',canMaster:false,desc:'💻 Windows'};
  if(p==='darwin')return{type:'laptop',canMaster:true,desc:'🍎 macOS'};
  // Linux — check RAM/CPU for VPS vs tiny
  let ramMB=0;
  try{const m=fs.readFileSync('/proc/meminfo','utf8').match(/MemTotal:\s+(\d+)/);if(m)ramMB=parseInt(m[1])/1024;}catch(e){}
  const cpuCount=os.cpus().length;
  if(ramMB>1024&&cpuCount>1)return{type:'vps',canMaster:true,desc:'🖥️ VPS',ramMB,cpuCount};
  return{type:'tiny',canMaster:true,desc:'📦 Tiny Linux',ramMB,cpuCount};
}

// ═════════════════════════════════════════════════════════
// TOKEN MANAGEMENT
// ═════════════════════════════════════════════════════════

function getOrCreateToken(){
  fs.mkdirSync(STATE_DIR,{recursive:true});
  const tf=path.join(STATE_DIR,'token');
  if(fs.existsSync(tf))return fs.readFileSync(tf,'utf8').trim();
  const tok=crypto.randomBytes(32).toString('hex');
  fs.writeFileSync(tf,tok,'utf8');fs.chmodSync(tf,0o600);
  return tok;
}

function getOrCreateShareToken(){
  const sf=path.join(STATE_DIR,'share-token');
  if(fs.existsSync(sf))return fs.readFileSync(sf,'utf8').trim();
  const tok=crypto.randomBytes(16).toString('hex');
  fs.writeFileSync(sf,tok,'utf8');fs.chmodSync(sf,0o600);
  return tok;
}

async function tryHealth(addr,options={}){
  try{
    const resolved=resolveCore(addr),proto=resolved.tls?https:http;
    return await new Promise(resolve=>{
      const remaining=options.deadline==null?1000:options.deadline-Date.now();
      if(remaining<=0)return resolve(false);
      const opts={hostname:options.local?'127.0.0.1':resolved.h,port:resolved.p,path:'/health',timeout:Math.min(1000,Math.max(1,remaining))};
      if(resolved.tls){
        opts.servername=resolved.h;
        opts.rejectUnauthorized=true;
        const caFile=options.caFile||process.env.FABRIC_CA_FILE;
        if(caFile)opts.ca=fs.readFileSync(caFile);
      }
      let settled=false,deadlineTimer;
      const finish=value=>{if(settled)return;settled=true;if(deadlineTimer)clearTimeout(deadlineTimer);resolve(value);};
      const req=proto.get(opts,res=>{
        let body='';
        res.on('error',()=>finish(false));
        res.on('aborted',()=>finish(false));
        res.on('data',chunk=>{body+=chunk;if(body.length>65536){res.destroy();finish(false);}});
        res.on('end',()=>{
          try{
            const health=JSON.parse(body);
            finish(Date.now()<=(options.deadline||Infinity)&&res.statusCode===200&&health.status==='ok'&&(!options.expectedId||health.nexus_id===options.expectedId));
          }catch(e){finish(false);}
        });
      });
      req.on('error',()=>finish(false));
      req.on('timeout',()=>{req.destroy();finish(false);});
      if(options.deadline!=null)deadlineTimer=setTimeout(()=>{req.destroy();finish(false);},Math.max(1,remaining));
    });
  }catch(e){return false;}
}

function assertPortFree(port){
  return new Promise((resolve,reject)=>{
    const probe=net.createServer();
    probe.once('error',reject);
    probe.listen(port,'127.0.0.1',()=>probe.close(resolve));
  });
}

async function stopOwnedChild(child){
  if(!child.pid||child.exitCode!==null||child.signalCode!==null)return;
  await new Promise(resolve=>{
    const timer=setTimeout(()=>{child.kill('SIGKILL');resolve();},1500);
    child.once('exit',()=>{clearTimeout(timer);resolve();});
    child.kill('SIGTERM');
  });
}

async function tryElectMaster(port,token){
  port=Number(port);
  if(!Number.isInteger(port)||port<1||port>65535)throw Error('Invalid Core port');
  // The launcher never opts into plaintext, including when a debug environment
  // is inherited. An explicitly started debug Core can still be joined by URL.
  if(process.env.NEXUS_DISABLE_TLS==='true')throw Error('Auto-election requires TLS; unset NEXUS_DISABLE_TLS');
  const coreState=path.join(STATE_DIR,'core-state.json');
  let knownMaster;
  try{knownMaster=JSON.parse(fs.readFileSync(coreState,'utf8'));}catch(e){}
  if(knownMaster&&knownMaster.addr&&await tryHealth(knownMaster.addr,{
    caFile:knownMaster.caFile,expectedId:knownMaster.nexusId,local:knownMaster.local===true
  }))return{...knownMaster,owned:false};
  const bp=await ensureBinary('fabric-server',5);
  // A pre-existing listener must never be mistaken for our newly spawned Core.
  await assertPortFree(port);
  const nexusId=process.env.NEXUS_ID||'nexus-'+port;
  const healthHost=process.env.FABRIC_CORE_HOST||'localhost';
  const caFile=process.env.TLS_CERT_PATH||path.join(STATE_DIR,'data',nexusId,'nexus-cert.pem');
  const child=spawn(bp,[],{stdio:['ignore','ignore','pipe'],env:{...process.env,
    FABRIC_STATE_DIR:STATE_DIR,NEXUS_ID:nexusId,NEXUS_AUTH_TOKEN:token,NEXUS_PORT:String(port)}});
  let startupError=null,exited=false,ready=false;
  child.on('error',e=>{startupError=e;});
  child.on('exit',(code,signal)=>{
    exited=true;
    if(ready){console.error('[fabric] Owned Core exited ('+(signal||code)+').');process.exitCode=1;}
  });
  if(child.stderr)child.stderr.on('data',d=>process.stderr.write(d));
  const requested=Number(process.env.FABRIC_STARTUP_TIMEOUT_MS||20000);
  const timeout=Number.isFinite(requested)?Math.max(100,Math.min(requested,120000)):20000;
  const deadline=Date.now()+timeout;
  try{
    while(Date.now()<deadline){
      if(startupError||exited)throw startupError||Error('Core exited before readiness');
      const alive=await tryHealth('https://'+healthHost+':'+port,{local:true,caFile,expectedId:nexusId,deadline});
      if(alive&&Date.now()<deadline&&!exited&&!startupError&&child.exitCode===null){
        const state={...knownMaster,addr:'https://'+healthHost+':'+port,caFile,nexusId,local:true,from:child.pid};
        fs.mkdirSync(STATE_DIR,{recursive:true});
        const tmp=coreState+'.tmp.'+process.pid+'.'+crypto.randomBytes(8).toString('hex');
        try{fs.writeFileSync(tmp,JSON.stringify(state),{mode:0o600,flag:'wx'});fs.renameSync(tmp,coreState);}
        finally{if(fs.existsSync(tmp))fs.unlinkSync(tmp);}
        ready=true;
        console.error('[fabric] Master ready at',state.addr);
        return{...state,owned:true,child};
      }
      await new Promise(resolve=>setTimeout(resolve,Math.min(250,Math.max(1,deadline-Date.now()))));
    }
    throw Error('Core did not confirm TLS readiness before startup deadline');
  }catch(e){await stopOwnedChild(child);throw e;}
}

// ═════════════════════════════════════════════════════════
// WEB SOCKET PROXY
// ═════════════════════════════════════════════════════════

function wsFr(d){
  const p=Buffer.isBuffer(d)?d:Buffer.from(d),l=p.length;let h;
  if(l<126){h=Buffer.alloc(6);h[0]=0x82;h[1]=0x80|l;crypto.randomBytes(4).copy(h,2);for(let i=0;i<l;i++)p[i]^=h[2+i%4];}
  else if(l<65536){h=Buffer.alloc(8);h[0]=0x82;h[1]=0x80|126;h.writeUInt16BE(l,2);crypto.randomBytes(4).copy(h,4);for(let i=0;i<l;i++)p[i]^=h[4+i%4];}
  else{h=Buffer.alloc(14);h[0]=0x82;h[1]=0x80|127;h.writeBigUInt64BE(BigInt(l),2);crypto.randomBytes(4).copy(h,10);for(let i=0;i<l;i++)p[i]^=h[10+i%4];}
  return Buffer.concat([h,p]);
}
function parseWS(s,onD,onC){
  while(s.b.length>=2){
    let l=s.b[1]&0x7f,o=2,op=s.b[0]&0x0f;
    if(l===126){if(s.b.length<4)return;l=s.b.readUInt16BE(2);o=4;}
    else if(l===127){if(s.b.length<10)return;l=Number(s.b.readBigUInt64BE(2));o=10;}
    const m=(s.b[1]&0x80)!==0;let mask;
    if(m){if(s.b.length<o+4)return;mask=s.b.slice(o,o+4);o+=4;}
    if(s.b.length<o+l)return;let pay=Buffer.from(s.b.slice(o,o+l));s.b=s.b.slice(o+l);
    if(m)for(let i=0;i<pay.length;i++)pay[i]^=mask[i%4];
    if(op===0x8){onC&&onC();return;}if(op===0x9)continue;
    if(op===0x1||op===0x2)onD(pay);
  }
}
function cWS(core,token,target){
  return new Promise((res,rej)=>{
    const{h,p,tls:sec}=resolveCore(core);
    if(/[\r\n]/.test(token))return rej(Error('Invalid Core credential'));
    const options={host:h,port:p};
    if(sec){options.rejectUnauthorized=true;options.servername=net.isIP(h)?undefined:h;if(process.env.FABRIC_CA_FILE)options.ca=fs.readFileSync(process.env.FABRIC_CA_FILE);}
    const sock=sec?tls.connect(options):net.connect(options);
    const key=crypto.randomBytes(16).toString('base64');
    const wsPath='/api/proxy/ws?target='+encodeURIComponent(target);
    let hand=Buffer.alloc(0),ready=false,settled=false,st={b:Buffer.alloc(0)};
    const fail=e=>{if(settled)return;settled=true;try{sock.destroy();}catch(_){}rej(e);};
    const succeed=api=>{if(settled)return;settled=true;res(api);};
    const api={socket:sock,send:b=>{if(!sock.destroyed)sock.write(wsFr(Buffer.from(b)))},close:()=>{try{sock.end()}catch(e){}},onData:null,onClose:null};
    sock.setTimeout(30000);
    sock.on(sec?'secureConnect':'connect',()=>{sock.write('GET '+wsPath+' HTTP/1.1\r\nHost: '+core+'\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: '+key+'\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: omegavps-binary\r\nAuthorization: Bearer '+token+'\r\n\r\n')});
    sock.on('data',c=>{
      if(!ready){hand=Buffer.concat([hand,c]);let i=hand.indexOf('\r\n\r\n');if(i<0)return;let hd=hand.slice(0,i).toString('latin1');if(!hd.startsWith('HTTP/1.1 101')&&!hd.startsWith('HTTP/1.0 101'))return fail(Error(hd.split('\r\n')[0]||'ws fail'));ready=true;let r=hand.slice(i+4);if(r.length){st.b=Buffer.concat([st.b,r]);parseWS(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose())}return succeed(api)}
      st.b=Buffer.concat([st.b,c]);parseWS(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose());
    });
    sock.on('timeout',()=>fail(Error('ws t/o')));
    sock.on('error',fail);sock.on('close',()=>{if(!ready)fail(Error('Core WebSocket closed before upgrade'));else if(api.onClose)api.onClose()});
  });
}

async function startProxy(core,token,opts={}){
  const listen=opts.listen||'127.0.0.1:1080',pacLs=opts.pac||'127.0.0.1:1081';
  const endpoint=value=>{
    const u=new URL('http://'+value),host=u.hostname.replace(/^\[|\]$/g,'');
    if(!u.port||u.username||u.password||u.pathname!=='/')throw Error('Invalid proxy listener');
    return{host,port:Number(u.port),loopback:['127.0.0.1','::1','localhost'].includes(host)};
  };
  const proxy=endpoint(listen),pac=endpoint(pacLs),remote=!proxy.loopback||!pac.loopback;
  const auth=opts.authToken||'';
  if(remote&&(opts.allowRemote!==true||auth.length<16||auth===token))throw Error('Remote proxy requires explicit opt-in and a separate FABRIC_PROXY_AUTH_TOKEN (16+ characters)');
  const expected=crypto.createHash('sha256').update('Basic '+Buffer.from('fabric:'+auth).toString('base64')).digest();
  const authorized=q=>!auth||crypto.timingSafeEqual(expected,crypto.createHash('sha256').update(q.headers['proxy-authorization']||'').digest());
  const server=http.createServer((q,r)=>{r.writeHead(501,{'content-type':'text/plain'});r.end('Fabric: HTTPS CONNECT only.\n');});
  server.on('connect',async(q,client,head)=>{
    let ws;
    client.on('error',()=>{if(ws)ws.close();});
    if(!authorized(q)){client.end('HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm="Fabric"\r\nContent-Length: 0\r\n\r\n');return;}
    try{
      ws=await cWS(core,token,q.url);
      if(client.destroyed){ws.close();return;}
      client.write('HTTP/1.1 200 Connection Established\r\n\r\n');
      ws.onData=b=>client.write(b);ws.onClose=()=>client.destroy();
      client.on('data',b=>ws.send(b));client.on('close',()=>ws.close());
      if(head.length)ws.send(head);
    }catch(e){client.end('HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n');}
  });
  const host=proxy.host==='0.0.0.0'?getLocalIP():proxy.host;
  const pacHost=net.isIP(host)===6?'['+host+']':host;
  const pacServer=http.createServer((q,r)=>{
    r.writeHead(200,{'content-type':'application/x-ns-proxy-autoconfig'});
    r.end('function FindProxyForURL(u,h){return "PROXY '+pacHost+':'+proxy.port+'; DIRECT"}');
  });
  const open=(s,ep)=>new Promise((resolve,reject)=>{s.once('error',reject);s.listen(ep.port,ep.host,resolve);});
  const opened=await Promise.allSettled([open(server,proxy),open(pacServer,pac)]);
  const failure=opened.find(result=>result.status==='rejected');
  if(failure){
    await Promise.all([server,pacServer].filter(s=>s.listening).map(s=>new Promise(resolve=>s.close(resolve))));
    throw failure.reason;
  }
  console.error('[fabric] Proxy active on '+listen+'; PAC http://'+pacLs+'/proxy.pac');
  return{server,pacServer};
}

// ═════════════════════════════════════════════════════════
// RUNNER: spawn sentry Cell with auto-reconnect
// ═════════════════════════════════════════════════════════

function resolveCore(addr){
  const explicit=/^https?:\/\//.test(addr);
  const u=new URL(explicit?addr:(process.env.FABRIC_TLS==='false'?'http://':'https://')+addr);
  if(!['http:','https:'].includes(u.protocol)||u.username||u.password||u.pathname!=='/'||u.search||u.hash)throw Error('Invalid Core address');
  return{h:u.hostname.replace(/^\[|\]$/g,''),p:Number(u.port||(u.protocol==='https:'?443:9090)),tls:u.protocol==='https:'};
}

async function joinCore(coreAddr,token,nodeId,group,extraEnv){
  const bp=await ensureBinary('fabric-sentry',1);
  const resolved=resolveCore(coreAddr);
  const env={...process.env,NEXUS_ADDR:resolved.h+':'+resolved.p,NEXUS_AUTH_TOKEN:token,SENTRY_NODE_ID:nodeId,SENTRY_GROUP:group,...extraEnv};
  env.OMEGAVPS_TLS=String(resolved.tls);
  const c=spawn(bp,[],{stdio:'inherit',env});
  c.on('exit',code=>{
    console.error('[fabric] Disconnected (code '+code+'). Reconnecting in 5s...');
    setTimeout(()=>main(),5000);
  });
  c.on('error',e=>{
    console.error('[fabric] Error:',e.message);
    setTimeout(()=>main(),5000);
  });
}

// ═════════════════════════════════════════════════════════
// MAIN ENTRY POINT
// ═════════════════════════════════════════════════════════

function capacityEnv(){
  // CPU count is locally measured. Disk quota and usable network throughput are
  // not measured here: omit those offers and explicitly disable storage.
  console.error('[fabric] Capacity: CPU count measured; disk and bandwidth unavailable.');
  return{SENTRY_OFFERING:'type=full,cpu='+os.cpus().length,SENTRY_DISABLE_STORAGE:'true',
    SENTRY_CAPACITY_STATUS:'cpu=logical-count,disk=unavailable,bw=unavailable'};
}

async function main(){
  const args=process.argv.slice(2);
  const first=args[0]||'';

  if(first==='--help'||first==='-h'||first==='help'){
    console.log(`
Fabric v4.0.0 — Universal Compute OS
[npm only — no git clone, no Go required]

USAGE:
  fabric [<stable-cf-url>] [<token>]

EXAMPLES:
  Export trusted FABRIC_SHA256 before installation and FABRIC_SERVER_SHA256
  before auto-election (different platform artifacts, independently obtained).
  npm install -g @fancide/fabric && fabric
    → auto-detects, connects or elects master
  fabric https://ourproxy.sryze.cc
    → connect to known Core via Cloudflare (WSS)

HOW IT WORKS:
  1. Detects: VPS? Modal (Zo)? Laptop? Phone?
  2. Modal → auto-join Cell (can't be master)
  3. Real VPS → try master else Cell
  4. Laptop → Cell (no local proxy)
  5. Phone → local HTTP CONNECT/PAC (no sentry)

  Local tokens persist in ~/.fabric/token; joining requires a Core-issued token.
  Local Core starts only after confirmed TLS health; startup failure is an error.
  Phone: loopback proxy forwards via the configured Core; Core access is required.

ENV:
  FABRIC_STATE_DIR   State dir (default: ~/.fabric)
  FABRIC_PORT        Master port (default: 9090)
  FABRIC_CDN         HTTPS artifact directory (same in postinstall and runtime)
  FABRIC_SHA256      Independently trusted sentry SHA-256 for this platform
  FABRIC_SERVER_SHA256 Independently trusted server SHA-256 for auto-election
  FABRIC_CA_FILE     Trusted Core CA/certificate PEM (normal TLS validation)
  FABRIC_CORE_HOST   Auto-election certificate hostname (default: localhost)
  FABRIC_STARTUP_TIMEOUT_MS Startup deadline (100..120000 ms, default 20000)
  FABRIC_PROXY_LISTEN / FABRIC_PAC_LISTEN Default 127.0.0.1:1080 / :1081
  FABRIC_PROXY_ALLOW_REMOTE=true Explicit opt-in for non-loopback listeners
  FABRIC_PROXY_AUTH_TOKEN Separate 16+ character proxy password, user "fabric"
                         Required for remote proxy; never use the Core token.
  Disk/bandwidth offers are unavailable until measured; storage is disabled.
  Auto-election requires TLS. Explicit http:// Core URLs are plaintext.
`);
    return;
  }

  const stableUrl=args[0]||'';
  const userToken=args[1]||'';
  const info=detectPlatform();
  const myToken=userToken||getOrCreateToken();
  const port=process.env.FABRIC_PORT||'9090';

  console.error('');
  console.error('╔══════════════════════════════════════════╗');
  console.error('║  Fabric v4.0.0 — Universal Compute OS   ║');
  console.error('╚══════════════════════════════════════════╝');
  console.error('');
  console.error('  Device:   '+info.desc);
  console.error('  Host:     '+os.hostname());
  console.error('  IP:       '+getLocalIP());
  console.error('');

  // ── MODAL: always Cell — measured CPU count only ──
  if(info.type==='modal'){
    const coreAddr=stableUrl||'ourproxy.sryze.cc';
    const alive=await tryHealth(coreAddr);
    if(!alive)console.error('[fabric] ⚠️ Core unreachable. Will retry...');
    const extraEnv={
      ...capacityEnv(),OMEGAVPS_TLS:'true'
    };
    await joinCore(coreAddr,myToken,'modal-'+os.hostname()+'-'+crypto.randomBytes(4).toString('hex'),'modal',extraEnv);
    return;
  }

  // ── PHONE: local HTTP CONNECT/PAC (no sentry) ──
  if(info.type==='phone'){
    const coreAddr=stableUrl||'ourproxy.sryze.cc';
    const shareToken=userToken||getOrCreateShareToken();
    await startProxy(coreAddr,shareToken,{listen:process.env.FABRIC_PROXY_LISTEN,
      pac:process.env.FABRIC_PAC_LISTEN,allowRemote:process.env.FABRIC_PROXY_ALLOW_REMOTE==='true',
      authToken:process.env.FABRIC_PROXY_AUTH_TOKEN});
    setInterval(()=>tryHealth(coreAddr).catch(e=>{}),30000);
    return;
  }

  // ── VPS / LAPTOP: find or elect master, then join ──
  const coreAddr=stableUrl||'ourproxy.sryze.cc';
  const masterAlive=await tryHealth(coreAddr);

  if(!masterAlive&&info.canMaster){
    console.error('[fabric] No active master. Electing self...');
    const m=await tryElectMaster(port,myToken);
    if(m.owned)return;
    // discovered master at different addr
    await joinCore(m.addr,myToken,info.type+'-'+os.hostname()+'-'+crypto.randomBytes(4).toString('hex'),info.type,capacityEnv());
    return;
  }

  // ── JOIN as Cell with measured CPU count ──
  const nodeId=info.type+'-'+os.hostname()+'-'+crypto.randomBytes(4).toString('hex');
  const extraEnv=capacityEnv();
  await joinCore(coreAddr,myToken,nodeId,info.type,extraEnv);
}

if(require.main===module)main().catch(e=>{console.error('[fabric] '+e.message);process.exitCode=1;});
