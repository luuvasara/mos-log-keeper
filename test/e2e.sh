#!/bin/bash
# Everything against a real rsyslogd with MOS's own configuration, in a throwaway
# privileged container without a network. /boot and /data are real file systems.
#   e2e.sh   (BIN: the test build, FLOORBIN: one with a huge free-space floor)
set -u
BIN=/usr/bin/plugins/mos-log-keeper
ok() { echo "PASS $*"; }
ko() { echo "FAIL $*"; }
is() { if [ "$2" = "$3" ]; then ok "$1 ($2)"; else ko "$1: got '$2', want '$3'"; fi; }
yes_no() { if "$@"; then echo yes; else echo no; fi; }
within() { local end=$((SECONDS + $1)); shift; until "$@"; do [ $SECONDS -lt $end ] || return 1; sleep 0.2; done; }
has() { grep -qa -- "$1" "$2" 2>/dev/null; }
q() { $BIN "$@"; }
boot() { echo "$1$1$1$1$1$1$1$1-0000-0000-0000-000000000000" >/tmp/bootid; rm -rf /run/mos-log-keeper; }
starts() { find /mnt/tank/log-keeper -mindepth 1 -maxdepth 1 -name '0*' 2>/dev/null | wc -l; }
cur() { ls -d /mnt/tank/log-keeper/0* | tail -n 1; }
due() { jq -c '.tried="2020-01-01T00:00:00Z"' /run/mos-log-keeper/seen.json >/tmp/s && cp /tmp/s /run/mos-log-keeper/seen.json; }
rspid() { cat /run/rsyslogd.pid; }
save_pool() { q save keep=pool pool=tank every=15 cap="${CAP:-200}" starts="${STARTS:-10}" send=off; }

mkdir -p /usr/bin/plugins /boot/config /boot/optional/plugins/log-keeper /mnt/tank /mnt/other /data/tank /var/log /etc/cron.d /etc/rc0.d /etc/rc6.d
cp "$BINARY" $BIN
echo '[{"name":"tank"},{"name":"other"}]' >/boot/config/pools.json
boot a
/etc/init.d/rsyslog start >/dev/null
within 10 test -s /run/rsyslogd.pid
# In a container rsyslog cannot give a new log file its group, says so and drops
# the line that made the file: each file gets one line before anything is measured.
sleep 1; for f in user.info auth.info cron.info; do logger -p $f warm-up; done; sleep 1

echo "--- off by default"
is "control: rsyslog logs with MOS's configuration" "$(logger before-anything; sleep 1; yes_no has before-anything /var/log/syslog)" yes
is "both parts are off" "$(q status | jq -r '"\(.settings.keep) \(.settings.send) \(.send)"')" "off false off"
q start; q tick
is "nothing is installed" "$(ls $BIN /etc/cron.d/mos-log-keeper /etc/rsyslog.d/90-mos-log-keeper.conf /etc/init.d/mos-log-keeper /etc/rc0.d/K01mos-log-keeper 2>/dev/null | wc -l)" 1

echo "--- a pool that is not mounted"
is "it is refused" "$(q save keep=pool pool=other cap=200 | jq -r .error | grep -c 'not mounted')" 1
is "nothing is written under /mnt" "$(find /mnt -mindepth 2 | wc -l)" 0
is "a pool MOS does not know is refused" "$(q save keep=pool pool=nope cap=200 | jq -r .error | grep -c 'no pool named')" 1
logger early-marker

echo "--- keeping on a pool"
mount --bind /data/tank /mnt/tank
logger -p auth.info auth-marker
sleep 1
is "saved with a first copy" "$(save_pool | jq -r .text | grep -c 'first copy was made')" 1
is "lines from before are in it" "$(yes_no has early-marker "$(cur)/syslog")" yes
is "and the sign-in log" "$(yes_no has auth-marker "$(cur)/auth")" yes
is "only root reads the folders and files" "$(stat -c '%u %a' /mnt/tank/log-keeper "$(cur)" "$(cur)/syslog" | tr '\n' ' ')" "0 700 0 700 0 600 "
is "the minute check and the shutdown calls are there" "$(ls /etc/cron.d/mos-log-keeper /etc/rc0.d/K01mos-log-keeper /etc/rc0.d/K04mos-log-keeper /etc/rc6.d/K01mos-log-keeper /etc/rc6.d/K04mos-log-keeper | wc -l)" 5
is "no program holds a file on the pool" "$(find /proc/[0-9]*/fd /proc/[0-9]*/cwd -lname '/mnt/tank*' 2>/dev/null | wc -l)" 0
is "so it can be unmounted" "$(yes_no umount /mnt/tank)" yes

