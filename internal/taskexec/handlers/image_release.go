package handlers

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/imagecatalog"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/releaseimage"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

type releaseDataPair struct{ generation, snapshot *pbcore.Record }

// prepareImageRelease runs only with a stopped application. It creates a frozen
// checkpoint and a separate writable copy; migrations never touch the checkpoint.
// Release, resource, instance and task pointers are committed in one transaction.
func (h PublishVersionHandler) prepareImageRelease(ctx context.Context, task *domain.Task) error {
	if done, _ := task.Payload["image_release_committed"].(bool); done {
		return nil
	}
	app := h.services.App
	instance, host, err := loadInstanceAndHost(ctx, h.services, task.InstanceID)
	if err != nil {
		return err
	}
	if instance == nil || host == nil {
		return errors.New("image release requires an instance and host")
	}
	targetID, _ := task.Payload["version_id"].(string)
	target, err := app.FindRecordById("instance_versions", targetID)
	if err != nil {
		return err
	}
	rollback, _ := task.Payload["rollback"].(bool)
	expected := "draft"
	if rollback {
		expected = "archived"
	}
	if target.GetString("instance") != instance.ID || target.GetString("status") != expected {
		return errors.New("release state changed before preparation")
	}
	previous, err := app.FindRecordById("instance_versions", instance.CurrentVersionID)
	if err != nil {
		return fmt.Errorf("load previous release: %w", err)
	}
	if previous.GetString("instance") != instance.ID {
		return errors.New("previous release belongs to another instance")
	}
	if !rollback {
		for _, collection := range []string{"db_generations", "storage_snapshots"} {
			rows, err := app.FindRecordsByFilter(collection, "instance={:instance} && status='draft'", "", 1, 0, dbx.Params{"instance": instance.ID})
			if err != nil {
				return err
			}
			if len(rows) > 0 {
				return errors.New("publish or discard uploaded database/storage drafts before an image upgrade")
			}
		}
	}
	running, err := hostfs.Output(ctx, host, "docker ps -q --filter "+shellescape.Quote("label=pc.instance_id="+instance.ID))
	if err != nil {
		return err
	}
	if strings.TrimSpace(running) != "" {
		return errors.New("stop all containers for this instance before preparing an image release")
	}
	if instance.ContainerID != "" {
		state, err := hostfs.Output(ctx, host, "docker inspect --format '{{.State.Running}}' "+shellescape.Quote(instance.ContainerID))
		if err != nil {
			return err
		}
		if strings.TrimSpace(state) != "false" {
			return errors.New("previous container is still running")
		}
	}
	oldRef := instance.Image
	if oldRef == "" {
		oldRef = imagecatalog.DefaultImage()
	}
	oldDigest := instance.ImageDigest
	if oldDigest == "" {
		oldDigest, err = releaseimage.Current(ctx, host, instance.ContainerID, oldRef)
		if err != nil {
			return err
		}
	}
	ref := target.GetString("image_digest")
	if ref == "" {
		ref = target.GetString("image")
	}
	digest, err := releaseimage.Pin(ctx, host, ref)
	if err != nil {
		return err
	}
	op, err := hostfs.ForHost(host)
	if err != nil {
		return err
	}
	paths := op.Layout().ForPointers(instance.ID, "", instance.CurrentGeneration, instance.CurrentStorageSnapshot)
	if instance.ContainerID == "" && instance.CurrentGeneration == "" {
		if err := op.RunCommand(ctx, "mkdir -p "+shellescape.Quote(paths.DataDir)+" "+shellescape.Quote(paths.StorageDir)); err != nil {
			return err
		}
	}
	checkpoint, err := newReleaseDataPair(app, instance.ID, op.Layout())
	if err != nil {
		return err
	}
	working, err := newReleaseDataPair(app, instance.ID, op.Layout())
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			// Only freshly allocated directories are removed. Existing live data
			// and recovery points are never overwritten during preparation.
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			for _, pair := range []releaseDataPair{checkpoint, working} {
				_ = op.RunCommand(cleanupCtx, "rm -rf "+shellescape.Quote(op.Layout().GenerationDir(instance.ID, pair.generation.Id))+" "+shellescape.Quote(op.Layout().SnapshotDir(instance.ID, pair.snapshot.Id)))
			}
		}
	}()
	if err := copyReleaseData(ctx, op, instance.ID, paths, checkpoint, host.RuntimeProfile != nil); err != nil {
		return err
	}
	workingSource := paths
	if rollback {
		if !target.GetBool("recovery_ready") || target.GetString("paired_generation") == "" || target.GetString("paired_storage_snapshot") == "" {
			return errors.New("target release has no complete recovery point")
		}
		for collection, id := range map[string]string{"db_generations": target.GetString("paired_generation"), "storage_snapshots": target.GetString("paired_storage_snapshot")} {
			row, err := app.FindRecordById(collection, id)
			if err != nil || row.GetString("instance") != instance.ID {
				return errors.New("target recovery data is unavailable")
			}
		}
		workingSource = op.Layout().ForPointers(instance.ID, "", target.GetString("paired_generation"), target.GetString("paired_storage_snapshot"))
	}
	if err := copyReleaseData(ctx, op, instance.ID, workingSource, working, host.RuntimeProfile != nil); err != nil {
		return err
	}
	err = app.RunInTransaction(func(tx pbcore.App) error {
		services := service.NewServices(pbstore.NewRepositories(tx), tx)
		fresh, err := services.Instances.GetInstance(ctx, instance.ID)
		if err != nil {
			return err
		}
		if fresh.CurrentVersionID != instance.CurrentVersionID || fresh.CurrentGeneration != instance.CurrentGeneration || fresh.CurrentStorageSnapshot != instance.CurrentStorageSnapshot || fresh.GroupID != instance.GroupID {
			return errors.New("instance changed while image release was prepared")
		}
		prev, err := tx.FindRecordById("instance_versions", previous.Id)
		if err != nil {
			return err
		}
		next, err := tx.FindRecordById("instance_versions", target.Id)
		if err != nil {
			return err
		}
		if next.GetString("status") != expected {
			return errors.New("release changed while preparation was running")
		}
		if err := saveReleaseDataPair(tx, instance.ID, checkpoint, "superseded"); err != nil {
			return err
		}
		if err := saveReleaseDataPair(tx, instance.ID, working, "active"); err != nil {
			return err
		}
		prev.Set("image_digest", oldDigest)
		prev.Set("paired_generation", checkpoint.generation.Id)
		prev.Set("paired_storage_snapshot", checkpoint.snapshot.Id)
		prev.Set("recovery_ready", true)
		prev.Set("status", "archived")
		if err := tx.Save(prev); err != nil {
			return err
		}
		next.Set("image_digest", digest)
		next.Set("status", "active")
		if !rollback {
			next.Set("paired_generation", working.generation.Id)
			next.Set("paired_storage_snapshot", working.snapshot.Id)
		}
		if err := tx.Save(next); err != nil {
			return err
		}
		fresh.CurrentVersionID = next.Id
		fresh.CurrentGeneration = working.generation.Id
		fresh.CurrentStorageSnapshot = working.snapshot.Id
		fresh.Image = next.GetString("image")
		fresh.ImageName = next.GetString("image_name")
		fresh.ImageVersion = next.GetString("image_version")
		fresh.ImageDigest = digest
		fresh.ReleasePrepared = false
		fresh.LastErrorMessage = ""
		if err := services.Instances.SaveInstance(ctx, fresh); err != nil {
			return err
		}
		task.Payload["image_release_committed"] = true
		if err := services.Tasks.SaveTask(ctx, task); err != nil {
			delete(task.Payload, "image_release_committed")
			return err
		}
		return nil
	})
	if err != nil {
		delete(task.Payload, "image_release_committed")
		return err
	}
	committed = true
	return nil
}

