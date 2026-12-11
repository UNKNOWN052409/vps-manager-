#!/usr/bin/env node
// Native artifacts require an independently trusted SHA-256, never a digest
// fetched alongside a mutable binary. Shared by postinstall and the CLI.
const https=require('https'),path=require('path'),fs=require('fs'),crypto=require('crypto');
const {pipeline}=require('stream/promises');
const {Transform}=require('stream');
const BIN_DIR=path.join(__dirname,'bin');
const DEFAULT_CDN='https://ourproxy.sryze.cc/install/fabric-cell';

function binName(prefix='fabric-sentry'){
  const platforms={win32:'windows',linux:'linux',darwin:'darwin',android:'linux'};
  const arches={x64:'amd64',arm64:'arm64'};
  if(!platforms[process.platform]||!arches[process.arch])throw Error('Unsupported native platform');
  return prefix+'-'+platforms[process.platform]+'-'+arches[process.arch]+(process.platform==='win32'?'.exe':'');
}

function trustedDigest(prefix){
  // FABRIC_SHA256 has the same sentry-artifact contract as install-fabric-cell.sh.
  // A server is a different artifact and must have its own independently trusted pin.
  const key=prefix==='fabric-server'?'FABRIC_SERVER_SHA256':'FABRIC_SHA256';
  const digest=process.env[key]||'';
  if(!/^[a-fA-F0-9]{64}$/.test(digest))throw Error(key+' must be an independently trusted 64-hex SHA-256 for '+binName(prefix));
  return digest.toLowerCase();
}

async function validateBinary(file,digest,minBytes,platform=process.platform){
  const st=fs.lstatSync(file);
  if(!st.isFile()||st.size<minBytes)throw Error('Native artifact is not a regular file of the required size');
  const hash=crypto.createHash('sha256');
  let header=Buffer.alloc(0);
  for await(const chunk of fs.createReadStream(file)){
    if(header.length<4)header=Buffer.concat([header,chunk]).subarray(0,4);
    hash.update(chunk);
  }
  if(hash.digest('hex')!==digest)throw Error('Native artifact SHA-256 mismatch');
  const magic=header.toString('hex');
  const valid=platform==='win32'?magic.startsWith('4d5a'):platform==='darwin'?
    ['feedface','feedfacf','cefaedfe','cffaedfe','cafebabe','bebafeca','cafebabf','bfbafeca'].includes(magic):magic==='7f454c46';
  if(!valid)throw Error('Native artifact has an invalid executable header');
}

function secureURL(value,base){
  const u=new URL(value,base);
  if(u.protocol!=='https:'||u.username||u.password)throw Error('Native downloads require credential-free HTTPS URLs');
  return u;
}

async function dl(url,dest,digest,minBytes){
  let current=secureURL(url),tmp=null;
  const controller=new AbortController();
  const deadline=setTimeout(()=>controller.abort(),30000);
  try{
    for(let redirects=0;;redirects++){
      const response=await new Promise((resolve,reject)=>{
        const req=https.get(current,{signal:controller.signal,rejectUnauthorized:true},resolve);
        req.setTimeout(15000,()=>req.destroy(Error('Native download timed out')));
        req.on('error',reject);
      });
      if([301,302,303,307,308].includes(response.statusCode)){
        response.destroy();
        if(!response.headers.location||redirects>=5)throw Error('Native download redirect limit or missing Location');
        current=secureURL(response.headers.location,current);
        continue;
      }
      if(response.statusCode!==200){response.destroy();throw Error('HTTP '+response.statusCode);}
      const candidate=dest+'.tmp.'+process.pid+'.'+crypto.randomBytes(8).toString('hex');
      let fd;
      try{fd=fs.openSync(candidate,'wx',0o600);}catch(e){response.destroy();throw e;}
      tmp=candidate;
      let bytes=0;
      const limit=new Transform({transform(chunk,encoding,done){
        bytes+=chunk.length;
        done(bytes>512*1024*1024?Error('Native artifact exceeds size limit'):null,chunk);
      }});
      await pipeline(response,limit,fs.createWriteStream(tmp,{fd,autoClose:true}),{signal:controller.signal});
      await validateBinary(tmp,digest,minBytes);
      fs.chmodSync(tmp,0o755);
      const syncfd=fs.openSync(tmp,'r');
      try{fs.fsyncSync(syncfd);}finally{fs.closeSync(syncfd);}
      // The old cache remains intact until verification and all writes complete.
      fs.renameSync(tmp,dest);
      tmp=null;
      return dest;
    }
  }finally{
    clearTimeout(deadline);
    if(tmp)fs.unlinkSync(tmp);
  }
}

async function ensureBinary(prefix,minMB){
  const name=binName(prefix),digest=trustedDigest(prefix),dest=path.join(BIN_DIR,name);
  const minBytes=minMB*1024*1024;
  if(fs.existsSync(dest)){
    // Never chmod through a cache symlink or replace it implicitly.
    if(!fs.lstatSync(dest).isFile())throw Error('Native cache must be a regular file');
    try{await validateBinary(dest,digest,minBytes);fs.chmodSync(dest,0o755);return dest;}
    catch(e){console.error('[fabric] Cached '+name+' failed validation; staging a verified replacement.');}
  }
  fs.mkdirSync(BIN_DIR,{recursive:true});
  const mirror=(process.env.FABRIC_CDN||DEFAULT_CDN).replace(/\/+$/,'');
  const urls=[mirror+'/'+name,'https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin/'+name];
  let lastError;
  for(const url of urls){
    try{return await dl(url,dest,digest,minBytes);}catch(e){lastError=e;}
  }
  throw Error('Native download failed: '+lastError.message);
}

async function install(){
  const dest=await ensureBinary('fabric-sentry',1);
  console.error('[fabric] Verified '+path.basename(dest)+' installed.');
}

module.exports={binName,trustedDigest,validateBinary,dl,ensureBinary,install};
if(require.main===module)install().catch(e=>{console.error('[fabric] '+e.message);process.exitCode=1;});