echo "--- unmounted: nothing lands in memory, one message"
logger while-away; sleep 1
due; q tick 2>/tmp/err
is "nothing is written where the pool was" "$(find /mnt/tank -mindepth 1 | wc -l)" 0
is "the page says why" "$(q status | jq -r .problem | grep -c 'not mounted')" 1
is "a message MOS did not take is not counted" "$(jq -r .told /run/mos-log-keeper/problem.json)" false
rm -f /run/mos-notify.sock; nc -lkU /run/mos-notify.sock >/tmp/notes & NC=$!
within 5 test -S /run/mos-notify.sock
due; q tick 2>>/tmp/err
is "it is taken at the next check" "$(jq -r .told /run/mos-log-keeper/problem.json)" true
due; q tick 2>>/tmp/err; sleep 1
is "and said once" "$(grep -c 'not being kept' /tmp/notes)" 1
kill $NC
mount --bind /data/tank /mnt/tank
due; q tick
is "mounted again: the new line is added" "$(yes_no has while-away "$(cur)/syslog")" yes
is "and no old line twice" "$(grep -c early-marker "$(cur)/syslog")" 1
is "the problem is gone" "$(q status | jq -r .problem)" ""

echo "--- a sleeping disk is left alone"
stamp=$(stat -c %y "$(cur)/meta.json")
# the cron log alone, which grows from the check itself, is no reason to write
echo "cron line" >>/var/log/cron
due; q tick
is "with nothing new the pool is not written" "$(stat -c %y "$(cur)/meta.json")" "$stamp"
# a copy now, so that the interval counts from here
logger counted-from-here; sleep 1; q copy >/dev/null; stamp=$(stat -c %y "$(cur)/meta.json")
logger something-new; sleep 1
q tick
is "before the interval has passed neither" "$(stat -c %y "$(cur)/meta.json")" "$stamp"
due; q tick
is "control: with news and the interval passed it is" "$(yes_no test "$(stat -c %y "$(cur)/meta.json")" != "$stamp")" yes

echo "--- a log started anew"
: >/var/log/auth; logger -p auth.info after-truncation; sleep 1; q copy >/dev/null
is "it is added with a note" "$(grep -c -e 'started anew' -e after-truncation -e auth-marker "$(cur)/auth")" 3

echo "--- starts and how they ended"
boot b; logger in-b; sleep 1; q copy >/dev/null
is "a restart makes a new folder" "$(starts)" 2
is "the start before was not shut down" "$(q status | jq -r '[.starts[].ended] | join(" ")')" "running unclean"
logger at-shutdown; sleep 1
/etc/rc0.d/K01mos-log-keeper stop
is "the first shutdown call copies" "$(yes_no has at-shutdown "$(cur)/syslog")" yes
is "and records that a shutdown began" "$(jq -r '.[-1].how' /boot/optional/plugins/log-keeper/ends.json)" began
q tick; logger late-line; sleep 1
/etc/rc6.d/K04mos-log-keeper stop
is "the second adds the shutdown's own lines" "$(yes_no has late-line "$(cur)/syslog")" yes
boot c; q copy >/dev/null
is "and the start reads as clean" "$(q status | jq -r '[.starts[].ended] | join(" ")')" "running clean unclean"
q stop began; umount /mnt/tank
is "a pool MOS has unmounted by then is no error" "$(q stop "done"; echo $?)" 0
is "and nothing is written in its place" "$(find /mnt/tank -mindepth 1 | wc -l)" 0
mount --bind /data/tank /mnt/tank

