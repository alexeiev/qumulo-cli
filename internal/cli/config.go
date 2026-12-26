package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/term"
)

const (
	hostKey     = "QUMULO_HOST"
	portKey     = "QUMULO_PORT"
	userKey     = "QUMULO_USER"
	rootKey     = "QUMULO_ROOT"
	caKey       = "QUMULO_CA_FILE"
	passwordKey = "QUMULO_PASSWORD"
	tokenKey    = "QUMULO_TOKEN"
)

var publicKeys = []string{hostKey, portKey, userKey, rootKey, caKey}
var qqEnvironment = map[string]string{
	hostKey:     "QQ_SERVER",
	portKey:     "QQ_PORT",
	userKey:     "QQ_USER",
	rootKey:     "QQ_ROOT",
	caKey:       "QQ_CA",
	passwordKey: "QQ_PASSWORD",
	tokenKey:    "QQ_TOKEN",
}
var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type settings struct {
	values  map[string]string
	sources map[string]string
}

func environmentValue(name, legacy string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return os.Getenv(legacy)
}

func profilePath() (string, bool, error) {
	if file := environmentValue("QQ_CONFIG", "QUMULO_CONFIG"); file != "" {
		return file, false, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false, err
	}
	return filepath.Join(home, ".config", "qumulo-cli", "config.json"), true, nil
}

func checkProfileDir(dir string, private bool) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("diretório de configuração inválido: %s", dir)
	}
	if private && !ownedByCurrentUser(info) {
		return fmt.Errorf("o diretório de configuração deve pertencer ao utilizador atual: %s", dir)
	}
	if private && info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("o diretório de configuração deve ser privado (chmod 700): %s", dir)
	}
	return nil
}

func loadProfile(file string, privateDir bool) (map[string]string, error) {
	if privateDir {
		err := checkProfileDir(filepath.Dir(file), true)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("a configuração deve ser um ficheiro regular privado (chmod 600): %s", file)
	}
	if !ownedByCurrentUser(info) {
		return nil, fmt.Errorf("a configuração deve pertencer ao utilizador atual: %s", file)
	}
	input, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	opened, err := input.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || opened.Mode().Perm()&0o077 != 0 || !ownedByCurrentUser(opened) {
		return nil, fmt.Errorf("a configuração mudou antes da leitura: %s", file)
	}
	content, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	var profile map[string]string
	if err := json.Unmarshal(content, &profile); err != nil || profile == nil {
		return nil, fmt.Errorf("JSON de configuração inválido: %s", file)
	}
	return profile, nil
}

func profileSettings(profile map[string]string) settings {
	cfg := settings{
		values:  map[string]string{portKey: "8000", rootKey: "/S3Bucket"},
		sources: map[string]string{portKey: "padrão", rootKey: "padrão"},
	}
	for _, key := range append(append([]string{}, publicKeys...), passwordKey) {
		if value, ok := profile[key]; ok {
			cfg.values[key], cfg.sources[key] = value, "ficheiro"
		}
	}
	return cfg
}

func loginTarget(values map[string]string) [3]string {
	return [3]string{values[hostKey], values[portKey], values[userKey]}
}

func effective(profile map[string]string) settings {
	cfg := profileSettings(profile)
	savedTarget := loginTarget(cfg.values)
	for _, key := range append(append([]string{}, publicKeys...), passwordKey, tokenKey) {
		value, ok := os.LookupEnv(qqEnvironment[key])
		credential := key == passwordKey || key == tokenKey
		if !ok || (credential && value == "") {
			value, ok = os.LookupEnv(key)
		}
		if ok && (!credential || value != "") {
			cfg.values[key], cfg.sources[key] = value, "ambiente"
		}
	}
	if cfg.sources[passwordKey] == "ficheiro" && loginTarget(cfg.values) != savedTarget {
		delete(cfg.values, passwordKey)
		delete(cfg.sources, passwordKey)
	}
	return cfg
}

func validate(values map[string]string, requireHost bool) error {
	host, hasHost := values[hostKey]
	if (requireHost || hasHost) && net.ParseIP(host) == nil && !hostnamePattern.MatchString(host) {
		return errors.New("defina QQ_SERVER com um hostname ou IP, sem esquema nem porta")
	}
	port, err := strconv.Atoi(values[portKey])
	if err != nil || port < 1 || port > 65535 {
		return errors.New("QQ_PORT deve estar entre 1 e 65535")
	}
	root := strings.TrimRight(values[rootKey], "/")
	if !strings.HasPrefix(root, "/") || strings.ContainsAny(root, "\\\x00") {
		return errors.New("QQ_ROOT deve ser um caminho absoluto diferente de /")
	}
	for _, component := range strings.Split(root[1:], "/") {
		if component == "" || component == "." || component == ".." {
			return errors.New("QQ_ROOT contém um componente inválido")
		}
	}
	values[rootKey] = root
	return nil
}

