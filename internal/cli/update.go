//go:build (linux && !android) || (darwin && !ios)

package cli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	latestUpdateURL = "https://api.github.com/repos/alexeiev/qumulo-cli/releases/latest"
	updateAssetURL  = "https://github.com/alexeiev/qumulo-cli/releases/download/"
	maxReleaseBytes = 1 << 20
	maxBinaryBytes  = 128 << 20
	metadataTimeout = 2 * time.Minute
	archiveTimeout  = 30 * time.Minute
)

var (
	stableVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	systemVersion = regexp.MustCompile(`^([0-9]+)(?:\.([0-9]+))?(?:[.-]|$)`)
	assetSHA256   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func runUpdate(ctx context.Context, in *os.File, out io.Writer) error {
	var input io.Reader = in
	if in == nil {
		input = strings.NewReader("")
	}
	return updateCLI(ctx, updateHTTPClient(), version, os.Executable, input, out)
}

func updateHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) > 5 {
				return errors.New("redirecionamento de atualização inválido")
			}
			return nil
		},
	}
}

func updateCLI(ctx context.Context, client *http.Client, current string, executable func() (string, error), in io.Reader, out io.Writer) error {
	if current == "dev" {
		return errors.New("compilação de desenvolvimento: instale uma release para usar update")
	}
	if !stableVersion.MatchString(current) {
		return fmt.Errorf("versão instalada inválida: %q", current)
	}
	body, err := fetchUpdate(ctx, client, latestUpdateURL, maxReleaseBytes, metadataTimeout)
	if err != nil {
		return fmt.Errorf("consultar a última release estável: %w", err)
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return fmt.Errorf("ler a última release estável: %w", err)
	}
	latest, hasPrefix := strings.CutPrefix(release.Tag, "v")
	if release.Draft || release.Prerelease {
		return errors.New("o GitHub devolveu uma release que ainda não é estável")
	}
	if !hasPrefix || !stableVersion.MatchString(latest) {
		return fmt.Errorf("a última release estável tem uma tag inválida: %q", release.Tag)
	}
	if slices.CompareFunc(strings.Split(latest, "."), strings.Split(current, "."), compareVersionPart) <= 0 {
		_, err := fmt.Fprintf(out, "Versão em uso: %s. Última release estável: %s. Nenhuma atualização disponível.\n", current, latest)
		return err
	}

	target, err := executable()
	if err != nil {
		return fmt.Errorf("localizar o executável em uso: %w", err)
	}
	target, err = filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("resolver o caminho do executável em uso: %w", err)
	}
	if _, err := fmt.Fprintf(out, "Versão em uso: %s. Última release estável: %s.\nExecutável: %s\nDeseja atualizar agora? [s/N]: ", current, latest, target); err != nil {
		return err
	}
	answer, err := bufio.NewReader(in).ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("ler a confirmação: %w", err)
	}
	if reply := strings.ToLower(strings.TrimSpace(string(answer))); reply != "s" && reply != "sim" {
		_, err := fmt.Fprintln(out, "Atualização cancelada.")
		return err
	}

	arch, err := updateArchitecture(ctx)
	if err != nil {
		return err
	}
	asset := fmt.Sprintf("qumulo-cli-%s-%s-%s.tar.gz", release.Tag, runtime.GOOS, arch)
	baseURL := updateAssetURL + release.Tag + "/"
	manifest, err := fetchUpdate(ctx, client, baseURL+"checksums.txt", maxReleaseBytes, metadataTimeout)
	if err != nil {
		return fmt.Errorf("descarregar checksums.txt: %w", err)
	}
	expected, err := updateChecksum(manifest, asset)
	if err != nil {
		return err
	}
	archive, err := fetchUpdate(ctx, client, baseURL+asset, maxBinaryBytes, archiveTimeout)
	if err != nil {
		return fmt.Errorf("descarregar %s: %w", asset, err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(archive)) != expected {
		return fmt.Errorf("SHA-256 divergente para %s", asset)
	}
	if err := replaceExecutable(ctx, target, current, latest, archive); err != nil {
		return fmt.Errorf("atualizar %q: %w", target, err)
	}
	// The executable has already been replaced, even if stdout is closed.
	_, _ = fmt.Fprintf(out, "Qumulo CLI atualizada para %s em %s.\n", latest, target)
	return nil
}

func compareVersionPart(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if order := cmp.Compare(len(a), len(b)); order != 0 {
		return order
	}
	return strings.Compare(a, b)
}

