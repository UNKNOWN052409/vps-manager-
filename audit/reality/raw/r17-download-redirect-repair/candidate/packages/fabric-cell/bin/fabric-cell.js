#!/usr/bin/env node
/**
 * Fabric v4.0.0 — Universal Compute OS
 * Zero Go. Zero git. One npm install.
 *
 * USAGE:
 *   npm install -g fabric
 *   fabric [<stable-cf-url>] [<token>]
 *
 * Auto-Detection & Decision:
 *   • Modal (Zo)  → Cell (cannot be master, ephemeral)
 *   • Real VPS    → tries to be master, else Cell
 *   • Laptop      → Cell + bandwidth proxy (share internet)
 *   • Phone       → Cell + bandwidth consumer
 *
 * Each node auto-generates its own token (~/.fabric/token).
 * First capable node claims master automatically.
 * Phone works via WiFi → Fabric proxy even without mobile coverage.
 */

const {spawn}=require('child_process');
const https=require('https'),http=require('http');
const net=require('net'),tls=require('tls'),crypto=require('crypto');
const path=require('path'),fs=require('fs'),os=require('os');

const BIN_DIR=path.join(__dirname,'..','bin');
const STATE_DIR=process.env.FABRIC_STATE_DIR||path.join(os.homedir(),'.fabric');
const STABLE_CDN='https://ourproxy.sryze.cc';
const GITHUB_BASE='https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin';

// ═══════════════════════════════════════════════════════
// UTILITY FUNCTIONS
// ═══════════════════════════════════════════════════════

function plat(){return{os:{win32:'windows',linux:'linux',darwin:'darwin'}[process.platform]||'linux',arch:{x64:'amd64',arm64:'arm64'}[process.arch]||'amd64'};}
function binName(p){const x=plat();return p+'-'+x.os+'-'+x.arch+(x.os==='windows'?'.exe':'');}

async function dl(url,dest){
  let target=new URL(url);
  for(let redirects=0;;redirects++){
    const proto=target.protocol==='https:'?https:target.protocol==='http:'?http:null;
    if(!proto)throw Error('Unsupported download protocol: '+target.protocol);
    const r=await new Promise((res,rej)=>{
      proto.get(target,response=>{response.on('error',rej);res(response);}).on('error',rej);
    });
    if(r.statusCode>=300&&r.statusCode<400&&r.headers.location){
      r.resume();
      if(redirects>=10)throw Error('Too many download redirects');
      target=new URL(r.headers.location,target);
      continue;
    }
    if(r.statusCode!==200){r.resume();throw Error('HTTP '+r.statusCode);}
    const tmp=dest+'.tmp.'+process.pid;
    try{
      await new Promise((res,rej)=>{
        require('stream').pipeline(r,fs.createWriteStream(tmp),e=>e?rej(e):res());
      });
      fs.renameSync(tmp,dest);
      return;
    }catch(e){
      try{fs.unlinkSync(tmp)}catch(ignore){}
      throw e;
    }
  }
}

async function ensureBinary(prefix,minMB){
  const name=binName(prefix),p=path.join(BIN_DIR,name);
  if(fs.existsSync(p)){
    const st=fs.statSync(p);
    if(st.size>=minMB*1024*1024){
      // Force chmod — tarball/extracted binary may lack +x
      try{fs.chmodSync(p,0o755)}catch(e){}
      return p;
    }
    try{fs.unlinkSync(p)}catch(e){}
  }
  fs.mkdirSync(BIN_DIR,{recursive:true});
  const urls=[STABLE_CDN+'/install/fabric-cell/'+name, GITHUB_BASE+'/'+name];
  let lastErr=null;
  for(const url of urls){
    try{await dl(url,p);try{fs.chmodSync(p,0o755)}catch(e){};return p;}catch(e){lastErr=e;}
  }
  console.error('[fabric] Download failed: '+lastErr.message);
  process.exit(1);
}

function splitHP(a){const i=a.lastIndexOf(':');return i<=0?{h:a,p:443}:{h:a.slice(0,i),p:parseInt(a.slice(i+1),10)||443};}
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

async function tryHealth(addr){
  try{
    const{h,p}=splitHP(addr);
    const useTLS=p===443||addr.includes('ourproxy.sryze.cc');
    const proto=useTLS?https:http;
    return await new Promise(r=>{
      const opts={host:h,port:p,path:'/health',timeout:5000,rejectUnauthorized:false};
      const req=proto.get(opts,res=>{
        let d='';res.on('data',c=>d+=c);res.on('end',()=>r(d.includes('ok')));
      });
      req.on('error',()=>r(false));req.on('timeout',()=>{req.destroy();r(false)});
    });
  }catch(e){return false}
}