func saveProfile(file string, privateDir bool, profile map[string]string) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := checkProfileDir(dir, privateDir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	if err := enc.Encode(profile); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

func showConfig(out io.Writer, file string, cfg settings) error {
	if _, err := fmt.Fprintf(out, "Configuração: %s\n", file); err != nil {
		return err
	}
	for _, key := range publicKeys {
		if _, err := fmt.Fprintf(out, "%-24s %-30s %s\n", qqEnvironment[key], cfg.values[key], cfg.sources[key]); err != nil {
			return err
		}
	}
	for _, key := range []string{passwordKey, tokenKey} {
		if cfg.values[key] != "" {
			if _, err := fmt.Fprintf(out, "%-24s %-30s %s\n", qqEnvironment[key], "***", cfg.sources[key]); err != nil {
				return err
			}
		}
	}
	return nil
}

func configure(in *os.File, out io.Writer, file string, privateDir bool, profile, overrides map[string]string, passwordStdin bool) error {
	cfg := profileSettings(profile)
	savedTarget := loginTarget(cfg.values)
	interactive := len(overrides) == 0 && !passwordStdin
	reader := bufio.NewReader(in)
	if interactive {
		for _, key := range publicKeys {
			value := cfg.values[key]
			if _, err := fmt.Fprintf(out, "%s [%s]: ", qqEnvironment[key], value); err != nil {
				return err
			}
			answer, err := reader.ReadString('\n')
			if errors.Is(err, io.EOF) {
				return errors.New("formulário incompleto. Para configurar sem terminal, defina QQ_SERVER, QQ_USER, QQ_PORT e QQ_CA conforme necessário")
			}
			if err != nil {
				return err
			}
			if answer = strings.TrimSpace(answer); answer != "" {
				value = answer
			}
			overrides[key] = value
		}
	}
	for key, value := range overrides {
		cfg.values[key] = value
	}
	if passwordStdin && (cfg.values[hostKey] == "" || cfg.values[userKey] == "") {
		return errors.New("indique --host e --user quando faltarem no perfil para guardar a palavra-passe")
	}
	if err := validate(cfg.values, interactive || passwordStdin); err != nil {
		return err
	}
	var secret string
	switch {
	case passwordStdin:
		if term.IsTerminal(int(in.Fd())) {
			return errors.New("--password-stdin requer stdin redirecionado de um ficheiro ou pipe")
		}
		var err error
		secret, err = readPasswordLine(reader)
		if err != nil {
			return err
		}
	case interactive && term.IsTerminal(int(in.Fd())):
		var err error
		secret, err = configurePassword(in, reader, out, cfg.values[userKey])
		if err != nil {
			return err
		}
	}
	for key := range overrides {
		profile[key] = cfg.values[key]
	}
	if loginTarget(cfg.values) != savedTarget {
		delete(profile, passwordKey)
	}
	if secret != "" {
		profile[passwordKey] = secret
	}
	if err := saveProfile(file, privateDir, profile); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Configuração guardada em %s. Execute qumulo-cli auth login para validar a ligação e a autenticação.\n", file); err != nil {
		return err
	}
	if interactive && term.IsTerminal(int(in.Fd())) && s3Settings(profile).values[s3Endpoint] == "" {
		if _, err := fmt.Fprint(out, "Configurar também o acesso S3? [s/N]: "); err != nil {
			return err
		}
		answer, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "s", "sim", "y", "yes":
			return configureS3(reader, out, file, privateDir, profile)
		}
	}
	return nil
}

func readPasswordLine(reader *bufio.Reader) (string, error) {
	value, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("ler a palavra-passe de stdin: %w", err)
	}
	if line, newline := strings.CutSuffix(value, "\n"); newline {
		value = strings.TrimSuffix(line, "\r")
	}
	if value == "" {
		return "", errors.New("a palavra-passe está vazia")
	}
	return value, nil
}

func configurePassword(in *os.File, reader *bufio.Reader, out io.Writer, user string) (string, error) {
	for {
		if _, err := fmt.Fprint(out, "Guardar a palavra-passe no perfil? [s/N]: "); err != nil {
			return "", err
		}
		answer, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "", "n", "não":
			return "", nil
		case "s", "sim":
			if user == "" {
				return "", errors.New("indique um utilizador para guardar a palavra-passe")
			}
			return promptPassword(in, out, user)
		}
	}
}

func password(in *os.File, errOut io.Writer, cfg settings) (string, error) {
	if secret := cfg.values[passwordKey]; secret != "" {
		return secret, nil
	}
	if !term.IsTerminal(int(in.Fd())) {
		return "", errors.New("defina QQ_TOKEN ou QQ_PASSWORD, ou guarde a palavra-passe no perfil com configure --password-stdin")
	}
	return promptPassword(in, errOut, cfg.values[userKey])
}

func promptPassword(in *os.File, out io.Writer, user string) (string, error) {
	if _, err := fmt.Fprintf(out, "Palavra-passe (%s): ", user); err != nil {
		return "", err
	}
	value, err := term.ReadPassword(int(in.Fd()))
	fmt.Fprintln(out)
	if err != nil {
		return "", err
	}
	if len(value) == 0 {
		return "", errors.New("a palavra-passe está vazia")
	}
	return string(value), nil
}
