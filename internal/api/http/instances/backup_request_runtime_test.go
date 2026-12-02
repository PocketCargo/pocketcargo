package instancesapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/sshkeys"
	"github.com/pocketcargo/pocketcargo/internal/taskexec/handlers"
	"golang.org/x/crypto/ssh"
)

// The control-plane path is real; a loopback SSH fixture emulates the agent's
// normal daily_full report. No shell command or remote service is executed.
func TestRequestedBackupUsesExactIdentityAndReusesSuccess(t *testing.T) {
	_, services, host, group, instance := mutationFixture(t)
	ctx := context.Background()
	t.Setenv("POCKETCARGO_BACKUP_DRY_RUN", "false")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_ADMIN_URL", "http://127.0.0.1:1")
	t.Setenv("POCKETCARGO_BACKUP_AGENT_HMAC_SECRET", "fixture-only")
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.MarshalPrivateKey(private, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	errors := make(chan error, 4)
	var executions atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				server, chans, requests, err := ssh.NewServerConn(conn, config)
				if err != nil {
					errors <- err
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(requests)
				for newch := range chans {
					ch, requests, err := newch.Accept()
					if err != nil {
						errors <- err
						return
					}
					for req := range requests {
						if req.Type != "exec" {
							req.Reply(false, nil)
							continue
						}
						var command struct{ Command string }
						ssh.Unmarshal(req.Payload, &command)
						req.Reply(true, nil)
						io.Copy(io.Discard, ch)
						exit := uint32(0)
						if strings.Contains(command.Command, "-run-daily-full-once") {
							executions.Add(1)
							args := strings.Fields(command.Command)
							flag := func(name string) string {
								for i, a := range args {
									if a == name && i+1 < len(args) {
										return strings.Trim(args[i+1], "'\"")
									}
								}
								return ""
							}
							id := flag("-backup-id")
							backup, err := services.Backups.GetBackup(ctx, id)
							if err == nil && (backup.TaskID != flag("-backup-task-id") || string(backup.Type) != flag("-backup-type")) {
								err = fmt.Errorf("command identity mismatch")
							}
							if err == nil {
								backup.Status = domain.BackupStatusCompleted
								backup.StoragePath = "s3://fixture-only/request.gz"
								err = services.Backups.SaveBackup(ctx, backup)
							}
							if err == nil {
								time.Sleep(time.Millisecond)
								err = services.Backups.SaveBackup(ctx, &domain.Backup{UserID: host.UserID, InstanceID: instance.ID, Type: domain.BackupTypeDailyFull, Status: domain.BackupStatusCompleted, StoragePath: "s3://fixture-only/newer-cron.gz"})
							}

							if err != nil {
								errors <- err
								exit = 1
							}
						}
						ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{exit}))
						ch.Close()
						break
					}
				}
			}()
		}
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	host.SSHPort, _ = strconv.Atoi(port)
	host.AccessMode = domain.AccessModeSSH
	host.IP = "127.0.0.1"
	host.SSHUser = "fixture"
	host.SSHKey = string(pem.EncodeToMemory(key))
	host.SSHKeyFingerprint = sshkeys.Fingerprint(signer.PublicKey())
	if err = services.Hosts.SaveHost(ctx, host); err != nil {
		t.Fatal(err)
	}
	task := &domain.Task{Type: domain.TaskTypeBackupManual, Status: domain.TaskStatusRunning, InstanceID: instance.ID, GroupID: group.ID, HostID: host.ID, MaxRetries: 3}
	if err = services.Tasks.SaveTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = handlers.NewBackupManualHandler(services).Handle(ctx, task); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errors:
		t.Fatal(err)
	default:
	}
	rows, err := services.Backups.ListBackupsByInstance(ctx, instance.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected requested and cron records, got %d", len(rows))
	}
	requested, err := services.Backups.GetBackupByTaskID(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if requested.Type != domain.BackupTypeManual || requested.TaskID != task.ID || requested.StoragePath != "s3://fixture-only/request.gz" {
		t.Fatal("controller accepted unrelated cron record")
	}
	if err = handlers.NewBackupManualHandler(services).Handle(ctx, task); err != nil {
		t.Fatal(err)
	}
	if executions.Load() != 1 {
		t.Fatal("retry uploaded another backup instead of reusing completed request")
	}
}
