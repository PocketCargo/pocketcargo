package taskexec

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pocketbase/pocketbase/tools/security"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/service/taskservice"
	"github.com/pocketcargo/pocketcargo/internal/taskexec/handlers"
)

type Executor struct {
	logger    *slog.Logger
	workerID  string
	notifyCh  chan string
	stopOnce  sync.Once
	lifecycle sync.Mutex
	cancel    context.CancelFunc
	doneCh    chan struct{}
	stopped   atomic.Bool
	registry  *handlers.Registry
	tasks     *taskservice.Service
}

// NewExecutor constructs the task executor. Hook sources are the
// edition-supplied registries of pre-bootstrap / pre-destroy hooks
// (typically the appkit.Builder); pass nil for the core-only
// configuration.
func NewExecutor(
	logger *slog.Logger,
	services service.Services,
	bootstrapHooks appkit.HostPreBootstrapHookSource,
	destroyHooks appkit.HostPreDestroyHookSource,
) *Executor {
	return &Executor{
		logger:   logger.With("component", "taskexec"),
		workerID: buildWorkerID(),
		notifyCh: make(chan string, 64),
		tasks:    services.Tasks,
		registry: handlers.NewRegistry(
			handlers.NewProvisionHostHandler(services, bootstrapHooks),
			handlers.NewStartInstanceHandler(services),
			handlers.NewRestartInstanceHandler(services),
			handlers.NewStopInstanceHandler(services),
			handlers.NewRestoreInstanceHandler(services),
			handlers.NewBackupManualHandler(services),
			handlers.NewDailyFullBackupHandler(services),
			handlers.NewFinalBackupHandler(services),
			handlers.NewSyncBackupModeHandler(services),
			handlers.NewDestroyInstanceHandler(services),
			handlers.NewPurgeInstanceHandler(services),
			handlers.NewDestroyGroupHandler(services, destroyHooks),
			handlers.NewPublishVersionHandler(services),
			handlers.NewPruneOldVersionsHandler(services),
			handlers.NewUpgradeAgentHandler(services),
		),
	}
}

func (e *Executor) Start(ctx context.Context) {
	loopCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	e.lifecycle.Lock()
	e.cancel = cancel
	e.doneCh = doneCh
	e.lifecycle.Unlock()

	ticker := time.NewTicker(3 * time.Second)
	go func() {
		defer close(doneCh)
		defer ticker.Stop()
		e.logger.InfoContext(loopCtx, "task executor loop started")
		e.runFallbackPoll(loopCtx)
		for {
			select {
			case <-loopCtx.Done():
				e.logger.InfoContext(loopCtx, "task executor loop stopped")
				return
			case taskID, ok := <-e.notifyCh:
				if !ok {
					e.logger.InfoContext(ctx, "task executor notification channel closed")
					return
				}
				e.logger.InfoContext(ctx, "received task notification", "task_id", taskID)
				if err := e.dispatchTaskByID(loopCtx, taskID); err != nil {
					e.logger.WarnContext(ctx, "task dispatch failed", "task_id", taskID, "error", err)
				}
			case <-ticker.C:
				e.runFallbackPoll(loopCtx)
			}
		}
	}()
}

func (e *Executor) Stop() {
	e.stopOnce.Do(func() {
		e.stopped.Store(true)

		e.lifecycle.Lock()
		cancel := e.cancel
		doneCh := e.doneCh
		e.lifecycle.Unlock()

		if cancel != nil {
			cancel()
		}
		close(e.notifyCh)
		if doneCh != nil {
			<-doneCh
		}
	})
}

func (e *Executor) Notify(taskID string) {
	if taskID == "" {
		return
	}
	if e.stopped.Load() {
		return
	}
	defer func() {
		if recover() != nil {
			// Ignore notify on a closing/closed channel during shutdown.
		}
	}()

	select {
	case e.notifyCh <- taskID:
	default:
		e.logger.Warn("task notification dropped because the queue is full", "task_id", taskID)
	}
}

func (e *Executor) dispatchTaskByID(ctx context.Context, taskID string) error {
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	if e.stopped.Load() {
		return nil
	}
	if e.tasks == nil {
		return errors.New("task service is not configured")
	}

	claimed, err := e.tasks.ClaimPendingTask(ctx, taskID, e.workerID)
	if err != nil {
		if isContextInterrupted(ctx, err) {
			return e.requeueClaimedTask(taskID, e.workerID)
		}
		return err
	}
	if !claimed {
		return nil
	}

	task, err := e.tasks.GetTask(ctx, taskID)
	if err != nil {
		if isContextInterrupted(ctx, err) {
			return e.requeueClaimedTask(taskID, e.workerID)
		}
		return err
	}

	return e.handleClaimedTask(ctx, task)
}

