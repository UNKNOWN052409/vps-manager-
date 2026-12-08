package main

import (
    "database/sql"
    "fmt"
    "net"
    "net/http"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "testing"
    "time"
)

// This helper runs the real production main in a separate owned process. It is
// selected only by child invocations, never by the causal cohort's root selector.
func TestStatePath08ServerHelper(t *testing.T) {
    if os.Getenv("STATEPATH08_HELPER") != "1" { return }
    main()
}

type statePath08Process struct {
    cmd *exec.Cmd
    done chan error
    log string
    baseURL string
}

func statePath08Start(t *testing.T, cwd, home, data, id string) *statePath08Process {
    t.Helper()
    listener, err := net.Listen("tcp", "127.0.0.1:0")
    if err != nil { t.Fatal(err) }
    port := listener.Addr().(*net.TCPAddr).Port
    _ = listener.Close()
    logPath := filepath.Join(t.TempDir(), "core.log")
    out, err := os.Create(logPath)
    if err != nil { t.Fatal(err) }
    t.Cleanup(func(){ _ = out.Close() })
    env := []string{}
    for _, value := range os.Environ() {
        key, _, _ := strings.Cut(value, "=")
        switch strings.ToUpper(key) {
        case "NEXUS_DATA_DIR", "FABRIC_STATE_DIR", "FABRIC_PASSIVE_STATE_PATH", "FABRIC_KERNEL_STATE_DIR", "FABRIC_OPTIMIZER_STATE_DIR", "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "NEXUS_MEMORY_ONLY", "NEXUS_ID", "NEXUS_PORT", "NEXUS_AUTH_TOKEN", "NEXUS_IS_PRIMARY", "NEXUS_PEERS", "STATEPATH08_HELPER", "TLS_CERT_PATH", "TLS_KEY_PATH", "TELEGRAM_BOT_TOKEN", "ADMIN_CHAT_IDS":
            continue
        }
        env = append(env, value)
    }
    env = append(env, "STATEPATH08_HELPER=1", "HOME="+home, "USERPROFILE="+home,
        "NEXUS_ID="+id, fmt.Sprintf("NEXUS_PORT=%d", port),
        "NEXUS_AUTH_TOKEN=statepath08-test-only", "NEXUS_DISABLE_TLS=true",
        "FABRIC_ALLOW_INSECURE_CORE=true", "BIND_HOST=127.0.0.1")
    if data != "" { env = append(env, "NEXUS_DATA_DIR="+data) }
    cmd := exec.Command(os.Args[0], "-test.run=^TestStatePath08ServerHelper$", "-test.timeout=100s")
    cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = cwd, env, out, out
    if err := cmd.Start(); err != nil { t.Fatal(err) }
    p := &statePath08Process{cmd:cmd, done:make(chan error,1), log:logPath, baseURL:fmt.Sprintf("http://127.0.0.1:%d", port)}
    go func(){ p.done <- cmd.Wait() }()
    t.Cleanup(func(){
        if cmd.Process != nil { _ = cmd.Process.Kill() }
        select { case <-p.done: case <-time.After(5*time.Second): t.Errorf("child process was not reaped") }
    })
    return p
}

func statePath08Health(t *testing.T, p *statePath08Process) {
    t.Helper()
    client := &http.Client{Timeout:time.Second}
    until := time.Now().Add(40*time.Second)
    for time.Now().Before(until) {
        response, err := client.Get(p.baseURL+"/health")
        if err == nil {
            _ = response.Body.Close()
            if response.StatusCode == http.StatusOK { return }
        }
        time.Sleep(100*time.Millisecond)
    }
    log, _ := os.ReadFile(p.log)
    t.Fatalf("server did not become healthy: %s", log)
}

func statePath08NoCWD(t *testing.T, cwd string) {
    t.Helper()
    entries, err := os.ReadDir(cwd)
    if err != nil { t.Fatal(err) }
    for _, entry := range entries {
        name := entry.Name()
        if strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".db-wal") || strings.HasSuffix(name, ".db-shm") || strings.HasPrefix(name, "data_") {
            t.Errorf("STATEPATH08_CWD_LEAK: %s", name)
        }
    }
}

