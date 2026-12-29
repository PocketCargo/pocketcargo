package controlplaneinstall

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var checksumLinePattern = regexp.MustCompile(`^([a-f0-9]{64})  (.+)$`)

const maxUIAssetSize int64 = 512 << 20

func VerifyChecksums(checksumsPath string, files map[string]string) error {
	payload, err := os.ReadFile(checksumsPath)
	if err != nil {
		return fmt.Errorf("read checksums: %w", err)
	}
	expected := map[string]string{}
	for _, rawLine := range strings.Split(string(payload), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		match := checksumLinePattern.FindStringSubmatch(line)
		if match == nil {
			return errors.New("invalid checksums file line")
		}
		expected[match[2]] = match[1]
	}
	for path, referenceName := range files {
		want, ok := expected[referenceName]
		if !ok {
			return fmt.Errorf("checksums.txt has no entry for %s", referenceName)
		}
		actual, err := fileSHA256(path)
		if err != nil {
			return fmt.Errorf("hash %s: %w", referenceName, err)
		}
		if actual != want {
			return fmt.Errorf("checksum mismatch for %s", referenceName)
		}
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func ExtractUIArchive(archivePath, targetDir string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open UI archive: %w", err)
	}
	defer reader.Close()
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return err
	}
	var total int64
	for _, entry := range reader.File {
		name := strings.TrimSpace(entry.Name)
		if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.ContainsRune(name, '\x00') {
			return fmt.Errorf("invalid UI archive entry %q", entry.Name)
		}
		cleaned := filepath.Clean(filepath.FromSlash(name))
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
			return fmt.Errorf("unsafe UI archive entry %q", entry.Name)
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("UI archive contains symlink %q", entry.Name)
		}
		target := filepath.Join(targetDir, cleaned)
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return fmt.Errorf("UI archive contains unsupported entry %q", entry.Name)
		}
		if entry.UncompressedSize64 > uint64(maxUIAssetSize) || entry.UncompressedSize64 > uint64(maxUIAssetSize-total) {
			return errors.New("UI archive exceeds size limit")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		source, err := entry.Open()
		if err != nil {
			return err
		}
		destination, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			source.Close()
			return err
		}
		remaining := maxUIAssetSize - total
		copied, copyErr := io.Copy(destination, io.LimitReader(source, remaining+1))
		closeErr := destination.Close()
		sourceErr := source.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if sourceErr != nil {
			return sourceErr
		}
		if copied > remaining {
			return errors.New("UI archive exceeds size limit")
		}
		if uint64(copied) != entry.UncompressedSize64 {
			return fmt.Errorf("UI archive entry %q size mismatch", entry.Name)
		}
		total += copied
	}
	indexInfo, err := os.Lstat(filepath.Join(targetDir, "index.html"))
	if err != nil || indexInfo.Mode()&os.ModeSymlink != 0 || !indexInfo.Mode().IsRegular() {
		return errors.New("UI archive does not contain a regular index.html")
	}
	return nil
}
