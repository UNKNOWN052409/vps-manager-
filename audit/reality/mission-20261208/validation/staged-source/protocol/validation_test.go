package protocol

import "testing"

func TestActionCap_ReadFileIsWrite(t *testing.T) {
	if ActionCap("read_file") != CapWrite {
		t.Fatalf("ActionCap(read_file)=%d want CapWrite=%d", ActionCap("read_file"), CapWrite)
	}
	if ActionCap("write_file") != CapWrite {
		t.Fatalf("ActionCap(write_file) mismatch")
	}
}

func TestValidateCommand_ReadFileAllowed(t *testing.T) {
	err := ValidateCommand(Command{CmdID: "r1", Action: "read_file", Params: map[string]string{"path": "/tmp/x"}})
	if err != nil {
		t.Fatalf("read_file should be allowed: %v", err)
	}
}

func TestValidateCommand_UnknownRejected(t *testing.T) {
	err := ValidateCommand(Command{CmdID: "u1", Action: "not_a_real_action_xyz"})
	if err == nil {
		t.Fatal("expected unsupported action error")
	}
}

func TestActionCap_DeleteFileIsWrite(t *testing.T) {
	if ActionCap("delete_file") != CapWrite {
		t.Fatalf("ActionCap(delete_file)=%d want CapWrite", ActionCap("delete_file"))
	}
}

func TestValidateCommand_DeleteFileAllowed(t *testing.T) {
	err := ValidateCommand(Command{CmdID: "d1", Action: "delete_file", Params: map[string]string{"path": "/tmp/x"}})
	if err != nil {
		t.Fatalf("delete_file should be allowed: %v", err)
	}
}

