# Архитектура VPN-сервиса

Этот документ описывает фактическое состояние рабочего дерева: реализованные пути в коде и поставляемые конфигурации. `PLAN.md`, `REALIZATION.md` и `TARGET_ARCHITECTURE.md` описывают замысел и целевое состояние; здесь они не используются как доказательство готовности.

## 1. Краткое резюме и статус MVP

Система состоит из **модульного Go-монолита `panel-api`**, отдельного процесса **`node-agent`**, двух независимых **Next.js UI** и VPN-нод на **XRay**. Панель управляет пользователями, тарифами, подписками, устройствами и желаемой конфигурацией нод. Агент получает эту конфигурацию и применяет её к локальному XRay.

**PostgreSQL — источник истины.** VPN-трафик пользователей идёт напрямую между клиентом и XRay на VPN-ноде по **VLESS + REALITY, TCP/443**; через панель, PostgreSQL или Redis он не проходит.

В коде реализованы следующие MVP-функции:

- первичная регистрация администратора, вход по паролю, опциональные Google/Telegram Login;
- access/refresh JWT с ротацией refresh-токена и сохранением его хеша в PostgreSQL;
- CRUD пользователей, тарифов (`offerings`), нод и просмотр подписок;
- создание `pending`-подписки, активация через payment stub или вручную администратором;
- атомарная активация подписки с созданием связанного VLESS-устройства;
- выдача VLESS URI, QR и публичной ссылки `/sub/{token}`;
- исходящее WebSocket-подключение агента, heartbeat, полная синхронизация XRay-конфига и сбор статистики;
- отзыв устройств при блокировке пользователя и фоновое истечение подписок: `billing.Maintenance` запущен в `panel-api` и выполняется сразу при старте, затем каждую минуту.

Это **каркас MVP, а не production-ready сервис**. Реальная оплата отсутствует: stub всегда подтверждает платёж, Platega остаётся skeleton без реальных API-вызовов. Каталог `decoy-site` содержит только README, а не маскирующий сайт. Sing-box JSON является **outbound-фрагментом**, а не готовой конфигурацией клиента. Манифесты Minikube предназначены для локальной демонстрации.

## 2. Архитектурные принципы и границы

### 2.1. Модульный монолит вместо распределённого backend

`panel-api` объединяет auth, billing, offerings, users, devices, nodes, subscription, traffic и Agent Hub в одном процессе. Домены разделены пакетами `backend/internal/*`, PostgreSQL-доступ вынесен в repository-слои, платёжный провайдер скрыт за `payments.Provider`. Отдельных billing-, user- или node-микросервисов нет.

`node-agent` — другой исполняемый файл из того же Go-модуля, а не вторая роль `panel-api` внутри одного процесса. Общие типы WS-протокола и генератор XRay-конфигурации находятся в `internal/agentstream` и `internal/xray`.

### 2.2. Control plane и data plane

- **Control plane:** NPM, два UI, `panel-api`, PostgreSQL, Redis, локальные log-server и backup. Отвечает за identity, коммерческое состояние, выдачу доступов и желаемую конфигурацию.
- **Data plane:** отдельный VPS с `node-agent`, XRay и decoy-контейнером. Отвечает за реальное VPN-соединение и локальные метрики XRay.
- Панель не открывает входящее управляющее соединение к ноде. Агент сам устанавливает исходящий WS/WSS к `PANEL_URL`; ответы и `config` идут по уже открытому каналу.
- Потеря связи с панелью не означает немедленную остановку XRay: последний применённый конфиг остаётся локально. При переподключении панель снова отправляет полный снимок конфигурации.

### 2.3. Желаемое состояние и доставка конфигурации

PostgreSQL хранит желаемое состояние доступов. Для каждой синхронизации панель заново читает ноду и разрешённые устройства, строит **полный** XRay `config.json` и отправляет его агенту. В список клиентов попадают только неотозванные и включённые устройства активных пользователей; для устройств с подпиской также проверяются её статус, срок и лимит трафика.

