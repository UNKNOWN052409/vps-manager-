#!/usr/bin/env node
/**
 * Fabric Cell v4.0.0 — Universal Compute OS
 * Zero Go. Zero git. One npm install.
 *
 * USAGE:
 *   npm install -g fabric
 *   fabric                          # auto-detect mode, join/elect master
 *   fabric <stable-cf-url> <token>  # connect to a known Core
 *
 * Auto-Detection:
 *   - Modal sandbox (Zo)     → Cell (cannot be master)
 *   - Linux VPS (real)       → tries to be master, else Cell
 *   - Windows laptop         → Cell with bandwidth proxy
 *   - Android Termux         → Phone consumer mode
 *   - macOS                  → Cell
 *
 * Auto Token:
 *   Each node generates its own token on first run, stores it.
 *   The first "capable" node claims master automatically.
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

function dl(url,dest){
  return new Promise((res,rej)=>{
    const tmp=dest+'.tmp.'+process.pid;
    const f=fs.createWriteStream(tmp);
    const proto=url.startsWith('https')?https:http;
    const cl=()=>{try{fs.unlinkSync(tmp)}catch(e){}};
    const go=u=>{
      proto.get(u,r=>{
        if(r.statusCode>=300&&r.statusCode<400&&r.headers.location){f.close();cl();return go(r.headers.location).then(res).catch(rej);}
        if(r.statusCode!==200){f.close();cl();return rej(Error('HTTP '+r.statusCode));}
        r.pipe(f);f.on('finish',()=>{f.close();try{fs.renameSync(tmp,dest)}catch(e){cl();return rej(e)};res();});
        r.on('error',e=>{f.close();cl();rej(e);});
      }).on('error',e=>{f.close();cl();rej(e);});
    };go(url);
  });
}

async function ensureBinary(prefix,minMB){
  const name=binName(prefix),p=path.join(BIN_DIR,name);
  if(fs.existsSync(p)){const st=fs.statSync(p);if(st.size>=minMB*1024*1024)return p;try{fs.unlinkSync(p)}catch(e){}}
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
  const isPhone=p==='android'||p==='linux'&&(h.includes('localhost')||!fs.existsSync('/proc/1/stat'))||process.env.TERMUX_VERSION;

  if(isPhone||p==='android')return{type:'phone',canMaster:false,needBinary:true,proxy:true,desc:'📱 Phone'};
  if(hasModal||h.includes('modal')||h.includes('sandbox')||!!process.env.ZO_COMPUTER)return{type:'modal',canMaster:false,needBinary:true,proxy:false,desc:'☁️ Modal (Zo)'};
  if(p==='win32')return{type:'laptop',canMaster:false,needBinary:true,proxy:true,desc:'💻 Windows'};
  if(p==='darwin')return{type:'laptop',canMaster:true,needBinary:true,proxy:true,desc:'🍎 macOS'};
  // Linux — check if it's a real VPS or container
  let ramMB=0;
  try{const m=fs.readFileSync('/proc/meminfo','utf8').match(/MemTotal:\s+(\d+)/);if(m)ramMB=parseInt(m[1])/1024;}catch(e){}
  const cpuCores=os.cpus().length;
  if(ramMB>1024&&cpuCores>1)return{type:'vps',canMaster:true,needBinary:true,proxy:false,desc:'🖥️ VPS'};
  return{type:'tiny',canMaster:true,needBinary:true,proxy:false,desc:'📦 Tiny Linux'};
}

function tryStat(f){try{return fs.statSync(f).size}catch(e){return null}}

// ═════════════════════════════════════════════════════════
// TOKEN MANAGEMENT (auto-generated, per-node)
// ═════════════════════════════════════════════════════════

function getOrCreateToken(){
  fs.mkdirSync(STATE_DIR,{recursive:true});
  const tf=path.join(STATE_DIR,'token');
  if(fs.existsSync(tf))return fs.readFileSync(tf,'utf8').trim();
  const tok=crypto.randomBytes(32).toString('hex');
  fs.writeFileSync(tf,tok,'utf8');
  fs.chmodSync(tf,0o600);
  return tok;
}

function getOrCreateShareToken(){
  const sf=path.join(STATE_DIR,'share-token');
  if(fs.existsSync(sf))return fs.readFileSync(sf,'utf8').trim();
  const tok=crypto.randomBytes(16).toString('hex');
  fs.writeFileSync(sf,tok,'utf8');
  fs.chmodSync(sf,0o600);
  return tok;
}

// ═════════════════════════════════════════════════════════
// AUTO MASTER ELECTION
// ═════════════════════════════════════════════════════════

async function tryElectMaster(port,token){
  // Check if Core is already running somewhere
  const coreState=path.join(STATE_DIR,'core-state.json');
  let knownMaster=null;
  if(fs.existsSync(coreState)){
    try{knownMaster=JSON.parse(fs.readFileSync(coreState,'utf8'))}catch(e){}
  }

  // If we know a master, try to connect first
  if(knownMaster&&knownMaster.addr){
    const alive=await tryHealth(knownMaster.addr);
    if(alive){console.error('[fabric] Found existing master at',knownMaster.addr);return knownMaster;}
  }

  // Start master on this node (best effort)
  // Only non-Modal, capable nodes try to be master
  const info=detectPlatform();
  if(!info.canMaster){
    // Modal/phone/laptop — we must find a master
    // For now: try ourproxy.sryze.cc
    const defaultMaster='ourproxy.sryze.cc:9090';
    const alive=await tryHealth(defaultMaster);
    if(alive)return{addr:defaultMaster,token};
    return{addr:defaultMaster,token}; // will fail gracefully
  }

  // Start master on our port
  console.error('[fabric] Starting Core master on port',port,'...');
  const bp=await ensureBinary('fabric-server',5);
  const c=spawn(bp,['--port',port],{stdio:'pipe',env:{...process.env,NEXUS_AUTH_TOKEN:token,NEXUS_PORT:String(port),NEXUS_DISABLE_TLS:'true'}});
  c.stderr.on('data',d=>process.stderr.write(d));

  // Wait for health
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

async function tryHealth(addr){
  try{
    const{h,p}=splitHP(addr);
    return await new Promise(r=>{
      const req=http.get({host:h,port:p,path:'/health',timeout:5000},res=>{
        let d='';res.on('data',c=>d+=c);res.on('end',()=>r(d.includes('ok')));
      });
      req.on('error',()=>r(false));
      req.on('timeout',()=>{req.destroy();r(false)});
    });
  }catch(e){return false}
}

// ═════════════════════════════════════════════════════════
// WEB SOCKET PROXY (for phone/laptop bandwidth)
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
      if(!ready){hand=Buffer.concat([hand,c]);let i=hand.indexOf('\r\n\r\n');if(i<0)return;let hd=hand.slice(0,i).toString('latin1');if(!hd.startsWith('HTTP/1.1 101')&&!hd.startsWith('HTTP/1.0 101')){sock.destroy();return rej(Error(hd.split('\r\n')[0]||'ws fail'))}ready=true;let r=hand.slice(i+4);if(r.length){st.b=Buffer.concat([st.b,r]);parseFr(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose())}return res(api)}
      st.b=Buffer.concat([st.b,c]);parseFr(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose());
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
  if(opts.phone)console.error('[fabric] Set WiFi proxy to',getLocalIP()+':'+pPort);
}

// ═════════════════════════════════════════════════════════
// MAIN ENTRY POINT
// ═════════════════════════════════════════════════════════

async function main(){
  const args=process.argv.slice(2);
  const first=args[0]||'';

  // Show help
  if(first==='--help'||first==='-h'||first==='help'){
    console.log(`
Fabric v4.0.0 — Universal Compute OS
[npm only — no git clone, no Go required]

USAGE:
  fabric [<stable-cf-url>] [<token>]
    Auto-detect device type, auto-connect or auto-elect master.
    If no URL given, tries known Core.

EXAMPLES:
  npm install -g fabric && fabric
    → auto-detects phone/laptop/VPS, connects or elects master
  npm install -g fabric && fabric https://ourproxy.cc:9090
    → connects to stable Core at ourproxy.cc

HOW IT WORKS:
  1. Detects: VPS? Modal (Zo)? Laptop? Phone?
  2. Modal (Zo) → auto-joins as Cell (cannot be master, ephemeral)
  3. Real VPS → tries to be master, else joins as Cell
  4. Laptop → Cell + bandwidth proxy (share internet)
  5. Phone → Cell + bandwidth consumption (--phone mode)

  Each node auto-generates its token (stored in ~/.fabric/token).
  If phone has no mobile coverage: use WiFi → Fabric proxy → internet

ENV:
  FABRIC_STATE_DIR   Override state directory (default: ~/.fabric)
  FABRIC_PORT        Override master port (default: 9090)
  FABRIC_PROXY       Force proxy mode: socks, phone, off
  FABRIC_CDN         Override binary download URL
`);
    return;
  }

  // Parse arguments
  const stableUrl=args[0]||'';
  const userToken=args[1]||'';

  // Detect what kind of device this is
  const info=detectPlatform();
  const myToken=userToken||getOrCreateToken();
  const port=process.env.FABRIC_PORT||'9090';

  console.error('');
  console.error('╔══════════════════════════════════════════╗');
  console.error('║  Fabric v4.0.0 — Universal Compute OS   ║');
  console.error('╚══════════════════════════════════════════╝');
  console.error('');
  console.error('  Device:   '+info.desc);
  console.error('  Type:     '+info.type);
  console.error('  Host:     '+os.hostname());
  console.error('  IP:       '+getLocalIP());
  console.error('  Token:    '+myToken.slice(0,16)+'...');
  console.error('');

  // ── Modal → always join as cell, never master ──
  if(info.type==='modal'){
    const coreAddr=stableUrl||'ourproxy.sryze.cc:9090';
    // Try health
    const alive=await tryHealth(coreAddr);
    if(!alive)console.error('[fabric] ⚠️ Core at '+coreAddr+' unreachable. Will retry...');

    console.error('[fabric] Joining as Cell...');
    const bp=await ensureBinary('fabric-sentry',1);
    const c=spawn(bp,[],{stdio:'inherit',env:{
      ...process.env,
      NEXUS_ADDR:coreAddr,
      NEXUS_AUTH_TOKEN:myToken,
      SENTRY_NODE_ID:'modal-'+os.hostname().split('.')[0]+'-'+crypto.randomBytes(4).toString('hex'),
      SENTRY_GROUP:'modal'
    }});
    c.on('exit',code=>{
      console.error('[fabric] Cell died (code '+code+'). Restarting in 5s...');
      setTimeout(()=>main(),5000);
    });
    c.on('error',e=>{
      console.error('[fabric] Cell error:',e.message);
      setTimeout(()=>main(),5000);
    });
    return;
  }

  // ── Phone → join as internet consumer ──
  if(info.type==='phone'){
    const coreAddr=stableUrl||'ourproxy.sryze.cc:9090';
    const shareToken=userToken||getOrCreateShareToken();
    console.error('[fabric] 📱 Phone mode: starting internet proxy...');
    startProxy(coreAddr,shareToken,{listen:'0.0.0.0:1080',phone:true});
    console.error('[fabric] 📱 Set WiFi proxy to '+getLocalIP()+':1080');
    // Keep alive
    setInterval(async()=>{
      try{await tryHealth(coreAddr)}catch(e){}
    },30000);
    return;
  }

  // ── VPS / Laptop: try to elect master first, then join ──
  if(info.canMaster){
    // Try known Core first
    const knownAddr=stableUrl||'ourproxy.sryze.cc:9090';
    const alive=await tryHealth(knownAddr);
    if(alive){
      console.error('[fabric] Core active at',knownAddr+'. Joining as Cell.');
    }else{
      // No master found — become master
      console.error('[fabric] No active Core found. Electing self as master...');
      const master=await tryElectMaster(port,myToken);
      if(master.addr.startsWith('127.0.0.1')){
        // We are the master — just start the server
        return;
      }
      // Use discovered master
      knownCore=master.addr;
    }

    console.error('[fabric] Joining as Cell...');
    const bp=await ensureBinary('fabric-sentry',1);
    const nodeId=info.type+'-'+os.hostname().split('.')[0]+'-'+crypto.randomBytes(4).toString('hex');
    const c=spawn(bp,[],{stdio:'inherit',env:{
      ...process.env,
      NEXUS_ADDR:knownCore,
      NEXUS_AUTH_TOKEN:myToken,
      SENTRY_NODE_ID:nodeId,
      SENTRY_GROUP:info.type
    }});
    c.on('exit',code=>{
      console.error('[fabric] Disconnected (code '+code+'). Reconnecting in 5s...');
      setTimeout(()=>main(),5000);
    });
    c.on('error',e=>{
      console.error('[fabric] Error:',e.message);
      setTimeout(()=>main(),5000);
    });
    return;
  }

  // ── Laptop (Windows/macOS): Cell + bandwidth proxy ──
  const coreAddr=stableUrl||'ourproxy.sryze.cc:9090';
  console.error('[fabric] Starting Cell + bandwidth proxy...');
  const bp=await ensureBinary('fabric-sentry',1);
  const nodeId=info.type+'-'+os.hostname().split('.')[0]+'-'+crypto.randomBytes(4).toString('hex');
  const c=spawn(bp,[],{stdio:'inherit',env:{
    ...process.env,
    NEXUS_ADDR:coreAddr,
    NEXUS_AUTH_TOKEN:myToken,
    SENTRY_NODE_ID:nodeId,
    SENTRY_GROUP:info.type,
    FABRIC_BW_GB:process.env.FABRIC_BW_GB||'100',
    FABRIC_DISABLE_STORAGE:'true'
  }});
  c.on('exit',code=>{
    console.error('[fabric] Disconnected (code '+code+'). Reconnecting in 5s...');
    setTimeout(()=>main(),5000);
  });
  c.on('error',e=>{
    console.error('[fabric] Error:',e.message);
    setTimeout(()=>main(),5000);
  });
}

if(require.main===module)main();