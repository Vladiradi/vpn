# Архитектура VPN-сервиса

Этот документ описывает фактическое состояние рабочего дерева: реализованные пути в коде и поставляемые конфигурации. `PLAN.md`, `REALIZATION.md` и `TARGET_ARCHITECTURE.md` описывают замысел и целевое состояние; здесь они не используются как доказательство готовности.

> **Локальный статус Step 2: критерии завершены.** Два storage-пула, admin repository/migrations, раздельные token services/session stores, auth routes, Admin UI и настройки Compose подключены. Fresh/legacy `MigratePanel`, идемпотентность и migration edge cases прошли на loopback PostgreSQL; `go test -race ./...` и `go vet ./...` проходят. Локальный `vpn-step0` обновлён in place с сохранением volumes и UUID, restore обеих БД и admin UI/API flows проверены. Стек остаётся запущенным. Реальные VPS не изменялись, поэтому локальная проверка не является production rollout.

## 1. Краткое резюме и статус MVP

Система состоит из **модульного Go-монолита `panel-api`**, двух независимых **Next.js UI** и VPN-нод на **XRay**. Панель управляет пользователями, тарифами, подписками, устройствами и желаемой конфигурацией нод. В каждом Compose-контейнере `vpn-node` отдельный процесс `node-agent` получает конфигурацию и применяет её к дочернему XRay.

**PostgreSQL — источник истины.** VPN-трафик пользователей идёт напрямую между клиентом и XRay на VPN-ноде по **VLESS + REALITY, TCP/443**; через панель, PostgreSQL или Redis он не проходит.

В коде реализованы следующие MVP-функции:

- первичная регистрация администратора, вход по паролю, опциональные Google/Telegram Login;
- access/refresh JWT с ротацией refresh-токена и сохранением его хеша в PostgreSQL;
- CRUD пользователей, тарифов (`offerings`), нод и просмотр подписок;
- создание `pending`-подписки, активация через payment stub или вручную администратором;
- атомарная активация подписки с созданием связанного VLESS-устройства;
- выдача VLESS URI, QR и публичной ссылки `/sub/{token}`;
- исходящее WebSocket-подключение агента, heartbeat, полная синхронизация XRay-конфига с revision/hash и acknowledgement, сбор статистики;
- отзыв устройств при блокировке пользователя и фоновое истечение подписок: `billing.Maintenance` запущен в `panel-api` и выполняется сразу при старте, затем каждую минуту.

Это **каркас MVP, а не production-ready сервис**. Реальная оплата отсутствует: stub всегда подтверждает платёж, Platega остаётся skeleton без реальных API-вызовов. `decoy-site` содержит версионируемый статический сайт и nginx-конфигурацию, но публичный REALITY fallback требует отдельной интеграционной проверки. Sing-box JSON является **outbound-фрагментом**, а не готовой конфигурацией клиента. Манифесты Minikube предназначены для локальной демонстрации.

## 2. Архитектурные принципы и границы

### 2.1. Модульный монолит вместо распределённого backend

`panel-api` объединяет auth, billing, offerings, users, devices, nodes, subscription, traffic и Agent Hub в одном процессе. Домены разделены пакетами `backend/internal/*`, PostgreSQL-доступ вынесен в repository-слои, платёжный провайдер скрыт за `payments.Provider`. Отдельных billing-, user- или node-микросервисов нет.

`node-agent` — другой исполняемый файл из того же Go-модуля, а не вторая роль `panel-api` внутри одного процесса. Общие типы WS-протокола и генератор XRay-конфигурации находятся в `internal/agentstream` и `internal/xray`. В Compose agent является supervisor дочернего XRay внутри `vpn-node`, поэтому Docker API и socket на ноде не нужны.

### 2.2. Control plane и data plane

- **Control plane:** NPM, два UI, `panel-api`, PostgreSQL, Redis, локальные log-server и backup. Отвечает за identity, коммерческое состояние, выдачу доступов и желаемую конфигурацию.
- **Data plane:** отдельный VPS ровно с двумя Compose-сервисами: `vpn-node` (agent + XRay) и `decoy-site`. Отвечает за реальное VPN-соединение и локальные метрики XRay.
- Панель не открывает входящее управляющее соединение к ноде. Агент сам устанавливает исходящий WS/WSS к `PANEL_URL`; ответы и `config` идут по уже открытому каналу.
- Потеря связи с панелью не означает немедленную остановку XRay: last-known-good конфиг остаётся в named volume. При переподключении панель снова отправляет полный снимок конфигурации.

### 2.3. Желаемое состояние и доставка конфигурации

PostgreSQL хранит желаемое состояние доступов. Для каждой синхронизации панель заново читает ноду и разрешённые устройства, строит **полный** XRay `config.json` и отправляет его агенту с revision и hash. В список клиентов попадают только неотозванные и включённые устройства активных пользователей; для устройств с подпиской также проверяются её статус, срок и лимит трафика.

Доставка push остаётся **best-effort**: ошибка отправки после активации или отзыва логируется и не откатывает уже зафиксированное состояние БД. Агент атомарно записывает snapshot, проверяет его через `xray run -test`, сохраняет last-known-good и возвращает `applied` либо `failed`; панель сохраняет результат применения. Обязательный `PushConfig` сразу после `hello` и после каждого reconnect восстанавливает синхронизацию. Durable outbox по-прежнему отсутствует, поэтому повторный push при следующем изменении остаётся частью механизма восстановления.

