package qumulo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
)

type bucketACE struct {
	Type    string   `json:"type"`
	Trustee identity `json:"trustee"`
	Rights  []string `json:"rights"`
	Flags   []string `json:"flags"`
}

type BucketACLPlan struct {
	Path    string
	Missing []string
	ACE     bucketACE

	endpoint string
	rootID   string
}

type BucketACLResult struct {
	Updated   int
	Unchanged int
	Skipped   int
}

func (c *Client) PlanBucketACL(ctx context.Context, bucket, user, selection, inherit string) (BucketACLPlan, error) {
	permissions, err := ParseBucketPermissions(selection)
	if err != nil {
		return BucketACLPlan{}, err
	}
	rights := []string{"EXECUTE"}
	if strings.Contains(permissions, "r") {
		rights = []string{"READ", "READ_ATTR", "READ_EA", "READ_ACL", "EXECUTE"}
	}
	if strings.Contains(permissions, "w") {
		rights = append(rights, "MODIFY", "EXTEND", "WRITE_ATTR", "WRITE_EA")
	}
	if strings.Contains(permissions, "d") {
		rights = append(rights, "DELETE_CHILD")
	}
	flags := []string{}
	switch inherit {
	case "none":
	case "descendants":
		flags = []string{"CONTAINER_INHERIT", "OBJECT_INHERIT"}
	default:
		return BucketACLPlan{}, errors.New("--inherit deve ser none ou descendants")
	}
	resolved, err := c.resolveUser(ctx, user)
	if err != nil {
		return BucketACLPlan{}, err
	}
	if len(resolved.Groups) == 0 {
		return BucketACLPlan{}, fmt.Errorf("o Core não devolveu grupos para %q. O diagnóstico de ACL requer pelo menos um grupo", user)
	}
	root, err := c.BucketRoot(ctx, bucket)
	if err != nil {
		return BucketACLPlan{}, fmt.Errorf("consultar diretório do bucket: %w", err)
	}
	directory, err := c.Attributes(ctx, root)
	if err != nil {
		return BucketACLPlan{}, fmt.Errorf("consultar diretório do bucket: %w", err)
	}
	if directory.ID == "" || directory.Type != Directory {
		return BucketACLPlan{}, fmt.Errorf("o caminho %q do bucket não identifica um diretório", root)
	}
	plan := BucketACLPlan{
		Path:     root,
		ACE:      bucketACE{Type: "ALLOWED", Trustee: identity{AuthID: resolved.ID.AuthID}, Rights: rights, Flags: flags},
		endpoint: "/v2/files/" + url.PathEscape(directory.ID) + "/info/acl",
		rootID:   directory.ID,
	}
	var access struct {
		Rights []string `json:"effective_rights"`
	}
	// Like qq, use the first returned group as the primary group for the
	// explanation and include the remaining memberships and equivalent IDs.
	request := struct {
		User         identity   `json:"user"`
		PrimaryGroup identity   `json:"primary_group"`
		Auxiliary    []identity `json:"auxiliary_identities,omitempty"`
	}{
		User:         resolved.ID,
		PrimaryGroup: resolved.Groups[0],
		Auxiliary:    slices.Concat(resolved.EquivalentIDs, resolved.Groups[1:]),
	}
	endpoint := fileEndpoint(directory.ID) + "/info/acl/explain-rights"
	if _, err := c.json(ctx, http.MethodPost, endpoint, request, &access); err != nil {
		return BucketACLPlan{}, fmt.Errorf("consultar direitos efetivos no diretório %q: %w", plan.Path, err)
	}
	if access.Rights == nil {
		return BucketACLPlan{}, errors.New("o Core não devolveu os direitos efetivos da ACL")
	}
	for _, right := range rights {
		if !slices.Contains(access.Rights, right) {
			plan.Missing = append(plan.Missing, right)
		}
	}
	return plan, nil
}

