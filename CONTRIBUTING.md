# Como contribuir com a Qumulo CLI

Abra PRs de funcionalidades, correções e documentação a partir de um fork,
com a branch **`dev`** de `alexeiev/qumulo-cli` como base. Os mantenedores
promovem `dev` para `main` em PRs próprios. Alterações na interface da CLI ou
no formato da configuração podem ser discutidas primeiro numa [issue](https://github.com/alexeiev/qumulo-cli/issues).

## Prepare a branch

Use a versão do Go indicada em [`go.mod`](go.mod). Faça um fork e substitua
`SEU_USUARIO` nos comandos.

```sh
git clone https://github.com/SEU_USUARIO/qumulo-cli.git
cd qumulo-cli
git remote add upstream https://github.com/alexeiev/qumulo-cli.git
git fetch upstream
git switch --no-track -c feat/minha-funcionalidade upstream/dev
```

- Use `feat/descricao`, `fix/descricao` ou `docs/descricao` para a branch.
- Use títulos como `feat(cli): Adiciona opção de saída`, `fix(s3): Corrige download` ou `docs(readme): Revê instalação`.
- Use `gofmt` nos ficheiros Go alterados. Atualize os testes, exemplos e a ajuda quando o comportamento mudar.

## Valide e abra o PR

```sh
go test -race -count=1 ./...
go vet ./...
mkdir -p bin
go build -o bin/qumulo-cli .
./bin/qumulo-cli --help
./bin/qumulo-cli --version
git diff --check upstream/dev
git push -u origin feat/minha-funcionalidade
```

No GitHub, escolha `alexeiev/qumulo-cli:dev` como base e a branch do seu fork
como origem. Descreva o problema, o comportamento esperado e os testes
executados. Para atualizar o PR após mudanças na base, execute
`git fetch upstream`, integre `upstream/dev` com `git merge upstream/dev`,
repita os testes e envie a branch.

A CI testa o resultado do merge com a base, analisa o diff e o código Go,
verifica vulnerabilidades alcançáveis, testa o instalador em Linux e macOS
e valida a imagem em Linux. A primeira execução de um fork pode precisar de
aprovação de um mantenedor.

Quando a execução de **CI e release** termina com falha, a automação fecha
o PR para `dev` e comenta com o link da execução. Veja a falha, corrija-a
na branch do seu fork e abra um novo PR. Os mantenedores revêm os PRs que
passam nos checks.

## Ativar o fluxo

Depois de integrar a configuração inicial, crie ou avance `dev` a partir de `main`. Abra um
PR de teste de um fork para confirmar os checks antes de configurar as
proteções da branch. Use sempre commits integrados em `main` para tags de
release. Depois de uma correção direta em `main`, integre-a também em `dev`.
