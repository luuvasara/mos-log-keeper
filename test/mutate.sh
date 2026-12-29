#!/bin/sh
# In the Go image: one build per defence taken away. usage: mutate.sh OUT
set -eu
out=$1; mkdir -p "$out"; out=$(cd "$out" && pwd)
x="-X main.bootIDFile=/tmp/bootid -X main.notifyAfter=0s"
cp test/e2e.sh "$out/e2e.sh"
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="$x -X main.floorMB=999999999" -o "$out/floorbin" .
mutant() { # NAME FILE SED-EXPRESSION [floor]
	rm -rf /tmp/m; cp -R . /tmp/m
	sed -i "$3" "/tmp/m/$2"
	if cmp -s "$2" "/tmp/m/$2"; then echo "mutation $1 changed nothing: the source moved" >&2; exit 1; fi
	(cd /tmp/m && CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="$x${4:+ -X main.floorMB=999999999}" -o "$out/m-$1${4:+.floor}" .)
}
mutant mount-check place.go 's/ || dev(here) == dev(above) {$/ \&\& false \&\& dev(here) == dev(above) {/'
mutant folder-owner place.go 's/!was.IsDir() || st.Uid != uint32(os.Geteuid()) || was.Mode().Perm()&0o022 != 0 {/st.Uid > 1<<31 {/'
mutant free-floor keep.go 's/if free-incoming-spare < floor() {/if free-incoming-spare < floor() \&\& false {/' floor
mutant restore send.go 's/if err := put(string(old)); err != nil {/if err := error(nil); err != nil {/'
mutant validate send.go 's/if out, err := run(rsyslogd, "-N1", "-f", rsyslogMain); err != nil {/if out, err := "", error(nil); err != nil {/'
mutant queue-wait send.go 's/ queue.timeoutEnqueue="0"//'
mutant cap keep.go 's/if total <= limit {/if total <= limit || true {/'
mutant start-count keep.go 's/(len(older)+1 > c.Starts || size > limit)/(size > limit)/'
mutant not-taken life.go 's/fmt.Fprintln(os.Stderr, "notification not delivered:", err)/p.Told = true/'
mutant sleeping-disk keep.go 's/if onlyNews \&\& !s.OK.IsZero() \&\& !news(s) /if onlyNews \&\& false /'
mutant stuck-problem keep.go 's/ \&\& readProblem().Text == "" {$/ {/'
mutant restarted-log keep.go 's/same = err == nil \&\& sum == old.Sum$/same = err == nil || sum == old.Sum/'
mutant unrecorded keep.go 's/if most := cur.Meta.Files\[name\].Len; size > most {/if most := cur.Meta.Files[name].Len; size > most \&\& false {/'
mutant clock-back life.go 's/c.Every == 0 || since >= 0 \&\& since </c.Every == 0 || since </'
mutant stuck-silent life.go 's/time.Since(fi.ModTime()) > 10\*time.Minute {/time.Since(fi.ModTime()) > 10*time.Minute \&\& false {/'
mutant no-restart send.go 's/if rules != "" \&\& !rsyslogRuns() {/if rules != "" \&\& !rsyslogRuns() \&\& false {/'
mutant stale-copy main.go '/args\[0\] == "copy"/,$ { s/c, err := loadConfig() \/\/ after the wait.*/c, err := before, beforeErr/; s/unlock, err := lock(true)$/before, beforeErr := loadConfig(); unlock, err := lock(true)/ }'
mutant unlocked-start life.go 's/c, errs, err := apply()/c, errs, err := unlockedApply()/; s/^\/\/ boot is mos_start, install and update./func unlockedApply() (Config, []error, error) { c, err := loadConfig(); if err != nil { return c, nil, err }; return c, []error{hooks(c.Keep != "off"), applySend(c)}, nil }\n&/'
mutant unlocked-removal life.go '/^func removeAll/,$ s/unlock, err := lock(true)$/unlock, err := func() {}, error(nil)/'
mutant trim-room keep.go 's/free-incoming-spare < floor()/free-incoming < floor() \&\& spare >= 0/'
# no mutant for the SameFile test of the lock: it covers the moment between open and flock only
mutant same-size keep.go 's/err != nil || sum != m.Sum {$/err != nil \&\& sum != m.Sum {/'
mutant missed-source keep.go 's/return errors.Join(append(missed, err)...)$/_ = missed; return err/'
mutant stale-length keep.go 's/stale = stale || size < cur.Meta.Files\[name\].Len$/stale = stale || size < 0/'
mutant suspended-state send.go 's/readJSON(state, \&s); err != nil {$/readJSON(state, \&s); err != nil || true {/; s/st.Ino != s.Ino || st.Size < s.Off {/st.Ino != s.Ino || st.Size < s.Off || st.Size > 256<<10 {/; s/s.Ino, s.Off = st.Ino, 0$/s.Ino, s.Off = st.Ino, max(0, st.Size-256<<10)/'
mutant shutdown-mark life.go 's/if err := recordEnd(boot, how); err != nil {/if err := error(nil); err != nil \&\& boot == how {/'
mutant private-files keep.go 's/os.O_APPEND|os.O_CREATE, 0o600)/os.O_APPEND|os.O_CREATE, 0o644)/'
cat >"$out/run.sh" <<'INNER'
# each in a fresh set of the files the checks leave behind
cd /m
cp -a /etc /tmp/etc.clean
survivors=0
[ $# -gt 0 ] || set -- m-*
for bin in "$@"; do
	name=${bin#m-}; name=${name%.floor}
	floor=/m/floorbin
	case $bin in *.floor) floor=/m/$bin ;; esac
	umount /mnt/tank 2>/dev/null
	/etc/init.d/rsyslog stop >/dev/null 2>&1
	pkill -9 -x nc 2>/dev/null; pkill -9 -x rsyslogd 2>/dev/null
	rm -rf /run/mos-log-keeper /run/mos-notify.sock /run/rsyslogd.pid /var/log/* /mnt/* /data/* /boot/* /tmp/elsewhere /tmp/notes /etc/rsyslog.d/90* /etc/rsyslog.d/99* /etc/cron.d/mos-log-keeper /etc/init.d/mos-log-keeper /etc/rc0.d/*mos-log-keeper /etc/rc6.d/*mos-log-keeper
	BINARY=/m/$bin FLOORBIN=$floor timeout 300 bash e2e.sh >log.$name 2>&1
	n=$(grep -c '^FAIL' log.$name)
	if [ "$n" -gt 0 ]; then echo "caught  $name: $n failed, first: $(grep -m1 '^FAIL' log.$name | cut -c6-90)"; else echo "SURVIVED $name"; survivors=$((survivors + 1)); fi
done
echo "survivors: $survivors"
[ $survivors = 0 ]
INNER
