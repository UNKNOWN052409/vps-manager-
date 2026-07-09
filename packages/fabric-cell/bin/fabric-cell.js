#!/usr/bin/env node
/**
 * Fabric Cell v3.0.0 — Universal Compute OS
 * One npm install, zero source code. Downloads platform binary on first run.
 *
 * Commands:
 *   server [--port N] [--token T]    Start Core master on this machine
 *   connect <host:port> <token> [id] Join an existing Core as a Cell
 *   one <host:port> <token> [id]     Join as trusted Cell (exec + bandwidth)
 *   internet <host:port> <stoken>    Share bandwidth via local proxy tunnel
 */

const {spawn}=require('child_process');
const https=require('https'),http=require('http');
const net=require('net'),tls=require('tls'),crypto=require('crypto');
const path=require('path'),fs=require('fs'),os=require('os');

const BIN_DIR=path.join(__dirname,'..','bin');
const GITHUB_BASE='https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin';
const CORE_CDN='https://ourproxy.sryze.cc/install/fabric-cell';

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
  const urls=[CORE_CDN+'/'+name, GITHUB_BASE+'/'+name];
  let lastErr=null;
  for(const url of urls){
    try{
      console.error('[fabric-cell] Downloading '+name+'...');
      await dl(url,p);
      try{fs.chmodSync(p,0o755)}catch(e){}
      const sz=(fs.statSync(p).size/1024/1024).toFixed(1);
      console.error('[fabric-cell] Downloaded '+name+' ('+sz+' MB)');
      return p;
    }catch(e){lastErr=e;console.error('[fabric-cell] Retry...');}
  }
  console.error('[fabric-cell] Download failed: '+lastErr.message);
  process.exit(1);
}

function splitHP(a){const i=a.lastIndexOf(':');return i<=0?{h:a,p:443}:{h:a.slice(0,i),p:parseInt(a.slice(i+1),10)||443};}

// ── WebSocket proxy internals ──
function wsF(d){
  const p=Buffer.isBuffer(d)?d:Buffer.from(d),l=p.length;let h;
  if(l<126){h=Buffer.alloc(6);h[0]=0x82;h[1]=0x80|l;crypto.randomBytes(4).copy(h,2);for(let i=0;i<l;i++)p[i]^=h[2+i%4];}
  else if(l<65536){h=Buffer.alloc(8);h[0]=0x82;h[1]=0x80|126;h.writeUInt16BE(l,2);crypto.randomBytes(4).copy(h,4);for(let i=0;i<l;i++)p[i]^=h[4+i%4];}
  else{h=Buffer.alloc(14);h[0]=0x82;h[1]=0x80|127;h.writeBigUInt64BE(BigInt(l),2);crypto.randomBytes(4).copy(h,10);for(let i=0;i<l;i++)p[i]^=h[10+i%4];}
  return Buffer.concat([h,p]);
}
function pF(s,onD,onC){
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
    const api={socket:sock,send:b=>{if(!sock.destroyed)sock.write(wsF(Buffer.from(b)))},close:()=>{try{sock.end()}catch(e){}},onData:null,onClose:null};
    sock.setTimeout(30000);
    sock.on('connect',()=>{sock.write('GET '+wsPath+' HTTP/1.1\r\nHost: '+core+'\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: '+key+'\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: omegavps-binary\r\nAuthorization: Bearer '+token+'\r\n\r\n')});
    sock.on('data',c=>{
      if(!ready){hand=Buffer.concat([hand,c]);let i=hand.indexOf('\r\n\r\n');if(i<0)return;let hd=hand.slice(0,i).toString('latin1');if(!hd.startsWith('HTTP/1.1 101')&&!hd.startsWith('HTTP/1.0 101')){sock.destroy();return rej(Error(hd.split('\r\n')[0]||'hs'))}ready=true;let r=hand.slice(i+4);if(r.length){st.b=Buffer.concat([st.b,r]);pF(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose())}return res(api)}
      st.b=Buffer.concat([st.b,c]);pF(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose());
    });
    sock.on('timeout',()=>{sock.destroy();rej(Error('ws t/o'))});
    sock.on('error',rej);sock.on('close',()=>{if(api.onClose)api.onClose()});
  });
}
function lA(){for(const l of Object.values(os.networkInterfaces()))for(const n of l||[])if(n.family==='IPv4'&&!n.internal)return n.address;return'127.0.0.1'}
function startI(core,token,opts){
  const listen=opts.listen||'127.0.0.1:1080',pacLs=opts.pac||(opts.phone?'0.0.0.0:1081':'127.0.0.1:1081');
  const pHost=listen.startsWith('0.0.0.0:')?lA():listen.split(':')[0],pPort=listen.split(':').pop();
  http.createServer((q,r)=>{r.writeHead(501,{'content-type':'text/plain'});r.end('Fabric: HTTPS CONNECT only.\n')})
    .on('connect',async(q,c)=>{let ws;try{ws=await cWS(core,token,q.url);c.write('HTTP/1.1 200 Connection Established\r\n\r\n');ws.onData=b=>c.write(b);ws.onClose=()=>c.destroy();c.on('data',b=>ws.send(b));c.on('close',()=>ws.close());c.on('error',()=>ws.close())}catch(e){console.error('[fabric-cell] CONNECT '+q.url+' failed:',e.message);c.write('HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain\r\nContent-Length: '+Buffer.byteLength(e.message)+'\r\n\r\n'+e.message);c.destroy()}})
    .listen(parseInt(pPort,10),listen.split(':')[0],()=>console.error('[fabric-cell] Internet proxy on http://'+listen));
  const pacP=parseInt(pacLs.split(':').pop(),10),pacH=pacLs.split(':')[0];
  http.createServer((q,r)=>{r.writeHead(200,{'content-type':'application/x-ns-proxy-autoconfig'});r.end('function FindProxyForURL(u,h){return"PROXY '+pHost+':'+pPort+'; DIRECT"}')}).listen(pacP,pacH,()=>console.error('[fabric-cell] PAC: http://'+pHost+':'+pacP+'/proxy.pac'));
}

