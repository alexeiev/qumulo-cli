// Package cli implements the Qumulo command-line interface.
package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"qumulo-cli/internal/qumulo"
)

// Release builds set version from the Git tag via the Go linker.
var version = "dev"

const interruptedRemoteTransfer = "Uma transferência interrompida para o cluster pode deixar o ficheiro remoto vazio ou parcial."

var queries = map[string]string{
	"cluster":     "/v1/cluster/settings",
	"buckets":     qumulo.S3BucketsEndpoint,
	"smb-shares":  "/v2/smb/shares/",
	"nfs-exports": "/v2/nfs/exports/",
	"snapshots":   "/v3/snapshots/?filter=all",
}

var apiPath = regexp.MustCompile(`^/v[1-9][0-9]*/.+`)

// Run executes a CLI command using the supplied input and output streams.
func Run(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) error {
	if len(args) == 0 || helpRequested(args[0]) {
		return printRootHelp(out)
	}
	if len(args) == 1 && args[0] == "--version" {
		_, err := fmt.Fprintln(out, version)
		return err
	}

	switch args[0] {
	case "completion":
		return runCompletion(args[1:], out)
	case "man":
		return runMan(args[1:], out)
	case "__complete":
		return writeCompletions(out, args[1:])
	}

	command, invocation, operandsAndFlags := resolveCommand(args)
	if command == "rm" || invocation == "files" && len(operandsAndFlags) > 0 && operandsAndFlags[0] == "rm" {
		return errors.New("files rm foi retirado. Para remover um objeto pelo protocolo S3, use qumulo-cli s3 rm --help")
	}
	if group := findCommandGroup(invocation); group != nil {
		if len(operandsAndFlags) == 0 || helpRequested(operandsAndFlags[0]) {
			return group.printHelp(out)
		}
		return fmt.Errorf("subcomando desconhecido %q. Use %s --help", operandsAndFlags[0], group.name)
	}

	flags, opts, usage, err := commandFlags(command, invocation)
	if err != nil {
		return err
	}
	flags.SetOutput(out)
	flags.Usage = func() {
		description := lookupHelp(command)
		fmt.Fprintf(out, "%s\n\nUso: qumulo-cli %s\n\n%s\n", description.summary, usage, description.detail)
		flags.PrintDefaults()
	}
	if err := flags.Parse(operandsAndFlags); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		return err
	}
	operands := flags.Args()
	if len(operands) < opts.minimum || len(operands) > opts.maximum {
		return fmt.Errorf("uso: qumulo-cli %s", usage)
	}
	if err := opts.admin.validate(command, flags); err != nil {
		return err
	}
	if command == "update" {
		return runUpdate(ctx, in, out)
	}

	file, privateDir, err := profilePath()
	if err != nil {
		return err
	}
	profile, err := loadProfile(file, privateDir)
	if err != nil {
		return err
	}
	switch command {
	case "s3 ls", "s3 upload", "s3 download", "s3 rm":
		return runS3(ctx, command, operands, opts, profile, in, out, errOut)
	case "configure s3":
		return configureS3(bufio.NewReader(in), out, file, privateDir, profile)
	case "configure":
		overrides := make(map[string]string)
		for key, value := range opts.configOptions {
			option := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(key, "QUMULO_"), "_", "-"))
			if flags.Changed(option) {
				overrides[key] = *value
			}
		}
		if len(overrides) == 0 && !opts.passwordStdin {
			cfg := effective(profile)
			if cfg.values[hostKey] != "" {
				if err := validate(cfg.values, true); err != nil {
					return err
				}
				_, err := fmt.Fprintf(out, "Ligação já configurada (servidor: %s). Use qumulo-cli configure list para consultar.\n", cfg.sources[hostKey])
				return err
			}
		}
		return configure(in, out, file, privateDir, profile, overrides, opts.passwordStdin)
	case "configure list":
		if err := showConfig(out, file, effective(profile)); err != nil {
			return err
		}
		return showS3Config(out, s3Settings(profile))
	case "logout":
		if _, exists := profile[passwordKey]; exists {
			delete(profile, passwordKey)
			if err := saveProfile(file, privateDir, profile); err != nil {
				return err
			}
			fmt.Fprintln(out, "Palavra-passe removida da configuração local.")
		} else {
			fmt.Fprintln(out, "Sem palavra-passe guardada na configuração local.")
		}
		for _, key := range []string{tokenKey, passwordKey} {
			for _, name := range []string{qqEnvironment[key], key} {
				if _, exists := os.LookupEnv(name); exists {
					fmt.Fprintf(out, "Para encerrar também a autenticação por ambiente, execute unset %s na sua shell.\n", name)
				}
			}
		}
		return nil
	}

	cfg := effective(profile)
	if err := validate(cfg.values, true); err != nil {
		return err
	}
	root := cfg.values[rootKey]
	var source, dest string
	switch command {
	case "ls":
		if len(operands) == 0 && opts.recursive {
			return errors.New("--recursive requer um caminho remoto")
		}
		source = root
		if len(operands) > 0 {
			source, err = qumulo.Resolve(root, operands[0], false)
		}
	case "upload", "download", "cp":
		source, dest, err = transferPaths(command, root, operands[0], operands[1])
	case "api":
		err = validateAPI(operands[0], operands[1], opts.dataFile)
	}
	if err != nil {
		return err
	}

	timeout := 30 * time.Minute
	if value := environmentValue("QQ_TIMEOUT", "QUMULO_TIMEOUT"); value != "" {
		timeout, err = time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return errors.New("QQ_TIMEOUT deve ser uma duração positiva, por exemplo 45m")
		}
	}
	token := cfg.values[tokenKey]
	if opts.anonymous {
		token = ""
	}
	client, err := qumulo.New(cfg.values[hostKey], cfg.values[portKey], cfg.values[caKey], token, timeout)
	if err != nil {
		return err
	}
	if !opts.anonymous && token == "" {
		if cfg.values[userKey] == "" {
			return errors.New("defina QQ_USER ou QQ_TOKEN")
		}
		secret, err := password(in, errOut, cfg)
		if err != nil {
			return err
		}
		if err := client.Login(ctx, cfg.values[userKey], secret); err != nil {
			return err
		}
	}

	switch command {
	case "login":
		if token != "" {
			response, err := client.Request(ctx, http.MethodGet, "/v1/session/who-am-i", "", nil, -1, nil)
			if err != nil {
				return err
			}
			response.Body.Close()
		}
		_, err = fmt.Fprintln(out, "Autenticação validada.")
		return err
	case "ls":
		return list(ctx, client, out, source, len(operands) == 0, opts.recursive)
	case "admin user create", "admin bucket create", "admin access-key create", "admin bucket-access grant", "admin bucket-access acl":
		return opts.admin.run(ctx, command, client, out)
	case "cp", "upload", "download":
		var size int64
		switch {
		case remote(operands[0]) && remote(operands[1]):
			size, err = copyRemote(ctx, client, source, dest, opts.force)
		case remote(operands[0]):
			size, err = download(ctx, client, source, dest, opts.force)
		default:
			size, err = upload(ctx, client, source, dest, opts.force)
		}
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Transferência concluída (%d bytes).\n", size)
		return err
	case "api":
		var headersOut io.Writer
		if opts.showHeaders {
			headersOut = errOut
		}
		return callAPI(ctx, client, in, out, headersOut, strings.ToUpper(operands[0]), operands[1], opts.dataFile, opts.contentType, opts.ifMatch)
	default:
		endpoint := queries[command]
		if invocation == "admin "+command && command != "cluster" {
			return listAdminJSON(ctx, client, out, endpoint)
		}
		return callAPI(ctx, client, in, out, nil, http.MethodGet, endpoint, "", "", "")
	}
}