Доставка push является **best-effort**: ошибка отправки после активации или отзыва логируется, но не откатывает уже зафиксированное состояние БД. Механизм восстановления — повторный push при следующем изменении и обязательная синхронизация при reconnect агента. Durable outbox, подтверждение применения и версия конфигурации отсутствуют.

### 2.4. Фактическая роль Redis и масштабирование панели

Redis сейчас **не хранит сессии, не является кешем доменных данных, очередью или pub/sub-шиной**. Код только выполняет `PING` при старте и в `/health`; поэтому Redis фактически является startup/health dependency. Refresh-сессии и их revocation находятся в PostgreSQL.

Agent Hub — in-memory map `node_id -> WebSocket` внутри одного `panel-api`. Поэтому **без дополнительной распределённой обвязки панель одноэкземплярная**: реплика, принявшая HTTP-запрос, не видит WS-подключения к другой реплике. In-memory rate limiter также имеет только процессную область действия.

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
        PG[("PostgreSQL<br/>источник истины")]
        Redis[("Redis<br/>только PING")]
    end

    subgraph DP["Data plane — публичный VPN VPS / Compose"]
        Agent["node-agent<br/>исходящее управление"]
        subgraph XRayContainer["Контейнер xray"]
            XRay["XRay<br/>VLESS + REALITY + TCP :443<br/>direct freedom"]
        end
        subgraph DecoyContainer["Отдельный контейнер decoy-site"]
            Decoy["Nginx :80<br/>сейчас заглушка"]
        end
    end

    Browser -->|"HTTPS: страницы, /api/v1, /sub"| NPM
    NPM -->|"HTTP :3000"| UserUI
    NPM -->|"HTTP :3000"| AdminUI
    NPM -->|"HTTP и WebSocket :8080"| Panel
    UserUI -.->|"опциональный Next.js rewrite /api"| Panel
    AdminUI -.->|"опциональный Next.js rewrite /api"| Panel

    Panel -->|"SQL: доменные данные, refresh-сессии, трафик"| PG
    Panel -->|"PING при старте и /health"| Redis

    Agent -.->|"исходящий WS/WSS: hello, heartbeat, stats"| Panel
    Panel -.->|"config по открытому WS"| Agent
    Agent -.->|"config.json, restart, statsquery"| XRay
    Client ==>|"VPN: VLESS + REALITY + TCP<br/>публичный IP VPS :443"| XRay
    XRay ==>|"direct freedom"| Internet
    XRay -.->|"fallback HTTP :80"| Decoy