### 2.4. Фактическая роль Redis и масштабирование панели

Redis сейчас **не хранит сессии, не является кешем доменных данных, очередью или pub/sub-шиной**. Код только выполняет `PING` при старте и в `/health`; поэтому Redis фактически является startup/health dependency. Refresh-сессии и их revocation находятся в PostgreSQL.

Agent Hub — in-memory map `node_id -> WebSocket` внутри одного `panel-api`. Поэтому **без дополнительной распределённой обвязки панель одноэкземплярная**: реплика, принявшая HTTP-запрос, не видит WS-подключения к другой реплике. In-memory rate limiter также имеет только процессную область действия.

### 2.5. Step 2: две БД и независимая auth-модель

**Storage и credentials.** `storage.Storage` описывает `Postgres` как pool для `vpn_service` и `AdminPostgres` для `vpn_admin`; `New`, `Close` и `Ping` работают с обоими pool. `config.Config` связывает `ServiceDatabaseURL` с `DATABASE_URL`, а `AdminDatabaseURL` — с `ADMIN_DATABASE_URL`; production validation требует разные DSN, нестандартные DB credentials, разные достаточно длинные `JWT_SECRET`/`ADMIN_JWT_SECRET`. `cmd/panel` передаёт оба DSN в `MigratePanel` и затем создаёт оба pool. В Compose роли и пароли PostgreSQL также задаются раздельно через `POSTGRES_*` и `ADMIN_POSTGRES_*`.

**Admin identity и sessions.** `admins.Repository` реализует `Create`, `GetByEmail`, `GetByID`, `Exists` и `GetAuthIdentity` поверх таблицы `admins`. В `migrations-admin/001_admin.up.sql` создаются:

- `admins`;
- `auth_sessions` с `user_id REFERENCES admins(id)` — именно `auth_sessions` в admin БД, чтобы общий `auth.SessionRepository` мог быть создан отдельно для admin и customer pool без смены SQL;
- `admin_audit_log` с внутренним FK `actor_admin_id → admins.id`, но без FK из `target_id` в service-сущности.

Customer `users`/`auth_sessions` и прежний customer `audit_log` остаются в service БД. Cross-database FK отсутствуют.

**JWT и HTTP.** `NewTokenService` выдаёт customer HS256 JWT с issuer/audience `vpn-user`, а `NewAdminTokenService` — admin JWT с issuer/audience `vpn-admin`; access/refresh типы проверяются независимо. `auth.Handler` имеет отдельные зависимости и session stores для двух контуров, а методы `AdminLogin`, `AdminRefresh` и `AdminLogout` работают только с admin repository/token service. Admin UI уже вызывает:

```text
POST /api/v1/auth/admin/login
POST /api/v1/auth/admin/refresh
POST /api/v1/auth/admin/logout
GET  /api/v1/admin/me
```

Customer UI сохраняет `/api/v1/auth/login`, `/google`, `/telegram`, `/refresh`, `/logout`. Регистрация первого администратора остаётся на `/api/v1/auth/register`. Все четыре admin endpoint выше зарегистрированы в `server.routes`: auth handlers публичны, а `/admin/me` защищён `adminAuthMW` + `AdminOnly`. `server.New` создаёт `adminAuthMW` с `NewAdminTokenService`/`admins.Repository` и admin session store на `AdminPostgres`; customer routes используют независимые `userAuthMW`, customer token service и session store.

**Порядок миграции.** `storage.MigratePanel(adminDSN, serviceDSN)` требует оба DSN и выполняет: admin migrations → service migrations до версии 8 → копирование legacy admins, их sessions и audit в admin БД → полный `MigrateUp(serviceDSN)` до версии 9. Только после этого `009_split_admin_identity.up.sql` удаляет admin-записи из service БД и ограничивает `users.role='user'`. Повторное копирование использует upsert по `id`; customer-записи и VPN UUID сохраняются. Прямой запуск service `MigrateUp` вместо `MigratePanel` на legacy-данных небезопасен, поскольку пропускает копирование.

До destructive 009 Step 2 блокирует OAuth-only legacy admin без `password_hash`: сначала пароль устанавливается через контролируемый recovery с проверкой владения учётной записью, поскольку customer OAuth/Telegram login не даёт доступа к новому admin-контуру. Step 2 также блокирует admin, владеющего `devices`, `subscriptions` или `legacy_subscriptions`: ресурсы предварительно явно переназначаются customer либо осознанно удаляются отдельной операцией. Миграция не должна молча удалять их, в том числе через `ON DELETE CASCADE`.

После upgrade требуется повторная аутентификация всех пользователей и администраторов: старые access/refresh JWT с issuer/audience `vpn-panel` не проходят проверку `vpn-user`/`vpn-admin`. Скопированные admin sessions сохраняют refresh-token hashes, expiry, `revoked_at` и `replaced_by` для истории ротации/отзыва, но не обеспечивают old-token compatibility; старый refresh token не принимается.

## 3. Общая схема

Стрелки показывают логические направления запросов. В production WS агента и HTTPS API проходят через NPM; VPN-трафик идёт отдельно на публичный IP VPN VPS. Сплошные толстые стрелки обозначают VPN data path, пунктирные — управление агентом и вспомогательные связи.