func (c *Client) ApplyBucketACL(ctx context.Context, plan BucketACLPlan) (BucketACLResult, error) {
	var result BucketACLResult
	if plan.endpoint == "" {
		return result, errors.New("falta o diagnóstico da ACL do bucket")
	}
	if len(plan.Missing) == 0 && len(plan.ACE.Flags) == 0 {
		result.Unchanged++
		return result, nil
	}
	apply := func(endpoint, name string, ace bucketACE) error {
		changed, err := c.applyBucketACE(ctx, endpoint, name, ace)
		if err != nil {
			return err
		}
		if changed {
			result.Updated++
		} else {
			result.Unchanged++
		}
		return nil
	}
	if err := apply(plan.endpoint, plan.Path, plan.ACE); err != nil || len(plan.ACE.Flags) == 0 {
		return result, err
	}

	type directory struct{ id, name string }
	pending := []directory{{plan.rootID, plan.Path}}
	seen := map[string]bool{plan.rootID: true}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		err := c.Entries(ctx, current.id, func(entry File) error {
			// A hard link can refer to a file with another name outside the bucket.
			if (entry.Type != Directory && entry.Type != RegularFile) ||
				(entry.Type == RegularFile && entry.NumLinks != 1) {
				result.Skipped++
				return nil
			}
			if !ValidName(entry.Name) || entry.ID == "" {
				return errors.New("a listagem contém uma entrada sem nome válido ou ID")
			}
			name := path.Join(current.name, entry.Name)
			reportedPath := entry.Path
			if entry.Type == Directory && reportedPath != "" {
				// Qumulo can include a trailing slash in directory paths.
				reportedPath = strings.TrimSuffix(reportedPath, "/")
			}
			if entry.Path != "" && reportedPath != name {
				return fmt.Errorf("caminho inesperado para a entrada: esperado %q, devolvido pelo Core %q", name, entry.Path)
			}
			if seen[entry.ID] {
				return fmt.Errorf("a listagem repetiu o ID da entrada %q", name)
			}
			ace := plan.ACE
			if entry.Type == Directory {
				seen[entry.ID] = true
				pending = append(pending, directory{entry.ID, name})
			} else {
				ace.Flags = []string{}
				ace.Rights = slices.DeleteFunc(slices.Clone(ace.Rights), func(right string) bool { return right == "DELETE_CHILD" })
			}
			return apply("/v2/files/"+url.PathEscape(entry.ID)+"/info/acl", name, ace)
		})
		if err != nil {
			return result, fmt.Errorf("processar ACLs de %q: %w", current.name, err)
		}
	}
	return result, nil
}

func (c *Client) applyBucketACE(ctx context.Context, endpoint, name string, desired bucketACE) (bool, error) {
	var acl struct {
		Control                 []string          `json:"control"`
		POSIXSpecialPermissions []string          `json:"posix_special_permissions"`
		ACEs                    []json.RawMessage `json:"aces"`
	}
	headers, err := c.json(ctx, http.MethodGet, endpoint, nil, &acl)
	if err != nil {
		return false, fmt.Errorf("consultar ACL de %q: %w", name, err)
	}
	if acl.Control == nil || acl.POSIXSpecialPermissions == nil || acl.ACEs == nil {
		return false, errors.New("a ACL devolvida pelo Core está incompleta")
	}

	insertion := len(acl.ACEs)
	for i, raw := range acl.ACEs {
		var existing bucketACE
		if err := json.Unmarshal(raw, &existing); err != nil {
			return false, errors.New("o Core devolveu uma ACE inválida")
		}
		if existing.Type == desired.Type && existing.Trustee.AuthID == desired.Trustee.AuthID &&
			sameValues(existing.Flags, desired.Flags) && sameValues(existing.Rights, desired.Rights) {
			return false, nil
		}
		if insertion == len(acl.ACEs) && slices.Contains(existing.Flags, "INHERITED") {
			insertion = i
		}
	}
	ace, err := json.Marshal(desired)
	if err != nil {
		return false, err
	}
	acl.ACEs = slices.Insert(acl.ACEs, insertion, json.RawMessage(ace))
	if err := c.replaceAdminResource(ctx, endpoint, headers, acl); err != nil {
		return false, fmt.Errorf("atualizar ACL de %q: %w", name, err)
	}
	return true, nil
}

func sameValues(left, right []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(left)), slices.Sorted(slices.Values(right)))
}
