# BOSSMCP — Plano de implementação

> **Documento histórico.** Plano original, escrito quando o BOSSMCP vivia
> dentro do repositório do site (goboss). Desde então: o BOSSMCP não lê
> Redis nem usa código do site — tudo vem da API pública `/api/v1` do
> site, cujo contrato é [OptionsBoss/boss-api](https://github.com/OptionsBoss/boss-api);
> caminhos como `internal/store`, `cmd/ingest` e `make bossmcp` referem-se
> ao repositório do site. As decisões de segurança (consentimento,
> credenciais, auditoria) continuam valendo; o `CLAUDE.md` é a referência atual.

Este documento é o plano de implementação do **BOSSMCP**: um sistema desktop
adjacente ao site [trumae.tech](https://trumae.tech/) que serve como
**gatekeeper de MCP** entre uma IA (Claude Desktop ou compatível) e
corretoras de opções (Deribit, OKX, Bybit).

O plano está escrito pra ser seguido por um agente de coding (Claude Code,
opencode, ou similar) ou por um humano voltando à tarefa após uma pausa.
Cada fase tem **gates de verificação** que precisam passar antes de
avançar. Onde uma decisão está em aberto, está marcada como
**[OPEN]** e listada em §10 — não inventar nem comprometer.

Antes de começar, ler integralmente:
- `README.md` — apenas a seção "Adding a new exchange" pra contexto de
  como as corretoras estão integradas.

## 0. Decisões da Fase 0 (2026-10-06) — prevalecem sobre o resto deste documento

- **Módulo separado.** BOSSMCP vive em `bossmcp/` com `go.mod` próprio
  (`github.com/trumae/goboss/bossmcp`, `replace github.com/trumae/goboss
  => ../`). Tudo que §4 lista como `internal/mcp`, `internal/notify`,
  `internal/secrets`, `internal/sys`, `internal/venue` e `cmd/bossmcp`
  fica em `bossmcp/internal/...` e `bossmcp/cmd/bossmcp`. O `go build
  ./...` da raiz nunca puxa keyring/D-Bus/código com credenciais; as
  regras do `CLAUDE.md` ("no trading endpoint", "zero secrets") seguem
  intactas para `cmd/boss`/`cmd/ingest`. Gates rodam nos dois módulos.
- **Transporte:** Claude Desktop executa `bossmcp bridge` (stdio). O
  bridge lê o pairing file e fala com o daemon do systray por socket
  local com challenge-response. O segredo nunca entra na config do
  cliente MCP.
- **Q1 = (a):** systray Linux via StatusNotifierItem próprio sobre
  `godbus/dbus/v5`, pure-Go.
- **Q2:** SDK oficial `modelcontextprotocol/go-sdk` (v1.x).
- **Q3/Q4/Q5:** defaults propostos em §10.
- **§2.9 esclarecido:** dados de mercado (preview) só via Pool;
  ordens/posições/saldos vão direto à API autenticada da corretora.
- **Testnet:** conta testnet não tem preview de preço (Redis só tem
  mainnet) — a notificação mostra só os parâmetros da ordem.
- **Plataformas:** v0.1 é só Linux; código com build tags para
  macOS/Windows depois.
- `cmd/spike-glaze` (citado na Fase 4) não existe; o gate equivalente é
  `CGO_ENABLED=0 go build ./...` nos dois módulos + checagem de que
  nenhum `.go` tem `import "C"`.
- O fallback de aprovação via browser exige token aleatório por consent
  na URL (anti-CSRF em localhost).

### Desvios de §5 decididos na Fase 2

- **Socket:** `$XDG_RUNTIME_DIR/bossmcp/mcp.sock` (dir 0700). Até o
  pairing da Fase 5, a permissão do diretório é o controle de acesso.
  Nenhuma porta TCP. Flag `-socket` em daemon e bridge; `-lang` define o
  idioma default das respostas.
- **`trumae_list_articles`** não tem `reviewed_only`: artigo não revisado
  não existe para o BOSSMCP (invariante do `CLAUDE.md`), em nenhum tool,
  busca ou resource.
- **`trumae_get_strategy`** devolve os campos reais do catálogo
  (`classification`, `description`, `setup`, `legs`, `context`,
  `risk_profile`, `pros`, `cons`, `time_effect`, `volatility_effect`,
  `related`) em vez de `payoff_shape`/`greeks` — que não existem como
  dado estático; payoff/Greeks ao vivo são outra fase.
- **`trumae_list_strategies`** devolve `classification` (as 6 dimensões
  do site) em vez de um `category` único.
- **`trumae_get_concept`** aceita chave de concept (`implied-volatility`)
  ou de artigo (`options/implied-volatility`).
- **`trumae_search`** cobre estratégias (o mesmo matcher do `/search`,
  agora `strategy.Search`), artigos e glossário.
- **Resources:** além de §5.4, `trumae://articles/{group}/{slug}` — é para
  onde os links internos dos artigos são reescritos. URIs do glossário
  usam a chave de concept (`trumae://glossary/implied-volatility`).
- **Refatoração na raiz (sem mudança de comportamento):**
  `foldSearchText`/`searchStrategies` viraram `strategy.FoldText`/
  `strategy.Search`; `glossaryConcepts` virou `learn.GlossaryConcepts`;
  nova chave i18n `strategy.legs`.

### Decisões da Fase 3

- **Nenhum endpoint HTTP, nem para a UI.** O wizard de contas (§6 Fase
  3: "o form POSTa pro endpoint local") fala com Go só pelo bridge JS do
  glaze (`Bind`), numa WebView `Ephemeral` com CSP `default-src 'none'`.
  O fallback de consent (D12: "deep link ao browser") virou uma **janela
  do próprio BOSSMCP** com Aprovar/Rejeitar — um link de browser exigiria
  um endpoint local que muda estado. Resultado: §13 vale à risca, o único
  canal é o socket MCP.
- **Consent fail-closed:** rejeitar, dispensar a notificação, timeout
  (D8, `-consent-timeout`, 30s) ou não haver como perguntar (sem servidor
  de notificação com botões e sem display) → nada muda; códigos
  `consent_denied` / `consent_timeout` / `consent_unavailable`. A
  notificação é `critical` e é retirada da tela no timeout. A janela de
  consent não rouba foco e só habilita "Aprovar" após 1s (Enter/clique
  acidental).
- **Credencial:** `{api_key, secret, passphrase?}` — passphrase
  obrigatória na OKX. Um item por conta no keychain (`service=bossmcp`,
  `username=<venue>/<conta>`). Nenhum tool MCP recebe credencial
  (`TestNoToolTakesACredential`), o que torna seguro logar os params.
- **Primeira conta de cada venue vira a padrão** (ação humana no wizard,
  sem consent). Remover a padrão deixa a venue sem padrão — nada é
  promovido sozinho.
- **Audit log adiantado da Fase 4:** toda tool (inclusive read-only,
  `decision: "n/a"`) já é registrada em `<config-dir>/audit.log` (0600).
- **`account_set_default` com nome inexistente** responde `not_found`
  sem perguntar ao usuário — permite à IA sondar nomes de conta (não
  credenciais); aceito.
- Textos de UI/notificação em português fixo por ora; i18n na Fase 5.
- **Gate manual pendente (usuário):** adicionar uma conta Deribit testnet
  real pelo wizard (tray → "Contas…") e aprovar um `account_set_default`
  clicando na notificação.

### Decisões da Fase 4

- **Só Deribit** nesta fase (`internal/venue/deribit.go`); OKX/Bybit
  respondem `venue_unsupported` até ganharem adapter + smoke ao vivo.
- **Ordens só em contas testnet** (`mainnet_disabled`); leitura
  (posições/saldos/ordens) funciona em mainnet. `-allow-mainnet-orders`
  libera depois da validação ao vivo.
- **Só limit.** `order_type` diferente de `limit` → `invalid_argument`.
- **Unidades nativas da venue**: na Deribit, `amount` em moeda (0.1 BTC) e
  `price` em moeda por moeda (0.0125 BTC) — nunca USD (`advanced=usd`
  nunca é enviado). `post_only` é sempre enviado explícito (o default da
  Deribit é `true`).
- **Preview** (`venue.BuildPreview`): converte o book do Pool de volta à
  unidade da ordem com o mesmo multiplicador do ingest (`underlying_price`),
  marca se o limite cruza o book, prêmio/taxa/total em USD, distância do
  mid e cotação velha (>2min). Conferido ao vivo contra o ticker público da
  Deribit em 3 instrumentos (bid/ask/underlying idênticos; prêmio e taxa
  iguais ao cálculo à mão). Em testnet não há comparação de mercado
  (decisão da Fase 0) — o prompt mostra só os parâmetros.
- **Consent:** ordem nova/alterada tem botão "Detalhes" (preview completo
  na janela de consent, mesmo prazo); cancelamento não (Q3). A ordem
  enviada leva `label = bossmcp-<consent_id>`, ligando-a à linha do audit.
- Erros: `no_account`, `mainnet_disabled`, `venue_unsupported`,
  `venue_error` (código e mensagem da venue repassados).
- Daemon lê o Redis do ingest (`-redis-addr`, `-exchanges`,
  `-currencies`) só via `store.Reader`; sem Redis, sobe assim mesmo e o
  preview diz que não há dados.
- **Gate manual pendente:** chave testnet Deribit real → leituras ao vivo
  + uma ordem limit fora do mercado aprovada na notificação, depois
  cancelada.

### Decisão de 2026-10-06: tudo vem do trumae.tech (substitui §2.9)

- O BOSSMCP **não usa Redis** nem conteúdo compilado: estratégias,
  artigos, glossário, busca e a cotação do preview vêm da API JSON
  só-leitura `/api/v1` do site (`-site-url`, padrão
  `https://trumae.tech`). O `cmd/boss` ganhou essa API
  (`internal/api` = contrato, `internal/content` = renderização,
  `internal/api/apiserver` = handler). O ingest continua sendo o único
  writer do Redis, agora lido só pelo `cmd/boss`.
- A cotação é pedida só na hora do consent e só com corretora +
  instrumento — nunca lado, tamanho ou conta. Ordem testnet nem consulta
  o site.
- Conteúdo é cacheado 5 min no cliente (igual ao `Cache-Control` da API);
  cotação nunca.
- Site fora do ar → `site_unavailable`; o site atual (deploy anterior à
  API) responde isso até o `cmd/boss` novo ser publicado.
- Validado ao vivo num ambiente isolado (Redis 6391 + ingest + `boss`
  novo): preview via API idêntico ao ticker público da Deribit em 3
  instrumentos; tools de conteúdo e resources via bridge.
- Leituras da Fase 4 validadas na conta testnet do usuário (saldos,
  posições e ordens reais).
- **Gate da Fase 4 fechado (2026-10-06):** na Deribit testnet, ordem
  limit post-only `BTC-9OCT26-85500-C` 0.1 @ 0.002 aprovada na
  notificação → `open`, listada, cancelamento aprovado → `cancelled`,
  nada executado; label `bossmcp-<consent_id>` igual ao do audit.log. Um
  teste anterior sem resposta terminou em `consent_timeout` sem enviar
  nada.

### Decisões da Fase 5

- **Sem arquivo de pairing (substitui §7 e o item 1 da Fase 5):** o
  daemon confere via `SO_PEERCRED` que cada conexão no socket é do mesmo
  usuário, além do diretório 0700. Um pairing 0600 seria legível pelos
  mesmos processos que já alcançam o socket — não acrescentaria nada.
- **Sem "aprovar tudo" (substitui D3):** pedidos simultâneos entram em
  fila, um prompt na tela por vez; o prazo de cada um conta a partir de
  quando aparece; quem desiste na fila recebe `consent_timeout`. D2 (uma
  aprovação por ação) mantido.
- **Pausar IA (D7/Q5):** caixa na bandeja, 1 h por padrão
  (`pause_minutes`), rótulo mostra até quando; toda tool e todo resource
  responde `paused` na hora, sem fila; fica no audit.
- **Auto-start (D9):** `~/.config/autostart/bossmcp.desktop`, ligado no
  primeiro uso, caixa "Iniciar com o sistema" na bandeja, reescrito a cada
  início (segue o binário se ele mudar de lugar). Binário em diretório
  temporário (`go run`) nunca é registrado.
- **Onboarding:** só a primeira execução abre "Contas…" sozinha.
- **Histórico:** janela "Histórico…" lê o `audit.log` (filtros por data,
  venue, decisão; 500 mais recentes). Continua inacessível à IA (Q4).
- **i18n da UI:** catálogo próprio `bossmcp/internal/text` (en/es/pt);
  idioma = `-lang` > `prefs.json` > `en`. Mensagens para a IA seguem em
  inglês.
- **prefs.json:** `lang`, `autostart`, `consent_timeout_seconds`,
  `pause_minutes`; flag explícita vence.
- **CI/release:** `.github/workflows/bossmcp.yml` roda os gates no módulo
  `bossmcp/` (inclusive checagem de cgo e de que o binário não linka
  tabelas/Pool/Redis) e, numa tag `bossmcp-vX.Y.Z`, publica binários
  Linux amd64/arm64 + SHA256SUMS. `go.yml` (raiz) passou a usar a versão
  do `go.mod` (estava em Go 1.20 e não compilava mais) e roda os gates
  completos.
- **Pendente do usuário:** criar a tag de release e publicar o
  `cmd/boss` com `/api/v1` no trumae.tech.

### Descoberta de capacidades pelo agente (2026-10-06)

O que o agente recebe ao conectar foi ampliado (A–E):

- **A. Schemas com `enum` e limites** (venue, side, order_type,
  time_in_force, lang, status; amount/price > 0; strikes_around 1–60), e
  o tool **`bossmcp_status`** (corretoras negociáveis, conta padrão e
  rede, redes permitidas para ordens, timeout do consent, site
  alcançável). Chamadas que violam o schema são recusadas pelo SDK antes
  de chegar ao BOSSMCP e **não entram no audit** (não fizeram nada) — a
  mensagem é "validating arguments: ...".
- **B. Instruções** reescritas (~2,8k caracteres): fluxo recomendado,
  regras de conduta antes de qualquer mudança (confirmar na conversa,
  unidades, uma perna por vez, parar se uma perna for recusada, não
  repetir recusas) e a tabela de todos os códigos de erro (um teste
  garante que nenhum código fica de fora).
- **C. Tools de mercado** `market_list_markets`, `market_list_expiries`,
  `market_get_chain` (corta em volta do forward), `market_get_quote` —
  preços na unidade da ordem e em USD, idade da cotação, aviso de que são
  dados de MAINNET. O site ganhou `/api/v1/markets`, `/expiries`,
  `/chain`. Conferido ao vivo: cotação idêntica ao ticker público da
  Deribit.
- **D. Prompts MCP** `explain_strategy`, `review_account`,
  `plan_strategy_orders` (este com as regras: plano com preços, esperar o
  "ok" na conversa, uma ordem por perna, parar se uma for recusada).
- **E. Recursos concretos**: estratégias e artigos listados por nome,
  publicados a partir do site depois que o daemon sobe (re-tenta a cada
  minuto se o site estiver fora; clientes recebem `list_changed`).

### Links para o site e paper trading no MCP (2026-10-06)

- **Links (i):** toda resposta de conteúdo, mercado e paper traz `url`
  da página do site no idioma pedido; `trumae_page_url` monta qualquer
  outra já configurada (página de estratégia com corretora, vencimento,
  strike e largura; scanner com filtros; dashboard; artigo; busca).
  Segue as convenções do site: idioma no caminho, vencimento em segundos
  Unix (resolvido a partir da data via `/api/v1/expiries`), e recusa
  link para página inexistente. As instruções mandam oferecer o link
  quando um gráfico ou tabela ajudar.
- **Paper trading (ii):** `/api/v1/paper/analyze` e `/paper/adjust` no
  site (handlers em `internal/web`, reusando o motor do `/paper`) e os
  tools `paper_analyze` / `paper_suggest_adjustments`: análise (P&L,
  gregas, margem, máx. lucro/perda, breakevens, prob. de lucro), sinais
  (perna testada, margem > 70%, gamma perto do vencimento, > 50% do lucro
  capturado; mensagem localizada) e alternativas precificadas (ajustes ou
  rolagens; as eficientes primeiro). Aceitam pernas hipotéticas, uma
  posição real (pernas com preço de fill) ou a posição devolvida antes.
  O `url` é o link de compartilhamento do próprio paper trading
  (`/paper#share=`), que importa a posição no navegador do usuário.
  Simulação: nada é negociado. Os prompts `review_account` e
  `plan_strategy_orders` passaram a usá-los.

### Scanner no MCP (2026-10-07)

- `/api/v1/scan` (handler em `internal/web/api_scan.go`): os mesmos
  filtros e padrões da página `/scanner` (`parseScannerOptions`) e o mesmo
  cálculo compartilhado em cache (~30 s, recalculado em segundo plano) —
  uma chamada nunca dispara um scan próprio. Cada candidata traz as pernas
  por instrumento (reconstruídas com o mesmo `pool.BuildLiveStructure`),
  métricas após custos e o caminho da página da estratégia que a
  reproduz.
- Tool `market_scan` (filtros com `enum`; até 20 candidatas; `url` de
  cada uma e `scanner_url` com os filtros; idade do ranking) e prompt
  `find_opportunities` (scan → tabela com links → diferenças → simulação
  no paper se o usuário escolher; nunca envia ordem).

### Disclaimer em toda resposta (2026-10-07)

- Toda resposta do agente que use dados do BOSSMCP termina com um aviso:
  ferramenta educacional, não é recomendação de investimento, as
  decisões são do usuário e o BOSS não se responsabiliza por perdas ou
  decisões erradas, com link para a página `/disclaimer` do site no
  idioma do usuário. Texto em `bossmcp/internal/text` (`disclaimer`,
  en/es/pt).
- Garantido em camadas: regra obrigatória no fim das instruções (com o
  texto exato); todo resultado de tool bem-sucedido traz o aviso como
  último texto (erros não); todo documento de recurso termina com ele;
  os quatro prompts pedem para terminar com ele.
- De quebra: os recursos publicados a partir do site passaram a usar o
  mesmo leitor dos templates e agora respeitam a pausa (antes não
  respeitavam).

## 1. Produto em uma frase

Daemon desktop que vive no systray, fala MCP com a IA, expõe o conteúdo
do trumae.tech como resources read-only, e **toda ação que escreve**
(ordens, cancelamentos, troca de conta) passa por notificação nativa do
SO + aprovação humana explícita antes de chegar na corretora. Credenciais
nunca saem da máquina.

## 2. Invariantes não negociáveis

Estas regras vêm de `CLAUDE.md` e não podem ser quebradas sem o usuário
explícito. Em caso de conflito entre este plano e `CLAUDE.md`,
**`CLAUDE.md` vence**.

1. **`cmd/ingest` é o único writer de Redis; `cmd/boss` é o único reader.**
   O BOSSMCP (novo `cmd/bossmcp`) é **read-only** sobre Redis —
   reusa `internal/store.Reader` (em `internal/store/reader.go`) e
   jamais escreve. Isso é enforçado em compile time pelas duas
   interfaces disjuntas `store.Writer` / `store.Reader`.

2. **`cmd/boss` continua bindando em `127.0.0.1`** (o header comment
   do `cmd/boss/main.go` afirma isso; há uma inconsistência conhecida
   na flag `-addr` que está documentada em `CLAUDE.md` e **não deve
   ser corrigida silenciosamente**). O BOSSMCP herda a mesma regra:
   bind local only, sem auth externa, sem mutação exposta.

3. **Estratégias são dados, não código.** Todo o conteúdo vive em
   `internal/strategy/data_*.go` (~58 estratégias × 3 idiomas).
   Adicionar uma estratégia = adicionar entrada na tabela
   `[]StrategyInfo` com `WidthAdjustable`/`RatioAdjustable` nos legs.
   Nunca criar tipo Go, handler, ou branch por estratégia.

4. **Payoff/breakeven/Greeks = uma fórmula em `internal/domain`**
   parametrizada por `Position`/`Ratio`/`Right`. Sem caso especial
   por shape (iron condor, butterfly). A função
   `pool.effectiveOffset` (`internal/pool/`) interpreta os offsets
   `WidthAdjustable`/`RatioAdjustable` — não duplicar essa lógica.

5. **`cmd/boss` é pure-Go** — `CGO_ENABLED=0 go build ./cmd/boss`
   funciona, zero `import "C"` no repo. **BOSSMCP mantém isso.**
   Toda a stack de UI/systray/notification/keychain deve ser
   pure-Go, com a única exceção já mapeada do systray em Linux
   (ver §6.4 e §10 Q1).

6. **Cookie-consent gate** (`internal/web/consent.go`,
   `hasCookieConsent(r)`). Se um dia o BOSSMCP setar cookies, gateá-los.
   Hoje BOSSMCP não seta cookies próprios, mas ao reusar `internal/web`
   pra UI local, **não** introduzir persistência via cookie sem consent.

7. **Language no path, não query param** (`internal/web/lang.go`,
   `pathLangPrefix`/`langPath`/`switcherHref`). Reuso integral via
   `langPath()` em todos os hrefs internos. Em novos tools MCP que
   aceitam `lang`, **não** validar `?lang=`, só path/header.

8. **Sub-resources vs páginas**: handler `*http.NotFound` para
   `/panel`, `/stream`, `/og-image` e similares não-página;
   `s.notFound` (`internal/web/routes.go`) para páginas. Se o
   BOSSMCP servir essas URLs no UI local, manter a regra.

9. **[SUBSTITUÍDO em 2026-10-06 — ver §0, "tudo vem do trumae.tech"]**
   **Cobertura `cmd/ingest`/Redis**: o BOSSMCP depende de que `cmd/ingest`
   esteja rodando e escrevendo em Redis. Sem ingest, sem quotes, sem
   pool. **BOSSMCP não faz fallback pra chamada direta à corretora.**
   Toda chamada passa pelo Pool, todo o Pool lê do Redis, todo o
   Redis é escrito pelo ingest. Esse é o contrato.

10. **Não autenticar a corretora com credenciais que não passaram
    pelo keychain do SO.** Mesmo se um dev quiser injetar credencial
    hardcoded em test, isso vai contra D1 e não vai pro código de
    produção. O store de credenciais é `zalando/go-keyring` (D1).

## 3. Stack final (já decidida, não renegociar sem motivo)

| Camada | Solução | Path/Pacote |
|---|---|---|
| Linguagem | Go 1.27.1+ | (toolchain atual) |
| UI (webview/janela) | `crgimenes/glaze` (pure-Go via `purego`) | `cmd/bossmcp/ui/` |
| Systray | `crgimenes/native/tray` (pure-Go) | `cmd/bossmcp/tray/` |
| Keychain | `zalando/go-keyring` (pure-Go) | `internal/secrets/keyring.go` |
| Notification Linux | `esiqveland/notify` (pure-Go via D-Bus) | `internal/notify/notify_linux.go` |
| Notification macOS | `purego` + Objective-C + `UNUserNotificationCenter` | `internal/notify/notify_darwin.go` |
| Notification Windows | `purego` + COM + WinRT toast | `internal/notify/notify_windows.go` |
| MCP SDK | **A DECIDIR NA FASE 2** (ver §10 Q2). Default: `mark3labs/mcp-go` | `internal/mcp/` |
| Build flag | `CGO_ENABLED=0` em todo o repo (ver §6.4 caveat Linux tray) | — |

**Cobertura por SO:**

|  | macOS | Windows | Linux |
|---|---|---|---|
| Janela (webview) | ✅ WKWebView via glaze | ✅ WebView2 via glaze | ✅ WebKitGTK via glaze |
| Systray | ✅ NSStatusItem via native/tray | ✅ Shell_NotifyIcon via native/tray | ⚠️ **A RESOLVER** (ver §10 Q1) |
| Keychain | ✅ Keychain via go-keyring | ✅ Credential Manager via go-keyring | ✅ Secret Service via D-Bus |
| Notification | ✅ UNUserNotificationCenter | ✅ WinRT toast | ✅ D-Bus via esiqveland/notify |

## 4. Estrutura de pastas alvo

Tudo no mesmo repo (`github.com/trumae/goboss`):

```
cmd/bossmcp/
  main.go                 # entrypoint: parse flags, init logger,
                          # start systray event loop, daemon MCP.
  tray.go                 # configura ícone/menu do systray; delega
                          # cliques pros handlers de internal/sys.
  ui/                     # webview handlers (consulta, wizard,
                          # preferências, audit). Reusa internal/web.
  pairing.go              # gera/lê pairing file (D1).

internal/mcp/
  server.go               # setup do MCP server + transport (ver §10 Q2).
  tools_consult.go        # tools consultivos (read-only, sem consent).
  tools_execute.go        # tools executivos (consent gate obrigatório).
  consent.go              # estado de consent + timeout + audit.
  audit.go                # append-only log de ações.
  pairing.go              # auth do TCP local com pairing file.
  resources.go            # resources MCP (markdown de strategies/concepts).
  errors.go               # erros estruturados retornados à IA.

internal/notify/
  notify.go               # interface Notifier + tipos públicos.
  notify_linux.go         # esiqveland/notify (build linux).
  notify_darwin.go        # purego + UNUserNotificationCenter (build darwin).
  notify_windows.go       # purego + COM + WinRT (build windows).
  notify_other.go         # ErrUnsupported fallback (build !linux && !darwin && !windows).

internal/secrets/
  keyring.go              # wrapper cross-platform via go-keyring.
  accounts.go             # CRUD de contas: nome, corretora,
                          # testnet/mainnet, labels. Nunca toca o valor
                          # da credencial em si — só passa índice.
  prefs.go                # preferências persistentes (timeout, autostart,
                          # conta default por corretora).

internal/sys/
  tray.go                 # interface do systray; delega pra native/tray.
  autostart.go            # registra app no login do SO (D9).

internal/venue/            # camada de execução: tools venue_*
  adapter.go              # interface comum sobre os adapters existentes.
  deribit.go              # reusa internal/exchange/deribit + autenticação.
  okx.go                  # reusa internal/exchange/okx + autenticação.
  bybit.go                # reusa internal/exchange/bybit + autenticação.
  preview.go              # cálculo de mid/slippage/taxa/total estimado.
```

**O que NÃO vai existir**: `cmd/bossmcp/` não ganha uma cópia de
nada que já está em `internal/`. Se aparecer tentação de duplicar
código de `internal/web`, `internal/strategy`, `internal/exchange`,
`internal/pool`, `internal/domain` — parar e reusar.

## 5. Tools MCP (spec)

### 5.1. Tools consultivos (read-only, **sem consent**)

- `trumae_list_strategies(lang?: string) → [{slug, name, category}]`
- `trumae_get_strategy(slug: string, lang?: string) → {description, payoff_shape, greeks, construction, context, related}`
- `trumae_search(query: string, lang?: string) → [{kind, slug|key, name, snippet}]`
- `trumae_get_concept(key: string, lang?: string) → {title, body_markdown}`
- `trumae_list_articles(lang?: string, reviewed_only?: bool) → [{key, title, slug}]`
- `trumae_get_glossary(term: string, lang?: string) → {definition, related}`

Reusa diretamente `internal/strategy.Strategies`,
`internal/learn.Articles`, `internal/i18n.T`. `lang` é opcional;
default = lang do BOSSMCP (configurável, NÃO o da IA).

### 5.2. Tools read-only de corretora (**sem consent** — D1)

- `account_list_accounts() → [{venue, account_name}]` — só o nome
  da conta **default** por corretora (D1). Nunca credenciais.

### 5.3. Tools que mutam estado (**consent obrigatório** — D1)

Todos exigem preview (D1: "Preview sempre") + consent notification +
audit log. O handler do MCP:

1. Resolve a conta default da corretora (D1).
2. Chama `internal/venue/preview.go` pra calcular
   mid/slippage/taxa/total estimado.
3. Renderiza preview (`internal/mcp/consent.go`).
4. Emite notificação (`internal/notify`) com botões "Aprovar" /
   "Rejeitar" / "Detalhes".
5. Bloqueia até: resposta do usuário, timeout (D8: 30s default), ou
   queda do app.
6. Se aprovado: executa via adapter autenticado. Se rejeitado/
   timeout: retorna erro estruturado `consent_denied` /
   `consent_timeout`.
7. Loga no append-only (D1).

Tools:

- `account_set_default(venue: string, account_name: string) → {ok}`
- `venue_get_positions(venue: string) → [...]` — D1 permite, mas
  alguns usuários podem preferir consent. **Default D1:** sem consent.
- `venue_get_balances(venue: string) → [...]` — idem.
- `venue_list_orders(venue: string, status?: string) → [...]` — idem.
- `venue_place_order(venue: string, instrument: string, side: string,
  qty: number, price?: number, order_type?: string, post_only?: bool,
  time_in_force?: string) → {order_id, status, preview}` — **consent**.
- `venue_cancel_order(venue: string, order_id: string) → {ok}` —
  **consent**.
- `venue_amend_order(venue: string, order_id: string, ...) → {ok}` —
  **consent**.

### 5.4. Resources MCP (consulta)

- `trumae://strategies/{slug}?lang={lang}` — markdown cru localizado.
- `trumae://concepts/{key}?lang={lang}` — markdown.
- `trumae://glossary/{term}?lang={lang}` — termo do glossário.
- `trumae://audit/log` — JSON Lines do audit log (read via BOSSMCP
  pelo próprio humano, **não** pela IA — ver §10 Q4).

## 6. Roadmap em fases

Cada fase termina com um **gate** que precisa passar. Gate = comando
+ resultado esperado. Não avançar com gate falhando.

### Fase 0 — Pre-flight (sem código)

**Objetivo:** confirmar decisões remanescentes antes de tocar em código.

**A fazer:**

1. Decidir Q1–Q5 em §10 (consultar o usuário sobre cada uma).
2. Se Q1 (systray Linux) for "(b) reintroduzir CGO em Linux só" —
   documentar a exceção em §6.4 (seria a única exceção ao
   `CGO_ENABLED=0`).
3. Se Q2 (MCP SDK) for "(a) oficial" — verificar se o SDK oficial
   está production-ready na data; se for "(b) mark3labs/mcp-go" —
   fixar como decisão.
4. Se Q4 (audit log exposto) for "sim" — definir o que a IA pode ver
   (sem expor credenciais ou PII).
5. Confirmar paths de pairing file em §7 (já decididos em D1, só
   reverificar).

**Gate:** usuário confirma Q1–Q5 + decisão sobre SDK MCP.

### Fase 1 — Esqueleto desktop

**Objetivo:** binário `cmd/bossmcp` que sobe systray + janela WebView
trivial, com menu mínimo. Sem MCP, sem credenciais, sem notificação.

**Arquivos a criar:**

- `cmd/bossmcp/main.go` — parse flag `-addr`, `-log-level`, chama
  `tray.Run` com menu "Sair".
- `cmd/bossmcp/tray.go` — wrapper thin sobre `native/tray`. Ícone
  PNG inline (gerar em runtime igual ao exemplo `examples/tray` do
  glaze).
- `internal/sys/tray.go` — interface `Tray` (delega pro native/tray).
- Smoke test: `internal/sys/tray_test.go` que valida start/stop.

**Gate:**

```sh
CGO_ENABLED=0 go build ./cmd/bossmcp
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -race ./...
gofmt -l .   # deve imprimir nada
```

**Critério de pronto:** binário roda em Linux (este ambiente) com
systray aparecendo; `tray.Stop` no menu encerra limpo. Janela
WebView não está ainda — é só systray e estrutura.

### Fase 2 — MCP server consultivo (read-only)

**Objetivo:** o BOSSMCP sobe um servidor MCP que expõe só os tools
consultivos. Sem credenciais, sem tools executivos, sem pairing
ainda.

**Arquivos a criar:**

- `internal/mcp/server.go` — implementa `server.Factory` do SDK MCP
  escolhido (Q2), registra os tools consultivos e resources.
- `internal/mcp/tools_consult.go` — wrappers finos sobre
  `internal/strategy.Strategies`, `internal/learn.Articles`,
  `internal/i18n.T`.
- `internal/mcp/resources.go` — handlers pra `trumae://...`.
- `internal/mcp/errors.go` — `BuildError` (de `internal/pool/builderr.go`)
  e erros específicos do BOSSMCP.
- `cmd/bossmcp/main.go` — adicionar `ServeMCP(ctx, addr)` que sobe
  o servidor MCP em `127.0.0.1:<porta>` (porta aleatória ou
  configurável via flag).

**Gates:**

```sh
# build/test cross-repo:
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
gofmt -l .

# MCP-specific:
# 1. Conectar via mcp-cli ou Claude Desktop apontando pro socket/TCP.
# 2. Chamar trumae_list_strategies, trumae_get_strategy, trumae_search
#    e validar que o conteúdo retornado bate com o que
#    internal/web renderiza.
```

**Critério de pronto:** um cliente MCP externo consegue listar 58
estratégias e ler uma específica, em 3 idiomas. Sem crash, sem
timeout em chamadas normais.

### Fase 3 — Credenciais + keychain + accounts

**Objetivo:** o BOSSMCP tem um wizard de configuração de contas (via
systray → janela WebView) que armazena credenciais no keychain do
SO. Tools `account_*` funcionam (read-only sem consent, mutação com
consent mínimo — só pra mudar default, não pra ver valor).

**Arquivos a criar:**

- `internal/secrets/keyring.go` — wrapper que expõe
  `Get(venue, account) → (api_key, secret_key, ok/error)`,
  `List(venue) → [account_name]` (sem preenche),
  `Set(venue, account, api_key, secret_key)`,
  `Delete(venue, account)`.
- `internal/secrets/accounts.go` — CRUD dos metadados da conta
  (label, testnet/mainnet, default por venue). Persistência em
  arquivo JSON sob
  `%APPDATA%/bossmcp/accounts.json` (Windows),
  `~/Library/Application Support/bossmcp/accounts.json` (macOS),
  `$XDG_CONFIG_HOME/bossmcp/accounts.json` ou
  `~/.config/bossmcp/accounts.json` (Linux). **Permissões 0600.**
- `internal/mcp/tools_consult.go` — adicionar `account_list_accounts`
  (D1: só default por venue).
- `internal/mcp/tools_execute.go` — `account_set_default` (consent).
- `cmd/bossmcp/ui/accounts.go` — wizard WebView pra adicionar/editar
  conta. Reusa `internal/web` (lang, funcs.go, consent gate se setar
  cookie).
- Wizard flow: o usuário digita API key + secret no form. O form
  POSTa pro endpoint local. O endpoint chama `keyring.Set(...)`.
  Credenciais **nunca** são logadas, **nunca** aparecem em URL,
  **nunca** aparecem em response JSON.

**Gates:**

```sh
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go test ./...
gofmt -l .

# Manual smoke (cross-platform):
# 1. Adicionar conta Deribit testnet via wizard.
# 2. Verificar que aparece em secret-tool (Linux) / Keychain
#    Access.app (macOS) / Credential Manager (Windows).
# 3. Verificar que account_list_accounts retorna só a default.
# 4. account_set_default com consent (notificação com botões ou
#    fallback deep link se servidor não suporta actions).
```

**Critério de pronto:** conta Deribit testnet configurada; keyring
contém a credencial; troca de default requer notificação de consent.

### Fase 4 — Tools executivos com consent gate

**Objetivo:** tools `venue_*` que mutam estado funcionam, todas com
preview + consent + audit. Notificação nativa cross-platform (D12).

**Arquivos a criar:**

- `internal/venue/adapter.go` — interface comum aos 3 venues:
  `PlaceOrder`, `CancelOrder`, `AmendOrder`, `GetPositions`,
  `GetBalances`, `ListOrders`. Cada venue tem
  `internal/venue/deribit.go` etc. que **reusa** os tipos de
  `internal/exchange/<venue>` adicionando autenticação via keyring.
- `internal/venue/preview.go` — dado `(venue, instrument, side, qty,
  price)`, busca book via `internal/pool.Pool.Quote(...)` e retorna
  `{mid, spread, est_slippage, fee, total}`.
- `internal/mcp/consent.go` — estado de consent. Mantém um map
  `pendingConsentId → chan Outcome`. Bloqueia a tool goroutine até
  outcome chegar.
- `internal/mcp/audit.go` — append-only JSON Lines em
  `<config-dir>/audit.log`. Permissões 0600. Linhas:
  `{ts, action, params, decision, reason, consent_id, latency_ms}`.
  Logar **toda** tool, mesmo as que não requerem consent, mas com
  `decision: "n/a"` quando read-only.
- `internal/notify/notify.go` — interface `Notifier` com
  `Notify(ctx, NotifyRequest) error`, `Capabilities()`, `Close()`.
  Tipos: `NotifyRequest{Title, Body, Icon, Actions []Action,
  OnAction func(string), OnClose func(CloseReason), ExpireTimeout}`.
- `internal/notify/notify_linux.go` — wrap de `esiqveland/notify`.
- `internal/notify/notify_darwin.go` — `purego` + Obj-C + UN.
- `internal/notify/notify_windows.go` — `purego` + COM + WinRT.
- `internal/notify/notify_other.go` — `ErrUnsupported`.
- `internal/mcp/tools_execute.go` — `venue_place_order`,
  `venue_cancel_order`, `venue_amend_order` (todos com consent);
  `venue_get_positions`, `venue_get_balances`, `venue_list_orders`
  (sem consent, mas com audit).

**Testes por plataforma (gate manual):**

- **Linux:** `dunst` em container Docker headless (apt install
  dunst + libgtk-3-0 + xvfb-run). Testar:
  - `Capabilities()` retorna `actions=true`.
  - Botões funcionam (callback `OnAction` dispara).
  - Fallback quando `actions=false` (clicar na notificação dispara
    deep link ao browser).
- **macOS:** Xcode tests em CI runner. App assinado (certificado
  Apple Developer). Testar:
  - Notificação entregue em foreground e background.
  - `addAction` mostra botões.
  - Deep link via `NSWorkspace`.
- **Windows:** Windows CI runner com WebView2 runtime pré-instalado.
  Testar:
  - Notificação aparece no Action Center.
  - `RegisterAppUserModelID` corretamente registrado.
  - Botões disparam callback.

**Gate automatizado:**

```sh
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -race ./...
gofmt -l .

# CI roda cmd/spike-glaze (já existe) em headless Linux pra
# garantir que deps não regrediram pra CGO.
```

**Critério de pronto:** pedido de IA "comprar 0.1 BTC-27JUN25-100000-C
a $0.05" gera preview legível na notificação, usuário clica
"Aprovar", ordem é enviada à Deribit testnet, audit log tem a
entrada com todos os campos. Se servidor não suporta actions, deep
link ao browser funciona como fallback.

### Fase 5 — Polish + hardening

**Objetivo:** segurança operacional, UX refinada, testes amplos.

**A fazer:**

1. **Pairing file de verdade.** Hoje Fase 2 pode ter começado com
   `127.0.0.1:porta` sem auth (dev). Adicionar chave simétrica +
   signed challenge (D1). Testar: 3ª tentativa errada = backoff
   exponencial; 5ª = dropa conexão.
2. **Pausar IA** (D7): toggle no systray com timeout configurável.
   Durante pausa, todas as tools retornam erro estruturado `paused`.
3. **Agrupamento de notificações** (D3): se N ações chegam em
   < 3s, mostrar notificação consolidada "IA pediu N ações.
   Aprovar tudo / rejeitar tudo / revisar uma a uma?".
4. **Auto-start** (D9): toggle em preferências, registro no login do
   SO por plataforma.
5. **Audit log UI**: janela WebView pra inspecionar audit log
   (filtro por data, venue, decisão).
6. **i18n do BOSSMCP**: reusar `internal/i18n` pra UI local.
7. **Cross-compile CI**: workflow com runners macOS/Windows/Linux
   buildando os 3 targets. CI falha se algum não construir.
9. **Testes de integração**: rodar contra Deribit/OKX/Bybit
   testnet, seed Redis com quotes, simular tool call, verificar
   que a corretora recebeu os mesmos parâmetros.

**Gate:**

```sh
# Tudo de antes, mais:
make cross           # se existir; senão, script com GOOS=...
                     # GOARCH=... go build em loop
go test -race ./...
```

**Critério de pronto:** release v0.1 publicada com binários pra
macOS (universal), Windows (amd64), Linux (amd64+arm64). README
do BOSSMCP escrito. Wizard de onboarding mostra o usuário configurar
sua primeira conta.

## 7. Pairing e config paths

Resolvido em D1. Paths canônicos:

| SO | Config dir | Pairing file |
|---|---|---|
| Windows | `%APPDATA%\bossmcp\` | `pairing` (key simétrica 256-bit, base64) |
| macOS | `~/Library/Application Support/bossmcp/` | `pairing` |
| Linux | `$XDG_CONFIG_HOME/bossmcp/` ou `~/.config/bossmcp/` | `pairing` |

Permissões 0600 em todos. Pairing é gerado na primeira execução
(`crypto/rand`); nunca exibido em log, UI, ou response. **Não há
reset** automático — se o usuário esquecer, deleta o arquivo e
re-roda (gera novo pairing).

Arquivos no config dir:

- `pairing` (0600) — chave de auth MCP.
- `accounts.json` (0600) — metadados de contas.
- `audit.log` (0600, append-only) — log de ações.
- `prefs.json` (0600) — preferências persistentes.

## 8. Notas operacionais por plataforma

### Linux

- **Dependências de runtime:**
  - `libwebkit2gtk-4.1-0` (GTK3) ou `libwebkitgtk-6.0-4` (GTK4)
    — o glaze decide em runtime qual carregar (D11).
  - `gnome-keyring` ou `kwallet` (ou `pass`/KeePassXC compatível
    com Secret Service) — pro keychain funcionar.
  - Um servidor de notificação: `dunst`, `mako`, `xfce4-notifyd`,
    `gnome-shell`, `plasma-workspace`, etc. **Sem servidor
    rodando, BOSSMCP cai no fallback deep link.**
- **Systray (Q1, pendente):** ver §10. Hoje o plano assume
  implementação própria via `godbus/dbus/v5` (StatusNotifierItem).
- **Auto-start:** `~/.config/autostart/bossmcp.desktop` com
  `Exec=/path/to/bossmcp`.
- **Wayland vs X11:** glaze e o keychain funcionam nos dois.
  Notification depende do servidor de notificação; comportamento
  varia entre sessões Wayland (cada compositor tem suas quirks).

### macOS

- **App bundle:** `.app` com `Info.plist` apontando pra
  `Contents/MacOS/bossmcp`. Bundle ID `tech.trumae.bossmcp`.
- **Code signing:** obrigatório pra notificações funcionarem.
  Sem assinatura, Notification Center filtra. Usar Apple
  Developer ID (certificado custoso mas necessário).
- **Notarização:** passar pelo `notarytool` antes do `xcrun stapler`.
  Sem isso, Gatekeeper bloqueia em primeiro launch.
- **Auto-start:** `LaunchAgent` em
  `~/Library/LaunchAgents/tech.trumae.bossmcp.plist`.
- **Permissions:** `UNUserNotificationCenter` requer permissão;
  app precisa pedi-la explicitamente no primeiro consent.

### Windows

- **WebView2 runtime:** pré-instalado em Windows 11; em Windows 10,
  Edge updates instalam. Sem ele, glaze retorna erro legível.
- **Code signing:** recomendado (EV certificate ideal) pra
  evitar SmartScreen. Não estritamente obrigatório pra o app
  funcionar.
- **AppUserModelID:** registrar pro toast aparecer no Action
  Center. Sem isso, notificação "some".
- **Auto-start:** registry key
  `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`.
- **MSI / MSIX:** distribuição. MSI é mais simples; MSIX é mais
  moderno mas exige mais setup.

## 9. Hard rules — checklist do agente

Antes de qualquer commit/PR:

- [ ] `CGO_ENABLED=0 go build ./...` passa.
- [ ] `CGO_ENABLED=0 go vet ./...` passa.
- [ ] `CGO_ENABLED=0 go test ./...` passa.
- [ ] `CGO_ENABLED=0 go test -race ./...` passa.
- [ ] `gofmt -l .` imprime nada.
- [ ] Nenhum arquivo `*.go` no repo (fora de `vendor/` se houver) tem
      `import "C"`.
- [ ] Mudança em `internal/strategy/data_*.go` foi só adição de
      entrada na tabela, não criação de tipo/handler.
- [ ] Mudança em fórmula de payoff está em `internal/domain` com
      teste fixture-based (`internal/domain/structure_test.go`),
      **e** verificada contra um número real rodando contra a
      Deribit (não só compila e passa).
- [ ] Se adicionou tool MCP novo, está registrado em
      `internal/mcp/server.go` e testado com `mcp-cli` ou cliente
      real.
- [ ] Se adicionou dependência nova, é pure-Go (`CGO_ENABLED=0`
      continua buildando).
- [ ] Se TOCOU em `internal/web`/`internal/store`/`internal/pool`/
      `internal/domain`, releu a seção correspondente de `CLAUDE.md`
      antes de começar e justificou a mudança.
- [ ] Audit log nunca loga credenciais (literal check no código).
- [ ] Nenhum literal `href="/..."` em templates/Go/JS — sempre via
      `langPath(...)`.
- [ ] `*http.NotFound` (não `s.notFound`) para handlers de
      sub-resource (`/panel`, `/stream`, etc.).

## 10. Open questions

Decisões que ficaram em aberto e precisam ser fechadas antes de
implementar a fase correspondente.

### Q1. Systray em Linux

`crgimenes/native/tray` **não** implementa backend Linux (StatusNotifierItem
exigiria D-Bus hard no package). Opções:

- (a) Implementar `internal/sys/tray_linux.go` próprio via
  `godbus/dbus/v5` (~200 linhas, StatusNotifierItem +
  `com.canonical.dbusmenu`). **Pure-Go**, mantém `CGO_ENABLED=0`.
  Compatível com GNOME/KDE/XFCE modernos.
- (b) Trocar por `fyne-io/systray` em Linux só (~50 linhas de
  integração). CGO reintroduzido em Linux; macOS/Windows continuam
  pure-Go. Inconsistência entre SOs.
- (c) Sem systray em Linux — só janela WebView e ícone
  standalone. UX pior.
- (d) Esperar `native/tray` ganhar backend Linux.

**Default a propor:** (a). **Resolve:** antes da Fase 1.

### Q2. SDK MCP

Candidatas: `modelcontextprotocol/go-sdk` (oficial, pode estar
alpha), `mark3labs/mcp-go` (community, maduro), ou subset sobre
`net/http` + JSON-RPC 2.0 manual (~300 linhas). Decisão depende
de maturidade na data da Fase 2.

**Default a propor:** `mark3labs/mcp-go` se oficial não estiver
production-ready; senão oficial. **Resolve:** antes da Fase 2.

### Q3. Notificação tem botão "Abrir detalhe"?

Cenários onde faz sentido:

- Ordem de tamanho significativo (notional > X USD).
- Ordem em instrumento exótico.
- Ordem com slippage estimado alto.

Cenários onde **não** faz sentido (notificação simples basta):

- `account_set_default`.
- Cancelar uma ordem que a própria IA acabou de colocar.

**Default a propor:** "Abrir detalhe" só em ordens de mutação,
não em cancelamentos logo após place. **Resolve:** durante Fase 4.

### Q4. Audit log exposto à IA?

`trumae://audit/log` — a IA vê o log? Prós: ela correlaciona com a
própria ação ("minha ordem X foi rejeitada, por quê?"). Contras:
vaza histórico de ações da IA, que pode ser PII em cenários de
trading multi-usuário (mas no nosso caso é single-user).

**Default a propor:** **não expor à IA**. Audit log é inspecionado
pelo humano via UI WebView dedicada. **Resolve:** durante Fase 4.

### Q5. Comportamento quando app está paused (T-Pausa D7)

Tools read-only: erro estruturado `paused`, sem retry automático.
Tools mutativas: mesmo erro. Nenhuma das duas enfileira pra depois.

**Default a propor:** erro imediato, sem retry. **Resolve:** durante
Fase 5.

## 11. Apêndice — referências cruzadas do código existente:**

Quando implementar, **sempre verificar estes paths antes de
reinventar**:

| Necessidade | Path |
|---|---|
| Lista de estratégias (dados) | `internal/strategy/data_*.go`, `internal/strategy/data_i18n_*.go` |
| Artigos do learn | `internal/learn/articles.go`, `internal/learn/content_*.go` |
| Traduções | `internal/i18n/strings_{en,es,pt}.go` |
| Quote da corretora | `internal/pool/pool.go`, `internal/pool/builderr.go` |
| Calcular payoff/breakeven/Greeks | `internal/domain/` |
| Offset escalado por Width/WingWidth | `internal/pool/effectiveOffset` |
| Templates HTML/CSS/JS | `internal/web/`, `web/templates/`, `web/static/` |
| Helpers de formato (`usd`, `money`, `pct`) | `internal/web/funcs.go` |
| Path lang-aware | `internal/web/lang.go` (`langPath`, `switcherHref`) |
| Cookie consent gate | `internal/web/consent.go` (`hasCookieConsent`) |
| 404 page vs sub-resource | `internal/web/routes.go` (`Server.notFound` vs `http.NotFound`) |
| Adapter de corretora (sem auth) | `internal/exchange/deribit/`, `internal/exchange/okx/`, `internal/exchange/bybit/` |
| Redis read | `internal/store/reader.go` (`NewReader`, `GetTicker`, `ScanMarkets`) |
| Redis keys/schema | `internal/store/keys.go` (`TickerKey`, `MarketKey`, `RVKey`) |
| Build errors tipados | `internal/pool/builderr.go` (`*pool.BuildError`, `BuildReason`) |

## 12. Decisões já tomadas (referência rápida)

Esta seção é apêndice — fonte da verdade do **quê** está decidido.
O **como** está nas fases de §6.

- **D1** — MCP via TCP local com pairing file; keychain nativo do SO
  sem fallback; só mutação requer consent; IA vê só conta default
  por corretora; mesmo repo que goboss.
- **D2** — Só por-ação na v1 (sem modo de lote).
- **D3** — Agrupar notificações com cooldown de 3s entre grupos.
- **D4** — Sem default de testnet/mainnet — usuário escolhe.
- **D5** — Systray via spike da Fase 1; virou D11.
- **D6** — SDK MCP a decidir (Q2).
- **D7** — Toggle de pausa no systray.
- **D8** — Timeout de consent 30s default, configurável.
- **D9** — Auto-start ON por default.
- **D10** — `CGO_ENABLED=0` em todo o repo (exceto se Q1 = b).
- **D11** — Stack UI = glaze + native/tray + zalando/go-keyring
  (achados, ainda em revisão).
- **D12** — Notificações: esiqveland/notify (Linux),
  purego+UNUserNotificationCenter (macOS), purego+COM+WinRT
  (Windows); fallback deep link quando `"actions"` capability
  ausente.

## 13. Não-objetivos (registrar pra evitar drift)

- **Não** vira terminal de trading (chart, gestão de portfolio
  próprio, depth-of-market view). É gatekeeper, não substituto
  da corretora.
- **Não** reescreve nada em `internal/web`, `internal/strategy`,
  `internal/learn`, `internal/domain`, `internal/exchange`. Reusa.
- **Não** autentica via OAuth ou similar — credencial API estática
  da corretora é o que existe.
- **Não** envia analytics, telemetria, ou crash reports pra lugar
  nenhum. App é 100% local.
- **Não** abre portas de rede além do MCP local. Zero TLS, zero
  surface area externa.
- **Não** introduz CGO no `cmd/boss` nem nos packages `internal/`
  que ele reusa. Stay-clear na baseline.