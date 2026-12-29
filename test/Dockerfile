# Debian 13 with the programs of MOS that Log Keeper meets, and MOS's own rsyslog
# files from mos-nas/mos-rootfs at a fixed commit. imklog is switched off: in a
# container it would read the kernel log of the machine that runs the tests.
FROM debian:13-slim
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends rsyslog netcat-openbsd jq shellcheck curl ca-certificates e2fsprogs >/dev/null
RUN set -eu; u=https://raw.githubusercontent.com/mos-nas/mos-rootfs/d720736/rootfs_files/etc; \
    rm -f /etc/rsyslog.d/*; \
    curl -sSfL -o /etc/rsyslog.conf $u/rsyslog.conf; \
    for f in 50-dhclient 51-smartd 52-mergerfs; do curl -sSfL -o /etc/rsyslog.d/$f.conf $u/rsyslog.d/$f.conf; done; \
    sed -i 's/^module(load="imklog")/#&/' /etc/rsyslog.conf; \
    grep -q '^#module(load="imklog")' /etc/rsyslog.conf; mkdir -p /var/spool/rsyslog
COPY --chmod=755 rsyslog.init /etc/init.d/rsyslog