echo "--- how many starts, how large"
mkdir /mnt/tank/log-keeper/mine
boot d; STARTS=2 save_pool >/dev/null
is "only the chosen number stays" "$(starts)" 2
is "the newest ones" "$(q status | jq -r '.starts | length')" 2
is "a folder that is not ours stays" "$(yes_no test -d /mnt/tank/log-keeper/mine)" yes
yes "a line of some length that fills the log, again and again and again" | head -c 30000000 >>/var/log/syslog
echo END-OF-LOG >>/var/log/syslog
CAP=10 save_pool >/dev/null
used() { find /mnt/tank/log-keeper -type f ! -name meta.json -printf '%s\n' | awk '{s+=$1} END {print s+0}'; }
is "all together stay under the cap" "$(yes_no test "$(used)" -le $((10 << 20)))" yes
is "with the end of the log" "$(yes_no has END-OF-LOG "$(cur)/syslog")" yes
is "and it says what was left out" "$(yes_no has 'left out here' "$(cur)/syslog")" yes
for i in 1 2 3; do yes "more and more lines in the same start of the server" | head -c 4000000 >>/var/log/syslog; echo "END-$i" >>/var/log/syslog; q copy >/dev/null; done
is "growth within one start is cut as well" "$(yes_no test "$(used)" -le $((10 << 20)))" yes
is "keeping the newest lines" "$(yes_no has END-3 "$(cur)/syslog")" yes
: >/var/log/syslog; /etc/init.d/rsyslog restart >/dev/null; sleep 1

echo "--- free space"
cp "$FLOORBIN" /tmp/floor
logger floor-test; sleep 1
is "below the floor nothing is written" "$(/tmp/floor copy | jq -r .error | grep -c 'never fills it')" 1
is "not even that line" "$(yes_no has floor-test "$(cur)/syslog")" no
q copy >/dev/null; /tmp/floor copy >/dev/null
due; q tick
is "a failure with nothing new left to copy is tried again, and clears" "$(q status | jq -r .problem)" ""

echo "--- a folder somebody else made"
mv /mnt/tank/log-keeper /mnt/tank/kept-aside
mkdir /tmp/elsewhere; ln -s /tmp/elsewhere /mnt/tank/log-keeper
is "a link is refused" "$(save_pool | jq -r .error | grep -c refused)" 1
is "and nothing goes through it" "$(find /tmp/elsewhere -mindepth 1 | wc -l)" 0
rm /mnt/tank/log-keeper; mkdir -m 777 /mnt/tank/log-keeper
is "a folder others can write is refused" "$(save_pool | jq -r .error | grep -c refused)" 1
rmdir /mnt/tank/log-keeper; mkdir /mnt/tank/log-keeper; chown 1000 /mnt/tank/log-keeper
is "one of another user too" "$(save_pool | jq -r .error | grep -c refused)" 1
rmdir /mnt/tank/log-keeper; mv /mnt/tank/kept-aside /mnt/tank/log-keeper

echo "--- look and download"
save_pool >/dev/null; logger view-marker; sleep 1; q copy >/dev/null
id=$(basename "$(cur)")
is "the end of a kept log" "$(q view pool "$id" syslog | jq -r .text | grep -c view-marker)" 1
is "the download is the file" "$(q get pool "$id" syslog | jq -r .b64 | base64 -d | md5sum)" "$(tail -c 4194304 "$(cur)/syslog" | md5sum)"
is "a name that leads out is refused" "$(q view pool ../../etc syslog | jq -r .error)$(q get pool "$id" ../meta.json | jq -r .error)" "no such kept logno such kept log"

echo "--- the stick"
boot e
is "a copy on the stick" "$(q save keep=stick every=360 cap=2 starts=3 | jq -r .text | grep -c 'first copy was made')" 1
is "in its own folder, which uninstall leaves" "$(ls /boot/log-keeper | wc -l)" 1
is "under its cap" "$(yes_no test "$(du -sb /boot/log-keeper | cut -f1)" -le $((3 << 20)))" yes
q save keep=off >/dev/null
is "off again: no check, no shutdown call" "$(ls /etc/cron.d/mos-log-keeper /etc/rc0.d/K0*mos-log-keeper /etc/init.d/mos-log-keeper 2>/dev/null | wc -l)" 0

echo "--- sending, UDP"
listen() { # udp|tcp
	: >/tmp/got
	if [ "$1" = udp ]; then nc -luk 127.0.0.1 5514 >/tmp/got 2>/dev/null & else nc -lk 127.0.0.1 5514 >/tmp/got 2>/dev/null & fi
	LP=$!; sleep 0.5
}
listen udp
is "test without sending on is refused" "$(q test | jq -r .error | grep -c 'sending is off')" 1
is "saved" "$(q save keep=off send=on host=127.0.0.1 port=5514 proto=udp | jq -r .text | grep -c Saved)" 1
is "rsyslog runs with it" "$(q status | jq -r .send)" running
text=$(q test | jq -r .text)
is "the page says UDP cannot confirm" "$(grep -c 'cannot confirm' <<<"$text")" 1
is "the test line arrives" "$(yes_no within 10 has 'Test line from' /tmp/got)" yes
logger -p auth.info auth-sent; logger -p cron.info cron-not-sent; logger last-udp
within 10 has last-udp /tmp/got
is "sign-ins are sent" "$(yes_no has auth-sent /tmp/got)" yes
is "cron lines are not" "$(yes_no has cron-not-sent /tmp/got)" no
pid=$(rspid); q start
is "an unchanged setting does not restart rsyslog" "$(rspid)" "$pid"
kill $LP; wait $LP 2>/dev/null

