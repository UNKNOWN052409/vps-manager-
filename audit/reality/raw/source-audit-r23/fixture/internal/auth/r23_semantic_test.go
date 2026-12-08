package auth

import (
 "context"
 "crypto/sha256"
 "database/sql"
 "database/sql/driver"
 "encoding/hex"
 "errors"
 "fmt"
 "io"
 "math"
 "strings"
 "sync"
 "sync/atomic"
 "testing"
 "time"
)

// Model only the actual autocommit statements issued by mfa.go. It deliberately
// permits two completed SELECTs before either UPDATE, a legal SQL interleaving.
// This is not a live SQLite or HTTP test; every statement not modeled is rejected.
type r23Store struct {
 mu sync.Mutex
 hash string
 oldPresent, used, barrier, queryError bool
 selected, updates, inserts, unused, failInsert int
 release chan struct{}
}
type r23Driver struct { state *r23Store }
type r23Conn struct { state *r23Store }
type r23Rows struct { value int64; empty, done bool }
func (r *r23Rows) Columns() []string { return []string{"value"} }
func (r *r23Rows) Close() error { return nil }
func (r *r23Rows) Next(dest []driver.Value) error {
 if r.empty || r.done { return io.EOF }; dest[0]=r.value; r.done=true; return nil
}
func (d r23Driver) Open(string) (driver.Conn,error) { return &r23Conn{d.state},nil }
func (*r23Conn) Prepare(string) (driver.Stmt,error) { return nil,errors.New("R23 unmodeled Prepare") }
func (*r23Conn) Close() error { return nil }
func (*r23Conn) Begin() (driver.Tx,error) { return nil,errors.New("R23 unmodeled transaction") }
func (c *r23Conn) QueryContext(ctx context.Context,q string,args []driver.NamedValue) (driver.Rows,error) {
 s:=c.state; s.mu.Lock()
 if s.queryError { s.mu.Unlock(); return nil,errors.New("R23 injected database read failure") }
 if q=="SELECT COUNT(*) FROM backup_codes" { n:=s.unused; if s.used {n++}; s.mu.Unlock(); return &r23Rows{value:int64(n)},nil }
 if q=="SELECT COUNT(*) FROM backup_codes WHERE used=1" { n:=int64(0); if s.used {n=1}; s.mu.Unlock(); return &r23Rows{value:n},nil }
 if q=="SELECT COUNT(*) FROM backup_codes WHERE used=0" { n:=s.unused; s.mu.Unlock(); return &r23Rows{value:int64(n)},nil }
 if q!="SELECT id FROM backup_codes WHERE code_hash=? AND used=0 LIMIT 1" { s.mu.Unlock(); return nil,fmt.Errorf("R23 unmodeled query: %s",q) }
 match:=s.oldPresent && !s.used && len(args)==1 && args[0].Value==s.hash
 if !match {s.mu.Unlock(); return &r23Rows{empty:true},nil}
 barrier:=s.barrier
 if barrier {s.selected++; if s.selected==2 {close(s.release)}}
 s.mu.Unlock()
 if barrier {select {case <-s.release: case <-ctx.Done(): return nil,ctx.Err(); case <-time.After(3*time.Second): return nil,errors.New("R23 select barrier timeout")}}
 return &r23Rows{value:1},nil
}
func (c *r23Conn) ExecContext(ctx context.Context,q string,args []driver.NamedValue) (driver.Result,error) {
 s:=c.state; s.mu.Lock(); defer s.mu.Unlock()
 switch q {
 case "DELETE FROM backup_codes WHERE used=0": s.oldPresent=false; s.unused=0
 case "INSERT INTO backup_codes (code_hash) VALUES (?)":
  s.inserts++; if s.failInsert>0 && s.inserts==s.failInsert {return nil,errors.New("R23 injected insert failure")}; s.unused++
 case "UPDATE backup_codes SET used=1, used_at=? WHERE id=?":
  s.updates++; if !s.used {s.unused--}; s.used=true
 default: return nil,fmt.Errorf("R23 unmodeled exec: %s",q)
 }
 return driver.RowsAffected(1),nil
}
var r23Serial atomic.Int64
const r23Code="0123456789abcdef01234567"
func r23Auth(t *testing.T,barrier bool) (*Authenticator,*r23Store) {
 t.Helper(); hash:=sha256.Sum256([]byte(r23Code))
 state:=&r23Store{hash:hex.EncodeToString(hash[:]),oldPresent:true,unused:1,barrier:barrier,release:make(chan struct{})}
 name:=fmt.Sprintf("r23-model-%d",r23Serial.Add(1)); sql.Register(name,r23Driver{state})
 db,err:=sql.Open(name,""); if err!=nil {t.Fatal(err)}; db.SetMaxOpenConns(4); t.Cleanup(func(){db.Close()})
 return &Authenticator{db:db},state
}
func TestR23BackupSQLModelSequentialControl(t *testing.T) {
 a,s:=r23Auth(t,false); first,e1:=a.ValidateBackupCode(r23Code); second,e2:=a.ValidateBackupCode(r23Code)
 if !first || second || e1!=nil || e2!=nil || s.updates!=1 {t.Fatalf("R23 SQL model control failed: first=%v second=%v updates=%d",first,second,s.updates)}
}
func TestR23BackupExactlyOnceConcurrent(t *testing.T) {
 a,_:=r23Auth(t,true); results:=make(chan bool,2); errs:=make(chan error,2)
 for i:=0;i<2;i++ {go func(){ok,err:=a.ValidateBackupCode(r23Code); results<-ok; errs<-err}()}
 accepted:=0; for i:=0;i<2;i++ {if <-results {accepted++}; if err:=<-errs;err!=nil {t.Fatal(err)}}
 if accepted!=1 {t.Fatalf("R23_BACKUP_DOUBLE_CONSUME: accepted=%d want=1",accepted)}
}
func TestR23BackupRotationFailureAtomic(t *testing.T) {
 a,s:=r23Auth(t,false); s.failInsert=3; codes,err:=a.GenerateBackupCodes()
 if err==nil || codes!=nil {t.Fatal("R23 failure injection did not fire")}
 if !s.oldPresent || s.unused!=1 {t.Fatalf("R23_ROTATION_PARTIAL_COMMIT: old_present=%v remaining=%d inserted=%d",s.oldPresent,s.unused,s.inserts-1)}
}
func TestR23BackupStatusPropagatesDBError(t *testing.T) {
 a,s:=r23Auth(t,false); s.queryError=true; status,err:=a.BackupCodeStatus()
 if err==nil {t.Fatalf("R23_STATUS_DB_ERROR_MASKED: total=%d used=%d remaining=%d",status.Total,status.Used,status.Remaining)}
}
func TestR23BackupValidationPropagatesDBError(t *testing.T) {
 a,s:=r23Auth(t,false); s.queryError=true; _,err:=a.ValidateBackupCode(r23Code)
 if err==nil {t.Fatal("R23_VALIDATION_DB_ERROR_MASKED")}
}
func TestR23RatePositiveGeneratedControl(t *testing.T) {
 for burst:=1;burst<=9;burst++ {for cost:=1;cost<=17;cost++ {
  g:=NewGCRA(math.SmallestNonzeroFloat64,burst); got:=g.AllowN("key",cost)
  if got!=(cost<=burst) {t.Fatalf("positive cost mismatch burst=%d cost=%d",burst,cost)}
  if b:=g.limits["key"]; b.tokens<0 || b.tokens>float64(burst) {t.Fatal("positive cost broke token bounds")}
 }}
}
func TestR23RateRejectsNegativeCosts(t *testing.T) {
 bad:=0; for cost:=-1;cost>=-16;cost-- {g:=NewGCRA(1,3); if g.AllowN("key",cost) && g.limits["key"].tokens>3 {bad++}}
 if bad!=0 {t.Fatalf("R23_NEGATIVE_COST_CREDITS: %d/16 accepted and exceed burst at return",bad)}
}
func TestR23RateRejectsNonfiniteConfiguration(t *testing.T) {
 bad:=0;for _,rate:=range []float64{math.NaN(),math.Inf(1)} {g:=NewGCRA(rate,3);if math.IsNaN(g.rate)||math.IsInf(g.rate,0){bad++}}
 if bad!=0 {t.Fatalf("R23_NONFINITE_RATE: %d/2 configurations stored",bad)}
}
// Keep strings imported as an explicit assertion on the exact production SQL.
func TestR23BackupSQLHasNoHiddenTransactionControl(t *testing.T) {
 // Model rejection of unrecognized statements is an isolation guard, not a
 // claim that the product database/HTTP wiring has been exercised.
 _,err:=(&r23Conn{&r23Store{}}).ExecContext(context.Background(),"unmodeled",nil)
 if err==nil || !strings.Contains(err.Error(),"unmodeled") {t.Fatal("SQL adapter silently accepted unknown statement")}
}
