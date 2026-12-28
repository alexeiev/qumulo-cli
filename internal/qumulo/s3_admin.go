package qumulo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type identity struct {
	AuthID string  `json:"auth_id,omitempty"`
	Domain string  `json:"domain,omitempty"`
	Name   string  `json:"name,omitempty"`
	SID    string  `json:"sid,omitempty"`
	UID    *uint32 `json:"uid,omitempty"`
	GID    *uint32 `json:"gid,omitempty"`
}

type expandedUser struct {
	ID            identity   `json:"id"`
	Type          string     `json:"type"`
	EquivalentIDs []identity `json:"equivalent_ids"`
	Groups        []identity `json:"group_ids"`
}

var userSID = regexp.MustCompile(`(?i)^S-[0-9]+-[0-9]+(?:-[0-9]+)+$`)

func parseUser(spec string) (identity, error) {
	prefix, value, qualified := strings.Cut(strings.TrimSpace(spec), ":")
	if !qualified {
		value, prefix = prefix, "name"
		if userSID.MatchString(value) {
			prefix = "sid"
		}
	}
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "\x00\r\n") {
		return identity{}, errors.New("indique uma identidade de utilizador válida")
	}
	switch strings.ToLower(prefix) {
	case "name":
		return identity{Name: value}, nil
	case "local":
		return identity{Domain: "LOCAL", Name: value}, nil
	case "ad":
		return identity{Domain: "ACTIVE_DIRECTORY", Name: value}, nil
	case "ldap_user":
		return identity{Domain: "POSIX_USER", Name: value}, nil
	case "sid":
		if userSID.MatchString(value) {
			return identity{SID: strings.ToUpper(value)}, nil
		}
	case "uid":
		if number, err := strconv.ParseUint(value, 10, 32); err == nil {
			uid := uint32(number)
			return identity{UID: &uid}, nil
		}
	case "auth_id":
		if number, err := strconv.ParseUint(value, 10, 64); err == nil {
			return identity{AuthID: strconv.FormatUint(number, 10)}, nil
		}
	}
	return identity{}, errors.New("identidade inválida. Use nome, local:nome, ad:nome, ldap_user:nome, SID, uid: ou auth_id:")
}

func (c *Client) resolveUser(ctx context.Context, spec string) (expandedUser, error) {
	id, err := parseUser(spec)
	if err != nil {
		return expandedUser{}, err
	}
	var resolved expandedUser
	if _, err := c.json(ctx, http.MethodPost, "/v1/identity/expand", map[string]identity{"id": id}, &resolved); err != nil {
		return expandedUser{}, fmt.Errorf("resolver utilizador no Qumulo Core: %w", err)
	}
	if _, err := strconv.ParseUint(resolved.ID.AuthID, 10, 64); resolved.Type != "USER" || err != nil {
		return expandedUser{}, errors.New("o Qumulo Core não confirmou uma identidade de utilizador com auth_id")
	}
	return resolved, nil
}

type AccessKey struct {
	ID     string `json:"access_key_id"`
	Secret string `json:"secret_access_key"`
}

func (c *Client) CreateAccessKey(ctx context.Context, user string) (AccessKey, error) {
	// The creation endpoint resolves the identifier and rejects groups.
	id, err := parseUser(user)
	if err != nil {
		return AccessKey{}, err
	}
	var key AccessKey
	_, err = c.json(ctx, http.MethodPost, "/v1/s3/access-keys/", map[string]identity{"user": id}, &key)
	if err != nil {
		var api *APIError
		if errors.As(err, &api) {
			// Keep fields from a response that may contain credentials out of errors.
			return AccessKey{}, fmt.Errorf("criar chave S3: %w", &APIError{Status: api.Status})
		}
		return AccessKey{}, errors.New("a criação da chave S3 ficou por confirmar. Consulte as chaves do utilizador antes de repetir")
	}
	if key.ID == "" || key.Secret == "" {
		return AccessKey{}, errors.New("o Core devolveu um par incompleto. Consulte as chaves do utilizador antes de repetir")
	}
	return key, nil
}

// ParseBucketPermissions accepts a combination of distinct r, w and d letters.
func ParseBucketPermissions(value string) (string, error) {
	var permissions string
	for _, letter := range strings.ToLower(value) {
		if !strings.ContainsRune("rwd", letter) || strings.ContainsRune(permissions, letter) {
			return "", errors.New("--permissions aceita r, w e d sem repetições, por exemplo rw ou rwd")
		}
		permissions += string(letter)
	}
	if permissions == "" {
		return "", errors.New("indique --permissions com r, w ou d, por exemplo rw ou rwd")
	}
	return permissions, nil
}

