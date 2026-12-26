package qumulo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type localAccount struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

func (c *Client) localUserExists(ctx context.Context, name string) (bool, error) {
	var users []localAccount
	if _, err := c.json(ctx, http.MethodGet, "/v1/users/", nil, &users); err != nil {
		return false, err
	}
	return slices.ContainsFunc(users, func(user localAccount) bool { return strings.EqualFold(user.Name, name) }), nil
}

// CreateLocalUser creates a local account for S3 with a generated login password.
func (c *Client) CreateLocalUser(ctx context.Context, name, group string) error {
	exists, err := c.localUserExists(ctx, name)
	if err != nil {
		return fmt.Errorf("consultar utilizadores locais: %w", err)
	}
	if exists {
		return fmt.Errorf("o utilizador local %q já existe", name)
	}

	var groups []localAccount
	if _, err := c.json(ctx, http.MethodGet, "/v1/groups/", nil, &groups); err != nil {
		return fmt.Errorf("consultar grupos locais: %w", err)
	}
	groupID := ""
	for _, candidate := range groups {
		if candidate.ID != "" && (candidate.ID == group || strings.EqualFold(candidate.Name, group)) {
			if groupID != "" && groupID != candidate.ID {
				return fmt.Errorf("o grupo local %q é ambíguo. Indique outro nome ou ID", group)
			}
			groupID = candidate.ID
		}
	}
	if groupID == "" {
		return fmt.Errorf("grupo local %q não encontrado", group)
	}

	// The Core 7.6.4.1 SDK sends all five fields, including the empty UID
	// and null home directory. Generate a password for the S3-only workflow.
	body := struct {
		Name          string  `json:"name"`
		PrimaryGroup  string  `json:"primary_group"`
		UID           string  `json:"uid"`
		HomeDirectory *string `json:"home_directory"`
		Password      string  `json:"password"`
	}{Name: name, PrimaryGroup: groupID, Password: "Aa1!" + rand.Text()}
	_, err = c.json(ctx, http.MethodPost, "/v1/users/", body, nil)
	if err != nil {
		if mayBeProvisionConflict(err) {
			// A second operator can create the name after the first lookup.
			// Preserve the POST error if the registry cannot confirm the name.
			if exists, _ := c.localUserExists(ctx, name); exists {
				return fmt.Errorf("o utilizador local %q já existe: %w", name, err)
			}
			if isEntryExists(err) {
				return fmt.Errorf("conflito ao criar o utilizador local %q: %w", name, err)
			}
		}
		return fmt.Errorf("criar utilizador local %q: %w", name, err)
	}
	return nil
}

func (c *Client) bucketExists(ctx context.Context, name string) (bool, error) {
	buckets, err := c.registeredBuckets(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(buckets, func(bucket registeredBucket) bool { return bucket.Name == name }), nil
}

// CreatePrivateBucket registers a directory with the Core's private initial policy.
func (c *Client) CreatePrivateBucket(ctx context.Context, name, root string, createPath bool) error {
	exists, err := c.bucketExists(ctx, name)
	if err != nil {
		return fmt.Errorf("consultar buckets registados: %w", err)
	}
	if exists {
		return fmt.Errorf("o bucket %q já existe", name)
	}

	body := struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		CreatePath bool   `json:"create_fs_path"`
		Private    bool   `json:"private"`
	}{Name: name, Path: root, CreatePath: createPath, Private: true}
	_, err = c.json(ctx, http.MethodPost, S3BucketsEndpoint, body, nil)
	if err != nil {
		if mayBeProvisionConflict(err) {
			if exists, _ := c.bucketExists(ctx, name); exists {
				return fmt.Errorf("o bucket %q já existe: %w", name, err)
			}
			if isEntryExists(err) {
				return fmt.Errorf("conflito ao criar o bucket %q. Verifique o nome e o caminho %q: %w", name, root, err)
			}
		}
		return fmt.Errorf("criar bucket %q: %w", name, err)
	}
	return nil
}

func mayBeProvisionConflict(err error) bool {
	var api *APIError
	return errors.As(err, &api) &&
		(isEntryExists(err) || api.Status == http.StatusBadRequest || api.Status == http.StatusUnprocessableEntity)
}