async function tryElectMaster(port,token){
  const coreState=path.join(STATE_DIR,'core-state.json');
  let knownMaster=null;
  if(fs.existsSync(coreState)){
    try{knownMaster=JSON.parse(fs.readFileSync(coreState,'utf8'))}catch(e){}
  }
  if(knownMaster&&knownMaster.addr){
    const alive=await tryHealth(knownMaster.addr);
    if(alive){console.error('[fabric] Found existing master at',knownMaster.addr);return knownMaster;}
  }
  // Start master
  console.error('[fabric] Starting Core master on port',port,'...');
  const bp=await ensureBinary('fabric-server',5);
  const c=spawn(bp,['--port',port],{stdio:'pipe',env:{...process.env,NEXUS_AUTH_TOKEN:token,NEXUS_PORT:String(port),NEXUS_DISABLE_TLS:'true'}});
  c.stderr.on('data',d=>process.stderr.write(d));
  for(let i=0;i<20;i++){
    await new Promise(r=>setTimeout(r,1000));
    const alive=await tryHealth('127.0.0.1:'+port);
    if(alive){
      const publicIP=getLocalIP();
      const addr=publicIP+':'+port;
      fs.writeFileSync(coreState,JSON.stringify({addr,token,from:c.pid}),'utf8');
      console.error('[fabric] ✅ Master ready at',addr);
      return{addr,token};
    }
  }
  console.error('[fabric] Master may still be starting...');
  return{addr:'127.0.0.1:'+port,token};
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
    const{h,p}=splitHP(core);
    const sec=p===443||process.env.FABRIC_TLS==='true';
    const sock=sec?tls.connect({host:h,port:p,servername:h,rejectUnauthorized:process.env.FABRIC_TLS_INSECURE!=='1'}):net.connect({host:h,port:p});
    const key=crypto.randomBytes(16).toString('base64');
    const wsPath='/api/proxy/ws?target='+encodeURIComponent(target);
    let hand=Buffer.alloc(0),ready=false,st={b:Buffer.alloc(0)};
    const api={socket:sock,send:b=>{if(!sock.destroyed)sock.write(wsFr(Buffer.from(b)))},close:()=>{try{sock.end()}catch(e){}},onData:null,onClose:null};
    sock.setTimeout(30000);
    sock.on('connect',()=>{sock.write('GET '+wsPath+' HTTP/1.1\r\nHost: '+core+'\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: '+key+'\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: omegavps-binary\r\nAuthorization: Bearer '+token+'\r\n\r\n')});
    sock.on('data',c=>{
      if(!ready){hand=Buffer.concat([hand,c]);let i=hand.indexOf('\r\n\r\n');if(i<0)return;let hd=hand.slice(0,i).toString('latin1');if(!hd.startsWith('HTTP/1.1 101')&&!hd.startsWith('HTTP/1.0 101')){sock.destroy();return rej(Error(hd.split('\r\n')[0]||'ws fail'))}ready=true;let r=hand.slice(i+4);if(r.length){st.b=Buffer.concat([st.b,r]);parseWS(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose())}return res(api)}
      st.b=Buffer.concat([st.b,c]);parseWS(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose());
    });
    sock.on('timeout',()=>{sock.destroy();rej(Error('ws t/o'))});
    sock.on('error',rej);sock.on('close',()=>{if(api.onClose)api.onClose()});
  });
}

function startProxy(core,token,opts){
  const listen=opts.listen||'127.0.0.1:1080',pacLs=opts.pac||(opts.phone?'0.0.0.0:1081':'127.0.0.1:1081');
  const pHost=listen.startsWith('0.0.0.0:')?getLocalIP():listen.split(':')[0],pPort=listen.split(':').pop();
  http.createServer((q,r)=>{r.writeHead(501,{'content-type':'text/plain'});r.end('Fabric: HTTPS CONNECT only.\n')})
    .on('connect',async(q,c)=>{let ws;try{ws=await cWS(core,token,q.url);c.write('HTTP/1.1 200 Connection Established\r\n\r\n');ws.onData=b=>c.write(b);ws.onClose=()=>c.destroy();c.on('data',b=>ws.send(b));c.on('close',()=>ws.close());c.on('error',()=>ws.close())}catch(e){console.error('[fabric] CONNECT '+q.url+' failed:',e.message);c.write('HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain\r\nContent-Length: '+Buffer.byteLength(e.message)+'\r\n\r\n'+e.message);c.destroy()}})
    .listen(parseInt(pPort,10),listen.split(':')[0]);
  http.createServer((q,r)=>{r.writeHead(200,{'content-type':'application/x-ns-proxy-autoconfig'});r.end('function FindProxyForURL(u,h){return"PROXY '+pHost+':'+pPort+'; DIRECT"}')}).listen(parseInt(pacLs.split(':').pop(),10),pacLs.split(':')[0]);
  console.error('[fabric] 🌐 Proxy active: http://'+listen+' (PAC: http://'+pHost+':'+pacLs.split(':').pop()+'/proxy.pac)');
  if(opts.phone)console.error('[fabric] 📱 Set WiFi proxy to',getLocalIP()+':'+pPort);
}

// ═════════════════════════════════════════════════════════
// RUNNER: spawn sentry Cell with auto-reconnect
// ═════════════════════════════════════════════════════════