func bucketActions(selection string) ([]string, error) {
	permissions, err := ParseBucketPermissions(selection)
	if err != nil {
		return nil, err
	}
	var actions []string
	if strings.Contains(permissions, "r") {
		actions = append(actions, "s3:GetBucketLocation", "s3:GetObject", "s3:ListBucket")
	}
	if strings.Contains(permissions, "w") {
		actions = append(actions, "s3:PutObject", "s3:AbortMultipartUpload", "s3:ListBucketMultipartUploads", "s3:ListMultipartUploadParts")
	}
	if strings.Contains(permissions, "d") {
		actions = append(actions, "s3:DeleteObject")
	}
	return actions, nil
}

type bucketStatement struct {
	Effect    string              `json:"Effect"`
	Principal map[string][]string `json:"Principal"`
	Action    []string            `json:"Action"`
}

func allowStatement(authID string, actions []string) bucketStatement {
	return bucketStatement{
		Effect: "Allow", Principal: map[string][]string{"Qumulo": {"auth_id:" + authID}}, Action: actions,
	}
}

func bucketPolicyEndpoint(bucket string) string {
	return S3BucketsEndpoint + url.PathEscape(bucket) + "/policy"
}

// ErrNoBucketPolicy reports a bucket that still uses the Core's implicit
// policy, which allows S3 access to every authenticated user.
var ErrNoBucketPolicy = errors.New("o bucket ainda não tem uma política própria")

// CreateBucketPolicy replaces the implicit policy with one that only allows
// the given user. It refuses to overwrite a policy that already exists.
func (c *Client) CreateBucketPolicy(ctx context.Context, bucket, user, permissions string) error {
	actions, err := bucketActions(permissions)
	if err != nil {
		return err
	}
	if !ValidName(bucket) {
		return errors.New("indique um nome de bucket válido")
	}
	resolved, err := c.resolveUser(ctx, user)
	if err != nil {
		return err
	}
	endpoint := bucketPolicyEndpoint(bucket)
	var current map[string]json.RawMessage
	headers, err := c.json(ctx, http.MethodGet, endpoint, nil, &current)
	if err != nil {
		return fmt.Errorf("consultar política do bucket %q: %w", bucket, err)
	}
	if len(current) != 0 {
		return errors.New("o bucket recebeu uma política durante a operação. Volte a executar o comando")
	}
	policy := struct {
		Version   string            `json:"Version"`
		Statement []bucketStatement `json:"Statement"`
	}{"2012-10-17", []bucketStatement{allowStatement(resolved.ID.AuthID, actions)}}
	// Omit allow-remove-self so the Core rejects a policy that would stop the
	// operator from managing it.
	if tags := headers.Values("ETag"); len(tags) == 1 && strongETag.MatchString(tags[0]) {
		err = c.replaceAdminResource(ctx, endpoint, headers, policy)
	} else {
		_, err = c.json(ctx, http.MethodPut, endpoint, policy, nil)
	}
	if err != nil {
		return fmt.Errorf("criar política do bucket %q: %w", bucket, err)
	}
	return nil
}