```mermaid
flowchart LR
    Browser["Браузер пользователя или администратора"]
    Client["VPN-клиент пользователя"]
    Internet["Internet"]

    subgraph CP["Control plane — VPS 1 / Compose"]
        NPM["Nginx Proxy Manager<br/>TLS и внешний ingress"]
        UserUI["User UI<br/>Next.js"]
        AdminUI["Admin UI<br/>Next.js"]
        Panel["panel-api<br/>Go-монолит + Agent Hub"]
        PG[("PostgreSQL 16<br/>один instance")]
        ADB[("vpn_admin<br/>admins, sessions, audit")]
        SDB[("vpn_service<br/>customers и VPN domain")]
        PG --- ADB
        PG --- SDB
        Redis[("Redis<br/>только PING")]
    end

    subgraph DP["Data plane — публичный VPN VPS / Compose"]
        subgraph NodeContainer["Контейнер vpn-node"]
            Agent["node-agent<br/>supervisor и исходящее управление"]
            XRay["Дочерний XRay<br/>VLESS + REALITY + TCP :443<br/>direct freedom"]
        end
        subgraph DecoyContainer["Отдельный контейнер decoy-site"]
            Decoy["Nginx :80<br/>версионируемый статический сайт"]
        end
    end

    Browser -->|"HTTPS: страницы, /api/v1, /sub"| NPM
    NPM -->|"HTTP :3000"| UserUI
    NPM -->|"HTTP :3000"| AdminUI
    NPM -->|"HTTP и WebSocket :8080"| Panel
    UserUI -.->|"опциональный Next.js rewrite /api"| Panel
    AdminUI -.->|"опциональный Next.js rewrite /api"| Panel

    Panel -->|"Admin pool: identity, sessions, audit"| ADB
    Panel -->|"Service pool: доменные данные, customer sessions, трафик"| SDB
    Panel -->|"PING при старте и /health"| Redis

    Agent -.->|"исходящий WS/WSS: hello, heartbeat, stats, ack"| Panel
    Panel -.->|"full config + revision/hash по открытому WS"| Agent
    Agent -.->|"config test, restart, statsquery"| XRay
    Client ==>|"VPN: VLESS + REALITY + TCP<br/>публичный IP VPS :443"| XRay
    XRay ==>|"direct freedom"| Internet
    XRay -.->|"fallback по внутренней сети<br/>decoy-site:80"| Decoy
```

NPM на control VPS и XRay на VPN VPS оба используют внешний порт 443, но это разные хосты и разные потоки. Конкретные Proxy Hosts в NPM настраиваются вручную; декларативной конфигурации маршрутов в репозитории нет.

Оба Next.js приложения содержат rewrite `/api/* -> NEXT_PUBLIC_API_URL/api/*`. Однако клиентский `API_BASE_URL` также использует эту переменную: при непустом значении браузер обращается к нему напрямую, минуя same-origin rewrite. Это важно для фактической Compose-конфигурации и разобрано в ограничениях ниже.

### 3.1. Путь пользовательского VPN-трафика

Это фактический direct-маршрут текущего MVP. Клиент подключается напрямую к публичному IP VPN VPS; выход в Internet выполняет XRay через `freedom`.

```mermaid
flowchart LR
    App["Клиентское приложение<br/>VLESS + REALITY + TCP"]
    HTTPClient["Обычный HTTPS-клиент"]
    Internet["Internet"]

    subgraph VPS["Публичный VPN VPS"]
        subgraph NodeContainer["Контейнер vpn-node"]
            Inbound["VLESS inbound + REALITY<br/>публичный IP VPS :443"]
            Routing["XRay routing<br/>direct freedom"]
            Inbound --> Routing
        end
        subgraph DecoyContainer["Отдельный контейнер decoy-site"]
            Decoy["Nginx :80<br/>статический сайт Aster & Field"]
        end
    end

    App ==>|"VLESS + REALITY + TCP :443"| Inbound
    Routing ==>|"Прямой выход в Internet"| Internet
    Inbound -.->|"Неавторизованный TLS / не-VLESS fallback<br/>внутренний decoy-site:80"| Decoy
    HTTPClient ==>|"Обычный HTTPS-запрос :443"| Inbound
```

Панель, PostgreSQL и Redis в пользовательском VPN-потоке не участвуют. Панель только заранее передаёт конфигурацию агенту по управляющему WS/WSS; при недоступной панели XRay продолжает использовать последний применённый конфиг.

### 3.2. XHTTP и каскадное подключение (целевое развитие)

Следующая схема описывает **целевой логический маршрут, а не реализованную конфигурацию**: клиент подключается к RU entry, entry устанавливает отдельный служебный туннель к FI exit, а exit направляет трафик в Internet через direct `freedom`.

```mermaid
flowchart LR
    Client["Клиент<br/>знает только RU entry"]

    subgraph Entry["RU entry VPS"]
        EntryXRay["XRay<br/>пользовательский VLESS + REALITY + XHTTP inbound<br/>служебный VLESS + REALITY + XHTTP outbound"]
    end
    subgraph Exit["FI exit VPS"]
        ExitXRay["XRay<br/>служебный VLESS + REALITY + XHTTP inbound<br/>direct freedom outbound"]
    end

    Internet["Internet"]

    Client ==>|"Цель: пользовательский VLESS + REALITY + XHTTP"| EntryXRay
    EntryXRay ==>|"Цель: служебный VLESS + REALITY + XHTTP<br/>отдельный UUID маршрута"| ExitXRay
    ExitXRay ==>|"direct freedom"| Internet
```