func updateArchitecture(ctx context.Context) (string, error) {
	arch := runtime.GOARCH
	command, arg := "uname", "-r"
	if runtime.GOOS == "darwin" {
		command, arg = "sw_vers", "-productVersion"
		if arch == "amd64" {
			arm64, err := exec.CommandContext(ctx, "sysctl", "-n", "hw.optional.arm64").Output()
			if err == nil && strings.TrimSpace(string(arm64)) == "1" {
				arch = "arm64"
			}
		}
	}
	if arch != "amd64" && arch != "arm64" {
		return "", fmt.Errorf("arquitetura incompatível: %s. Suportadas: AMD64 e ARM64", arch)
	}
	value, err := exec.CommandContext(ctx, command, arg).Output()
	if err != nil {
		return "", fmt.Errorf("detetar a versão do sistema operativo: %w", err)
	}
	system := strings.TrimSpace(string(value))
	parts := systemVersion.FindStringSubmatch(system)
	if runtime.GOOS == "darwin" {
		if parts == nil || compareVersionPart(parts[1], "13") < 0 {
			return "", fmt.Errorf("macOS %q incompatível. Requer macOS 13 ou posterior", system)
		}
	} else if parts == nil || parts[2] == "" || slices.CompareFunc(parts[1:], []string{"3", "2"}, compareVersionPart) < 0 {
		return "", fmt.Errorf("kernel Linux %q incompatível. Requer Linux 3.2 ou posterior", system)
	}
	return arch, nil
}

func fetchUpdate(ctx context.Context, client *http.Client, url string, limit int64, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub devolveu HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if int64(len(body)) > limit {
		return nil, errors.New("a resposta excede o limite de tamanho")
	}
	return body, err
}

func updateChecksum(manifest []byte, asset string) (string, error) {
	var checksum string
	for _, line := range bytes.Split(manifest, []byte{'\n'}) {
		fields := strings.Fields(string(line))
		if len(fields) < 2 || fields[1] != asset {
			continue
		}
		if checksum != "" || len(fields) != 2 || !assetSHA256.MatchString(fields[0]) {
			return "", fmt.Errorf("checksum SHA-256 inválido ou duplicado para %s", asset)
		}
		checksum = fields[0]
	}
	if checksum == "" {
		return "", fmt.Errorf("checksum SHA-256 ausente para %s", asset)
	}
	return checksum, nil
}

func replaceExecutable(ctx context.Context, target, current, latest string, archive []byte) error {
	installed, _, err := openRegularFile(target)
	if err != nil {
		return err
	}
	defer func() { _ = installed.Close() }()
	// Other update processes lock the same inode. Check the path again before renaming.
	if err := syscall.Flock(int(installed.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("bloquear o executável para atualização: %w", err)
	}
	original, err := installed.Stat()
	if err != nil {
		return err
	}
	if original.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return errors.New("o executável tem permissões especiais: reinstale manualmente a nova versão")
	}
	if err := checkExecutableVersion(ctx, target, current); err != nil {
		return fmt.Errorf("confirmar a versão do executável em uso: %w", err)
	}

	staged, err := os.CreateTemp(filepath.Dir(target), ".qumulo-cli-update-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = staged.Close()
		_ = os.Remove(staged.Name())
	}()
	if err := extractUpdate(staged, archive); err != nil {
		return fmt.Errorf("extrair o binário: %w", err)
	}
	stagedInfo, err := staged.Stat()
	if err != nil {
		return err
	}
	owner := original.Sys().(*syscall.Stat_t)
	stagedOwner := stagedInfo.Sys().(*syscall.Stat_t)
	if owner.Uid != stagedOwner.Uid || owner.Gid != stagedOwner.Gid {
		if err := staged.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return fmt.Errorf("preservar o proprietário e o grupo do executável: %w", err)
		}
	}
	if err := staged.Chmod(original.Mode().Perm()); err != nil {
		return fmt.Errorf("preservar as permissões do executável: %w", err)
	}
	if err := staged.Sync(); err != nil {
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	if err := checkExecutableVersion(ctx, staged.Name(), latest); err != nil {
		return fmt.Errorf("validar o novo binário: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	live, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !os.SameFile(original, live) {
		return errors.New("o executável em uso mudou durante a atualização")
	}
	return os.Rename(staged.Name(), target)
}

func checkExecutableVersion(ctx context.Context, executable, expected string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, executable, "--version").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(output)) != expected {
		return fmt.Errorf("o binário não corresponde à versão %s", expected)
	}
	return nil
}

func extractUpdate(out io.Writer, archive []byte) error {
	compressed, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer func() { _ = compressed.Close() }()
	entries := tar.NewReader(compressed)
	header, err := entries.Next()
	if err != nil {
		return err
	}
	if header.Name != "qumulo-cli" || header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > maxBinaryBytes {
		return errors.New("conteúdo inesperado no arquivo da release")
	}
	if _, err := io.Copy(out, entries); err != nil {
		return err
	}
	if _, err := entries.Next(); !errors.Is(err, io.EOF) {
		return errors.New("conteúdo adicional ou inválido no arquivo da release")
	}
	// The tar reader may stop before the gzip footer. Read the padding and verify the footer.
	n, err := io.Copy(io.Discard, io.LimitReader(compressed, maxReleaseBytes+1))
	if n > maxReleaseBytes {
		return errors.New("conteúdo adicional no arquivo da release")
	}
	return err
}
