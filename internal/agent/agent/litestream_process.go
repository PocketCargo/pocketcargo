package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/agent/config"
)

type streamProcess struct {
	signature [32]byte
	cancel    context.CancelFunc
	done      chan struct{}
}

type streamSpec struct {
	instance   config.InstanceConfig
	configText string
	env        []string
	signature  [32]byte
}

// The agent owns child processes directly in container mode. Credentials remain
// in child environments, and neither command arguments nor logs contain them.
func (a *Agent) reconcileStreamingProcesses(instances []config.InstanceConfig, runtimeCfg config.RuntimeConfig) error {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	if a.streams == nil {
		a.streams = make(map[string]*streamProcess)
	}
	desired := map[string]streamSpec{}
	// Validate the complete desired set before stopping any existing process.
	for _, instance := range instances {
		if !wantsStreaming(instance) {
			continue
		}
		if instance.InstanceID == "" || instance.InstanceID == "." || instance.InstanceID == ".." || strings.ContainsAny(instance.InstanceID, "/\\\x00\r\n") {
			return errors.New("invalid streaming instance ID")
		}
		if _, exists := desired[instance.InstanceID]; exists {
			return errors.New("duplicate streaming instance ID")
		}
		if instance.RuntimeUser != "" {
			return errors.New("process streaming requires the agent container identity; runtime_user must be empty")
		}
		info, statErr := os.Stat(instance.DBPath)
		if os.IsNotExist(statErr) || (statErr == nil && info.Size() == 0) {
			continue
		}
		if statErr != nil {
			return fmt.Errorf("instance %s database is unavailable", instance.InstanceID)
		}
		if !info.Mode().IsRegular() {
			return errors.New("streaming database must be a regular file")
		}
		storage := resolveEffectiveStorage(runtimeCfg, instance)
		if instance.DBPath == "" || storage.Bucket == "" || storage.ObjectPrefix == "" {
			return fmt.Errorf("instance %s missing streaming database or storage configuration", instance.InstanceID)
		}
		text, err := renderLitestreamConfig(instance, runtimeCfg, storage)
		if err != nil {
			return err
		}
		env := streamEnvironment(storage)
		signatureData, _ := json.Marshal(struct {
			Config string
			Env    []string
		}{text, env})
		desired[instance.InstanceID] = streamSpec{instance, text, env, sha256.Sum256(signatureData)}
	}
	var binary string
	if len(desired) > 0 {
		var err error
		binary, err = exec.LookPath("litestream")
		if err != nil {
			return errors.New("litestream executable is unavailable")
		}
	}
	a.mu.RLock()
	baseCtx := a.runCtx
	a.mu.RUnlock()
	if len(desired) > 0 && (baseCtx == nil || baseCtx.Err() != nil) {
		return errors.New("agent must be running before starting streaming")
	}
	configPaths := make(map[string]string)
	// Prepare changed configurations before stopping healthy existing children.
	for id, spec := range desired {
		if process, exists := a.streams[id]; exists && process.signature == spec.signature {
			continue
		}
		stateDir := litestreamStateDir(runtimeCfg, spec.instance)
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return fmt.Errorf("create streaming state: %w", err)
		}
		// No recursive ownership changes: frozen release data stays untouched.
		if _, err := runSQLiteAsRuntimeUser(spec.instance, "pragma journal_mode=WAL;"); err != nil {
			return fmt.Errorf("prepare streaming WAL for %s", id)
		}
		configPath := filepath.Join(stateDir, "replicate.yml")
		if err := writePrivateConfig(configPath, []byte(spec.configText)); err != nil {
			return err
		}
		configPaths[id] = configPath
	}
	for id, process := range a.streams {
		spec, exists := desired[id]
		if exists && spec.signature == process.signature {
			continue
		}
		process.cancel()
		<-process.done
		delete(a.streams, id)
	}
	for id, spec := range desired {
		if _, exists := a.streams[id]; exists {
			continue
		}
		ctx, cancel := context.WithCancel(baseCtx)
		process := &streamProcess{signature: spec.signature, cancel: cancel, done: make(chan struct{})}
		a.streams[id] = process
		go a.superviseStream(ctx, process, id, binary, configPaths[id], spec.env)
	}
	return nil
}

func streamEnvironment(storage config.StorageConfig) []string {
	var env []string
	// Do not inherit unrelated AWS credentials, profiles or endpoints from the
	// agent process. Effective storage configuration is authoritative.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, "AWS_") {
			env = append(env, entry)
		}
	}
	return append(env, "AWS_ACCESS_KEY_ID="+storage.AccessKey, "AWS_SECRET_ACCESS_KEY="+storage.SecretKey, "AWS_REGION="+storage.Region, "AWS_DEFAULT_REGION="+storage.Region, "AWS_EC2_METADATA_DISABLED=true")
}

func writePrivateConfig(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".replicate-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (a *Agent) superviseStream(ctx context.Context, process *streamProcess, id, binary, configPath string, env []string) {
	defer close(process.done)
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		cmd := exec.CommandContext(ctx, binary, "replicate", "-config", configPath)
		cmd.Env = env
		// Litestream needs time to flush and release its database lock on reload.
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 10 * time.Second
		// Discard child diagnostics because upstream may print credential-bearing URLs.
		_ = cmd.Run()
		if ctx.Err() != nil {
			return
		}
		if a.logger != nil {
			a.logger.Printf("instance %s streaming exited; retrying in %s", id, backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		} else if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (a *Agent) stopStreamingProcesses() {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	for _, process := range a.streams {
		process.cancel()
	}
	for id, process := range a.streams {
		<-process.done
		delete(a.streams, id)
	}
}
