package main

// Life around the copies: the minute check, the two calls at shutdown, the
// record of how each start ended, and the one message when keeping fails.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type problem struct {
	Text  string    `json:"text"`
	Since time.Time `json:"since"`
	Told  bool      `json:"told"`
}

// notifyAfter is how long a failure lasts before MOS is told: pools that mount
// late after a start must not raise a message each time.
var notifyAfter = "10m"

func problemPath() string { return filepath.Join(runDir, "problem.json") }

func readProblem() (p problem) {
	if err := readJSON(problemPath(), &p); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return p
}

func noteProblem(cause error) {
	p := readProblem()
	if p.Since.IsZero() || p.Since.After(time.Now()) { // a clock set back
		p.Since = time.Now()
	}
	p.Text = cause.Error()
	wait, err := time.ParseDuration(notifyAfter)
	if err != nil {
		wait = 10 * time.Minute
	}
	// only what MOS took counts as said; otherwise the next check tries again
	if !p.Told && time.Since(p.Since) >= wait {
		if err := notify("The logs are not being kept: "+p.Text, "warning"); err != nil {
			fmt.Fprintln(os.Stderr, "notification not delivered:", err)
		} else {
			p.Told = true
		}
	}
	if err := writeJSON(problemPath(), p); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func clearProblem() {
	if err := os.Remove(problemPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(os.Stderr, err)
	}
}

func notify(message, priority string) error {
	c, err := net.DialTimeout("unix", notifySock, 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	return json.NewEncoder(c).Encode(map[string]string{"title": title, "message": message, "priority": priority})
}

// end records how far the shutdown of one start came.
type end struct {
	Boot string    `json:"boot"`
	How  string    `json:"how"` // began or done
	At   time.Time `json:"at"`
}

func endsPath() string { return filepath.Join(pluginDir, "ends.json") }

func ends() (out []end) {
	if err := readJSON(endsPath(), &out); err != nil {
		fmt.Fprintln(os.Stderr, "the record of shutdowns is damaged:", err)
		return nil
	}
	return out
}

func recordEnd(boot, how string) error {
	var list []end
	if err := readJSON(endsPath(), &list); err != nil {
		var syntax *json.SyntaxError
		var kind *json.UnmarshalTypeError
		if !errors.As(err, &syntax) && !errors.As(err, &kind) {
			return fmt.Errorf("the record of shutdowns could not be read and is left as it is: %w", err)
		}
		// kept beside the new one: the earlier entries are not thrown away
		if err := os.Rename(endsPath(), endsPath()+".damaged"); err != nil {
			return err
		}
		list = nil
	}
	list = slices.DeleteFunc(list, func(e end) bool { return e.Boot == boot })
	list = append(list, end{boot, how, time.Now().UTC()})
	if len(list) > 120 {
		list = list[len(list)-120:]
	}
	return writeJSON(endsPath(), list)
}

func stoppingPath() string { return filepath.Join(runDir, "stopping") }

// stop is called twice at a shutdown or restart. "began" comes before MOS stops
// anything, while every pool is still mounted; "done" after all programs have
// ended and before rsyslog ends, with the lines of the shutdown itself.
func stop(how string) error {
	// Read here only to see whether there is anything to do: a save may be at work.
	if c, err := loadConfig(); err != nil || c.Keep == "off" {
		return err
	}
	boot, err := bootID()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(stoppingPath(), nil, 0o600); err != nil {
		return err
	}
	// On the stick first and without the lock: a copy may hang on a sick disk, and
	// the record must be there.
	if err := recordEnd(boot, how); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	unlock, err := lock(true)
	if err != nil {
		return err
	}
	defer unlock()
	// as they are now: a save may have changed them while this waited
	c, err := loadConfig()
	if err != nil || c.Keep == "off" {
		return err
	}
	err = copyNow(c, false)
	// MOS unmounts its array pool between the two calls
	if how == "done" && errors.Is(err, errNotMounted) {
		return nil
	}
	return err
}

// tick runs each minute from cron.
func tick() error {
	if c, err := loadConfig(); err != nil || c.Keep == "off" {
		return err
	}
	if _, err := os.Stat(stoppingPath()); err == nil {
		return nil
	}
	unlock, err := lock(false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		// a copy stuck on a disk that does not answer cannot be ended; it can be said
		if fi, err := os.Stat(copyingPath()); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			noteProblem(fmt.Errorf("a copy has not finished since %s: the disk of the pool or the stick may not answer",
				fi.ModTime().Format("2006-01-02 15:04")))
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	c, err := loadConfig() // as they are now that nobody else can change them
	if err != nil || c.Keep == "off" {
		return err
	}
	var s seen
	if err := readJSON(seenPath(), &s); err != nil {
		s = seen{}
	}
	// until the first copy of this start has worked, every minute is tried
	if s.Target == placePath(c) && !s.OK.IsZero() && readProblem().Text == "" {
		// a last copy in the future means the clock was set back: copy, do not wait for it
		since := time.Since(s.Tried)
		if c.Every == 0 || since >= 0 && since < time.Duration(c.Every)*time.Minute-30*time.Second {
			return nil
		}
	}
	// said on the page and to MOS; in the system log only when it is a new one
	before := readProblem().Text
	if err := copyNow(c, true); err != nil && err.Error() != before {
		return err
	}
	return nil
}

// bootWait makes the first copy as soon as the pool is mounted, well before cron
// starts: a server that hangs while starting Docker or a VM still leaves its log.
func bootWait() error {
	for i := 0; i < 120; i++ {
		if _, err := os.Stat(stoppingPath()); err == nil {
			return nil
		}
		unlock, err := lock(true)
		if err != nil {
			return err
		}
		c, err := loadConfig()
		if err != nil || c.Keep == "off" {
			unlock()
			return err
		}
		var p *Place
		if p, err = openPlace(c, false); err == nil {
			if p != nil {
				p.Close()
			}
			err = copyNow(c, false)
		}
		unlock()
		if err == nil {
			return nil
		}
		time.Sleep(5 * time.Second)
	}
	return errors.New("the copy could not be made in the first ten minutes; the minute check goes on trying")
}

func initScript() string {
	return `#!/bin/sh
### BEGIN INIT INFO
# Provides:          mos-log-keeper
# Required-Start:
# Required-Stop:
# Default-Start:
# Default-Stop:      0 6
# Short-Description: Log Keeper's last copy at shutdown
### END INIT INFO
# Written by the MOS plugin Log Keeper. K01: before MOS stops anything. K04: before rsyslog ends.
[ "$1" = stop ] && [ -x ` + selfPath + ` ] || exit 0
case "${0##*/}" in K04*) how=done ;; *) how=began ;; esac
` + selfPath + ` stop $how &
pid=$!
# a sick disk must not hold up the shutdown for more than a minute
i=0
while kill -0 $pid 2>/dev/null && [ $i -lt 300 ]; do sleep 0.2; i=$((i + 1)); done
exit 0
`
}

var linkNames = []string{"K01mos-log-keeper", "K04mos-log-keeper"}

// hooks installs or takes away the minute check and the two shutdown calls.
func hooks(on bool) error {
	var errs []error
	remove := func(path string) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if on {
		errs = append(errs, writeFile(initFile, []byte(initScript()), 0o755),
			writeFile(cronFile, []byte("# Every minute: copy the logs if the chosen interval has passed.\n* * * * * root [ -x "+selfPath+" ] && "+selfPath+" tick 2>&1 >/dev/null | logger -t mos-log-keeper\n"), 0o644))
		for _, dir := range strings.Split(rcDirs, ":") {
			for _, n := range linkNames {
				link := filepath.Join(dir, n)
				if t, err := os.Readlink(link); err == nil && t == initFile {
					continue
				}
				remove(link)
				errs = append(errs, os.Symlink(initFile, link))
			}
		}
		return errors.Join(errs...)
	}
	remove(cronFile)
	for _, dir := range strings.Split(rcDirs, ":") {
		for _, n := range linkNames {
			remove(filepath.Join(dir, n))
		}
	}
	remove(initFile)
	return errors.Join(errs...)
}

// apply brings the hooks and rsyslog in line with the saved settings, under the
// lock: a save cannot then change them between the reading and the doing.
func apply() (Config, []error, error) {
	unlock, err := lock(true)
	if err != nil {
		return Config{}, nil, err
	}
	defer unlock()
	c, err := loadConfig()
	if err != nil {
		return c, nil, err
	}
	return c, []error{hooks(c.Keep != "off"), applySend(c)}, nil
}

// boot is mos_start, install and update.
func boot() error {
	c, errs, err := apply()
	if err != nil {
		return err
	}
	if c.Keep != "off" {
		null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		defer null.Close()
		// its own session and no pipe: MOS's start must not wait for it
		cmd := exec.Command(selfPath, "boot-wait")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		errs = append(errs, cmd.Start())
	}
	return errors.Join(errs...)
}

// removeAll is uninstall. The kept logs stay; the settings leave with MOS's own removal.
func removeAll() error {
	var errs []error
	// Held from the reading to the end, so that a save at work cannot put back what
	// is taken away here. A copy stuck on a sick disk must not stop an uninstall:
	// without the lock it goes on all the same, and says so.
	unlock, err := lock(true)
	if err == nil {
		defer unlock()
	} else {
		errs = append(errs, err)
	}
	c, loadErr := loadConfig()
	if loadErr != nil {
		c = defaults()
	}
	off := c
	off.Keep, off.Send = "off", false
	errs = append(errs, hooks(false), applySend(off))
	if unlock != nil {
		errs = append(errs, os.RemoveAll(runDir)) // in memory, and only ever ours
	}
	switch {
	case loadErr != nil:
		fmt.Println("The settings could not be read. Kept logs stay in the folder log-keeper on the pool or the stick.")
	case c.Keep != "off":
		fmt.Printf("The kept logs stay in %s.\n", placePath(c))
	}
	return errors.Join(errs...)
}