echo "--- sending, TCP"
listen tcp
q save keep=off send=on host=127.0.0.1 port=5514 proto=tcp >/dev/null
is "the answer does not claim arrival" "$(q test | jq -r .text | grep -c 'does not prove')" 1
is "the line arrives" "$(yes_no within 10 has 'Test line from' /tmp/got)" yes

echo "--- a receiver that stops reading"
logger first-tcp; within 10 has first-tcp /tmp/got
kill -STOP $LP
before=$SECONDS
pad=$(head -c 900 /dev/zero | tr '\0' x)
seq 1 30000 | sed "s/\$/ $pad/" | timeout 60 logger -t flood
logger flood-end
is "local logging goes on" "$(yes_no within 20 has flood-end /var/log/syslog)" yes
is "without waiting for the receiver" "$(yes_no test $((SECONDS - before)) -lt 30)" yes
rss=$(awk '/^VmRSS/ {print $2}' /proc/"$(rspid)"/status)
is "rsyslog stays small (${rss} kB)" "$(yes_no test "$rss" -lt 120000)" yes
before=$SECONDS
is "it can still be restarted" "$(timeout 60 /etc/init.d/rsyslog restart >/dev/null; yes_no test $((SECONDS - before)) -lt 30)" yes
kill -9 $LP; wait $LP 2>/dev/null

echo "--- a receiver that is not there"
q save keep=off send=on host=127.0.0.1 port=5999 proto=tcp >/dev/null
is "the test says so" "$(q test | jq -r .error | grep -c 'does not accept')" 1
logger down-1; sleep 3; logger down-2
is "local logging goes on" "$(yes_no within 10 has down-2 /var/log/syslog)" yes
is "the page shows that it cannot be reached" "$(within 40 bash -c "$BIN status | jq -e '.send==\"suspended\"' >/dev/null"; q status | jq -r .send)" suspended

echo "--- rsyslog refuses its configuration"
old=$(md5sum </etc/rsyslog.d/90-mos-log-keeper.conf); pid=$(rspid)
echo 'this is (not a rule' >/etc/rsyslog.d/99-broken.conf
is "control: rsyslogd -N1 fails now" "$(if /usr/sbin/rsyslogd -N1 >/tmp/n1 2>&1; then echo yes; else echo no; fi)" no
is "saving is refused with its words" "$(q save keep=off send=on host=127.0.0.2 port=5514 proto=udp | jq -r .error | grep -c 'refuses its configuration')" 1
is "the old file is back" "$(md5sum </etc/rsyslog.d/90-mos-log-keeper.conf)" "$old"
is "rsyslog was not restarted" "$(rspid)" "$pid"
is "and the settings are as before" "$(q status | jq -r .settings.host)" 127.0.0.1
rm /etc/rsyslog.d/99-broken.conf

echo "--- uninstall"
boot f; q save keep=pool pool=tank cap=200 send=on host=127.0.0.1 port=5514 proto=udp >/dev/null
kept=$(starts)
is "control: all parts are there" "$(ls /etc/cron.d/mos-log-keeper /etc/rsyslog.d/90-mos-log-keeper.conf /etc/init.d/mos-log-keeper | wc -l)" 3
is "it says where the logs stay" "$(q remove)" "The kept logs stay in /mnt/tank/log-keeper."
is "nothing of it is left" "$(ls -d /etc/cron.d/mos-log-keeper /etc/rsyslog.d/90-mos-log-keeper.conf /etc/init.d/mos-log-keeper /etc/rc0.d/K0*mos-log-keeper /etc/rc6.d/K0*mos-log-keeper /run/mos-log-keeper 2>/dev/null | wc -l)" 0
is "the kept logs are" "$(starts)" "$kept"
is "rsyslog runs" "$(logger after-removal; yes_no within 5 has after-removal /var/log/syslog)" yes
echo "=== done"
