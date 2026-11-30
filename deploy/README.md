# Деплой

Все сервисы запускаются через Docker Compose. На хосте не устанавливается ПО, кроме Docker.

## Control Plane (VPS 1)

```bash
cd deploy
cp .env.example .env
# Замените все секреты в .env перед запуском.
docker compose -f docker-compose.control.yml up -d
```

Для production установите `APP_ENV=production`, уникальные секреты и реальный payment provider; `PAYMENT_PROVIDER=stub` будет отклонён при запуске.

Сервисы:

- `log-server` — центральный syslog + logrotate для всех логов
- `postgres` — один PostgreSQL 16; новая установка создаёт БД `vpn_service` и `vpn_admin`
- `redis` — Redis 7
- `panel-api` — Go backend
- `npm` — Nginx Proxy Manager (ingress + TLS)
- `backup` — независимые `pg_dump` обеих БД с ротацией

### Две базы данных панели

Service API использует `POSTGRES_USER`/`POSTGRES_DB`, `DATABASE_URL` и `JWT_SECRET`. Административная часть использует отдельные `ADMIN_POSTGRES_USER`/`ADMIN_POSTGRES_DB`, `ADMIN_DATABASE_URL` и `ADMIN_JWT_SECRET`. Пароли и JWT-секреты двух частей должны быть разными. На новой установке service БД обычно называется `vpn_service`; при обновлении сохраняется фактическое имя существующей БД, пока отдельная процедура явно его не изменит.

#### Предусловия миграции существующей установки

Обновление legacy-данных выполняется только через `MigratePanel(ADMIN_DATABASE_URL, DATABASE_URL)`, после резервного копирования и проверки следующих условий для каждого `users` с `role='admin'`:

- **Должен существовать локальный пароль.** Step 2 блокирует OAuth-only legacy admin без `password_hash`: новый admin login не принимает customer OAuth/Telegram identity. До повторного запуска миграции установите пароль через контролируемую процедуру восстановления с проверкой владения учётной записью. Публичная регистрация первого администратора и customer OAuth endpoints такой процедурой не являются.
- **Администратор не должен владеть VPN-ресурсами.** Step 2 блокирует admin, на которого ссылаются `devices`, `subscriptions` или `legacy_subscriptions`. Каждый ресурс нужно заранее явно переназначить выбранному customer либо осознанно удалить через отдельную контролируемую операцию после оценки последствий для доступа и статистики. Миграция не переназначает и не удаляет такие ресурсы автоматически; нельзя полагаться на `ON DELETE CASCADE`.

При нарушении условия остановите rollout, выполните восстановление пароля или разберите ресурсы и только затем повторите `MigratePanel`. Не запускайте service `MigrateUp` напрямую: это обходит копирование admin-данных и защитный порядок Step 2.

Разделение issuer/audience намеренно требует **повторной аутентификации всех пользователей и администраторов после обновления**: старые access/refresh JWT с `vpn-panel` не принимаются новыми контурами `vpn-user` и `vpn-admin`. Скопированные admin-сессии сохраняют хеши refresh token, сроки действия и записи ротации/отзыва (`revoked_at`, `replaced_by`), но **не совместимость старых токенов**; старый refresh token нельзя использовать для входа после upgrade.

#### Инициализация ролей и баз данных

При инициализации **нового пустого** volume `pgdata` официальный entrypoint PostgreSQL создаёт service role/БД из `POSTGRES_*`, затем `postgres/initdb/10-create-admin.sh` создаёт admin role и БД. Скрипт проверяет SQL-идентификаторы, не меняет существующие role/БД и не сбрасывает их пароли или владельцев.

На существующем volume initdb-скрипты автоматически не выполняются. Смонтируйте обновлённый скрипт и задайте `ADMIN_POSTGRES_*`, но **во время ручного запуска initdb оставьте `POSTGRES_USER` и `POSTGRES_DB` равными существующим legacy role и БД**: скрипт использует их для подключения через `psql`. Не меняйте их заранее на `vpn_service`.

```bash
cd deploy
# POSTGRES_USER/POSTGRES_DB всё ещё указывают на существующие legacy role/БД.
docker compose -f docker-compose.control.yml up -d postgres
docker compose -f docker-compose.control.yml exec postgres \
  sh /docker-entrypoint-initdb.d/10-create-admin.sh
```