func statePath08Audit(t *testing.T, root, id string) {
    t.Helper()
    var databases []string
    err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
        if err != nil { return err }
        if !info.IsDir() && info.Name() == "audit_"+id+".db" { databases = append(databases,path) }
        return nil
    })
    if err != nil { t.Fatalf("STATEPATH08_AUDIT_NOT_UNDER_ROOT: %s: %v", root, err) }
    if len(databases) != 1 { t.Fatalf("STATEPATH08_AUDIT_NOT_UNDER_ROOT: %s: found %d", root, len(databases)) }
    db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(databases[0])+"?mode=ro")
    if err != nil { t.Fatal(err) }
    defer db.Close()
    until := time.Now().Add(5*time.Second)
    var count int
    for time.Now().Before(until) {
        err = db.QueryRow("SELECT COUNT(*) FROM audit_events WHERE component='server' AND action='startup' AND fields LIKE ?", "%"+id+"%").Scan(&count)
        if err == nil && count > 0 { return }
        time.Sleep(50*time.Millisecond)
    }
    t.Fatalf("STATEPATH08_AUDIT_STARTUP_MISSING: %s: count=%d err=%v", databases[0], count, err)
}

func statePath08Dirs(t *testing.T, names ...string) {
    t.Helper()
    for _, name := range names { if err := os.MkdirAll(name,0700); err != nil { t.Fatal(err) } }
}

func TestStatePath08ExplicitRootOwnsAudit(t *testing.T) {
    tmp:=t.TempDir()
    cwd, home, data:=filepath.Join(tmp,"cwd"),filepath.Join(tmp,"home"),filepath.Join(tmp,"explicit")
    statePath08Dirs(t,cwd,home,data)
    p:=statePath08Start(t,cwd,home,data,"explicit-core")
    statePath08Health(t,p)
    statePath08NoCWD(t,cwd)
    statePath08Audit(t,data,"explicit-core")
}

func TestStatePath08DefaultRootOwnsAudit(t *testing.T) {
    tmp:=t.TempDir()
    cwd, home:=filepath.Join(tmp,"cwd"),filepath.Join(tmp,"home")
    statePath08Dirs(t,cwd,home)
    p:=statePath08Start(t,cwd,home,"","default-core")
    statePath08Health(t,p)
    statePath08NoCWD(t,cwd)
    statePath08Audit(t,filepath.Join(home,".fabric","data"),"default-core")
}

func TestStatePath08SameIDSeparateRoots(t *testing.T) {
    tmp:=t.TempDir()
    cwdA,cwdB,home,dataA,dataB:=filepath.Join(tmp,"cwd-a"),filepath.Join(tmp,"cwd-b"),filepath.Join(tmp,"home"),filepath.Join(tmp,"a"),filepath.Join(tmp,"b")
    statePath08Dirs(t,cwdA,cwdB,home,dataA,dataB)
    a:=statePath08Start(t,cwdA,home,dataA,"same-core")
    b:=statePath08Start(t,cwdB,home,dataB,"same-core")
    statePath08Health(t,a)
    statePath08Health(t,b)
    statePath08NoCWD(t,cwdA)
    statePath08NoCWD(t,cwdB)
    statePath08Audit(t,dataA,"same-core")
    statePath08Audit(t,dataB,"same-core")
}

func TestStatePath08LegacyStateCannotBeSilentlyReplaced(t *testing.T) {
    for _, name:=range []string{"audit_migrate-core.db","auth_migrate-core.db","fleet_migrate-core.db","workloads_migrate-core.db","ddos_blacklist_migrate-core.db","data_migrate-core"} {
        t.Run(name,func(t *testing.T){
            tmp:=t.TempDir()
            cwd,home,data:=filepath.Join(tmp,"cwd"),filepath.Join(tmp,"home"),filepath.Join(tmp,"new-root")
            statePath08Dirs(t,cwd,home,data)
            legacy:=filepath.Join(cwd,name)
            sentinel:=[]byte("retained legacy state\n")
            if name=="data_migrate-core" { statePath08Dirs(t,legacy);legacy=filepath.Join(legacy,"used_invites.json");sentinel=[]byte("{\"already-redeemed\":1700000000}\n") }
            if err:=os.WriteFile(legacy,sentinel,0600);err!=nil { t.Fatal(err) }
            p:=statePath08Start(t,cwd,home,data,"migrate-core")
            time.Sleep(2*time.Second)
            log,_:=os.ReadFile(p.log)
            if !strings.Contains(string(log),"Core state migration required") { t.Errorf("STATEPATH08_LEGACY_SILENT_REPLACEMENT: %s",name) }
            kept,err:=os.ReadFile(legacy)
            if err!=nil || string(kept)!=string(sentinel) { t.Errorf("legacy state changed: %s: %v",name,err) }
            entries,err:=os.ReadDir(data)
            if err!=nil { t.Fatal(err) }
            if len(entries)!=0 { t.Errorf("STATEPATH08_LEGACY_CREATED_NEW_STATE: %s",name) }
        })
    }
}
