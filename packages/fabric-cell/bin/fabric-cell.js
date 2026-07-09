#!/usr/bin/env node
/**
 * Fabric Cell v3.0.0 — Universal Compute OS
 * Thin npm package: downloads binaries on first run.
 * Commands: server, connect, one, internet
 */

const {spawn}=require('child_process');
const https=require('https'),http=require('http');
const net=require('net'),tls=require('tls'),crypto=require('crypto');
const path=require('path'),fs=require('fs'),os=require('os');

const BIN_DIR=path.join(__dirname,'..','bin');
const BINARY_BASE=process.env.FABRIC_CELL_MIRROR||'https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin';

function getPlat(){return{os:{win32:'windows',linux:'linux',darwin:'darwin'}[process.platform]||'linux',arch:{x64:'amd64',arm64:'arm64'}[process.arch]||'amd64'};}
function binName(p){const x=getPlat();return p+'-'+x.os+'-'+x.arch+(x.os==='windows'?'.exe':'');}

function downloadAtomically(url,dest){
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
  console.error('[fabric-cell] Downloading '+name+'...');
  fs.mkdirSync(BIN_DIR,{recursive:true});
  await downloadAtomically(BINARY_BASE+'/'+name,p);
  try{fs.chmodSync(p,0o755)}catch(e){}
  console.error('[fabric-cell] Downloaded '+name+' ('+(fs.statSync(p).size/1024/1024).toFixed(1)+' MB)');
  return p;
}

function splitHostPort(a){const i=a.lastIndexOf(':');return i<=0?{host:a,port:443}:{host:a.slice(0,i),port:parseInt(a.slice(i+1),10)||443};}