func (e *Executor) handleClaimedTask(ctx context.Context, task *domain.Task) error {
	if task == nil {
		return errors.New("task is nil")
	}
	if ctx != nil && ctx.Err() != nil {
		return e.requeueClaimedTask(task.ID, e.workerID)
	}

	err := e.registry.Handle(ctx, task)
	if ctx != nil && ctx.Err() != nil {
		return e.requeueClaimedTask(task.ID, e.workerID)
	}

	switch {
	case err == nil:
		task.Status = taskstatusSucceeded
		task.ErrorMessage = ""
		now := time.Now().UTC()
		task.CompletedAt = &now
		if saveErr := e.saveClaimedTask(ctx, task); saveErr != nil {
			return errors.Join(err, saveErr)
		}
		return nil
	case errors.Is(err, handlers.ErrTaskTypeUnhandled):
		task.Status = taskstatusFailed
		task.ErrorMessage = "task type is not implemented"
		now := time.Now().UTC()
		task.CompletedAt = &now
		if saveErr := e.saveClaimedTask(ctx, task); saveErr != nil {
			return errors.Join(err, saveErr)
		}
		return nil
	default:
		nextRetryCount := task.RetryCount + 1
		if task.MaxRetries > 0 && nextRetryCount <= task.MaxRetries {
			task.Status = domain.TaskStatusPending
			task.RetryCount = nextRetryCount
			task.WorkerID = ""
			task.ErrorMessage = err.Error()
			task.StartedAt = nil
			task.CompletedAt = nil
			nextSchedule := time.Now().UTC().Add(retryBackoff(nextRetryCount))
			task.ScheduledAt = &nextSchedule
			if saveErr := e.saveClaimedTask(ctx, task); saveErr != nil {
				return errors.Join(err, saveErr)
			}
			return err
		}

		task.Status = taskstatusFailed
		task.RetryCount = nextRetryCount
		task.ErrorMessage = err.Error()
		now := time.Now().UTC()
		task.CompletedAt = &now
		if saveErr := e.saveClaimedTask(ctx, task); saveErr != nil {
			return errors.Join(err, saveErr)
		}
		return err
	}
}

func (e *Executor) saveClaimedTask(ctx context.Context, task *domain.Task) error {
	if err := e.tasks.SaveTask(ctx, task); err != nil {
		if isContextInterrupted(ctx, err) {
			return e.requeueClaimedTask(task.ID, e.workerID)
		}
		return err
	}
	return nil
}

func isContextInterrupted(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		(ctx != nil && ctx.Err() != nil)
}

// requeueClaimedTask releases a claim after shutdown or context interruption.
// Use a detached, bounded context because the executor's task context is
// already canceled by the time this path runs.
func (e *Executor) requeueClaimedTask(taskID string, workerID string) error {
	if taskID == "" || e.tasks == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	task, err := e.tasks.GetTask(ctx, taskID)
	if err != nil {
		return fmt.Errorf("reload interrupted task %s: %w", taskID, err)
	}
	if task == nil || task.Status != domain.TaskStatusRunning || task.WorkerID != workerID {
		return nil
	}

	task.Status = domain.TaskStatusPending
	task.WorkerID = ""
	task.ErrorMessage = "task interrupted before completion; queued for retry"
	task.StartedAt = nil
	task.CompletedAt = nil
	nextSchedule := time.Now().UTC().Add(retryBackoff(1))
	task.ScheduledAt = &nextSchedule
	if err := e.tasks.SaveTask(ctx, task); err != nil {
		return fmt.Errorf("requeue interrupted task %s: %w", taskID, err)
	}
	return nil
}

func retryBackoff(retryCount int) time.Duration {
	switch retryCount {
	case 1:
		return 3 * time.Second
	case 2:
		return 10 * time.Second
	default:
		return 60 * time.Second
	}
}

func (e *Executor) runFallbackPoll(ctx context.Context) {
	if e.tasks == nil {
		return
	}

	e.logger.InfoContext(ctx, "running fallback task poll")
	tasks, err := e.tasks.ListPendingDueTasks(ctx, 20)
	if err != nil {
		e.logger.WarnContext(ctx, "fallback task poll failed", "error", err)
		return
	}

	for _, task := range tasks {
		if task == nil || task.ID == "" {
			continue
		}
		if err := e.dispatchTaskByID(ctx, task.ID); err != nil {
			e.logger.WarnContext(ctx, "fallback task dispatch failed", "task_id", task.ID, "error", err)
		}
	}
}

func buildWorkerID() string {
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "localhost"
	}

	return hostname + "-taskexec-" + security.RandomString(12)
}

const (
	taskstatusSucceeded = "succeeded"
	taskstatusFailed    = "failed"
)
