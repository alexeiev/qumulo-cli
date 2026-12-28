package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"golang.org/x/term"

	"qumulo-cli/internal/s3store"
)

const (
	s3Endpoint = "QQ_S3_ENDPOINT"
	s3Region   = "QQ_S3_REGION"
	s3AccessID = "QQ_S3_ACCESS_KEY_ID"
	s3Secret   = "QQ_S3_SECRET_ACCESS_KEY"
)

var s3ProfileKeys = []string{s3Endpoint, s3Region, s3AccessID}
var s3BucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func s3Settings(profile map[string]string) settings {
	cfg := settings{values: map[string]string{s3Region: "local"}, sources: map[string]string{s3Region: "padrão"}}
	for _, key := range s3ProfileKeys {
		if value, ok := profile[key]; ok {
			cfg.values[key], cfg.sources[key] = value, "ficheiro"
		}
	}
	for _, key := range []string{s3Endpoint, s3Region, s3AccessID, s3Secret} {
		if value := os.Getenv(key); value != "" {
			cfg.values[key], cfg.sources[key] = value, "ambiente"
		}
	}
	return cfg
}

func configureS3(reader *bufio.Reader, out io.Writer, file string, privateDir bool, profile map[string]string) error {
	if _, err := fmt.Fprintln(out, "Configuração S3. O servidor tem de ser confiável para o sistema operativo."); err != nil {
		return err
	}
	cfg := map[string]string{s3Region: "local"}
	for _, key := range s3ProfileKeys {
		if saved := profile[key]; saved != "" {
			cfg[key] = saved
		}
	}
	for _, key := range s3ProfileKeys {
		if _, err := fmt.Fprintf(out, "%s [%s]: ", key, cfg[key]); err != nil {
			return err
		}
		answer, err := reader.ReadString('\n')
		if err != nil {
			return fmt.Errorf("ler configuração S3: %w", err)
		}
		if value := strings.TrimSpace(answer); value != "" {
			cfg[key] = value
		}
	}
	if err := s3store.ValidateEndpoint(cfg[s3Endpoint]); err != nil {
		return err
	}
	if cfg[s3AccessID] == "" {
		return errors.New("indique o ID da chave S3")
	}
	for _, key := range s3ProfileKeys {
		profile[key] = cfg[key]
	}
	if err := saveProfile(file, privateDir, profile); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, "Configuração S3 guardada. Forneça a chave secreta com QQ_S3_SECRET_ACCESS_KEY ou no terminal ao executar um comando S3.")
	return err
}

func showS3Config(out io.Writer, cfg settings) error {
	for _, key := range []string{s3Endpoint, s3Region, s3AccessID, s3Secret} {
		value := cfg.values[key]
		if value != "" && (key == s3AccessID || key == s3Secret) {
			value = "***"
		}
		if _, err := fmt.Fprintf(out, "%-24s %-30s %s\n", key, value, cfg.sources[key]); err != nil {
			return err
		}
	}
	return nil
}

func parseS3Location(remote string, objectRequired bool) (string, string, error) {
	location, ok := strings.CutPrefix(remote, "s3://")
	bucket, key, _ := strings.Cut(location, "/")
	if !ok || !s3BucketName.MatchString(bucket) || (objectRequired && key == "") || strings.ContainsRune(key, 0) {
		return "", "", errors.New("indique um caminho S3 no formato s3://bucket/objeto")
	}
	return bucket, key, nil
}

func s3HTTPStatus(err error) int {
	var response interface{ HTTPStatusCode() int }
	if errors.As(err, &response) {
		return response.HTTPStatusCode()
	}
	return 0
}

