package objectstorage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/pocketcargo/pocketcargo/internal/config"
)

type UploadResult struct {
	S3Path    string
	ObjectKey string
	FileSize  int64
	SHA256    string
}

func UploadBytes(ctx context.Context, storage config.BackupStorageConfig, objectKey string, body []byte, contentType string) (UploadResult, error) {
	if strings.TrimSpace(storage.Bucket) == "" {
		return UploadResult{}, fmt.Errorf("storage bucket is required")
	}
	objectKey = strings.Trim(strings.TrimSpace(objectKey), "/")
	if objectKey == "" {
		return UploadResult{}, fmt.Errorf("object key is required")
	}
	client, err := newS3Client(ctx, storage)
	if err != nil {
		return UploadResult{}, err
	}
	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      awsv2.String(strings.TrimSpace(storage.Bucket)),
		Key:         awsv2.String(objectKey),
		Body:        bytes.NewReader(body),
		ContentType: awsv2.String(strings.TrimSpace(contentType)),
	})
	if err != nil {
		return UploadResult{}, fmt.Errorf("put object: %w", err)
	}
	sum := sha256.Sum256(body)
	return UploadResult{
		S3Path:    "s3://" + strings.TrimSpace(storage.Bucket) + "/" + objectKey,
		ObjectKey: objectKey,
		FileSize:  int64(len(body)),
		SHA256:    hex.EncodeToString(sum[:]),
	}, nil
}

// DeleteByS3Prefix removes every object under an s3://bucket/prefix path.
// It is used to clean up retry attempts that were uploaded but never linked
// to a completed backup record.
func DeleteByS3Prefix(ctx context.Context, storage config.BackupStorageConfig, s3Prefix string) error {
	raw := strings.TrimSpace(s3Prefix)
	if !strings.HasPrefix(raw, "s3://") {
		return fmt.Errorf("invalid s3 prefix: %s", raw)
	}
	trimmed := strings.TrimPrefix(raw, "s3://")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return fmt.Errorf("invalid s3 prefix: %s", raw)
	}
	bucket := strings.TrimSpace(parts[0])
	prefix := parts[1]
	client, err := newS3Client(ctx, storage)
	if err != nil {
		return err
	}

	var token *string
	for {
		page, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            awsv2.String(bucket),
			Prefix:            awsv2.String(prefix),
			ContinuationToken: token,
		})
		if err != nil {
			return fmt.Errorf("list objects: %w", err)
		}
		if len(page.Contents) > 0 {
			objects := make([]s3types.ObjectIdentifier, 0, len(page.Contents))
			for _, object := range page.Contents {
				if object.Key != nil && strings.TrimSpace(*object.Key) != "" {
					objects = append(objects, s3types.ObjectIdentifier{Key: object.Key})
				}
			}
			if len(objects) > 0 {
				out, err := client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
					Bucket: awsv2.String(bucket),
					Delete: &s3types.Delete{Objects: objects, Quiet: awsv2.Bool(true)},
				})
				if err != nil {
					return fmt.Errorf("delete objects: %w", err)
				}
				if out != nil && len(out.Errors) > 0 {
					return fmt.Errorf("delete objects: %s", awsv2.ToString(out.Errors[0].Message))
				}
			}
		}
		if page.IsTruncated == nil || !*page.IsTruncated {
			return nil
		}
		token = page.NextContinuationToken
		if token == nil || strings.TrimSpace(*token) == "" {
			return nil
		}
	}
}

func DeleteByS3Path(ctx context.Context, storage config.BackupStorageConfig, s3Path string) error {
	path := strings.TrimSpace(s3Path)
	if path == "" {
		return nil
	}
	if !strings.HasPrefix(path, "s3://") {
		return fmt.Errorf("invalid s3 path: %s", path)
	}
	raw := strings.TrimPrefix(path, "s3://")
	parts := strings.SplitN(raw, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return fmt.Errorf("invalid s3 path: %s", path)
	}
	client, err := newS3Client(ctx, storage)
	if err != nil {
		return err
	}
	_, err = client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: awsv2.String(parts[0]),
		Key:    awsv2.String(parts[1]),
	})
	if err != nil {
		return fmt.Errorf("delete object: %w", err)
	}
	return nil
}

func ReadBytes(ctx context.Context, storage config.BackupStorageConfig, path string) ([]byte, error) {
	value := strings.TrimSpace(path)
	if value == "" {
		return nil, fmt.Errorf("storage path is required")
	}
	if strings.HasPrefix(value, "s3://") {
		return downloadByS3Path(ctx, storage, value)
	}
	data, err := os.ReadFile(value)
	if err != nil {
		return nil, fmt.Errorf("read local backup path: %w", err)
	}
	return data, nil
}

func downloadByS3Path(ctx context.Context, storage config.BackupStorageConfig, s3Path string) ([]byte, error) {
	raw := strings.TrimSpace(s3Path)
	if !strings.HasPrefix(raw, "s3://") {
		return nil, fmt.Errorf("invalid s3 path: %s", raw)
	}
	trimmed := strings.TrimPrefix(raw, "s3://")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return nil, fmt.Errorf("invalid s3 path: %s", raw)
	}
	client, err := newS3Client(ctx, storage)
	if err != nil {
		return nil, err
	}
	resp, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: awsv2.String(strings.TrimSpace(parts[0])),
		Key:    awsv2.String(strings.TrimSpace(parts[1])),
	})
	if err != nil {
		return nil, fmt.Errorf("get object: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read object: %w", err)
	}
	return data, nil
}

func newS3Client(ctx context.Context, storage config.BackupStorageConfig) (*s3.Client, error) {
	region := strings.TrimSpace(storage.Region)
	if region == "" {
		region = "auto"
	}
	options := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(region),
	}
	if strings.TrimSpace(storage.AccessKey) != "" || strings.TrimSpace(storage.SecretKey) != "" {
		options = append(options, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(strings.TrimSpace(storage.AccessKey), strings.TrimSpace(storage.SecretKey), ""),
		))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpoint := strings.TrimSpace(storage.Endpoint); endpoint != "" {
			o.BaseEndpoint = awsv2.String(endpoint)
		}
		o.UsePathStyle = storage.ForcePathStyle
	})
	return client, nil
}
