package instancesapi

import (
	"context"
	"errors"
	"reflect"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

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
			return errors.New("instance changed; refresh before retrying")
		}
		busy, err := imageReleaseBusy(tx, observed.ID)
		if err != nil {
			return err
		}
		if busy || fresh.Status == domain.InstanceStatusMigrating {
			return errors.New("wait for the current instance task to finish")
		}
		return mutate(scoped)
	})
}