В этой целевой схеме **XHTTP используется как transport для VLESS + REALITY**, но **сейчас не реализован**. Генератор `backend/internal/xray/config.go` и VLESS URI в `backend/internal/subscription/uri.go` задают TCP; для XHTTP потребуется согласованно изменить generator, URI и sing-box fragment, а также тесты. Текущий код поддерживает только TCP и direct `freedom`: route model и cascade outbounds отсутствуют, поэтому и сам каскад пока не реализован.

Целевые правила каскада:

- клиент знает адрес и доступы только entry-ноды и не получает параметры exit;
- служебный inbound exit-ноды использует отдельный UUID, не совпадающий с пользовательскими UUID;
- одна нода может одновременно обслуживать direct-подключения и выполнять роль exit для каскадов;
- сначала реализуется full cascade для всего трафика клиента; split routing по доменам, IP или приложениям откладывается на более поздний этап.

## 4. Компоненты, ответственность и стек

| Компонент | Фактическая ответственность | Стек и особенности |
|---|---|---|
| `panel-api` | HTTP API, RBAC, миграции, доменные транзакции, генерация доступов, Agent Hub, maintenance | Go; `go.mod` — 1.25.0, Docker builder — Go 1.27; `net/http`, pgx, gorilla/websocket, golang-jwt, distroless runtime |
| `vpn-node` / `node-agent` | WS reconnect, hello/heartbeat/stats, revision/hash acknowledgement, атомарная запись и проверка конфига, supervisor XRay | Отдельный `cmd/agent`; XRay запускается дочерним процессом без Docker API; локальный `/health` на 8081 не публикуется |
| User UI | Вход, выбор offering, stub-оплата, кабинет, отображение доступов | Next.js 16.3.4, React 19.2.8, TypeScript, App Router, TanStack Query, Zustand, Tailwind 4 |
| Admin UI | Пользователи, ноды, offerings, подписки, трафик | Отдельный Next.js-стек; использует admin auth/me endpoints, защищённые отдельной backend middleware |
| PostgreSQL | `vpn_service`: customers и VPN domain; `vpn_admin`: admins, sessions, audit | PostgreSQL 16; два pgx pool и embedded migration sets; `cmd/panel` запускает `MigratePanel` для обеих БД |
| Redis | Техническая зависимость запуска и health | Redis 7; доменных операций чтения/записи в коде нет |
| NPM | Внешний HTTP/HTTPS ingress и WebSocket upgrade | Nginx Proxy Manager, ручная настройка Proxy Hosts и Let's Encrypt |
| XRay | VLESS + REALITY inbound и исходящий freedom | Pinned `26.11.9`; TCP/443, локальный StatsService на 127.0.0.1:10085 внутри `vpn-node`, полный конфиг генерируется панелью |
| decoy-site | Fallback для не-VLESS подключений | Pinned nginx `1.29.3-alpine`, статический сайт и собственный nginx config; только внутренний `decoy-site:80` |
| log-server / backup | Локальные эксплуатационные файлы Control Plane | syslog + logrotate только в control Compose; раздельные `pg_dump` для `vpn_service` и `vpn_admin`, по 7 копий на БД |

Dockerfiles UI используют Node 20 и Next.js standalone output. Panel runtime — distroless nonroot. `vpn-node` использует Alpine nonroot; XRay получает file capability `cap_net_bind_service`, а Compose отбрасывает остальные capabilities. Docker socket и Docker CLI в образ не входят.

## 5. Ключевые потоки

### 5.1. Покупка и выдача доступа в текущем MVP

```mermaid
sequenceDiagram
    actor U as "Пользователь"
    participant UI as "User UI"
    participant P as "panel-api"
    participant Pay as "payments.Provider"
    participant DB as "PostgreSQL"
    participant H as "Agent Hub in-memory"
    participant A as "node-agent"
    participant X as "Дочерний XRay"

    U->>UI: Выбрать доступный offering
    UI->>P: POST /api/v1/subscriptions с Bearer JWT
    P->>DB: Проверить offering и создать pending-подписку
    DB-->>P: subscription_id, status=pending
    P-->>UI: pending-подписка
    U->>UI: Нажать «Оплатить»
    UI->>P: POST /api/v1/subscriptions/{id}/pay
    P->>Pay: VerifyPayment(subscription_id)
    Pay-->>P: stub возвращает true без реальной оплаты
    P->>DB: Найти первую online-ноду страны и проверить лимиты
    P->>DB: Транзакция: active + subscription_token + device UUID
    DB-->>P: Активная подписка
    P->>H: PushConfig(node_id)
    H->>DB: Прочитать ноду и разрешённые устройства
    H->>A: Полный XRay config + revision/hash по WS
    A->>A: Атомарная запись и xray run -test
    alt Конфигурация валидна
        A->>X: Перезапустить дочерний процесс
        A-->>P: applied(revision, hash)
    else Ошибка
        A-->>P: failed(revision, ошибка)
        Note over A,X: Сохранить last-known-good
    end
    P-->>UI: status=paid и активная подписка
    UI->>P: GET device config с Bearer JWT
    P-->>UI: VLESS URI и sing-box outbound-фрагмент

    Note over P,Pay: CreatePayment в HTTP-потоке не вызывается; webhook и запись платежа отсутствуют.
    Note over P,A: HTTP-активация не ждёт applied; результат применения приходит асинхронно.
```

