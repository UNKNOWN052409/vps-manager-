"""Compare codec before/after on identical inputs in one process; no production duplication."""
import json,os,re,subprocess,tempfile,shutil,statistics
from pathlib import Path
from cluster_bootstrap import ensure_go
ROOT=Path(__file__).resolve().parents[2]
LEGACY="func legacyMarshalEnvBinary(env Envelope) []byte {\n\ttypeLen := len(env.Type)\n\tif typeLen > 65535 {\n\t\ttypeLen = 65535\n\t}\n\tdataLen := len(env.Data)\n\tif dataLen > 4294967295 {\n\t\tdataLen = 4294967295\n\t}\n\n\tbuf := make([]byte, 1+2+typeLen+4+dataLen)\n\tbuf[0] = binaryMagic\n\tbinary.BigEndian.PutUint16(buf[1:3], uint16(typeLen))\n\tcopy(buf[3:3+typeLen], env.Type[:typeLen])\n\tbinary.BigEndian.PutUint32(buf[3+typeLen:7+typeLen], uint32(dataLen))\n\tcopy(buf[7+typeLen:], env.Data[:dataLen])\n\treturn buf\n}\n\n"
BENCH='''package protocol
import ("encoding/binary";"encoding/json";"fmt";"testing")
var auditBenchmarkSink []byte
'''+LEGACY+'''
func BenchmarkAuditCodec(b *testing.B) {
 for _,size:=range []int{128,4096,65536} {
  payload:=make([]byte,size)
  for _,kind:=range []string{"stream_data","stream_π"} {
   env:=Envelope{Type:kind,Data:json.RawMessage(payload)}
   for _,mode:=range []string{"before","after"} {
    b.Run(fmt.Sprintf("%d/%s/%s",size,kind,mode),func(b *testing.B) {
     b.ReportAllocs();b.SetBytes(int64(size))
     for i:=0;i<b.N;i++ {if mode=="before" {auditBenchmarkSink=legacyMarshalEnvBinary(env)} else {auditBenchmarkSink=MarshalEnvBinary(env)}}
    })
   }
  }
 }
}
'''
def main():
 go=ensure_go()
 with tempfile.TemporaryDirectory(prefix='codec-benchmark-') as tmp:
  target=Path(tmp)/'protocol';shutil.copytree(ROOT/'protocol',target)
  (target/'audit_benchmark_test.go').write_text(BENCH)
  args=[go,'test','-run','^$','-bench','^BenchmarkAuditCodec$','-benchmem','-benchtime=100ms','-count=5']
  v=subprocess.run(args,cwd=target,env=dict(os.environ,GOWORK='off',GOARCH='amd64'),text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,timeout=180)
  rows={}
  for line in v.stdout.splitlines():
   m=re.match(r'BenchmarkAuditCodec/(.+)/(before|after)-\d+\s+\d+\s+([0-9.]+) ns/op',line)
   if m: rows.setdefault(m[1],{}).setdefault(m[2],[]).append(float(m[3]))
  summary={k:{'before_median_ns':statistics.median(v['before']),'after_median_ns':statistics.median(v['after']),'speedup':statistics.median(v['before'])/statistics.median(v['after'])} for k,v in rows.items() if set(v)=={'before','after'}}
  report={'exit_code':v.returncode,'command':args,'output':v.stdout,'samples':5,'summary':summary,'limitation':'Microbenchmark on one cluster worker, not end-to-end agent throughput or a controlled CI speed comparison.'}
  print('AUDIT_BENCHMARK_JSON '+json.dumps(report,separators=(',',':')),flush=True)
  return v.returncode
if __name__=='__main__':raise SystemExit(main())