// GrantBucketAccess adds a rule to an existing policy. It returns
// ErrNoBucketPolicy when the bucket only has the implicit policy.
func (c *Client) GrantBucketAccess(ctx context.Context, bucket, user, permissions string, exclusiveEdit bool) (bool, error) {
	actions, err := bucketActions(permissions)
	if err != nil {
		return false, err
	}
	if !ValidName(bucket) {
		return false, errors.New("indique um nome de bucket válido")
	}
	resolved, err := c.resolveUser(ctx, user)
	if err != nil {
		return false, err
	}
	id := identity{AuthID: resolved.ID.AuthID}

	endpoint := bucketPolicyEndpoint(bucket)
	var policy map[string]json.RawMessage
	headers, err := c.json(ctx, http.MethodGet, endpoint, nil, &policy)
	if err != nil {
		return false, fmt.Errorf("consultar política do bucket %q: %w", bucket, err)
	}
	if len(policy) == 0 {
		return false, ErrNoBucketPolicy
	}

	// The management API uses Statement. Also preserve the spelling used by
	// releases returning the Statements form described in the admin guide.
	field := "Statement"
	if _, exists := policy["Statements"]; exists {
		if _, ambiguous := policy[field]; ambiguous {
			return false, errors.New("a política devolvida contém Statement e Statements")
		}
		field = "Statements"
	}
	var statements []json.RawMessage
	if err := json.Unmarshal(policy[field], &statements); err != nil || statements == nil {
		return false, errors.New("a política devolvida não contém uma lista de regras válida")
	}

	var access struct {
		Allowed []string `json:"allowed_actions"`
		RBAC    []string `json:"rbac_allowed_actions"`
		Rules   []*struct {
			Allow   bool     `json:"allow"`
			Actions []string `json:"actions"`
		} `json:"statement_access"`
	}
	if _, err := c.json(ctx, http.MethodPost, endpoint+"/explain-access", map[string]identity{"identity": id}, &access); err != nil {
		return false, fmt.Errorf("consultar acesso efetivo à política: %w", err)
	}
	if access.Allowed == nil || access.RBAC == nil || len(access.Rules) != len(statements) {
		return false, errors.New("o Core devolveu uma explicação incompleta da política")
	}

	needsGrant := false
	for _, action := range actions {
		if slices.Contains(access.Allowed, action) || slices.Contains(access.RBAC, action) {
			continue
		}
		for _, rule := range access.Rules {
			if rule != nil && !rule.Allow && (slices.Contains(rule.Actions, action) || slices.Contains(rule.Actions, "s3:*")) {
				return false, fmt.Errorf("a política existente contém um Deny aplicável a %s", action)
			}
		}
		needsGrant = true
	}
	if !needsGrant {
		return false, nil
	}
	// Use the conditional update whenever a strong validator is available.
	tags := headers.Values("ETag")
	conditional := len(tags) == 1 && strongETag.MatchString(tags[0])
	if conditional || !exclusiveEdit {
		if err := c.requireBucketPolicyPrecondition(ctx); err != nil {
			return false, err
		}
		if !conditional {
			return false, errors.New("o Core não devolveu um ETag forte. Para um bucket sob gestão exclusiva, use --exclusive-policy-edit")
		}
	}
	// The explanation is a separate request. Confirm it was bracketed by
	// reads of the same policy version before using it to plan the update.
	var current map[string]json.RawMessage
	recheckHeaders, err := c.json(ctx, http.MethodGet, endpoint, nil, &current)
	if err != nil {
		return false, fmt.Errorf("revalidar a política do bucket %q: %w", bucket, err)
	}
	if !slices.Equal(recheckHeaders.Values("ETag"), tags) || !reflect.DeepEqual(current, policy) {
		return false, errors.New("a política mudou durante a consulta. Volte a executar o comando")
	}

	rule, err := json.Marshal(allowStatement(id.AuthID, actions))
	if err != nil {
		return false, err
	}
	policy[field], err = json.Marshal(append(statements, rule))
	if err != nil {
		return false, err
	}
	if conditional {
		err = c.replaceAdminResource(ctx, endpoint, headers, policy)
	} else {
		_, err = c.json(ctx, http.MethodPut, endpoint, policy, nil)
	}
	if err != nil {
		return false, fmt.Errorf("atualizar política do bucket %q: %w", bucket, err)
	}
	return true, nil
}

var numericCoreVersion = regexp.MustCompile(`^(?:Qumulo Core )?([0-9]+)\.([0-9]+)\.[0-9]+(?:\.[0-9]+)?$`)

func (c *Client) requireBucketPolicyPrecondition(ctx context.Context) error {
	var version struct {
		Revision string `json:"revision_id"`
	}
	if _, err := c.json(ctx, http.MethodGet, "/v1/version", nil, &version); err != nil {
		return fmt.Errorf("consultar versão do Qumulo Core: %w", err)
	}
	parts := numericCoreVersion.FindStringSubmatch(version.Revision)
	if parts == nil {
		return fmt.Errorf("versão %q sem suporte confirmado para If-Match na política do bucket", version.Revision)
	}
	major, majorErr := strconv.Atoi(parts[1])
	minor, minorErr := strconv.Atoi(parts[2])
	if majorErr != nil || minorErr != nil || major > 7 || major == 7 && minor >= 11 {
		return fmt.Errorf("a versão %q carece de suporte documentado a If-Match na política do bucket", version.Revision)
	}
	return nil
}

var strongETag = regexp.MustCompile(`^"[\x21\x23-\x7e\x80-\xff]*"$`)

func (c *Client) replaceAdminResource(ctx context.Context, endpoint string, headers http.Header, input any) error {
	tags := headers.Values("ETag")
	if len(tags) != 1 || !strongETag.MatchString(tags[0]) {
		return errors.New("o Core não devolveu um ETag forte para atualizar com If-Match")
	}
	_, err := c.jsonWithHeaders(ctx, http.MethodPut, endpoint, input, nil, match(tags[0]))
	var api *APIError
	if errors.As(err, &api) && api.Status == http.StatusPreconditionFailed {
		return errors.New("o recurso mudou durante a operação (HTTP 412). Volte a executar o comando")
	}
	return err
}
