# Publicar a imagem no Docker Hub

Crie o repositório de imagens no Docker Hub. Em **Settings → Secrets and variables
→ Actions** no GitHub, configure:

- A variável `DOCKERHUB_REPOSITORY` com o nome no formato `namespace/qumulo-cli`.
- O secret `DOCKERHUB_USERNAME` com a conta com acesso ao repositório de imagens.
- O secret `DOCKERHUB_TOKEN` com um token pessoal do Docker Hub com escopo
  **Read, Write, Delete**, exigido pela [ação que atualiza a descrição](https://github.com/peter-evans/dockerhub-description).
  Para repositórios de uma organização, a conta precisa de permissão de
  administração nesse repositório para atualizar a descrição.

Após a publicação de cada GitHub Release, o CI descarrega os assets da mesma tag,
verifica os checksums, publica a imagem com essa tag e sincroniza o guia
`container/README.md` com a página do Docker Hub. Se apenas a publicação no Docker Hub
falhar, repita o job que falhou usando **Re-run failed jobs**.


## Editar a página pelo painel do Docker Hub

Entre no Docker Hub e abra **My Hub → Repositories → repositório → General**.
Em **Repository overview**, clique em **Add overview** ou **Edit**, escreva ou
cole o Markdown no separador **Write**, confira em **Preview** e clique em
**Update**. Para a descrição curta, clique no ícone de lápis junto ao campo de
descrição e grave com **Update**. O Overview é partilhado por todas as tags e
aparece na vista pública quando o repositório tem pelo menos uma imagem.
[Guia do Docker Hub](https://docs.docker.com/docker-hub/repos/manage/information/)

Para manter a documentação do Qumulo CLI entre releases, edite
`container/README.md` no GitHub. A publicação seguinte substitui o Overview
com o conteúdo desse ficheiro.

## Testar o build localmente

Na raiz do repositório, com o diretório `dist` ainda por criar, execute:

```sh
bash scripts/build-release.sh v9.8.7 dist
docker buildx build --file container/Dockerfile --load \
  --build-arg RELEASE_TAG=v9.8.7 --tag qumulo-cli:v9.8.7 .
docker run --rm qumulo-cli:v9.8.7 --version
```
