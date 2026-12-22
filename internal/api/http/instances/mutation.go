package instancesapi

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/api/http/common"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

var (
	// errInstanceChanged and the busy sentinels are returned for optimistic
	// concurrency conflicts and active-task collisions. HTTP handlers map them
	// to 409 Conflict instead of treating them as server failures.
	errInstanceChanged     = errors.New("instance changed; refresh before retrying")
	errInstanceTaskBusy    = errors.New("wait for the current instance task to finish")
	errInstanceReleaseBusy = errors.New("wait for the current release task to finish")
)

type instanceConflictError struct{ message string }

func (e instanceConflictError) Error() string { return e.message }

func newInstanceConflictError(message string) error {
	return instanceConflictError{message: message}
}

func isInstanceConflict(err error) bool {
	if errors.Is(err, errInstanceChanged) ||
		errors.Is(err, errInstanceTaskBusy) ||
		errors.Is(err, errInstanceReleaseBusy) {
		return true
	}
	var conflict instanceConflictError
	return errors.As(err, &conflict)
}

func writeInstanceQueueError(w http.ResponseWriter, err error) {
	if isInstanceConflict(err) {
		common.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	common.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

// Every metadata writer shares the release/lifecycle transaction boundary.
func commitInstanceMutation(ctx context.Context, services service.Services, observed *domain.Instance, mutate func(service.Services) error) error {
	if services.App == nil {
		return errors.New("application is not ready")
	}
	return services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := scoped.Instances.GetInstance(ctx, observed.ID)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(fresh, observed) {
			return errInstanceChanged
		}
		busy, err := imageReleaseBusy(tx, observed.ID)
		if err != nil {
			return err
		}
		if busy || fresh.Status == domain.InstanceStatusMigrating {
			return errInstanceTaskBusy
		}
		return mutate(scoped)
	})
}
