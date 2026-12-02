package handlers

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

var ErrTaskTypeUnhandled = errors.New("task type is not handled by this registry")

type Handler interface {
	Type() domain.TaskType
	Handle(context.Context, *domain.Task) error
}

type Registry struct {
	handlers map[domain.TaskType]Handler
}

func NewRegistry(items ...Handler) *Registry {
	registry := &Registry{handlers: make(map[domain.TaskType]Handler, len(items))}
	for _, item := range items {
		if item == nil {
			continue
		}
		registry.handlers[item.Type()] = item
	}
	return registry
}

func (r *Registry) Get(taskType domain.TaskType) (Handler, bool) {
	if r == nil {
		return nil, false
	}
	handler, ok := r.handlers[taskType]
	return handler, ok
}

func (r *Registry) Handle(ctx context.Context, task *domain.Task) error {
	if task == nil {
		return ErrTaskTypeUnhandled
	}
	handler, ok := r.Get(task.Type)
	if !ok {
		return ErrTaskTypeUnhandled
	}
	return handler.Handle(ctx, task)
}