```

NPM на control VPS и XRay на VPN VPS оба используют внешний порт 443, но это разные хосты и разные потоки. Конкретные Proxy Hosts в NPM настраиваются вручную; декларативной конфигурации маршрутов в репозитории нет.

Оба Next.js приложения содержат rewrite `/api/* -> NEXT_PUBLIC_API_URL/api/*`. Однако клиентский `API_BASE_URL` также использует эту переменную: при непустом значении браузер обращается к нему напрямую, минуя same-origin rewrite. Это важно для фактической Compose-конфигурации и разобрано в ограничениях ниже.

### 3.1. Путь пользовательского VPN-трафика

Это фактический direct-маршрут текущего MVP. Клиент подключается напрямую к публичному IP VPN VPS; выход в Internet выполняет XRay через `freedom`.

```mermaid
flowchart LR
    App["Клиентское приложение<br/>VLESS + REALITY + TCP"]
    HTTPClient["Обычный не-VPN HTTP-клиент"]
    Internet["Internet"]

    subgraph VPS["Публичный VPN VPS"]
        subgraph XRayContainer["Контейнер xray"]
            Inbound["VLESS inbound + REALITY<br/>публичный IP VPS :443"]
            Routing["XRay routing<br/>direct freedom"]
            Inbound --> Routing
        end
        subgraph DecoyContainer["Отдельный контейнер decoy-site"]
            Decoy["Nginx :80<br/>контент пока не реализован"]
        end
    end

    App ==>|"VLESS + REALITY + TCP :443"| Inbound
    Routing ==>|"Прямой выход в Internet"| Internet
    Inbound -.->|"Неавторизованный TLS / не-VLESS fallback<br/>HTTP :80"| Decoy
    HTTPClient -->|"Обычный HTTP :80"| Decoy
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
| `node-agent` | WS reconnect, hello/heartbeat/stats, запись конфига, restart XRay | Отдельный `cmd/agent`; Docker API через socket; локальный `/health` на 8081 не проверяет состояние XRay или WS |
| User UI | Вход, выбор offering, stub-оплата, кабинет, отображение доступов | Next.js 16.3.4, React 19.2.8, TypeScript, App Router, TanStack Query, Zustand, Tailwind 4 |
| Admin UI | Пользователи, ноды, offerings, подписки, трафик | Тот же отдельный Next.js-стек; полномочия всё равно проверяются на backend |
| PostgreSQL | Пользователи, refresh-сессии, тарифы, подписки, устройства, ноды, статистика | PostgreSQL 16 в Compose; pgx pool; миграции embedded и запускаются при старте панели |
| Redis | Техническая зависимость запуска и health | Redis 7; доменных операций чтения/записи в коде нет |
| NPM | Внешний HTTP/HTTPS ingress и WebSocket upgrade | Nginx Proxy Manager, ручная настройка Proxy Hosts и Let's Encrypt |
| XRay | VLESS + REALITY inbound и исходящий freedom | TCP/443, локальный StatsService на 127.0.0.1:10085, полный конфиг генерируется панелью |
| decoy-site | Fallback для не-VLESS подключений | Nginx на VPN VPS; XRay fallback настроен на HTTP/80, контент сайта не реализован |
| log-server / backup | Локальные эксплуатационные файлы | syslog + logrotate в named volume; `pg_dump` в named volume на control VPS, retention 7 копий |

Dockerfiles UI используют Node 20 и Next.js standalone output. Backend runtime — distroless nonroot, но это не устраняет привилегии, которые агент получает через Docker socket на VPN-хосте.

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
    participant X as "XRay"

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
    H->>A: Полный XRay config по WS
    A->>X: Записать конфиг и перезапустить XRay
    P-->>UI: status=paid и активная подписка
    UI->>P: GET device config с Bearer JWT
    P-->>UI: VLESS URI и sing-box outbound-фрагмент

    Note over P,Pay: CreatePayment в HTTP-потоке не вызывается; webhook и запись платежа отсутствуют.
    Note over P,A: Ошибка push только логируется; активация в PostgreSQL уже завершена.
```

Выбор ноды через `FindByCountry` — это `ORDER BY created_at LIMIT 1` среди online-нод нужной страны, **не балансировка нагрузки**. Жёсткие лимиты создания устройств не учитывают реальную загрузку CPU, сети или число активных VPN-сессий.

При активации создаётся одно связанное устройство и генерируется `subscription_token`. Публичный `/sub/{token}` без JWT отдаёт VLESS URI либо тот же sing-box fragment по User-Agent, но только для активной и неистёкшей подписки в пределах лимита. Доступ по этой ссылке является bearer-доступом.

### 5.2. Подключение ноды и синхронизация конфигурации

```mermaid
sequenceDiagram
    participant A as "node-agent"
    participant P as "panel-api / WS handler"
    participant DB as "PostgreSQL"
    participant H as "Agent Hub in-memory"
    participant X as "XRay"

    A->>P: Исходящий WS/WSS /api/v1/nodes/stream
    A->>P: hello: enroll token, public_ip, version
    P->>DB: Найти ноду по SHA-256(token)
    DB-->>P: Нода найдена
    P->>DB: status=online, last_seen_at=NOW()
    P->>H: Register(node_id, WebSocket)
    P->>DB: Загрузить REALITY-параметры и разрешённые устройства
    P->>A: config: полный снимок XRay
    A->>A: Записать /data/xray/config.json
    alt Docker Compose
        A->>X: Найти контейнер и restart через Docker socket
    else Minikube
        A->>X: Обновить shared volume; wrapper перезапускает XRay
    end
    loop Каждые 10 секунд
        A->>P: heartbeat
        P->>DB: Обновить online и last_seen_at
    end
    Note over A,P: После разрыва агент ждёт 5 секунд и переподключается; панель помечает ноду offline.
    Note over P,X: Изменение ноды, выдача или отзыв доступа вызывают новый полный снимок, а не патч клиента.
```

При создании ноды plaintext enroll token возвращается администратору один раз; в `nodes.api_token` сохраняется его SHA-256. REALITY keypair и short IDs генерируются панелью при обновлении конфигурации ноды, если ещё не заданы.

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
        A->>X: docker exec xray api statsquery -reset=true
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
    Note over A,X: В KUBERNETES_MODE=1 сбор статистики через Docker API отключён.
```

Учёт трафика best-effort: это не отдельная metering-система с идемпотентными событиями и сверкой. Приём статистики и изменение доступа асинхронны относительно VPN-трафика.

## 6. Основные сущности

Ниже компактная рабочая модель; перечислены не все служебные поля.

```mermaid
erDiagram
    USERS ||--o{ AUTH_SESSIONS : "имеет"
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
- `auth_sessions.refresh_token_hash` поддерживает ротацию и отзыв; Redis в этом не участвует.
- `audit_log` создаётся начальной миграцией, но текущий backend не записывает в него события: полноценного аудита действий нет.

## 7. Развёртывание

### 7.1. Docker Compose: control plane

`deploy/docker-compose.control.yml` поднимает `panel-api`, PostgreSQL, Redis, оба UI, NPM, log-server и backup в общей bridge-сети. Порты PostgreSQL, Redis, panel и UI опубликованы только на `127.0.0.1`; NPM публикует 80, 443 и 81 на внешних интерфейсах.

При старте панель сначала применяет миграции, затем требует доступные PostgreSQL и Redis. `/health` также проверяет оба хранилища. Данные PostgreSQL, сертификаты/NPM, логи и backup находятся в Docker named volumes.

Backup делает `pg_dump` при запуске контейнера и далее по cron, по умолчанию ежедневно в 03:00, и хранит семь последних копий. **Backup локален на том же control VPS**, без S3 или другого внешнего хранилища.

### 7.2. Docker Compose: VPN node

`deploy/docker-compose.vpn.yml` запускается отдельно на каждом VPN VPS:

- `node-agent` получает `PANEL_URL`, `NODE_TOKEN`, `NODE_PUBLIC_IP`, монтирует `/var/run/docker.sock` и named volume `/data/xray`;
- `xray` работает с `network_mode: host`, читает общий volume как `/etc/xray` и слушает TCP/443;
- `decoy-site` — Nginx с host network и read-only монтированием `decoy-site/`;
- отдельный log-server пишет логи этой ноды в её локальный named volume.

Логи control plane и VPN-нод **не централизованы между хостами**: каждый Compose-стек имеет собственный локальный log-server. Ротация настроена по размеру 100 MB с десятью архивами и сжатием.

### 7.3. Краткое отличие Minikube

`deploy/k8s/minikube/` — **demo-манифесты**, а не production Kubernetes-платформа. Они используют локальные образы (`imagePullPolicy: Never`), ingress-nginx без TLS redirect, одну реплику панели и PostgreSQL StatefulSet с PVC.

VPN demo объединяет agent и XRay в один Pod с `hostNetwork`, `hostPort: 443` и NodePort 30443. Вместо Docker socket применяется `KUBERNETES_MODE=1`: agent пишет в shared `emptyDir`, shell-wrapper в XRay-контейнере следит за mtime и перезапускает процесс. Статистика в этом режиме не собирается. Backup и log-server из Compose здесь не развёрнуты.

## 8. Security и trust boundaries

- **Внешняя граница:** предполагается TLS termination на NPM и WSS для агента. Внутри Compose панель принимает обычный HTTP/WS, поэтому безопасность зависит от правильной маршрутизации и изоляции сети.
- **Пользователи и администраторы:** JWT HS256, access TTL 15 минут, refresh TTL 7 дней. Middleware проверяет тип токена и каждый раз загружает актуальные role/status пользователя из PostgreSQL. Admin-only проверки выполняются на backend.
- **Refresh:** ротация и logout отзывают серверную сессию по SHA-256-хешу токена. Однако UI сохраняет access и refresh через Zustand `persist` в browser storage, а не в HttpOnly-cookie; это увеличивает последствия XSS.
- **Первичный доступ:** `/auth/register` создаёт только первого администратора; последующих пользователей создаёт администратор или OAuth/Telegram flow. Для auth POST включён процессный fixed-window limit 10 запросов в минуту на IP, размер HTTP body ограничен 1 MiB.
- **Агент:** аутентифицируется отдельным node token в первом `hello`, а не пользовательским JWT. Для защиты токена и REALITY private key внешний канал должен быть WSS.
- **Публичная подписка:** владение `/sub/{token}` достаточно для получения VLESS UUID и параметров подключения. Ссылку нужно считать секретом; механизма её ротации в API нет.
- **PostgreSQL:** содержит REALITY private keys, subscription tokens, хеши refresh/node-токенов и учётные данные пользователей. Компрометация БД затрагивает как control plane, так и выданные VPN-доступы.
- **VPN-хост:** Docker socket у агента — граница высокого доверия к панели и процессу агента; host network у XRay и decoy увеличивает последствия компрометации контейнера.
- **Секреты примеров:** Compose требует задать PostgreSQL/JWT secrets через `.env`; Minikube содержит явно development credentials и payment stub. Проверка production-конфига отклоняет известные небезопасные значения только при `APP_ENV=production`; сама по себе она не создаёт секреты, политики доступа или TLS.

## 9. Приоритетные ограничения production readiness

Список намеренно ограничен архитектурными блокерами, а не всеми найденными дефектами.

1. **P0 — нет реального платёжного контура.** `CreatePayment` не вызывается в покупке, Platega не проверяет оплату, нет invoice/webhook/idempotency. Default stub активирует доступ без денег; при этом production validation запрещает stub, поэтому готовой production-комбинации провайдера сейчас нет.
2. **P0 — защищённая выдача QR/file требует доработки.** Браузерные API используют same-origin rewrites во внутренний `panel-api`, а `/sub/{token}` проксируется через user UI. Однако QR и file download в UI открываются обычными `<img>`/`<a>` без Bearer-заголовка, а backend требует JWT. Нужен проверенный способ выдачи защищённых файлов.
3. **P0 — поставляемые конфигурации не являются production TLS/bootstrap baseline.** NPM admin порт 81 ограничен loopback, но используются mutable `latest`-образы NPM/XRay, а Proxy Hosts настраиваются вручную. Нужны фиксация версий, firewall и воспроизводимый bootstrap; бэкапы по-прежнему хранятся локально.
4. **P1 — control plane не масштабируется горизонтально.** Agent Hub и auth rate limiter находятся в памяти процесса; maintenance запускается в каждой панели. Для нескольких реплик нужны distributed routing/pub-sub либо выделенный coordinator, лидерство фоновых задач и внешний rate limiting.
5. **P1 — нет подтверждённого жизненного цикла конфигурации.** Push не имеет ACK от XRay, сохранённой версии, durable retry или статуса применения; ошибка после commit видна только в логе. Каждое применение в Compose перезапускает XRay, что может прерывать существующие подключения.
6. **P1 — отказоустойчивость доступа ограничена.** Выбор первой online-ноды по стране не является балансировкой или автоматическим failover уже выданных клиентов. Метрики загрузки и capacity-aware scheduling отсутствуют, а online основан на живом WS/heartbeat, не на проверке клиентского VPN-подключения.
7. **P1 — эксплуатационная надёжность не доказана.** Логи и backup локальны, внешняя копия и проверка восстановления не автоматизированы; alerting и централизованные метрики отсутствуют. Учёт трафика best-effort, в Minikube он отключён, `audit_log` не наполняется.
8. **P2 — клиентский и маскировочный контур не завершены.** Sing-box response нужно встраивать в полный клиентский конфиг самостоятельно. Decoy имеет только README, хотя Compose и XRay fallback уже описаны; правдоподобный контент и поведение при сканировании нужно реализовать и проверить отдельно.
9. **P2 — XHTTP и каскадная маршрутизация не реализованы.** Текущие generator, VLESS URI и sing-box fragment рассчитаны на TCP, а XRay-конфигурация использует только direct `freedom`. Для каскада нужны route model, отдельные служебные доступы и cascade outbounds; XHTTP дополнительно потребует согласованных изменений generator, URI, sing-box и тестов.

## 10. Карта репозитория

| Путь | Содержимое |
|---|---|
| `backend/cmd/panel/` | Composition root панели: config, миграции, storage, repositories, Hub, maintenance, HTTP server |
| `backend/cmd/agent/` | Отдельный node-agent: WS reconnect, heartbeat, stats, применение конфига |
| `backend/internal/server/` | Маршруты `/api/v1`, `/health`, `/sub/{token}` и wiring handlers |
| `backend/internal/auth/`, `middleware/` | JWT, OAuth/Telegram, refresh-сессии, RBAC, rate limit |
| `backend/internal/billing/`, `offerings/`, `payments/` | Подписки, активация, тарифы, maintenance, payment stub и Platega skeleton |
| `backend/internal/devices/`, `subscription/` | Устройства и лимиты, VLESS URI, QR, файлы и публичная подписка |
| `backend/internal/nodes/`, `agentstream/` | Node registry, enroll token, in-memory Hub и WS-протокол |
| `backend/internal/xray/`, `dockerctl/` | Полный XRay config, REALITY keys, stats parser, Docker API |
| `backend/internal/users/`, `traffic/` | Администрирование пользователей и хранение статистики |
| `backend/internal/storage/` | PostgreSQL/Redis clients и SQL-миграции |
| `frontend/user/` | Next.js User UI: `app/`, `components/`, `lib/api.ts`, auth store |
| `frontend/admin/` | Отдельный Next.js Admin UI с аналогичной структурой |
| `deploy/docker-compose.control.yml` | Control plane, NPM, локальные логи и backup |
| `deploy/docker-compose.vpn.yml` | Agent, XRay, decoy и локальные логи VPN VPS |
| `deploy/npm/`, `backup/`, `log-server/` | Ручная настройка ingress и вспомогательные контейнеры |
| `deploy/k8s/minikube/` | Демонстрационные Kubernetes-манифесты |
| `decoy-site/` | Только описание требований к маскирующему сайту |
| `docs/` | План, реализация, целевая архитектура и настоящее описание текущего кода |
| `.github/workflows/`, `.gitlab-ci.yml` | CI build/test и ручные deployment jobs |

---

Документ описывает **наличие и связи кода**, а не сертификат его работоспособности. Наличие handler, UI-страницы, unit-теста или Compose-манифеста **не равно пройденному E2E**. Перед production необходимо отдельно проверить чистое развёртывание, публичные маршруты и TLS, покупку с реальным провайдером, выдачу и импорт конфигов, VPN-подключение, reconnect, отзыв доступа и восстановление из backup.
