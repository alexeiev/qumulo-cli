package qumulo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

const Directory = "FS_FILE_TYPE_DIRECTORY"
const RegularFile = "FS_FILE_TYPE_FILE"

type File struct {
	ID       string      `json:"id"`
	NumLinks int         `json:"num_links"`
	Type     string      `json:"type"`
	Size     json.Number `json:"size"`
	Name     string      `json:"name"`
	Path     string      `json:"path"`
	Modified string      `json:"modification_time"`
	ETag     string      `json:"-"`
}

func (f File) SizeBytes() (int64, error) {
	size, err := f.Size.Int64()
	if err != nil || size < 0 {
		return 0, fmt.Errorf("tamanho inválido para o ficheiro %q", f.Path)
	}
	return size, nil
}

func ValidName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

// Resolve maps the Python CLI's s3:// syntax to a filesystem path.
func Resolve(root, remote string, requireFile bool) (string, error) {
	bucket, key, err := SplitRemote(remote, requireFile)
	if err != nil {
		return "", err
	}
	if key == "" {
		return root + "/" + bucket, nil
	}
	return root + "/" + bucket + "/" + key, nil
}

// SplitRemote validates an s3:// path and returns its bucket and relative key.
func SplitRemote(remote string, requireFile bool) (string, string, error) {
	bucketPath, ok := strings.CutPrefix(remote, "s3://")
	if !ok {
		return "", "", errors.New("o caminho remoto deve começar por s3://")
	}
	trimmed := strings.Trim(bucketPath, "/")
	parts := strings.Split(trimmed, "/")
	for _, part := range parts {
		if !ValidName(part) {
			return "", "", fmt.Errorf("caminho remoto inválido: %q", remote)
		}
	}
	if requireFile && (len(parts) < 2 || strings.HasSuffix(bucketPath, "/")) {
		return "", "", errors.New("indique um ficheiro em s3://bucket/ficheiro")
	}
	bucket, key, _ := strings.Cut(trimmed, "/")
	return bucket, key, nil
}

func Destination(root, remote, name string) (string, error) {
	resolved, err := Resolve(root, remote, false)
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(remote, "/") || !strings.Contains(strings.Trim(strings.TrimPrefix(remote, "s3://"), "/"), "/") {
		if !ValidName(name) {
			return "", fmt.Errorf("nome de ficheiro inválido: %q", name)
		}
		return resolved + "/" + name, nil
	}
	return resolved, nil
}

func fileEndpoint(ref string) string {
	return "/v1/files/" + url.PathEscape(ref)
}

func (c *Client) Attributes(ctx context.Context, ref string) (File, error) {
	var file File
	header, err := c.json(ctx, http.MethodGet, fileEndpoint(ref)+"/info/attributes", nil, &file)
	file.ETag = header.Get("ETag")
	return file, err
}

func (c *Client) Regular(ctx context.Context, ref string) (File, error) {
	file, err := c.Attributes(ctx, ref)
	if err != nil {
		return File{}, err
	}
	if file.Type != RegularFile || file.ID == "" {
		return File{}, fmt.Errorf("o caminho não identifica um ficheiro regular: %q", ref)
	}
	return file, nil
}

func (c *Client) Entries(ctx context.Context, ref string, visit func(File) error) error {
	endpoint := fileEndpoint(ref) + "/entries/"
	seen := make(map[string]bool)
	for endpoint != "" {
		target, err := c.target(endpoint)
		if err != nil {
			return err
		}
		if seen[target.String()] {
			return errors.New("a API repetiu o cursor de paginação")
		}
		seen[target.String()] = true
		var page struct {
			Files  []File `json:"files"`
			Paging struct {
				Next string `json:"next"`
			} `json:"paging"`
		}
		if _, err := c.json(ctx, http.MethodGet, endpoint, nil, &page); err != nil {
			return err
		}
		for _, file := range page.Files {
			if err := visit(file); err != nil {
				return err
			}
		}
		endpoint = page.Paging.Next
		if strings.HasPrefix(endpoint, "?") {
			endpoint = fileEndpoint(ref) + "/entries/" + endpoint
		}
	}
	return nil
}

func (c *Client) CreateFile(ctx context.Context, destination string, force bool) (File, bool, error) {
	var file File
	payload := map[string]string{"action": "CREATE_FILE", "name": path.Base(destination)}
	header, err := c.json(ctx, http.MethodPost, fileEndpoint(path.Dir(destination))+"/entries/", payload, &file)
	if isEntryExists(err) {
		if !force {
			return File{}, false, fmt.Errorf("%q já existe. Use --force para substituir", destination)
		}
		file, err = c.Regular(ctx, destination)
		return file, false, err
	}
	if err != nil {
		return File{}, false, fmt.Errorf("criar o ficheiro remoto %q: %w", destination, err)
	}
	if file.ID == "" {
		return File{}, false, errors.New("a API criou um ficheiro sem devolver o ID")
	}
	file.ETag = header.Get("ETag")
	return file, true, nil
}

func match(etag string) http.Header {
	header := make(http.Header)
	if etag != "" {
		header.Set("If-Match", etag)
	}
	return header
}

func (c *Client) Write(ctx context.Context, file File, data io.Reader, size int64) error {
	response, err := c.Request(ctx, http.MethodPut, fileEndpoint(file.ID)+"/data", "application/octet-stream", data, size, match(file.ETag))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, err = io.Copy(io.Discard, response.Body)
	return err
}

func (c *Client) Read(ctx context.Context, file File, to io.Writer) (int64, error) {
	response, err := c.Request(ctx, http.MethodGet, fileEndpoint(file.ID)+"/data", "", nil, -1, nil)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	return io.Copy(to, response.Body)
}

func CheckSize(expected, actual int64) error {
	if actual != expected {
		return fmt.Errorf("tamanho divergente: esperado %d bytes, recebido %d", expected, actual)
	}
	return nil
}