func listAdminJSON(ctx context.Context, client *qumulo.Client, out io.Writer, endpoint string) error {
	response, err := client.Request(ctx, http.MethodGet, endpoint, "", nil, -1, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}

	var formatted bytes.Buffer
	if err := json.Indent(&formatted, bytes.TrimSpace(body), "", "  "); err != nil {
		return fmt.Errorf("resposta JSON inválida da API: %w", err)
	}
	formatted.WriteByte('\n')
	_, err = formatted.WriteTo(out)
	return err
}

func remote(value string) bool { return strings.HasPrefix(value, "s3://") }

func transferPaths(command, root, source, dest string) (string, string, error) {
	srcRemote, dstRemote := remote(source), remote(dest)
	if !srcRemote && !dstRemote || command == "upload" && (srcRemote || !dstRemote) ||
		command == "download" && (!srcRemote || dstRemote) {
		return "", "", fmt.Errorf("origem e destino incompatíveis com %s. Caminhos remotos usam s3://", command)
	}
	name := filepath.Base(source)
	if srcRemote {
		var err error
		source, err = qumulo.Resolve(root, source, true)
		if err != nil {
			return "", "", err
		}
		name = path.Base(source)
	}
	if dstRemote {
		var err error
		dest, err = qumulo.Destination(root, dest, name)
		if err != nil {
			return "", "", err
		}
	}
	return source, dest, nil
}

func validateAPI(method, endpoint, dataFile string) error {
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead:
		if dataFile != "" {
			return errors.New("GET e HEAD não aceitam --data-file")
		}
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
	default:
		return fmt.Errorf("método HTTP não suportado: %q", method)
	}
	urlPath, err := url.ParseRequestURI(endpoint)
	if err != nil || urlPath.IsAbs() || !apiPath.MatchString(endpoint) || strings.Contains(endpoint, "#") {
		return errors.New("indique um caminho REST no formato /vN/recurso")
	}
	return nil
}

func callAPI(ctx context.Context, client *qumulo.Client, in io.Reader, out, headersOut io.Writer, method, endpoint, file, contentType, ifMatch string) error {
	var body io.Reader
	length := int64(-1)
	switch file {
	case "":
		contentType = ""
	case "-":
		body = in
	default:
		data, err := os.Open(file)
		if err != nil {
			return err
		}
		defer data.Close()
		stat, err := data.Stat()
		if err != nil {
			return err
		}
		if !stat.Mode().IsRegular() {
			return errors.New("--data-file requer um ficheiro regular. Use - para ler de stdin")
		}
		body, length = data, stat.Size()
	}
	headers := make(http.Header)
	if ifMatch != "" {
		headers.Set("If-Match", ifMatch)
	}
	response, err := client.Request(ctx, method, endpoint, contentType, body, length, headers)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if headersOut != nil {
		if err := response.Header.Write(headersOut); err != nil {
			return err
		}
	}
	if method == http.MethodHead {
		return response.Header.Write(out)
	}
	_, err = io.Copy(out, response.Body)
	return err
}
