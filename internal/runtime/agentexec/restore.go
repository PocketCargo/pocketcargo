package agentexec

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/pocketbase/pocketbase/tools/security"
	corecfg "github.com/pocketcargo/pocketcargo/internal/config"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/dataio"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostfs"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/instanceruntime"
)

func instancePaths(host *domain.Host, instance *domain.Instance) (instanceruntime.Paths, error) {
	if instance == nil || !resourceID.MatchString(instance.ID) {
		return instanceruntime.Paths{}, errors.New("invalid instance ID")
	}
	for _, id := range []string{instance.CurrentGeneration, instance.CurrentStorageSnapshot, instance.CurrentVersionID} {
		if id != "" && !resourceID.MatchString(id) {
			return instanceruntime.Paths{}, errors.New("invalid instance resource ID")
		}
	}
	layout, err := instanceruntime.LayoutForHost(host)
	if err != nil {
		return instanceruntime.Paths{}, err
	}
	return layout.ForPointers(instance.ID, instance.CurrentVersionID, instance.CurrentGeneration, instance.CurrentStorageSnapshot), nil
}

func ArchiveStorage(ctx context.Context, host *domain.Host, instance *domain.Instance) ([]byte, string, error) {
	paths, err := instancePaths(host, instance)
	if err != nil {
		return nil, "", err
	}
	script := "set -eu; mkdir -p " + shellQuote(paths.StorageDir) + "; tar -C " + shellQuote(path.Dir(paths.StorageDir)) + " -czf - storage"
	var result []byte
	if host.RuntimeProfile != nil {
		mapped, err := dataio.New(host)
		if err != nil {
			return nil, "", err
		}
		output, err := mapped.Run(ctx, script, nil)
		if err != nil {
			return nil, "", err
		}
		result = output.Stdout
	} else {
		if prefix := sudoPrefix(host); prefix != "" {
			script = prefix + "/bin/sh -c " + shellQuote(script)
		}
		output, err := (runtime{host: host}).runBytes(ctx, script)
		if err != nil {
			return nil, "", err
		}
		result = output
	}
	return result, time.Now().UTC().Format(time.RFC3339), nil
}

func RestoreDatabaseBackup(ctx context.Context, host *domain.Host, instance *domain.Instance, payload []byte) error {
	if len(payload) == 0 {
		return errors.New("backup payload is empty")
	}
	paths, err := instancePaths(host, instance)
	if err != nil {
		return err
	}
	op, err := hostfs.ForHost(host)
	if err != nil {
		return err
	}
	staged := path.Join(paths.DataDir, ".pc-restore-"+security.RandomString(15)+".gz")
	if err = op.WriteFile(ctx, staged, payload, 0600); err != nil {
		return err
	}
	defer cleanupRestoreFiles(ctx, op, staged, staged+".db")
	script := fmt.Sprintf(`set -eu; test ! -e %[1]s; gzip -dc %[2]s > %[3]s; test -s %[3]s; test "$(sqlite3 -readonly %[3]s 'PRAGMA quick_check;')" = ok; chmod 600 %[3]s; mv %[3]s %[1]s`, shellQuote(paths.DBPath), shellQuote(staged), shellQuote(staged+".db"))
	return op.RunCommand(ctx, script)
}

func validateStorageArchive(payload []byte) error {
	gz, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid storage gzip archive")
	}
	defer gz.Close()
	archive := tar.NewReader(gz)
	found := false
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("invalid storage tar archive")
		}
		name := strings.TrimSuffix(header.Name, "/")
		clean := path.Clean(name)
		if name == "" || strings.ContainsAny(name, "\\\x00\r\n") || path.IsAbs(name) || (clean != "storage" && !strings.HasPrefix(clean, "storage/")) {
			return errors.New("storage archive entry is outside storage/")
		}
		for _, part := range strings.Split(name, "/") {
			if part == ".." {
				return errors.New("storage archive traversal is not allowed")
			}
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir {
			return errors.New("storage archive links and special files are not supported")
		}
		if header.Mode&07000 != 0 {
			return errors.New("storage archive special permissions are not supported")
		}
		found = true
	}
	if !found {
		return errors.New("storage archive is empty")
	}
	if _, err = io.Copy(io.Discard, gz); err != nil {
		return errors.New("invalid storage gzip checksum")
	}
	return nil
}

func RestoreStorageArchive(ctx context.Context, host *domain.Host, instance *domain.Instance, payload []byte) error {
	if err := validateStorageArchive(payload); err != nil {
		return err
	}
	paths, err := instancePaths(host, instance)
	if err != nil {
		return err
	}
	op, err := hostfs.ForHost(host)
	if err != nil {
		return err
	}
	parent := path.Dir(paths.StorageDir)
	staged := path.Join(parent, ".pc-storage-"+security.RandomString(15))
	if err = op.WriteFile(ctx, staged+".tgz", payload, 0600); err != nil {
		return err
	}
	defer cleanupRestoreFiles(ctx, op, staged+".tgz", staged)
	command := fmt.Sprintf("set -eu; test ! -e %s; mkdir -p %s; tar --no-same-owner -xzf %s -C %s; test -d %s; mv %s %s", shellQuote(paths.StorageDir), shellQuote(staged), shellQuote(staged+".tgz"), shellQuote(staged), shellQuote(path.Join(staged, "storage")), shellQuote(path.Join(staged, "storage")), shellQuote(paths.StorageDir))
	return op.RunCommand(ctx, command)
}