func s3OperationError(operation string, err error) error {
	if s3HTTPStatus(err) == http.StatusForbidden {
		return fmt.Errorf("%s: acesso negado (HTTP 403). Confirme a chave S3, a política do bucket e a ACL do diretório ou objeto: %w", operation, err)
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func runS3(ctx context.Context, command string, args []string, opts *commandOptions, profile map[string]string, in *os.File, out, errOut io.Writer) error {
	force := opts.force
	listBuckets := command == "s3 ls" && len(args) == 0
	var address, bucket, key string
	var err error
	if !listBuckets {
		address = args[0]
	}
	if command == "s3 upload" {
		address = args[1]
		if remote(args[0]) {
			return errors.New("a origem do upload S3 deve ser um ficheiro local")
		}
	}
	if command == "s3 download" && remote(args[1]) {
		return errors.New("o destino do download S3 deve ser local")
	}
	if !listBuckets {
		bucket, key, err = parseS3Location(address, command != "s3 ls")
		if err != nil {
			return err
		}
	}
	cfg := s3Settings(profile).values
	if err := s3store.ValidateEndpoint(cfg[s3Endpoint]); err != nil {
		return err
	}
	if command == "s3 rm" {
		for component := range strings.SplitSeq(strings.TrimSuffix(key, "/"), "/") {
			if component == "" || component == "." || component == ".." {
				return errors.New("indique a chave exata no bucket S3, sem componentes vazios, . ou ..")
			}
		}
		if !opts.yes {
			if in == nil || !term.IsTerminal(int(in.Fd())) {
				return errors.New("a remoção exige confirmação. Use --yes em execução sem terminal")
			}
			confirmed, err := confirmS3Removal(in, errOut, address, cfg[s3Endpoint])
			if err != nil {
				return err
			}
			if !confirmed {
				_, err := fmt.Fprintln(errOut, "Remoção cancelada.")
				return err
			}
		}
	}
	if cfg[s3AccessID] == "" {
		return errors.New("defina QQ_S3_ACCESS_KEY_ID ou execute configure s3")
	}
	secret := cfg[s3Secret]
	if secret == "" {
		if in == nil || !term.IsTerminal(int(in.Fd())) {
			return errors.New("defina QQ_S3_SECRET_ACCESS_KEY para uso sem terminal")
		}
		if _, err := fmt.Fprint(errOut, "Chave secreta S3: "); err != nil {
			return err
		}
		answer, err := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(errOut)
		if err != nil {
			return err
		}
		secret = string(answer)
		if secret == "" {
			return errors.New("a chave secreta S3 está vazia")
		}
	}
	client := s3store.New(cfg[s3Endpoint], cfg[s3Region], cfg[s3AccessID], secret)
	if listBuckets {
		return listS3Buckets(ctx, client, out)
	}
	switch command {
	case "s3 rm":
		if strings.HasSuffix(key, "/") {
			// A directory key itself can be returned alongside its children.
			page, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
				Bucket: aws.String(bucket), Prefix: aws.String(key), MaxKeys: aws.Int32(2),
			})
			if err != nil {
				return s3OperationError("verificar conteúdo do diretório S3", err)
			}
			for _, object := range page.Contents {
				if aws.ToString(object.Key) != key {
					return fmt.Errorf("o diretório S3 %q contém objetos", address)
				}
			}
			if aws.ToBool(page.IsTruncated) {
				return fmt.Errorf("não foi possível confirmar que o diretório S3 %q está vazio", address)
			}
		}
		response, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(key),
		}, func(o *s3.Options) {
			// A repeated DELETE could affect a new object at the same key.
			o.Retryer = aws.NopRetryer{}
		})
		if err != nil {
			return s3OperationError("remover objeto S3", err)
		}
		if aws.ToBool(response.DeleteMarker) {
			_, err = fmt.Fprintf(out, "Marcador de exclusão criado para %q.\n", address)
		} else {
			_, err = fmt.Fprintf(out, "Pedido de remoção concluído para %q.\n", address)
		}
		return err
	case "s3 ls":
		pager := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket), Prefix: aws.String(key), EncodingType: "url",
		})
		firstPage := true
		for pager.HasMorePages() {
			page, err := pager.NextPage(ctx)
			if err != nil {
				return s3OperationError("listar objetos S3", err)
			}
			if firstPage {
				if _, err := fmt.Fprintf(out, "%-20s  %s\n", "TAMANHO (BYTES)", "CHAVE"); err != nil {
					return err
				}
				firstPage = false
			}
			for _, object := range page.Contents {
				name := aws.ToString(object.Key)
				if page.EncodingType == "url" {
					name, err = url.PathUnescape(name)
					if err != nil {
						return fmt.Errorf("descodificar chave S3: %w", err)
					}
				}
				if _, err := fmt.Fprintf(out, "%-20d  %s\n", aws.ToInt64(object.Size), name); err != nil {
					return err
				}
			}
		}
		return nil
	case "s3 upload":
		input, size, err := openRegularFile(args[0])
		if err != nil {
			return err
		}
		defer input.Close()
		if !force {
			_, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
			switch {
			case err == nil:
				return fmt.Errorf("o objeto %q já existe. Use --force para o substituir", address)
			case s3HTTPStatus(err) != http.StatusNotFound:
				return s3OperationError("verificar destino S3 antes do upload", err)
			}
		}
		_, err = client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(key), Body: input, ContentLength: aws.Int64(size),
		}, func(o *s3.Options) {
			if !force {
				// A repeated write after an ambiguous failure would skip the existence check.
				o.Retryer = aws.NopRetryer{}
			}
		})
		if err != nil {
			return s3OperationError("enviar objeto S3", err)
		}
		_, err = fmt.Fprintf(out, "Upload S3 concluído (%d bytes).\n", size)
		return err
	default:
		response, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		if err != nil {
			return s3OperationError("descarregar objeto S3", err)
		}
		defer response.Body.Close()
		size, err := publishDownload(args[1], path.Base(strings.TrimSuffix(key, "/")), force, response.ContentLength, func(to io.Writer) (int64, error) {
			return io.Copy(to, response.Body)
		})
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Download S3 concluído (%d bytes).\n", size)
		return err
	}
}

func confirmS3Removal(in io.Reader, out io.Writer, address, endpoint string) (bool, error) {
	if _, err := fmt.Fprintf(out, "Remover %q em %s? [s/N]: ", address, endpoint); err != nil {
		return false, err
	}
	return readConfirmation(in)
}

func readConfirmation(in io.Reader) (bool, error) {
	answer, err := bufio.NewReader(in).ReadString('\n')
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "s" || answer == "sim", nil
}

func listS3Buckets(ctx context.Context, client *s3.Client, out io.Writer) error {
	pager := s3.NewListBucketsPaginator(client, &s3.ListBucketsInput{}, func(options *s3.ListBucketsPaginatorOptions) {
		options.StopOnDuplicateToken = true
	})
	firstPage := true
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("listar buckets pelo protocolo S3: %w", err)
		}
		if firstPage {
			if _, err := fmt.Fprintln(out, "BUCKET"); err != nil {
				return err
			}
			firstPage = false
		}
		for _, bucket := range page.Buckets {
			if _, err := fmt.Fprintln(out, aws.ToString(bucket.Name)); err != nil {
				return err
			}
		}
	}
	return nil
}