Выбор ноды через `FindByCountry` — это `ORDER BY created_at LIMIT 1` среди online-нод нужной страны, **не балансировка нагрузки**. Жёсткие лимиты создания устройств не учитывают реальную загрузку CPU, сети или число активных VPN-сессий.

При активации создаётся одно связанное устройство и генерируется `subscription_token`. Публичный `/sub/{token}` без JWT отдаёт VLESS URI либо тот же sing-box fragment по User-Agent, но только для активной и неистёкшей подписки в пределах лимита. Доступ по этой ссылке является bearer-доступом.

### 5.2. Подключение ноды и синхронизация конфигурации

```mermaid
sequenceDiagram
    participant A as "node-agent / vpn-node"
    participant P as "panel-api / WS handler"
    participant DB as "PostgreSQL"
    participant H as "Agent Hub in-memory"
    participant X as "Дочерний XRay"

    A->>P: Исходящий WS/WSS /api/v1/nodes/stream
    A->>P: hello: enroll token, public_ip, version
    P->>DB: Найти ноду по SHA-256(token)
    DB-->>P: Нода найдена
    P->>DB: status=online, last_seen_at=NOW()
    P->>H: Register(node_id, WebSocket)
    P->>H: Обязательный начальный PushConfig после hello
    H->>DB: Загрузить REALITY-параметры, устройства и revision
    H->>A: config: полный снимок + revision + hash
    A->>A: Проверить hash, атомарно записать candidate
    A->>X: xray run -test -config candidate
    alt Конфигурация валидна
        A->>X: Перезапустить дочерний XRay
        A->>A: Сохранить last-known-good
        A-->>P: applied(revision, hash)
        P->>DB: Сохранить applied revision
    else Ошибка записи, hash или test
        A-->>P: failed(revision, ошибка)
        P->>DB: Сохранить ошибку применения
        Note over A,X: Текущий рабочий XRay не заменяется
    end
    loop Каждые 10 секунд
        A->>P: heartbeat
        P->>DB: Обновить online и last_seen_at
    end
    Note over A,P: После разрыва агент ждёт 5 секунд и переподключается; начальный PushConfig повторяется.
    Note over P,X: Изменение ноды, выдача или отзыв доступа вызывают новый полный снимок, а не патч клиента.
```

При создании ноды plaintext enroll token возвращается администратору один раз; в `nodes.api_token` сохраняется его SHA-256. REALITY keypair и short IDs генерируются панелью при обновлении конфигурации ноды, если ещё не заданы. Compose-агент запускает и перезапускает `/usr/local/bin/xray` сам, без Docker socket. Отдельный legacy Minikube wrapper с `KUBERNETES_MODE=1` описан в разделе 7.3 и не участвует в этом Compose-потоке.

### 5.3. Телеметрия и истечение доступа

```mermaid
sequenceDiagram
    participant X as "XRay StatsService"
    participant A as "node-agent"
    participant P as "panel-api / WS handler"
    participant DB as "PostgreSQL"
    participant M as "billing.Maintenance"
    participant H as "Agent Hub"

    loop Каждые 60 секунд в Compose-режиме
        A->>X: Локальный xray api statsquery -reset=true
        X-->>A: Uplink/downlink по UUID
        A->>P: stats: агрегат ноды и значения устройств
        P->>DB: Проверить UUID и принадлежность устройства этой ноде
        P->>DB: INSERT traffic_stats
        P->>DB: AddTraffic(subscription_id, uplink + downlink)
    end
    loop При старте и каждую минуту
        M->>DB: ExpireDue: истёк срок или превышен лимит
        M->>DB: status=expired и revoked_at у связанных устройств
        M->>H: PushConfig для затронутых нод
    end
    Note over A,X: StatsService доступен только на 127.0.0.1:10085 внутри vpn-node.
    Note over A,X: В legacy KUBERNETES_MODE=1 сбор статистики отключён.
```

Учёт трафика best-effort: это не отдельная metering-система с идемпотентными событиями и сверкой. Приём статистики и изменение доступа асинхронны относительно VPN-трафика.

## 6. Основные сущности

Ниже компактная модель **`vpn_service`**; перечислены не все служебные поля. После service 009 `USERS.role` ограничен значением `user`. Admin `admins`, admin-side `auth_sessions` и `admin_audit_log` физически находятся в `vpn_admin` и не связаны с этой ER-диаграммой cross-database FK; их схема приведена в разделе 2.5.