function wsFrame(d){
  const p=Buffer.isBuffer(d)?d:Buffer.from(d),l=p.length;let h;
  if(l<126){h=Buffer.alloc(6);h[0]=0x82;h[1]=0x80|l;crypto.randomBytes(4).copy(h,2);for(let i=0;i<l;i++)p[i]^=h[2+i%4];}
  else if(l<65536){h=Buffer.alloc(8);h[0]=0x82;h[1]=0x80|126;h.writeUInt16BE(l,2);crypto.randomBytes(4).copy(h,4);for(let i=0;i<l;i++)p[i]^=h[4+i%4];}
  else{h=Buffer.alloc(14);h[0]=0x82;h[1]=0x80|127;h.writeBigUInt64BE(BigInt(l),2);crypto.randomBytes(4).copy(h,10);for(let i=0;i<l;i++)p[i]^=h[10+i%4];}
  return Buffer.concat([h,p]);
}
function parseFrames(s,onData,onClose){
  while(s.buf.length>=2){
    let l=s.buf[1]&0x7f,o=2,op=s.buf[0]&0x0f;
    if(l===126){if(s.buf.length<4)return;l=s.buf.readUInt16BE(2);o=4;}
    else if(l===127){if(s.buf.length<10)return;l=Number(s.buf.readBigUInt64BE(2));o=10;}
    const m=(s.buf[1]&0x80)!==0;let mask;
    if(m){if(s.buf.length<o+4)return;mask=s.buf.slice(o,o+4);o+=4;}
    if(s.buf.length<o+l)return;let pay=Buffer.from(s.buf.slice(o,o+l));s.buf=s.buf.slice(o+l);
    if(m)for(let i=0;i<pay.length;i++)pay[i]^=mask[i%4];
    if(op===0x8){onClose&&onClose();return;}if(op===0x9)continue;
    if(op===0x1||op===0x2)onData(pay);
  }
}
function connectWS(core,token,target){
  return new Promise((res,rej)=>{
    const{host,port}=splitHostPort(core);
    const sec=port===443||process.env.FABRIC_TLS==='true';
    const sock=sec?tls.connect({host,port,servername:host,rejectUnauthorized:process.env.FABRIC_TLS_INSECURE!=='1'}):net.connect({host,port});
    const key=crypto.randomBytes(16).toString('base64');
    const wsPath='/api/proxy/ws?target='+encodeURIComponent(target);
    let hand=Buffer.alloc(0),ready=false,st={buf:Buffer.alloc(0)};
    const api={socket:sock,send:b=>{if(!sock.destroyed)sock.write(wsFrame(Buffer.from(b)))},close:()=>{try{sock.end()}catch(e){}},onData:null,onClose:null};
    sock.setTimeout(30000);
    sock.on('connect',()=>{sock.write('GET '+wsPath+' HTTP/1.1\r\nHost: '+core+'\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: '+key+'\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: omegavps-binary\r\nAuthorization: Bearer '+token+'\r\n\r\n')});
    sock.on('data',c=>{
      if(!ready){hand=Buffer.concat([hand,c]);let i=hand.indexOf('\r\n\r\n');if(i<0)return;let h=hand.slice(0,i).toString('latin1');if(!h.startsWith('HTTP/1.1 101')&&!h.startsWith('HTTP/1.0 101')){sock.destroy();return rej(Error(h.split('\r\n')[0]||'handshake'))}ready=true;let r=hand.slice(i+4);if(r.length){st.buf=Buffer.concat([st.buf,r]);parseFrames(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose())}return res(api)}
      st.buf=Buffer.concat([st.buf,c]);parseFrames(st,b=>api.onData&&api.onData(b),()=>api.onClose&&api.onClose());
    });
    sock.on('timeout',()=>{sock.destroy();rej(Error('ws timeout'))});
    sock.on('error',rej);sock.on('close',()=>{if(api.onClose)api.onClose()});
  });
}
function localAddr(){for(const l of Object.values(os.networkInterfaces()))for(const n of l||[])if(n.family==='IPv4'&&!n.internal)return n.address;return'127.0.0.1'}
function startInternet(core,token,opts){
  const listen=opts.listen||'127.0.0.1:1080',pacLs=opts.pac||(opts.phone?'0.0.0.0:1081':'127.0.0.1:1081');
  const pHost=listen.startsWith('0.0.0.0:')?localAddr():listen.split(':')[0],pPort=listen.split(':').pop();
  const pac='function FindProxyForURL(url,host){return "PROXY '+pHost+':'+pPort+'; DIRECT"}';
  http.createServer((q,r)=>{r.writeHead(501,{'content-type':'text/plain'});r.end('Fabric internet client supports HTTPS CONNECT.\n')})
    .on('connect',async(q,c)=>{let ws;try{ws=await connectWS(core,token,q.url);c.write('HTTP/1.1 200 Connection Established\r\n\r\n');ws.onData=b=>c.write(b);ws.onClose=()=>c.destroy();c.on('data',b=>ws.send(b));c.on('close',()=>ws.close());c.on('error',()=>ws.close())}catch(e){console.error('[fabric-cell] CONNECT '+q.url+' failed:',e.message);c.write('HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain\r\nContent-Length: '+Buffer.byteLength(e.message)+'\r\n\r\n'+e.message);c.destroy()}})
    .listen(parseInt(pPort,10),listen.split(':')[0],()=>console.error('[fabric-cell] Internet proxy on http://'+listen));
  const pacP=parseInt(pacLs.split(':').pop(),10),pacH=pacLs.split(':')[0];
  http.createServer((q,r)=>{r.writeHead(200,{'content-type':'application/x-ns-proxy-autoconfig'});r.end(pac)}).listen(pacP,pacH,()=>console.error('[fabric-cell] PAC: http://'+pHost+':'+pacP+'/proxy.pac'));
}

function help(){
  console.log(`
Fabric Cell v3.0.0 — Universal Compute OS

  fabric-cell server [--port 9090] [--token <token>]
    Start Core master. Cells connect to this.

  fabric-cell connect <core-host:port> <token> [node-id]
    Join as compute cell.

  fabric-cell internet <core-host:port> <share-token> [--phone] [--listen addr:port]
    Share bandwidth via local proxy. --phone for mobile.

  fabric-cell --help
    This help.

Env:
  NEXUS_AUTH_TOKEN     Auth token for connect/server
  FABRIC_SHARE_TOKEN   Share token for internet
  FABRIC_CELL_MIRROR   Binary download mirror
`);
}

