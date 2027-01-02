<img src="images/log-keeper.png" alt="Log Keeper icon" width="96" align="right">

# Log Keeper for MOS: keep the logs after a reboot, remote syslog

Persistent logs for [MOS](https://github.com/mos-nas/mos-releases). This plugin keeps a copy of the syslog and other system logs, forwards new lines to a syslog server on another machine
(remote syslog), or both. Both parts are off until you switch them on.

## Why this plugin

MOS keeps `/var/log` in memory: after a crash, a power cut or a restart the logs are gone. So the lines that would say why the server went down are lost in the very event they describe. MOS's "persist history" setting keeps the shell history, not the logs.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-1-dark.png">
  <img src="images/screenshot-1.png" alt="Log Keeper page: the logs of earlier starts with whether each ended cleanly">
</picture>

*After a crash you can still read the logs of the start before it.*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-2-dark.png">
  <img src="images/screenshot-2.png" alt="Settings: where to keep the logs, how often to save them, and sending them to another machine">
</picture>

*Keep them on a pool, or send them to another machine as they happen.*

## Keep a copy

- **On a pool** (the folder `log-keeper`), or **a small copy on the MOS stick**.
- Kept: `syslog`, `auth` (sign-ins), `cron`, `mergerfs`, `api`, `boot`, `docker`, `nginx/error.log`. One folder for each
  start of the server, with whether it was shut down cleanly.
- Copied as soon as the pool is mounted (lines from before are included), then at the interval you choose, and at
  shutdown and restart. A crash loses the lines after the last copy.
- Size cap for all kept starts together (the oldest go first) and a number of starts. 500 MB are always left free.
- Nothing is written where the pool is not mounted, and no file is held open on it, so it can be unmounted.
- Wear and sleep: each copy with new lines writes to the pool or the stick. A hard disk set to spin down after longer
  than the interval will not sleep. The stick offers hourly at most, 6 hours by default.
- Root only. The logs can hold user names, addresses and file names.

## Send to another machine

Host, port, UDP or TCP, through MOS's own rsyslog. **No TLS**: the MOS image has no TLS driver for rsyslog, so lines
cross the network unencrypted, sign-ins included.

- Sent: what goes to `syslog` and `auth`, without cron lines and what MOS already filters out.
- Not sent: lines from before the plugin started at boot, and `api`, `docker`, `boot` and the other separate files.
- A receiver that is down never holds up the server. Over TCP up to 5000 lines wait in memory; later ones are not sent.
- "Send a test line" writes one line the same way. UDP cannot confirm arrival.
- Restarting rsyslog (when you change these settings, and at boot) can lose a line written in that moment.

## Uninstall

Takes away the plugin's rsyslog file, its minute check, its shutdown calls and its settings. **Kept logs stay** in the
folder `log-keeper` on the pool or the stick (`/boot/log-keeper`); delete them there if you do not want them.

## Install

From the MOS hub repository `https://github.com/luuvasara/mos-templates`.

## Develop

`./test.sh` runs the checks in containers against a real rsyslogd with MOS's own configuration; `./test.sh mutate`
takes one defence away at a time and expects the checks to fail. `./build.sh` makes the packages.

## Licence

GPL-2.0, see [LICENSE](LICENSE).
