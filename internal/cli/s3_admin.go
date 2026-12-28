package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/spf13/pflag"
	"golang.org/x/term"

	"qumulo-cli/internal/qumulo"
)

type s3AdminOptions struct {
	user, bucket, inherit, permissions             string
	name, group, root                              string
	apply, createPath, createPolicy, exclusiveEdit bool
}

func (opts *s3AdminOptions) registerFlags(command string, flags *pflag.FlagSet) string {
	switch command {
	case "admin user create":
		flags.StringVar(&opts.name, "name", "", "Nome da nova conta local")
		flags.StringVar(&opts.group, "group", "Users", "Nome ou ID do grupo local principal")
		return command + " --name NOME [--group GRUPO]"
	case "admin bucket create":
		flags.StringVar(&opts.name, "name", "", "Nome do novo bucket S3")
		flags.StringVar(&opts.root, "path", "", "Caminho absoluto do diretório no cluster")
		flags.BoolVar(&opts.createPath, "create-path", false, "Criar o diretório se ainda não existir")
		return command + " --name NOME --path DIRETÓRIO [--create-path]"
	}
	flags.StringVar(&opts.user, "user", "", "Identidade do utilizador, por exemplo local:ana ou auth_id:1234")
	usage := command + " --user IDENTIDADE"
	if command == "admin access-key create" {
		return usage
	}
	flags.StringVar(&opts.bucket, "bucket", "", "Nome do bucket S3 registado")
	flags.StringVar(&opts.permissions, "permissions", "", "Letras combináveis: r lista e lê objetos, w envia objetos (incluindo multipart), d remove objetos")
	usage += " --bucket NOME --permissions r|w|d|rw|rd|wd|rwd"
	if command == "admin bucket-access grant" {
		flags.BoolVar(&opts.exclusiveEdit, "exclusive-policy-edit", false, "Autorizar PUT sem ETag quando nenhum outro operador ou processo puder editar esta política")
		flags.BoolVar(&opts.createPolicy, "create-policy", false, "Criar a política inicial sem abrir o prompt se o bucket ainda não tiver uma. Os outros utilizadores perdem o acesso S3 implícito")
		usage += " [--create-policy] [--exclusive-policy-edit]"
	}
	if command == "admin bucket-access acl" {
		flags.BoolVar(&opts.apply, "apply", false, "Aplicar a ACE mostrada no diagnóstico")
		flags.StringVar(&opts.inherit, "inherit", "none", "none aplica só à raiz. descendants aplica recursivamente e configura a herança")
		usage += " [--inherit none|descendants] [--apply]"
	}
	return usage
}

func (opts s3AdminOptions) validate(command string, flags *pflag.FlagSet) error {
	switch command {
	case "admin user create":
		if strings.TrimSpace(opts.name) == "" || strings.TrimSpace(opts.name) != opts.name || strings.ContainsAny(opts.name, ":/\\\x00\r\n") {
			return errors.New("indique o nome simples da conta local em --name")
		}
		if strings.TrimSpace(opts.group) == "" {
			return errors.New("indique o nome ou ID do grupo local em --group")
		}
		return nil
	case "admin bucket create":
		if !s3BucketName.MatchString(opts.name) || strings.Contains(opts.name, "..") {
			return errors.New("indique um nome válido de bucket S3 em --name")
		}
		if !path.IsAbs(opts.root) || path.Clean(opts.root) == "/" || strings.ContainsAny(opts.root, "\x00\r\n") {
			return errors.New("indique um diretório absoluto do cluster em --path")
		}
		return nil
	case "admin access-key create", "admin bucket-access grant", "admin bucket-access acl":
	default:
		return nil
	}
	if strings.TrimSpace(opts.user) == "" {
		return errors.New("indique --user")
	}
	if command == "admin access-key create" {
		return nil
	}
	if !qumulo.ValidName(opts.bucket) || strings.TrimSpace(opts.bucket) != opts.bucket {
		return errors.New("indique um nome de bucket válido em --bucket")
	}
	if _, err := qumulo.ParseBucketPermissions(opts.permissions); err != nil {
		return err
	}
	if command == "admin bucket-access acl" {
		if opts.apply && !flags.Changed("inherit") {
			return errors.New("indique --inherit none ou --inherit descendants")
		}
		if opts.inherit != "none" && opts.inherit != "descendants" {
			return errors.New("--inherit deve ser none ou descendants")
		}
	}
	return nil
}

