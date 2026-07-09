#!/usr/bin/env node
/**
 * Fabric Cell — postinstall hook.
 * Downloads the platform-specific sentry binary from Core CDN or GitHub raw.
 * Uses atomic download (temp file → rename) to prevent partial/corrupt files.
 */
const https=require('https'),http=require('http'),path=require('path'),fs=require('fs');
const BIN_DIR=path.join(__dirname,'bin');
var MIRROR=process.env.FABRIC_CELL_MIRROR||'https://ourproxy.sryze.cc/install/fabric-cell';
var FALLBACK='8acb5449f68c692f3dbecc261e1007a8289a25c8';

function binName(){
  const m={'win32':'windows','linux':'linux','darwin':'darwin'},a={'x64':'amd64','arm64':'arm64'};
  return 'fabric-sentry-'+(m[process.platform]||'linux')+'-'+(a[process.arch]||'amd64')+(process.platform==='win32'?'.exe':'');
}

function dl(url,fp){
  const tp=fp+'.tmp.'+process.pid;
  return new Promise((res,rej)=>{
    const f=fs.createWriteStream(tp),p=url.startsWith('https')?https:http;
    const cl=()=>{try{fs.unlinkSync(tp)}catch(e){}};
    const go=u=>{
      p.get(u,r=>{
        if(r.statusCode>=300&&r.statusCode<400&&r.headers.location){f.close();cl();return go(r.headers.location).then(res).catch(rej);}
        if(r.statusCode!==200){f.close();cl();return rej(Error('HTTP '+r.statusCode));}
        r.pipe(f);f.on('finish',()=>{f.close();try{fs.renameSync(tp,fp)}catch(e){cl();return rej(e)};res();});
        r.on('error',e=>{f.close();cl();rej(e);});
      }).on('error',e=>{f.close();cl();rej(e);});
    };go(url);
  });
}

async function install(){
  const name=binName(),dest=path.join(BIN_DIR,name);
  if(fs.existsSync(dest)){try{fs.chmodSync(dest,0o755)}catch(e){};const st=fs.statSync(dest);if(st.size>=1024*1024){console.error('[fabric-cell] '+name+' installed ('+(st.size/1024/1024).toFixed(1)+' MB)');return;}try{fs.unlinkSync(dest)}catch(e){}}
  fs.mkdirSync(BIN_DIR,{recursive:true});
  const urls=[MIRROR+'/'+name,'https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/refs/heads/master/packages/fabric-cell/bin/'+name,'https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin/'+name];
  let lastErr=null;
  for(const url of urls){
    try{console.error('[fabric-cell] Downloading '+name+'...');await dl(url,dest);try{fs.chmodSync(dest,0o755)}catch(e){};const sz=(fs.statSync(dest).size/1024/1024).toFixed(1);console.error('[fabric-cell] Installed '+name+' ('+sz+' MB)');return;}catch(e){lastErr=e;}
  }
  console.error('[fabric-cell] Download failed: '+lastErr.message);console.error('[fabric-cell] Run manually: fabric-cell connect ... (will retry)');
}
install();
