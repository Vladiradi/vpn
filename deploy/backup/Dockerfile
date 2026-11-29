FROM postgres:16-alpine

RUN apk add --no-cache tzdata

WORKDIR /backup

COPY run.sh restore-verify.sh /backup/
RUN chmod +x /backup/run.sh /backup/restore-verify.sh

ENV BACKUP_DIR=/backups
ENV RETAIN_COUNT=7
ENV SCHEDULE="0 3 * * *"
ENV PGPASSWORD=""
ENV PGHOST="postgres"
ENV PGUSER="vpn_service"
ENV PGDATABASE="vpn_service"
ENV ADMIN_PGPASSWORD=""
ENV ADMIN_PGUSER="vpn_admin"
ENV ADMIN_PGDATABASE="vpn_admin"

CMD ["/backup/run.sh"]
