package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"qumulo-cli/internal/qumulo"
)

var errUnconfirmedRemoval = errors.New("o DELETE da API de ficheiros do Qumulo Core não tem uma precondição documentada que vincule atomicamente o nome à identidade da entrada")

func openRegularFile(source string) (*os.File, int64, error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("a origem deve ser um ficheiro regular: %q", source)
	}
	input, err := os.Open(source)
	if err != nil {
		return nil, 0, err
	}
	opened, err := input.Stat()
	if err != nil {
		input.Close()
		return nil, 0, err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		input.Close()
		return nil, 0, errors.New("o ficheiro de origem mudou")
	}
	return input, opened.Size(), nil
}

func upload(ctx context.Context, client *qumulo.Client, source, destination string, force bool) (int64, error) {
	input, size, err := openRegularFile(source)
	if err != nil {
		return 0, err
	}
	defer input.Close()
	file, created, err := client.CreateFile(ctx, destination, force)
	if err != nil {
		return 0, err
	}

	err = client.Write(ctx, file, input, size)
	if err == nil {
		var stored qumulo.File
		stored, err = client.Regular(ctx, destination)
		if err == nil && stored.ID != file.ID {
			err = errors.New("o ficheiro de destino mudou durante o upload")
		}
		if err == nil {
			var actual int64
			actual, err = stored.SizeBytes()
			if err == nil {
				err = qumulo.CheckSize(size, actual)
			}
		}
	}
	if err == nil {
		return size, nil
	}
	if !created {
		return 0, fmt.Errorf("a substituição falhou e o ficheiro existente pode ter sido alterado: %w", err)
	}

	return 0, fmt.Errorf("o upload falhou em %q. A limpeza automática foi suspensa para preservar a entrada porque %s: %w",
		destination, errUnconfirmedRemoval, err)
}

func download(ctx context.Context, client *qumulo.Client, source, dest string, force bool) (int64, error) {
	file, err := client.Regular(ctx, source)
	if err != nil {
		return 0, err
	}
	expected, err := file.SizeBytes()
	if err != nil {
		return 0, err
	}
	return publishDownload(dest, path.Base(source), force, &expected, func(to io.Writer) (int64, error) {
		return client.Read(ctx, file, to)
	})
}

func publishDownload(dest, name string, force bool, expected *int64, write func(io.Writer) (int64, error)) (int64, error) {
	if info, err := os.Stat(dest); err == nil && info.IsDir() {
		if !qumulo.ValidName(name) {
			return 0, errors.New("indique o nome do ficheiro local de destino")
		}
		dest = filepath.Join(dest, name)
	}
	if err := checkLocalDestination(dest, force); err != nil {
		return 0, err
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	temp, err := os.CreateTemp(dir, ".qumulo-download-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()

	size, err := write(temp)
	if err != nil {
		return 0, err
	}
	if expected != nil {
		if err := qumulo.CheckSize(*expected, size); err != nil {
			return 0, err
		}
	}
	if err := temp.Sync(); err != nil {
		return 0, err
	}
	if err := temp.Close(); err != nil {
		return 0, err
	}
	if force {
		if err := checkLocalDestination(dest, true); err != nil {
			return 0, err
		}
		return size, os.Rename(temp.Name(), dest)
	}
	return size, os.Link(temp.Name(), dest)
}

func checkLocalDestination(dest string, force bool) error {
	info, err := os.Lstat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("destino local não é um ficheiro regular: %q", dest)
	}
	if !force {
		return fmt.Errorf("%q já existe. Use --force para substituir", dest)
	}
	return nil
}

func copyRemote(ctx context.Context, client *qumulo.Client, source, dest string, force bool) (int64, error) {
	if source == dest {
		return 0, errors.New("origem e destino são o mesmo ficheiro")
	}
	dir, err := os.MkdirTemp("", "qumulo-copy-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	local := filepath.Join(dir, "object")
	if _, err := download(ctx, client, source, local, false); err != nil {
		return 0, err
	}
	return upload(ctx, client, local, dest, force)
}

func list(ctx context.Context, client *qumulo.Client, out io.Writer, dir string, buckets, recursive bool) error {
	pending := []string{dir}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		err := client.Entries(ctx, current, func(file qumulo.File) error {
			if !qumulo.ValidName(file.Name) {
				return fmt.Errorf("a API devolveu um nome inválido em %q", current)
			}
			isDirectory := file.Type == qumulo.Directory
			if buckets {
				if isDirectory {
					_, err := fmt.Fprintf(out, "BUCKET\t%s\n", file.Name)
					return err
				}
				return nil
			}

			child := current + "/" + file.Name
			kind, size := "FILE", file.Size.String()
			if isDirectory {
				kind, size = "DIR", "-"
				if recursive {
					pending = append(pending, child)
				}
			} else if file.Type != qumulo.RegularFile {
				kind = file.Type
			}
			_, err := fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", kind, size, file.Modified, child)
			return err
		})
		if err != nil {
			return fmt.Errorf("listar %q: %w", current, err)
		}
	}
	return nil
}