```mermaid
erDiagram
    USERS ||--o{ AUTH_SESSIONS : "customer sessions"
    USERS ||--o{ SUBSCRIPTIONS : "оформляет"
    USERS ||--o{ DEVICES : "владеет"
    OFFERINGS ||--o{ SUBSCRIPTIONS : "используется в"
    SUBSCRIPTIONS |o--o{ DEVICES : "связывается с"
    NODES |o--o{ DEVICES : "обслуживает"
    DEVICES ||--o{ TRAFFIC_STATS : "порождает"
    NODES |o--o{ TRAFFIC_STATS : "собирает"

    USERS {
        UUID id PK
        string email
        string role
        string status
    }
    AUTH_SESSIONS {
        UUID id PK
        UUID user_id FK
        string refresh_token_hash
        timestamptz expires_at
        timestamptz revoked_at
    }
    OFFERINGS {
        UUID id PK
        int duration_months
        int price_rubles
        string country_code
        boolean is_available
    }
    SUBSCRIPTIONS {
        UUID id PK
        UUID user_id FK
        UUID offering_id FK
        string status
        string subscription_token
        timestamptz expires_at
        bigint traffic_limit_bytes
        bigint total_traffic_bytes
    }
    DEVICES {
        UUID id PK
        UUID user_id FK
        UUID subscription_id FK
        UUID node_id FK
        UUID uuid
        boolean enabled
        timestamptz revoked_at
    }
    NODES {
        UUID id PK
        string hostname
        string country_code
        string status
        string api_token
        string reality_private_key
        string reality_public_key
    }
    TRAFFIC_STATS {
        UUID id PK
        UUID device_id FK
        UUID node_id FK
        timestamptz ts
        bigint uplink
        bigint downlink
    }
```

Важные особенности модели:

- `devices.uuid` одновременно идентифицирует VLESS client в XRay и статистику устройства.
- `subscription_token` — случайный bearer-секрет публичной ссылки; в БД он хранится в открытом виде, в отличие от хешей refresh- и node-токенов.
- Отдельных таблиц платежей, invoice, webhook events и provider payment ID нет.
- Обе `auth_sessions` (customer в `vpn_service`, admin в `vpn_admin`) хранят SHA-256-хеш refresh token и поддерживают ротацию/отзыв через отдельные экземпляры общего repository; Redis в этом не участвует.
- Service `audit_log` и admin `admin_audit_log` создаются миграциями, но текущий backend не записывает в них события: полноценного аудита действий нет.

## 7. Развёртывание

### 7.1. Docker Compose: control plane

`deploy/docker-compose.control.yml` поднимает `panel-api`, PostgreSQL, Redis, оба UI, NPM, log-server и backup в общей bridge-сети. Порты PostgreSQL, Redis, panel и UI опубликованы только на `127.0.0.1`; NPM публикует 80, 443 и 81 на внешних интерфейсах.

При старте панель вызывает `MigratePanel(ADMIN_DATABASE_URL, DATABASE_URL)`, затем создаёт оба PostgreSQL pool и требует доступный Redis. `/health` через `Storage.Ping` проверяет service PostgreSQL, admin PostgreSQL и Redis. Данные PostgreSQL, сертификаты/NPM, логи и backup находятся в Docker named volumes.

На новом пустом `pgdata` официальный entrypoint создаёт service role/БД из `POSTGRES_*`, а смонтированный `deploy/postgres/initdb/10-create-admin.sh` — отдельные admin role/БД из `ADMIN_POSTGRES_*`. **На существующем volume initdb автоматически не выполняется.** До запуска обновлённой панели нужно однократно запустить тот же скрипт вручную, оставив `POSTGRES_USER`/`POSTGRES_DB` на существующие legacy role/БД: скрипт использует эти значения для подключения к `psql`.

```bash
cd deploy
# POSTGRES_USER/POSTGRES_DB всё ещё указывают на существующие legacy role/БД.
docker compose -f docker-compose.control.yml up -d postgres
docker compose -f docker-compose.control.yml exec postgres \
  sh /docker-entrypoint-initdb.d/10-create-admin.sh
```

Скрипт идемпотентен по имени admin role/БД и не меняет существующие пароли. На существующем volume смена service `POSTGRES_USER`/`POSTGRES_DB` на `vpn_service` ничего не переименовывает и не создаёт service role/БД. Если существующая БД называется `vpn`, это имя сохраняется в `POSTGRES_DB` и `DATABASE_URL`; переименование выполняется только отдельной процедурой. Initdb создаёт admin role/БД и дополняет, а не заменяет `MigratePanel`. Полный `up -d` выполняется после настройки обоих DSN на существующие БД и соблюдения предусловий из раздела 2.5. Локальный `vpn-step0` обновлён in place с сохранением volumes и остаётся запущенным; реальные VPS не изменялись.

Backup делает независимые `pg_dump` для `vpn_service` и `vpn_admin` при запуске контейнера и далее по cron, по умолчанию ежедневно в 03:00, и хранит по семь последних копий каждой БД. **Backup локален на том же control VPS**, без S3 или другого внешнего хранилища. Restore обеих новых dumps проверен через `BACKUP_SOURCE=service|admin`: каждый backup восстановлен в отдельную пустую БД, число строк и версии схем совпали с источниками.

### 7.2. Docker Compose: VPN node

`deploy/docker-compose.vpn.yml` запускается отдельно на каждом VPN VPS и содержит ровно два сервиса:

