package qumulo

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strings"
)

const S3BucketsEndpoint = "/v1/s3/buckets/"

type registeredBucket struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func (c *Client) registeredBuckets(ctx context.Context) ([]registeredBucket, error) {
	var registry struct {
		Buckets []registeredBucket `json:"buckets"`
	}
	if _, err := c.json(ctx, http.MethodGet, S3BucketsEndpoint, nil, &registry); err != nil {
		return nil, err
	}
	return registry.Buckets, nil
}

// BucketRoot looks up the filesystem directory registered for an S3 bucket.
func (c *Client) BucketRoot(ctx context.Context, name string) (string, error) {
	buckets, err := c.registeredBuckets(ctx)
	if err != nil {
		return "", err
	}
	for _, bucket := range buckets {
		if bucket.Name == name {
			if !path.IsAbs(bucket.Path) || strings.ContainsRune(bucket.Path, 0) {
				return "", fmt.Errorf("o cadastro devolveu um caminho inválido para o bucket %q", name)
			}
			return bucket.Path, nil
		}
	}
	return "", fmt.Errorf("bucket %q não encontrado no cadastro do Qumulo Core", name)
}