Команда идемпотентна по имени admin role/БД и создаёт только их. Смена `POSTGRES_USER`/`POSTGRES_DB` на `vpn_service` на существующем volume ничего не переименовывает и не создаёт service role/БД. Если существующая service БД называется `vpn`, оставьте `POSTGRES_DB=vpn` и путь `/vpn` в `DATABASE_URL` на время обновления; её переименование в `vpn_service` — отдельная операция, а не часть initdb или `MigratePanel`.

После успешного создания admin role/БД, настройки `DATABASE_URL`/`ADMIN_DATABASE_URL` на фактически существующие БД и выполнения всех предусловий выше можно запустить обновлённый стек:

```bash
docker compose -f docker-compose.control.yml up -d
```

### Резервное копирование и проверка восстановления

При запущенном локальном control stack создайте разовый backup без запуска дополнительных зависимостей и посмотрите список файлов:

```bash
cd deploy
docker compose -f docker-compose.control.yml run --rm --no-deps \
  backup /backup/run.sh backup
docker compose -f docker-compose.control.yml exec backup \
  sh -c 'ls -1t /backups/vpn_service_*.sql.gz /backups/vpn_admin_*.sql.gz'
```

`vpn_service_YYYYMMDD_HHMMSS.sql.gz` создаётся с service credentials (`PGUSER`/`PGPASSWORD`/`PGDATABASE`), а `vpn_admin_YYYYMMDD_HHMMSS.sql.gz` — с admin credentials (`ADMIN_PGUSER`/`ADMIN_PGPASSWORD`/`ADMIN_PGDATABASE`). `RETAIN_COUNT` применяется к каждому набору независимо.

Для проверки восстановления явно выберите источник `service` или `admin`, файл и новую целевую БД. Пример для admin:

```bash
BACKUP_SOURCE=admin
BACKUP_FILE=/backups/vpn_admin_YYYYMMDD_HHMMSS.sql.gz
TARGET_DATABASE=vpn_admin_restore_verify
```

Для service задайте `BACKUP_SOURCE=service`, `BACKUP_FILE=/backups/vpn_service_YYYYMMDD_HHMMSS.sql.gz` и `TARGET_DATABASE=vpn_service_restore_verify`.

**Восстанавливайте только в отдельную, специально созданную пустую БД. Никогда не указывайте `POSTGRES_DB` или `ADMIN_POSTGRES_DB` как цель.** Следующая команда создаёт цель из `template0` с владельцем, соответствующим источнику; она завершится ошибкой, если БД уже существует, и ничего не удаляет:

```bash
docker compose -f docker-compose.control.yml exec \
  -e BACKUP_SOURCE="$BACKUP_SOURCE" \
  -e TARGET_DATABASE="$TARGET_DATABASE" \
  postgres sh -c '
    case "$BACKUP_SOURCE" in
      service) owner="$POSTGRES_USER" ;;
      admin) owner="$ADMIN_POSTGRES_USER" ;;
      *) echo "Invalid BACKUP_SOURCE" >&2; exit 64 ;;
    esac
    createdb -U "$POSTGRES_USER" --owner="$owner" --template=template0 "$TARGET_DATABASE"
  '
docker compose -f docker-compose.control.yml run --rm --no-deps \
  -e BACKUP_SOURCE="$BACKUP_SOURCE" \
  backup /backup/restore-verify.sh "$BACKUP_FILE" "$TARGET_DATABASE"
```

`restore-verify.sh` использует credentials выбранного источника, проверяет gzip-архив, отклоняет отсутствующую или непустую целевую БД и обе рабочие БД. Восстановление выполняется в одной транзакции с `ON_ERROR_STOP=1`. После успеха можно проверить объекты в изолированной БД:

```bash
docker compose -f docker-compose.control.yml exec \
  -e TARGET_DATABASE="$TARGET_DATABASE" \
  postgres sh -c 'psql -U "$POSTGRES_USER" -d "$TARGET_DATABASE" -c "\dt"'
```

### Логи Control Plane

Логи Control Plane **не хранятся в PostgreSQL** и **не в Docker internal json-file**. Все его контейнеры отправляют логи по syslog в отдельный контейнер `log-server`, который пишет их в named volume `logs` (`/var/log/vpn/<service>.log`). Эта схема относится только к `docker-compose.control.yml`; VPN-нода использует Docker `local` logging, описанный ниже.

Ротация настроена через `logrotate` внутри `log-server`:

- `size 100M`
- `rotate 10`
- `compress`

Общий лимит ~1 GB на все логи (можно увеличить количество файлов в `deploy/log-server/logrotate.conf`).

Просмотр логов:

