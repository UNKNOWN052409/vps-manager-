package fleet
import ("testing";"time")
func r23Manager(entry *breakerEntry) *Manager {return &Manager{breakers:map[string]*breakerEntry{"n":entry}}}
func TestR23CircuitReservesOneHalfOpenProbe(t *testing.T) {
 m:=r23Manager(&breakerEntry{state:CircuitOpen,openedAt:time.Now().Add(-circuitCooldown-time.Minute)})
 allowed:=0;for i:=0;i<8;i++ {if !m.IsCircuitTripped("n"){allowed++}}
 if allowed!=1 {t.Fatalf("R23_UNRESERVED_PROBES: allowed=%d want=1 before any completion",allowed)}
}
func TestR23CircuitFailedProbeReopens(t *testing.T) {
 m:=r23Manager(&breakerEntry{state:CircuitHalfOpen,openedAt:time.Now().Add(-circuitCooldown-time.Minute)})
 opened:=m.RecordCrash("n")
 if !opened || !m.IsCircuitTripped("n") {t.Fatalf("R23_FAILED_PROBE_NOT_REOPENED: opened=%v state=%v",opened,m.breakers["n"].state)}
}
func TestR23CircuitSuccessfulHalfOpenProbeControl(t *testing.T) {
 m:=r23Manager(&breakerEntry{state:CircuitHalfOpen,consecutive:3});m.RecordRevive("n")
 if m.breakers["n"].state!=CircuitClosed || m.breakers["n"].consecutive!=0 || m.breakers["n"].lastRevive.IsZero() {t.Fatal("successful probe failed to close")}
}