- `vpn-node` собирается из `backend/Dockerfile.agent`: Go agent и pinned XRay `26.11.9` находятся в одном Alpine-образе. Agent получает `PANEL_URL`, `NODE_TOKEN`, `NODE_PUBLIC_IP`, запускает `/usr/local/bin/xray` как дочерний процесс, проверяет candidate config и перезапускает его без Docker API. Named volume `xray-config` смонтирован в writable `/data/xray` для конфигурации и last-known-good.
- `vpn-node` работает от nonroot UID/GID 65532. Compose задаёт `cap_drop: ALL` и добавляет только `NET_BIND_SERVICE`, необходимую XRay для TCP/443. Наружу публикуется только `443:443/tcp`; health `:8081` и StatsService `:10085` остаются непубличными.
- `decoy-site` собирается из `decoy-site/Dockerfile` на pinned nginx `1.29.3-alpine`. Статический сайт и nginx config входят в образ, а не монтируются с хоста. Сервис имеет только `expose: 80` и доступен как `decoy-site:80` в общей bridge-сети; публичного порта у него нет.
- Отдельных сервисов `node-agent`, `xray` и `log-server` нет. Docker socket, Docker CLI, host network и host-path mount для decoy не используются.

Agent, дочерний XRay и nginx пишут в stdout/stderr. Docker `local` logging для каждого сервиса ограничен `max-size: 100m` и `max-file: 10`, поэтому локальная ротация не требует дополнительного контейнера. Это не меняет Control Plane: его `docker-compose.control.yml` по-прежнему использует syslog в собственный log-server, `logrotate` со сжатием и named volume `logs`. Логи между хостами не централизованы.

### 7.3. Краткое отличие legacy Minikube

`deploy/k8s/minikube/` — **demo-манифесты**, а не production Kubernetes-платформа и не описание текущего VPN Compose. Они используют локальные образы (`imagePullPolicy: Never`), ingress-nginx без TLS redirect, одну реплику панели и PostgreSQL StatefulSet с PVC.

Legacy VPN demo объединяет agent и XRay в один Pod с `hostNetwork`, `hostPort: 443` и NodePort 30443. В этом отдельном пути применяется `KUBERNETES_MODE=1`: agent пишет в shared `emptyDir`, а shell-wrapper в XRay-контейнере следит за mtime и перезапускает процесс. Статистика в legacy-режиме не собирается. Backup и log-server из Compose здесь не развёрнуты. Для production Kubernetes нужен новый манифест по модели `vpn-node` + `decoy-site`, без переноса demo host networking и wrapper как готового решения.

## 8. Security и trust boundaries

- **Внешняя граница:** предполагается TLS termination на NPM и WSS для агента. Внутри Compose панель принимает обычный HTTP/WS, поэтому безопасность зависит от правильной маршрутизации и изоляции сети.
- **Пользователи и администраторы:** оба контура используют HS256, access TTL 15 минут и refresh TTL 7 дней, но issuer/audience и secrets различаются: `vpn-user`/`JWT_SECRET` и `vpn-admin`/`ADMIN_JWT_SECRET`. `userAuthMW` и `adminAuthMW` проверяют тип/issuer/audience токена и каждый раз загружают актуальные status/role из соответствующей БД; customer token не принимается admin middleware и наоборот. Admin-only проверки выполняются на backend.
- **Refresh:** ротация и logout отзывают серверную сессию по SHA-256-хешу токена в соответствующей `auth_sessions`: customer в `vpn_service`, admin в `vpn_admin`. UI сохраняют access и refresh через Zustand `persist` в browser storage, а не в HttpOnly-cookie; это увеличивает последствия XSS.
- **Первичный доступ:** `/api/v1/auth/register` создаёт только первого администратора в `vpn_admin`; последующих customers создаёт администратор или OAuth/Telegram flow в `vpn_service`. Для auth POST включён процессный fixed-window limit 10 запросов в минуту на IP, размер HTTP body ограничен 1 MiB.
- **Агент:** аутентифицируется отдельным node token в первом `hello`, а не пользовательским JWT. Для защиты токена и REALITY private key внешний канал должен быть WSS.
- **Публичная подписка:** владение `/sub/{token}` достаточно для получения VLESS UUID и параметров подключения. Ссылку нужно считать секретом; механизма её ротации в API нет.
- **PostgreSQL:** `vpn_service` содержит REALITY private keys, subscription tokens, customer refresh/node-token hashes; `vpn_admin` — password hashes и admin refresh sessions. Разные DB roles ограничивают доступ приложения, но обе БД находятся на одном PostgreSQL-хосте: его компрометация затрагивает оба контура.
- **VPN-хост:** Compose-агент не получает Docker socket и не может через него управлять хостом. Nonroot `vpn-node` имеет только `NET_BIND_SERVICE`; XRay и decoy используют bridge-network вместо host network, а единственный публичный listener — TCP/443. При этом named volume ноды содержит REALITY private key и активные UUID, поэтому компрометация контейнера всё равно требует revoke/rotation секретов ноды.
- **Секреты примеров:** Compose требует отдельные service/admin PostgreSQL и JWT secrets через `.env`; production validation проверяет оба JWT secret, различие DSN/secrets и отсутствие default DB credentials. Minikube содержит явно development credentials и payment stub. Эти проверки сами по себе не создают секреты, политики доступа или TLS.

## 9. Приоритетные ограничения production readiness

Список намеренно ограничен архитектурными блокерами, а не всеми найденными дефектами.