async function main(){
  const args=process.argv.slice(2);
  if(!args.length||args[0]==='--help'||args[0]==='-h'){help();return;}
  const cmd=args[0];let binArgs=[],envVars={};

  if(cmd==='server'){
    let port='9090',token=process.env.NEXUS_AUTH_TOKEN||'';
    for(let i=1;i<args.length;i++){if((args[i]==='--port'||args[i]==='-p')&&args[i+1]){port=args[++i];continue;}if((args[i]==='--token'||args[i]==='-t')&&args[i+1]){token=args[++i];continue;}}
    if(!token){token=crypto.randomBytes(24).toString('hex');console.error('[fabric-cell] Generated token: '+token);}
    const bp=await ensureBinary('fabric-server',5);
    console.error('[fabric-cell] Starting Core :'+port+'...');
    const c=spawn(bp,['--port',port],{stdio:'inherit',env:{...process.env,NEXUS_AUTH_TOKEN:token,NEXUS_PORT:port,NEXUS_IS_PRIMARY:'true',NEXUS_DISABLE_TLS:'true'}});
    c.on('exit',c=>process.exit(c||0));c.on('error',e=>{console.error('[fabric-cell] Server failed:',e.message);process.exit(1)});return;
  }

  if(cmd==='internet'||cmd==='proxy'||cmd==='bandwidth'){
    const host=args[1]||'',token=args[2]||process.env.FABRIC_SHARE_TOKEN||'';
    const opts={listen:'127.0.0.1:1080',pac:'',phone:false};
    for(let i=3;i<args.length;i++){if((args[i]==='--listen'||args[i]==='-l')&&args[i+1]){opts.listen=args[++i];continue;}if(args[i]==='--phone'||args[i]==='--share'){opts.phone=true;opts.listen='0.0.0.0:1080';continue;}}
    if(!host||!token){console.error('Usage: fabric-cell internet <host:port> <share-token> [--phone]');process.exit(1);}
    console.error('[fabric-cell] Internet proxy -> '+host);startInternet(host,token,opts);return;
  }

  if(cmd==='connect'||cmd==='one'){
    const host=args[1]||'',token=args[2]||'',nodeId=args[3]||('cell-'+os.hostname().split('.')[0]+'-'+crypto.randomBytes(4).toString('hex'));
    if(!host){console.error('Usage: fabric-cell connect <host:port> <token> [node-id]');process.exit(1);}
    if(!token&&!process.env.NEXUS_AUTH_TOKEN){console.error('Missing token');process.exit(1);}
    envVars={NEXUS_ADDR:host,NEXUS_AUTH_TOKEN:token||process.env.NEXUS_AUTH_TOKEN||'',SENTRY_NODE_ID:nodeId,SENTRY_GROUP:process.env.SENTRY_GROUP||'default'};
    if(cmd==='one'){envVars.FABRIC_TRUSTED_EXEC='1';envVars.FABRIC_BW_GB=process.env.FABRIC_BW_GB||'1000';}
    console.error('[fabric-cell] '+(cmd==='one'?'Trusted cell':'Cell')+' '+nodeId+' -> '+host);
    const bp=await ensureBinary('fabric-sentry',1);
    const c=spawn(bp,args.slice(4),{stdio:'inherit',env:{...process.env,...envVars,FABRIC_SENTRY_BINARY:'1'}});
    c.on('exit',c=>process.exit(c||0));c.on('error',e=>{console.error('[fabric-cell] Failed:',e.message);process.exit(1)});return;
  }

  console.error('[fabric-cell] Unknown: '+cmd);process.exit(1);
}
if(require.main===module)main();
