package taskexec

import (
	"context"
	"testing"

	"github.com/pocketbase/pocketbase"
	pbcore "github.com/pocketbase/pocketbase/core"
)

func TestExclusiveWorkerAndInterruptedRecovery(t *testing.T) {
	dir := t.TempDir()
	first, err := lockWorker(dir)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := lockWorker(dir); err == nil {
		other.Close()
		t.Fatal("second live worker acquired directory")
	}
	first.Close()
	replacement, err := lockWorker(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	app := pocketbase.NewWithConfig(pocketbase.Config{DefaultDataDir: t.TempDir()})
	if err = app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	defer app.ResetBootstrapState()
	col := pbcore.NewBaseCollection("tasks")
	for _, name := range []string{"status", "worker_id", "started_at", "completed_at", "scheduled_at", "error_message"} {
		col.Fields.Add(&pbcore.TextField{Name: name})
	}
	col.Fields.Add(&pbcore.JSONField{Name: "payload"})
	if err = app.Save(col); err != nil {
		t.Fatal(err)
	}
	record := pbcore.NewRecord(col)
	record.Set("status", "running")
	record.Set("worker_id", "dead-worker")
	record.Set("payload", map[string]any{"restore_committed": true, "provider_host_id": "existing-resource"})
	if err = app.Save(record); err != nil {
		t.Fatal(err)
	}
	if err = recoverInterruptedTasks(context.Background(), app); err != nil {
		t.Fatal(err)
	}
	saved, err := app.FindRecordById("tasks", record.Id)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err = saved.UnmarshalJSONField("payload", &payload); err != nil {
		t.Fatal(err)
	}
	if payload["restore_committed"] != true || payload["provider_host_id"] != "existing-resource" {
		t.Fatal("recovery lost committed progress")
	}
	if saved.GetString("status") != "pending" || saved.GetString("worker_id") != "" {
		t.Fatal("interrupted claim was not released")
	}
}
