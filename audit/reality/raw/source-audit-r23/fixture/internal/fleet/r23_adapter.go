// R23 adapter: only fields used by unchanged crash_circuit.go.
package fleet
import "sync"
type Manager struct { breakersMu sync.RWMutex; breakers map[string]*breakerEntry }