func newReleaseDataPair(app pbcore.App, instanceID string, layout instanceruntime.Layout) (releaseDataPair, error) {
	genCol, err := app.FindCollectionByNameOrId("db_generations")
	if err != nil {
		return releaseDataPair{}, err
	}
	snapCol, err := app.FindCollectionByNameOrId("storage_snapshots")
	if err != nil {
		return releaseDataPair{}, err
	}
	g, s := pbcore.NewRecord(genCol), pbcore.NewRecord(snapCol)
	g.Id = security.RandomStringWithAlphabet(15, "abcdefghijklmnopqrstuvwxyz0123456789")
	s.Id = security.RandomStringWithAlphabet(15, "abcdefghijklmnopqrstuvwxyz0123456789")
	for _, record := range []*pbcore.Record{g, s} {
		record.Set("instance", instanceID)
		record.Set("source", "release")
		record.Set("notes", "Host-local image release data; retained with its release")
	}
	s.Set("storage_provider", "local")
	s.Set("bucket", "local")
	s.Set("object_prefix", layout.SnapshotDir(instanceID, s.Id))
	g.Set("storage_snapshot", s.Id)
	return releaseDataPair{g, s}, nil
}

func copyReleaseData(ctx context.Context, op hostfs.Operator, instanceID string, source instanceruntime.Paths, pair releaseDataPair, preserveOwnership bool) error {
	dataDir := op.Layout().GenerationDir(instanceID, pair.generation.Id)
	storageDir := op.Layout().SnapshotStorageDir(instanceID, pair.snapshot.Id)
	// Every destination is a new, private directory. The app is stopped, so
	// copying data.db together with its WAL and auxiliary files is consistent.
	copyFlags := "-a --no-preserve=ownership"
	if preserveOwnership {
		copyFlags = "-a"
	}
	command := fmt.Sprintf("set -eu; test -d %s; test -d %s; mkdir -p %s %s; cp %s %s/. %s/; rm -rf %s; cp %s %s/. %s/", shellescape.Quote(source.DataDir), shellescape.Quote(source.StorageDir), shellescape.Quote(dataDir), shellescape.Quote(storageDir), copyFlags, shellescape.Quote(source.DataDir), shellescape.Quote(dataDir), shellescape.Quote(filepath.Join(dataDir, "storage")), copyFlags, shellescape.Quote(source.StorageDir), shellescape.Quote(storageDir))
	// The backup agent may still hold a SQLite connection after the app stops.
	// Use SQLite's backup API for both PocketBase databases rather than rely
	// on a raw copy of files that a WAL checkpoint could concurrently change.
	for _, name := range []string{"data.db", "auxiliary.db"} {
		src, dest := filepath.Join(source.DataDir, name), filepath.Join(dataDir, name)
		cliPath := strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(dest)
		command += fmt.Sprintf("; if test -f %s; then rm -f %s %s %s %s; sqlite3 %s %s %s; fi", shellescape.Quote(src), shellescape.Quote(dest), shellescape.Quote(dest+"-wal"), shellescape.Quote(dest+"-shm"), shellescape.Quote(dest+"-journal"), shellescape.Quote(src), shellescape.Quote(".timeout 10000"), shellescape.Quote(".backup \""+cliPath+"\""))
		if preserveOwnership {
			command += fmt.Sprintf("; if test -f %s; then chown \"$(stat -c '%%u:%%g' %s)\" %s; chmod \"$(stat -c %%a %s)\" %s; fi", shellescape.Quote(src), shellescape.Quote(src), shellescape.Quote(dest), shellescape.Quote(src), shellescape.Quote(dest))
		}
	}
	if err := op.RunCommand(ctx, command); err != nil {
		return fmt.Errorf("copy stopped release data: %w", err)
	}
	return nil
}

func saveReleaseDataPair(app pbcore.App, instanceID string, pair releaseDataPair, status string) error {
	for collection, record := range map[string]*pbcore.Record{"db_generations": pair.generation, "storage_snapshots": pair.snapshot} {
		field := "generation_no"
		if collection == "storage_snapshots" {
			field = "snapshot_no"
		}
		var rows []*pbcore.Record
		if err := app.RecordQuery(collection).AndWhere(dbx.HashExp{"instance": instanceID}).OrderBy(field + " DESC").Limit(1).All(&rows); err != nil {
			return err
		}
		no := 1
		if len(rows) > 0 {
			no = rows[0].GetInt(field) + 1
		}
		if status == "active" {
			var active []*pbcore.Record
			if err := app.RecordQuery(collection).AndWhere(dbx.HashExp{"instance": instanceID, "status": "active"}).All(&active); err != nil {
				return err
			}
			for _, row := range active {
				row.Set("status", "superseded")
				if err := app.Save(row); err != nil {
					return err
				}
			}
		}
		record.Set(field, no)
		record.Set("status", status)
		if err := app.Save(record); err != nil {
			return err
		}
	}
	return nil
}