function resolveCore(addr){
  // Cloudflare tunnel detection: https://ourproxy.sryze.cc → port 443 + TLS
  if(addr.includes('ourproxy.sryze.cc')||addr.startsWith('https://')){
    const h=addr.replace(/^https?:\/\//,'').split(':')[0];
    return{h,p:443,tls:true};
  }
  // Normal: host:port
  const i=addr.lastIndexOf(':');
  if(i<=0)return{h:addr,p:9090,tls:false};
  return{h:addr.slice(0,i),p:parseInt(addr.slice(i+1),10)||9090,tls:addr.includes('443')};
}

async function joinCore(coreAddr,token,nodeId,group,extraEnv){
  const bp=await ensureBinary('fabric-sentry',1);
  const resolved=resolveCore(coreAddr);
  const env={...process.env,NEXUS_ADDR:resolved.h+':'+resolved.p,NEXUS_AUTH_TOKEN:token,SENTRY_NODE_ID:nodeId,SENTRY_GROUP:group,...extraEnv};
  if(resolved.tls)env.OMEGAVPS_TLS='true';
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
  npm install -g fabric && fabric
    → auto-detects, connects or elects master
  npm install -g fabric https://ourproxy.sryze.cc
    → connect to known Core via Cloudflare (WSS)

HOW IT WORKS:
  1. Detects: VPS? Modal (Zo)? Laptop? Phone?
  2. Modal → auto-join Cell (can't be master)
  3. Real VPS → try master else Cell
  4. Laptop → Cell + bandwidth proxy
  5. Phone → Cell + bandwidth consumer

  Each node auto-generates its own token (~/.fabric/token).
  First capable node claims master.
  Phone: WiFi → Fabric proxy works without mobile coverage.

ENV:
  FABRIC_STATE_DIR   State dir (default: ~/.fabric)
  FABRIC_PORT        Master port (default: 9090)
  FABRIC_CDN         Binary download mirror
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
  console.error('  Token:    '+myToken.slice(0,16)+'...');
  console.error('');

  // ── MODAL: always Cell — offers compute + bandwidth + storage ──
  if(info.type==='modal'){
    const coreAddr=stableUrl||'ourproxy.sryze.cc';
    const alive=await tryHealth(coreAddr);
    if(!alive)console.error('[fabric] ⚠️ Core unreachable. Will retry...');
    const extraEnv={
      SENTRY_OFFERING:'type=full,cpu='+os.cpus().length+',bw=1000',
      OMEGAVPS_TLS:'true'
    };
    await joinCore(coreAddr,myToken,'modal-'+os.hostname()+'-'+crypto.randomBytes(4).toString('hex'),'modal',extraEnv);
    return;
  }

  // ── PHONE: bandwidth consumer (socks proxy, no sentry) ──
  if(info.type==='phone'){
    const coreAddr=stableUrl||'ourproxy.sryze.cc';
    const shareToken=userToken||getOrCreateShareToken();
    console.error('[fabric] 📱 Starting internet proxy on 0.0.0.0:1080...');
    startProxy(coreAddr,shareToken,{listen:'0.0.0.0:1080',phone:true});
    console.error('[fabric] 📱 Set WiFi proxy to '+getLocalIP()+':1080');
    setInterval(()=>tryHealth(coreAddr).catch(e=>{}),30000);
    return;
  }

  // ── VPS / LAPTOP: find or elect master, then join ──
  const coreAddr=stableUrl||'ourproxy.sryze.cc';
  const masterAlive=await tryHealth(coreAddr);

  if(!masterAlive&&info.canMaster){
    console.error('[fabric] No active master. Electing self...');
    const m=await tryElectMaster(port,myToken);
    if(m.addr.startsWith('127.0.0.1')){
      return; // we ARE the master
    }
    // discovered master at different addr
    await joinCore(m.addr,myToken,info.type+'-'+os.hostname()+'-'+crypto.randomBytes(4).toString('hex'),info.type,{});
    return;
  }

  // ── JOIN as Cell with full resource offering ──
  const nodeId=info.type+'-'+os.hostname()+'-'+crypto.randomBytes(4).toString('hex');
  let extraEnv={};
  if(info.type==='laptop'||info.type==='macos'){
    extraEnv={SENTRY_OFFERING:'type=full,cpu='+os.cpus().length+',bw=100',SENTRY_DISABLE_STORAGE:'true'};
  }else if(info.type==='vps'){
    const diskGB=Math.floor((info.ramMB||4096)*0.5);
    extraEnv={SENTRY_OFFERING:'type=full,cpu='+(info.cpuCount||os.cpus().length)+',bw=2000,disk='+diskGB};
  }else{
    extraEnv={SENTRY_OFFERING:'type=full,cpu='+os.cpus().length+',bw=500'};
  }
  await joinCore(coreAddr,myToken,nodeId,info.type,extraEnv);
}

if(require.main===module)main();
