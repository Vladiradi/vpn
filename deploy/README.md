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
- `postgres` — PostgreSQL 16
- `redis` — Redis 7
- `panel-api` — Go backend
- `npm` — Nginx Proxy Manager (ingress + TLS)

### Резервное копирование и проверка восстановления

При запущенном локальном control stack создайте разовый backup без запуска дополнительных зависимостей и посмотрите список файлов:

```bash
cd deploy
docker compose -f docker-compose.control.yml run --rm --no-deps \
  backup /backup/run.sh backup
docker compose -f docker-compose.control.yml exec backup \
  sh -c 'ls -1t /backups/vpn_*.sql.gz'
```

Для проверки восстановления выберите файл из списка и задайте его полный путь внутри контейнера:

```bash
BACKUP_FILE=/backups/vpn_YYYYMMDD_HHMMSS.sql.gz
```

**Восстанавливайте только в отдельную, специально созданную пустую БД. Никогда не указывайте текущую рабочую БД (`POSTGRES_DB`) как цель.** В примере создаётся новая `vpn_restore_verify` из `template0`; команда завершится ошибкой, если такая БД уже существует, и не удаляет её:

```bash
docker compose -f docker-compose.control.yml exec postgres \
  sh -c 'createdb -U "$POSTGRES_USER" --template=template0 vpn_restore_verify'
docker compose -f docker-compose.control.yml run --rm --no-deps \
  backup /backup/restore-verify.sh "$BACKUP_FILE" vpn_restore_verify
```

`restore-verify.sh` проверяет gzip-архив, отклоняет отсутствующую или непустую целевую БД, а также БД источника. Восстановление выполняется в одной транзакции с `ON_ERROR_STOP=1`. После успеха можно проверить объекты в изолированной БД:

```bash
docker compose -f docker-compose.control.yml exec postgres \
  sh -c 'psql -U "$POSTGRES_USER" -d vpn_restore_verify -c "\dt"'
```

### Логи

Логи **не хранятся в PostgreSQL** и **не в Docker internal json-file**. Все контейнеры отправляют логи по syslog в отдельный контейнер `log-server`, который пишет их в named volume `logs` (`/var/log/vpn/<service>.log`).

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

```bash
cd deploy
docker compose -f docker-compose.vpn.yml up -d
```

Перед запуском создайте `.env`:

```env
PANEL_URL=https://panel.example.com
NODE_TOKEN=<enroll-token-from-admin-panel>
NODE_PUBLIC_IP=<this-vps-public-ip>
```

VPN-нода также отправляет логи в локальный `log-server`.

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