func cleanupRestoreFiles(ctx context.Context, op hostfs.Operator, files ...string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	parts := []string{"rm", "-rf", "--"}
	for _, file := range files {
		parts = append(parts, shellQuote(file))
	}
	_ = op.RunCommand(cleanup, strings.Join(parts, " "))
}

func streamingRestoreDocuments(replicaURL string, paths instanceruntime.Paths, storage corecfg.BackupStorageConfig) ([]byte, []byte, error) {
	parsed, err := url.Parse(replicaURL)
	if err != nil || parsed.Scheme != "s3" || parsed.Host == "" || parsed.User != nil {
		return nil, nil, errors.New("streaming restore requires an S3 replica URL")
	}
	endpoint := storage.Endpoint
	if value := parsed.Query().Get("endpoint"); value != "" {
		endpoint = value
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	replica := map[string]any{"url": parsed.String(), "force-path-style": storage.ForcePathStyle}
	if endpoint != "" {
		replica["endpoint"] = endpoint
	}
	if storage.Region != "" {
		replica["region"] = storage.Region
	}
	config, err := json.Marshal(map[string]any{"dbs": []any{map[string]any{"path": paths.DBPath, "replica": replica}}})
	env := []string{"unset AWS_PROFILE AWS_CONFIG_FILE AWS_SHARED_CREDENTIALS_FILE AWS_SESSION_TOKEN AWS_ENDPOINT_URL", "AWS_EC2_METADATA_DISABLED=true", "AWS_ACCESS_KEY_ID=" + shellQuote(storage.AccessKey), "AWS_SECRET_ACCESS_KEY=" + shellQuote(storage.SecretKey), "AWS_REGION=" + shellQuote(storage.Region), "AWS_DEFAULT_REGION=" + shellQuote(storage.Region)}
	return config, []byte(strings.Join(env, "\n") + "\n"), err
}

func RestoreStreamingDatabase(ctx context.Context, host *domain.Host, instance *domain.Instance, replicaURL, restoreTimestamp string, storage corecfg.BackupStorageConfig) error {
	paths, err := instancePaths(host, instance)
	if err != nil {
		return err
	}
	doc, env, err := streamingRestoreDocuments(replicaURL, paths, storage)
	if err != nil {
		return err
	}
	op, err := hostfs.ForHost(host)
	if err != nil {
		return err
	}
	// Create only the destination directory; missing replicas must fail rather
	// than silently produce a fresh empty database.
	if err = op.RunCommand(ctx, "mkdir -p "+shellQuote(paths.DataDir)+"; test ! -e "+shellQuote(paths.DBPath)); err != nil {
		return err
	}
	token := security.RandomString(15)
	configPath := path.Join(paths.DataDir, ".pc-stream-"+token+".json")
	envPath := path.Join(paths.DataDir, ".pc-stream-"+token+".env")
	tempDB := paths.DBPath + ".restore-" + token
	args := []string{"restore", "-config", configPath, "-o", tempDB}
	if restoreTimestamp != "" {
		args = append(args, "-timestamp", restoreTimestamp)
	}
	args = append(args, paths.DBPath)
	if host.RuntimeProfile != nil {
		r, err := newContainerRuntime(host)
		if err != nil {
			return err
		}
		if err = r.requireAgent(ctx); err != nil {
			return err
		}
		configPath = path.Join(r.profile.ConfigRoot, "restore-"+token+".json")
		envPath = path.Join(r.profile.ConfigRoot, "restore-"+token+".env")
		args[2] = configPath
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_, _ = r.runner.Run(cleanup, ownerRemove(configPath, envPath))
		}()
		if err = r.writeConfig(ctx, configPath, doc); err != nil {
			return err
		}
		if err = r.writeConfig(ctx, envPath, env); err != nil {
			return err
		}
		command := []string{"exec", r.name, "/bin/sh", "-c", `set -eu; set -a; . "$1"; set +a; shift; exec litestream "$@"`, "pc-restore", envPath}
		command = append(command, args...)
		if _, err = r.runner.Docker(ctx, command...); err != nil {
			cleanupRestoreFiles(ctx, op, tempDB)
			return err
		}
	} else {
		if err = op.WriteFile(ctx, configPath, doc, 0600); err != nil {
			return err
		}
		defer cleanupRestoreFiles(ctx, op, configPath, envPath, tempDB)
		if err = op.WriteFile(ctx, envPath, env, 0600); err != nil {
			return err
		}
		command := "set -eu; set -a; . " + shellQuote(envPath) + "; set +a; exec litestream " + shellJoin(args)
		if err = op.RunCommand(ctx, command); err != nil {
			return err
		}
	}
	defer cleanupRestoreFiles(ctx, op, tempDB)
	return op.RunCommand(ctx, fmt.Sprintf(`set -eu; test -s %[1]s; test "$(sqlite3 -readonly %[1]s 'PRAGMA quick_check;')" = ok; chmod 600 %[1]s; mv %[1]s %[2]s`, shellQuote(tempDB), shellQuote(paths.DBPath)))
}

func ownerRemove(paths ...string) hostruntime.Command {
	return hostruntime.Command{Program: "rm", Args: append([]string{"-f", "--"}, paths...)}
}