function help(){
  console.log(`
Fabric Cell v3.0.0 — Universal Compute OS
[npm only — no git clone, no Go required]

COMMANDS:
  server [--port PORT] [--token TOKEN]
    Start a Fabric Core (master). Other Cells connect to this.
    If token omitted, one is auto-generated and printed.

  connect <core-host:port> <auth-token> [node-id]
    Join an existing Core as a compute Cell.

  internet <core-host:port> <share-token> [--phone] [--listen addr:port]
    Share bandwidth: local proxy tunneled through Core.
    --phone: bind 0.0.0.0 (for mobile/tablet).

EXAMPLES:
  # On Zo Computer VPS (master):
  fabric-cell server --port 9090 --token my-secret

  # On second VPS (student):
  fabric-cell connect <zo-vps-ip>:9090 my-secret student-1

  # On Windows laptop:
  fabric-cell connect <zo-vps-ip>:9090 my-secret win-laptop

  # On mobile (via Termux):
  fabric-cell internet <zo-vps-ip>:9090 my-share-token --phone

ENV:
  NEXUS_AUTH_TOKEN     Auth token for connect/server
  FABRIC_SHARE_TOKEN   Share token for internet command
  FABRIC_CELL_MIRROR   Override binary download mirror
`);
}

async function main(){
  const args=process.argv.slice(2);
  if(!args.length||args[0]==='--help'||args[0]==='-h'){help();return;}
  const cmd=args[0];let binArgs=[],envVars={};

  if(cmd==='server'){
    let port='9090',token=process.env.NEXUS_AUTH_TOKEN||'';
    for(let i=1;i<args.length;i++){if((args[i]==='--port'||args[i]==='-p')&&args[i+1]){port=args[++i];continue;}if((args[i]==='--token'||args[i]==='-t')&&args[i+1]){token=args[++i];continue;}}
    if(!token){token=crypto.randomBytes(24).toString('hex');console.error('[fabric-cell] Generated token: '+token);console.error('[fabric-cell] SAVE THIS -- cells need it!');}
    const bp=await ensureBinary('fabric-server',5);
    console.error('[fabric-cell] Starting Fabric Core on port '+port+'...');
    const c=spawn(bp,['--port',port],{stdio:'inherit',env:{...process.env,NEXUS_AUTH_TOKEN:token,NEXUS_PORT:port,NEXUS_IS_PRIMARY:'true',NEXUS_DISABLE_TLS:'true'}});
    c.on('exit',c=>process.exit(c||0));c.on('error',e=>{console.error('[fabric-cell] Server failed:',e.message);process.exit(1)});return;
  }

  if(cmd==='internet'||cmd==='proxy'||cmd==='bandwidth'){
    const host=args[1]||'',token=args[2]||process.env.FABRIC_SHARE_TOKEN||'';
    const opts={listen:'127.0.0.1:1080',phone:false};
    for(let i=3;i<args.length;i++){if((args[i]==='--listen'||args[i]==='-l')&&args[i+1]){opts.listen=args[++i];continue;}if(args[i]==='--phone'||args[i]==='--share'){opts.phone=true;opts.listen='0.0.0.0:1080';continue;}}
    if(!host||!token){console.error('Usage: fabric-cell internet <host:port> <share-token> [--phone]');process.exit(1);}
    console.error('[fabric-cell] Internet proxy -> '+host);startI(host,token,opts);return;
  }

  if(cmd==='connect'||cmd==='one'){
    const host=args[1]||'',token=args[2]||'',nodeId=args[3]||('cell-'+os.hostname().split('.')[0]+'-'+crypto.randomBytes(4).toString('hex'));
    if(!host){console.error('Usage: fabric-cell connect <host:port> <token> [node-id]');process.exit(1);}
    if(!token&&!process.env.NEXUS_AUTH_TOKEN){console.error('Missing token. Provide as arg 2 or set NEXUS_AUTH_TOKEN');process.exit(1);}
    envVars={NEXUS_ADDR:host,NEXUS_AUTH_TOKEN:token||process.env.NEXUS_AUTH_TOKEN||'',SENTRY_NODE_ID:nodeId,SENTRY_GROUP:process.env.SENTRY_GROUP||'default'};
    if(cmd==='one'){envVars.FABRIC_TRUSTED_EXEC='1';envVars.FABRIC_BW_GB=process.env.FABRIC_BW_GB||'1000';envVars.FABRIC_DISABLE_STORAGE='true';}
    console.error('[fabric-cell] '+(cmd==='one'?'Trusted cell':'Cell')+' '+nodeId+' -> '+host);
    const bp=await ensureBinary('fabric-sentry',1);
    const c=spawn(bp,args.slice(4),{stdio:'inherit',env:{...process.env,...envVars,FABRIC_SENTRY_BINARY:'1'}});
    c.on('exit',c=>process.exit(c||0));c.on('error',e=>{console.error('[fabric-cell] Failed:',e.message);process.exit(1)});return;
  }

  console.error('[fabric-cell] Unknown: '+cmd+'. Try --help');process.exit(1);
}
if(require.main===module)main();