```bash
docker exec deploy-log-server-1 tail -f /var/log/vpn/deploy-panel-api-1.log
docker exec deploy-log-server-1 tail -f /var/log/vpn/deploy-postgres-1.log
```

## VPN Node (VPS 2+)

Перед запуском создайте `.env` рядом с Compose-файлом:

```env
PANEL_URL=https://panel.example.com
NODE_TOKEN=<enroll-token-from-admin-panel>
NODE_PUBLIC_IP=<this-vps-public-ip>
```

- `PANEL_URL` — HTTPS-адрес панели; agent преобразует его в исходящее WSS-подключение к `/api/v1/nodes/stream`.
- `NODE_TOKEN` — enroll token, выданный при создании ноды в административной панели.
- `NODE_PUBLIC_IP` — публичный IP этой VPN-ноды.

Запуск:

```bash
cd deploy
docker compose -f docker-compose.vpn.yml up -d --build
```

Compose создаёт ровно два сервиса:

- `vpn-node` — Go agent и дочерний процесс XRay в одном образе. XRay закреплён на версии `26.11.9`; agent сам проверяет конфигурацию и управляет процессом. Контейнер работает от nonroot-пользователя и получает только capability `NET_BIND_SERVICE` для TCP/443. Named volume `xray-config` монтируется в `/data/xray` и сохраняет последнюю рабочую конфигурацию.
- `decoy-site` — версионируемый nginx-образ со статическим сайтом из `decoy-site/`. Он доступен только как `decoy-site:80` во внутренней bridge-сети.

Наружу публикуется единственный порт `443:443/tcp`. Agent health `:8081`, XRay StatsService и nginx не публикуются. `/var/run/docker.sock`, Docker CLI, host network и отдельные контейнеры `xray`, `node-agent`, `log-server` на VPN-ноде не используются.

### Логи VPN Node

Agent, XRay и nginx пишут в stdout/stderr. Для обоих сервисов включён Docker `local` logging driver с `max-size: 100m` и `max-file: 10`: старые файлы автоматически ротируются, отдельный log-server не требуется.

Просмотр состояния и логов:

```bash
cd deploy
docker compose -f docker-compose.vpn.yml ps
docker compose -f docker-compose.vpn.yml logs -f vpn-node
docker compose -f docker-compose.vpn.yml logs -f decoy-site
```

Логи остаются локальными на VPN VPS и не отправляются в syslog Control Plane.

## Minikube (локальный Kubernetes)

Манифесты в `deploy/k8s/minikube/`:

```bash
cd deploy/k8s/minikube
kubectl apply -f namespace.yaml
kubectl apply -f postgres.yaml
kubectl apply -f redis.yaml
kubectl apply -f panel-api.yaml
kubectl apply -f admin-ui.yaml
kubectl apply -f user-ui.yaml
kubectl apply -f ingress.yaml
```

Подробная инструкция: `deploy/k8s/minikube/README.md`.

## CI/CD

Поддерживаются GitHub Actions и GitLab CI.

### GitHub Actions

- `.github/workflows/ci.yml` — запускается на push/PR: сборка и тесты backend, сборка user и admin UI.
- `.github/workflows/deploy.yml` — ручной деплой на VPS 1 по SSH.

Секреты:

- `VPS_HOST`
- `VPS_USER`
- `VPS_SSH_KEY`

### GitLab CI

- `.gitlab-ci.yml` — аналогичные stages: `test`, `build`, `deploy`.
- Деплой вручную (`when: manual`) на push в `main`.

Variables:

- `VPS_HOST`
- `VPS_USER`
- `VPS_SSH_KEY`

Деплой не использует S3. Код забирается с GitHub/GitLab прямо на сервер через `git pull`, затем пересобираются и перезапускаются контейнеры.

## Платежи

По умолчанию используется `PAYMENT_PROVIDER=stub` — оплата всегда успешна (для MVP).

Для подключения [platega.io](https://platega.io/en):

1. Зарегистрироваться и получить API ключ.
2. Установить переменные в `docker-compose.control.yml`:
   ```yaml
   PAYMENT_PROVIDER: "platega"
   PLATEGA_API_KEY: "your-api-key"
   PLATEGA_ENDPOINT: "https://api.platega.io/v1"
   ```
3. Реализовать реальные HTTP-вызовы в `backend/internal/payments/platega.go` (сейчас там skeleton).

Код плательщика изолирован за интерфейсом `payments.Provider`, поэтому добавить любой другой провайдер можно через новую реализацию интерфейса.
