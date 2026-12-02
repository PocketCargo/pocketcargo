package taskexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	pbcore "github.com/pocketbase/pocketbase/core"
)

// The controller runs one executor per data directory. Kernel-held locking is
// released even after SIGKILL; a replacement worker can then recover its claims.
func lockWorker(dataDir string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(dataDir, "task-executor.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("another task executor holds this data directory")
	}
	return file, nil
}
func recoverInterruptedTasks(ctx context.Context, app pbcore.App) error {
	_, err := app.DB().NewQuery(`UPDATE tasks SET status='pending', worker_id='', started_at='', completed_at='', scheduled_at='', error_message='Previous worker interrupted; resuming saved task' WHERE status='running'`).WithContext(ctx).Execute()
	return err
}