1. **P0 — нет реального платёжного контура.** `CreatePayment` не вызывается в покупке, Platega не проверяет оплату, нет invoice/webhook/idempotency. Default stub активирует доступ без денег; при этом production validation запрещает stub, поэтому готовой production-комбинации провайдера сейчас нет.
2. **P0 — защищённая выдача QR/file требует доработки.** Браузерные API используют same-origin rewrites во внутренний `panel-api`, а `/sub/{token}` проксируется через user UI. Однако QR и file download в UI открываются обычными `<img>`/`<a>` без Bearer-заголовка, а backend требует JWT. Нужен проверенный способ выдачи защищённых файлов.
3. **P0 — поставляемые конфигурации не являются production TLS/bootstrap baseline.** XRay и decoy nginx закреплены по версиям, но NPM по-прежнему использует mutable `latest`, а Proxy Hosts настраиваются вручную. Нужны фиксация остальных версий, firewall и воспроизводимый bootstrap; бэкапы по-прежнему хранятся локально.
4. **P1 — control plane не масштабируется горизонтально.** Agent Hub и auth rate limiter находятся в памяти процесса; maintenance запускается в каждой панели. Для нескольких реплик нужны distributed routing/pub-sub либо выделенный coordinator, лидерство фоновых задач и внешний rate limiting.
5. **P1 — жизненный цикл конфигурации не полностью durable.** Revision/hash, `applied`/`failed`, atomic write, config test и last-known-good реализованы, но durable outbox отсутствует, а HTTP-операция не ждёт acknowledgement. Каждое применение новой revision в Compose перезапускает дочерний XRay, что может прерывать существующие подключения.
6. **P1 — отказоустойчивость доступа ограничена.** Выбор первой online-ноды по стране не является балансировкой или автоматическим failover уже выданных клиентов. Метрики загрузки и capacity-aware scheduling отсутствуют, а online основан на живом WS/heartbeat, не на проверке клиентского VPN-подключения.
7. **P1 — эксплуатационная надёжность не доказана.** Логи и backup локальны, внешняя копия и проверка восстановления не автоматизированы; alerting и централизованные метрики отсутствуют. Учёт трафика best-effort, в legacy Minikube он отключён, `audit_log` не наполняется.
8. **P2 — клиентский и маскировочный контур не завершены.** Sing-box response нужно встраивать в полный клиентский конфиг самостоятельно. Версионируемый decoy и nginx config реализованы, но внешнее поведение REALITY fallback при сканировании ещё нужно проверить интеграционным тестом на ноде.
9. **P2 — XHTTP и каскадная маршрутизация не реализованы.** Текущие generator, VLESS URI и sing-box fragment рассчитаны на TCP, а XRay-конфигурация использует только direct `freedom`. Для каскада нужны route model, отдельные служебные доступы и cascade outbounds; XHTTP дополнительно потребует согласованных изменений generator, URI, sing-box и тестов.

## 10. Карта репозитория

| Путь | Содержимое |
|---|---|
| `backend/cmd/panel/` | Composition root панели: config, миграции, storage, repositories, Hub, maintenance, HTTP server |
| `backend/cmd/agent/` | Node-agent: WS reconnect, heartbeat, stats, supervisor XRay, проверка и применение конфига |
| `backend/internal/server/` | Маршруты `/api/v1`, `/health`, `/sub/{token}` и wiring handlers |
| `backend/internal/auth/`, `middleware/` | JWT, OAuth/Telegram, refresh-сессии, RBAC, rate limit |
| `backend/internal/billing/`, `offerings/`, `payments/` | Подписки, активация, тарифы, maintenance, payment stub и Platega skeleton |
| `backend/internal/devices/`, `subscription/` | Устройства и лимиты, VLESS URI, QR, файлы и публичная подписка |
| `backend/internal/nodes/`, `agentstream/` | Node registry, enroll token, in-memory Hub и WS-протокол с acknowledgement |
| `backend/internal/xray/` | Полный XRay config, REALITY keys и stats parser |
| `backend/internal/users/`, `traffic/` | Администрирование пользователей и хранение статистики |
| `backend/internal/storage/` | PostgreSQL/Redis clients и SQL-миграции |
| `frontend/user/` | Next.js User UI: `app/`, `components/`, `lib/api.ts`, auth store |
| `frontend/admin/` | Отдельный Next.js Admin UI с аналогичной структурой |
| `deploy/docker-compose.control.yml` | Control plane, NPM, syslog log-server и backup |
| `deploy/docker-compose.vpn.yml` | Ровно `vpn-node` и `decoy-site`, Docker local logs на VPN VPS |
| `deploy/npm/`, `backup/`, `log-server/` | Ручная настройка ingress и вспомогательные контейнеры Control Plane |
| `deploy/k8s/minikube/` | Legacy демонстрационные Kubernetes-манифесты |
| `decoy-site/` | Версионируемый статический сайт, nginx config и Dockerfile |
| `docs/` | План, реализация, целевая архитектура и настоящее описание текущего кода |
| `.github/workflows/`, `.gitlab-ci.yml` | CI build/test и ручные deployment jobs |

---

Документ описывает **наличие и связи кода**, а не сертификат его работоспособности. Наличие handler, UI-страницы, unit-теста или Compose-манифеста **не равно пройденному E2E**. Перед production необходимо отдельно проверить чистое развёртывание, публичные маршруты и TLS, покупку с реальным провайдером, выдачу и импорт конфигов, VPN-подключение, reconnect, отзыв доступа и восстановление из backup.
