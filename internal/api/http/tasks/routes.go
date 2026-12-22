package tasksapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

const (
	tasksCollectionPath = "/api/tasks"
	tasksItemPrefix     = "/api/tasks/"
	defaultTaskLimit    = 100
	maxTaskLimit        = 500
)

type resolver func() (service.Services, error)

type taskResponse struct {
	ID           string  `json:"id"`
	Type         string  `json:"type"`
	Status       string  `json:"status"`
	InstanceID   string  `json:"instance_id"`
	GroupID      string  `json:"group_id"`
	HostID       string  `json:"host_id"`
	RetryCount   int     `json:"retry_count"`
	MaxRetries   int     `json:"max_retries"`
	ErrorMessage string  `json:"error_message"`
	ScheduledAt  *string `json:"scheduled_at"`
	StartedAt    *string `json:"started_at"`
	CompletedAt  *string `json:"completed_at"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

type listTasksResponse struct {
	Items []taskResponse `json:"items"`
}

func Register(builder *appkit.Builder, resolve resolver) {
	builder.HandleRouteFunc("", tasksCollectionPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		handleListTasks(r.Context(), w, r, resolve)
	})

	builder.HandleRouteFunc("", tasksItemPrefix, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		id, ok := common.PathID(r.URL.Path, tasksItemPrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		handleGetTask(r.Context(), w, r, resolve, id)
	})
}

func handleListTasks(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}

	query := r.URL.Query()
	filter := store.TaskFilter{
		UserID:     userID,
		InstanceID: firstQuery(query.Get("instance_id"), query.Get("instance")),
		GroupID:    firstQuery(query.Get("group_id"), query.Get("vps_id"), query.Get("group")),
		HostID:     firstQuery(query.Get("host_id"), query.Get("host")),
		Limit:      defaultTaskLimit,
	}
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed <= 0 {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be a positive integer"})
			return
		}
		if parsed > maxTaskLimit {
			parsed = maxTaskLimit
		}
		filter.Limit = parsed
	}
	if raw := strings.ToLower(strings.TrimSpace(query.Get("status"))); raw != "" {
		status := domain.TaskStatus(raw)
		if !status.Valid() {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be pending, running, succeeded, or failed"})
			return
		}
		filter.Status = status
	}
	if raw := strings.ToLower(strings.TrimSpace(query.Get("type"))); raw != "" {
		taskType := domain.TaskType(raw)
		if !taskType.Valid() {
			common.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown task type"})
			return
		}
		filter.Type = taskType
	}

	tasks, err := services.Tasks.ListTasks(ctx, filter)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	items := make([]taskResponse, 0, len(tasks))
	for _, task := range tasks {
		if task != nil {
			items = append(items, mapTask(task))
		}
	}
	common.WriteJSON(w, http.StatusOK, listTasksResponse{Items: items})
}

func handleGetTask(ctx context.Context, w http.ResponseWriter, r *http.Request, resolve resolver, id string) {
	userID, ok := common.RequireAuthUserID(w, r)
	if !ok {
		return
	}
	services, err := resolve()
	if err != nil {
		common.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	task, err := services.Tasks.GetTask(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	owned, err := taskOwnedByUser(ctx, services, userID, task)
	if err != nil {
		common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if !owned {
		http.NotFound(w, r)
		return
	}
	common.WriteJSON(w, http.StatusOK, mapTask(task))
}

func taskOwnedByUser(ctx context.Context, services service.Services, userID string, task *domain.Task) (bool, error) {
	if task == nil {
		return false, nil
	}
	owned := false
	if task.HostID != "" {
		host, err := services.Hosts.GetHost(ctx, task.HostID)
		if err == nil && host != nil {
			if host.UserID != userID {
				return false, nil
			}
			owned = true
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	if task.GroupID != "" {
		group, err := services.Groups.GetGroup(ctx, task.GroupID)
		if err == nil && group != nil {
			if group.UserID != userID {
				return false, nil
			}
			owned = true
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	if task.InstanceID != "" {
		instance, err := services.Instances.GetInstance(ctx, task.InstanceID)
		if err == nil && instance != nil {
			group, groupErr := services.Groups.GetGroup(ctx, instance.GroupID)
			if groupErr == nil && group != nil {
				if group.UserID != userID {
					return false, nil
				}
				owned = true
			} else if groupErr != nil && !errors.Is(groupErr, sql.ErrNoRows) {
				return false, groupErr
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	return owned, nil
}

func mapTask(task *domain.Task) taskResponse {
	return taskResponse{
		ID:           task.ID,
		Type:         string(task.Type),
		Status:       string(task.Status),
		InstanceID:   task.InstanceID,
		GroupID:      task.GroupID,
		HostID:       task.HostID,
		RetryCount:   task.RetryCount,
		MaxRetries:   task.MaxRetries,
		ErrorMessage: task.ErrorMessage,
		ScheduledAt:  formatOptionalTime(task.ScheduledAt),
		StartedAt:    formatOptionalTime(task.StartedAt),
		CompletedAt:  formatOptionalTime(task.CompletedAt),
		CreatedAt:    task.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:    task.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func formatOptionalTime(value *time.Time) *string {
	if value == nil || value.IsZero() {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339)
	return &formatted
}

func firstQuery(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