func (opts s3AdminOptions) run(ctx context.Context, command string, client *qumulo.Client, in *os.File, out, errOut io.Writer) error {
	switch command {
	case "admin user create":
		if err := client.CreateLocalUser(ctx, opts.name, opts.group); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "Utilizador local:%s criado.\n", opts.name)
		return err
	case "admin bucket create":
		root := path.Clean(opts.root)
		if err := client.CreatePrivateBucket(ctx, opts.name, root, opts.createPath); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "Bucket privado %q criado em %q.\n", opts.name, root)
		return err
	case "admin access-key create":
		key, err := client.CreateAccessKey(ctx, opts.user)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(out).Encode(key); err != nil {
			return errors.New("o Core criou a chave S3, mas a entrega do segredo falhou. Consulte as chaves do utilizador antes de repetir")
		}
		return nil
	case "admin bucket-access grant":
		changed, err := client.GrantBucketAccess(ctx, opts.bucket, opts.user, opts.permissions, opts.exclusiveEdit)
		if errors.Is(err, qumulo.ErrNoBucketPolicy) {
			return opts.createBucketPolicy(ctx, client, in, out, errOut)
		}
		if err != nil {
			return err
		}
		if !changed {
			_, err = fmt.Fprintln(out, "A política ou o RBAC já permite as operações pedidas. A ACL do sistema de ficheiros também se aplica.")
			return err
		}
		_, err = fmt.Fprintf(out, "Política do bucket %q atualizada para %s (%s). A ACL do sistema de ficheiros também se aplica.\n",
			opts.bucket, opts.user, opts.permissions)
		return err
	default:
		return opts.bucketACL(ctx, client, out)
	}
}

func (opts s3AdminOptions) createBucketPolicy(ctx context.Context, client *qumulo.Client, in *os.File, out, errOut io.Writer) error {
	if !opts.createPolicy {
		if in == nil || !term.IsTerminal(int(in.Fd())) {
			return fmt.Errorf("%w. Criar a primeira retira o acesso S3 implícito dos outros utilizadores. Para confirmar sem terminal, acrescente --create-policy", qumulo.ErrNoBucketPolicy)
		}
		confirmed, err := confirmBucketPolicy(in, errOut, opts.bucket, opts.user, opts.permissions)
		if err != nil {
			return err
		}
		if !confirmed {
			_, err := fmt.Fprintln(errOut, "Operação cancelada. A política do bucket não foi alterada.")
			return err
		}
	}
	if err := client.CreateBucketPolicy(ctx, opts.bucket, opts.user, opts.permissions); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "Política inicial do bucket %q criada para %s (%s). Execute grant para cada um dos outros utilizadores do bucket. A ACL do sistema de ficheiros também se aplica.\n",
		opts.bucket, opts.user, opts.permissions)
	return err
}

func confirmBucketPolicy(in io.Reader, out io.Writer, bucket, user, permissions string) (bool, error) {
	if _, err := fmt.Fprintf(out, `O bucket %q ainda não tem uma política própria. Neste estado, qualquer utilizador
S3 autenticado tem acesso, limitado apenas pelas ACLs.
A política inicial dará acesso só a %s (%s). Os outros utilizadores perdem o
acesso S3 até receberem o seu próprio grant, salvo o que o RBAC autorizar.
Criar a política inicial? [s/N]: `, bucket, user, permissions); err != nil {
		return false, err
	}
	return readConfirmation(in)
}

func (opts s3AdminOptions) bucketACL(ctx context.Context, client *qumulo.Client, out io.Writer) error {
	plan, err := client.PlanBucketACL(ctx, opts.bucket, opts.user, opts.permissions, opts.inherit)
	if err != nil {
		return err
	}
	missing := strings.Join(plan.Missing, ", ")
	if missing == "" {
		missing = "nenhum dos direitos pedidos"
	}
	scope := "apenas este diretório"
	if opts.inherit == "descendants" {
		scope = "raiz, ficheiros e subdiretórios existentes, com herança para novos ficheiros e subdiretórios"
	}
	if _, err := fmt.Fprintf(out, "Diretório do bucket %q: %q\nDireitos em falta na raiz: %s\nAlcance da ACE: %s.\n", opts.bucket, plan.Path, missing, scope); err != nil {
		return err
	}
	if len(plan.Missing) > 0 || opts.inherit == "descendants" {
		inheritance := "nenhuma"
		if len(plan.ACE.Flags) > 0 {
			inheritance = strings.Join(plan.ACE.Flags, ", ")
		}
		if _, err := fmt.Fprintf(out, "\nACE proposta\n  Identidade: %s (auth_id:%s)\n  Tipo: %s\n  Direitos: %s\n  Herança: %s\n",
			opts.user, plan.ACE.Trustee.AuthID, plan.ACE.Type, strings.Join(plan.ACE.Rights, ", "), inheritance); err != nil {
			return err
		}
	}
	if !opts.apply {
		_, err := fmt.Fprintln(out, "\nDiagnóstico concluído. Acrescente --apply para aplicar as permissões.")
		return err
	}
	result, err := client.ApplyBucketACL(ctx, plan)
	if err != nil {
		return fmt.Errorf("aplicação interrompida após atualizar %d ACL(s): %w", result.Updated, err)
	}
	if opts.inherit == "descendants" {
		_, err = fmt.Fprintf(out, "ACLs atualizadas: %d. Sem alterações: %d. Entradas ignoradas: %d.\n",
			result.Updated, result.Unchanged, result.Skipped)
		return err
	}
	if result.Updated > 0 {
		_, err = fmt.Fprintln(out, "ACE aplicada. Volte a consultar o diagnóstico e verifique o acesso aos objetos por S3.")
		return err
	}
	_, err = fmt.Fprintln(out, "A ACL já contém a ACE pedida ou concede os direitos na raiz.")
	return err
}
