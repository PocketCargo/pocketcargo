package config

import "testing"

func TestBackupRequestArguments(t *testing.T) {
	args, err := (BackupRequest{BackupID: "backup1", TaskID: "task1", Type: "manual"}).Args()
	if err != nil || len(args) != 6 || args[1] != "backup1" || args[3] != "task1" || args[5] != "manual" {
		t.Fatalf("invalid identity arguments %v %v", args, err)
	}
	for _, r := range []BackupRequest{{TaskID: "task1"}, {BackupID: "../bad", Type: "manual"}, {BackupID: "backup1", Type: "unknown"}, {BackupID: "backup1"}} {
		if _, err := r.Args(); err == nil {
			t.Fatalf("accepted invalid request %#v", r)
		}
	}
	if args, err := (BackupRequest{}).Args(); err != nil || len(args) != 0 {
		t.Fatal("standalone daily backup changed")
	}
}
