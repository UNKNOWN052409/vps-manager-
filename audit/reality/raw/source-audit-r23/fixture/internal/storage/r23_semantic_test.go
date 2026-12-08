package storage
import ("bytes";"encoding/json";"log/slog";"strings";"testing";"github.com/omega-vps/protocol")
func TestR23MountLoadPropagatesFailures(t *testing.T) {
 cm:=NewConnectorManager();data,err:=json.Marshal(MountConfig{Mounts:[]protocol.StorageMount{{ID:"unavailable",Driver:protocol.StorageS3,Auth:map[string]string{"bucket":"r23-fixture"}}}});if err!=nil {t.Fatal(err)}
 err=cm.LoadMounts(data);if err==nil {t.Fatalf("R23_LOAD_FALSE_SUCCESS: restored=%d/1 err=nil",len(cm.ListMounts()))}
}
func TestR23MountDatabaseDoesNotLogCredential(t *testing.T) {
 var output bytes.Buffer;previous:=slog.Default();slog.SetDefault(slog.New(slog.NewTextHandler(&output,nil)));defer slog.SetDefault(previous)
 secret:="r23-synthetic-password";cm:=NewConnectorManager();_,err:=cm.Mount(protocol.StorageMount{ID:"db",Driver:protocol.StorageDB,Auth:map[string]string{"connection_string":"postgres://r23:"+secret+"@example.invalid/db"}},"node")
 if err==nil {t.Fatal("disabled DB connector unexpectedly succeeded")};if strings.Contains(output.String(),secret) {t.Fatal("R23_DATABASE_CREDENTIAL_LOGGED: synthetic credential appears in log output")}
}
func TestR23MountDisabledDriversFailClosedControl(t *testing.T) {
 entries:=[]protocol.StorageMount{
  {ID:"google",Driver:protocol.StorageGoogleDrive,Auth:map[string]string{"client_id":"fixture","refresh_token":"synthetic"}},
  {ID:"s3",Driver:protocol.StorageS3,Auth:map[string]string{"bucket":"fixture"}},
  {ID:"dav",Driver:protocol.StorageWebDAV,Auth:map[string]string{"url":"https://example.invalid"}},
  {ID:"db",Driver:protocol.StorageDB,Auth:map[string]string{"host":"example.invalid"}},
  {ID:"drop",Driver:protocol.StorageDropbox,Auth:map[string]string{"access_token":"synthetic"}},
 };cm:=NewConnectorManager();for _,entry:=range entries {state,err:=cm.Mount(entry,"node");if err==nil||state==nil||state.Status!="error"||cm.GetMount(entry.ID)!=nil {t.Fatalf("driver %s failed open",entry.Driver)}}
}
func TestR23MountAuthAliasingObservation(t *testing.T) {
 cm:=NewConnectorManager();_,err:=cm.Mount(protocol.StorageMount{ID:"fixture",Auth:map[string]string{"marker":"before"}},"node");if err!=nil {t.Fatal(err)}
 listed:=cm.ListMounts();listed[0].Mount.Auth["marker"]="after"
 if cm.GetMount("fixture").Mount.Auth["marker"]!="after" {t.Fatal("R23 mutable-alias observation no longer reproduces")}
 // Observation only: the API does not explicitly promise immutable snapshots.
}
