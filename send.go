package main

// Sending: one file for MOS's rsyslog, checked before rsyslog is restarted and
// taken back if either fails. The queue is in memory, has a fixed length and
// never makes the sender wait, so a receiver that is down costs only its lines.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var (
	rsyslogd   = "/usr/sbin/rsyslogd"
	rsyslogRC  = "/etc/init.d/rsyslog"
	rsyslogPid = "/run/rsyslogd.pid"
)

const queueLines = 5000

func sendRules(c Config) string {
	if !c.Send {
		return ""
	}
	return fmt.Sprintf(`# Written by the MOS plugin %s. Change it on the plugin's page, not here.
# Everything that goes to syslog and auth is sent, without the cron lines.
if prifilt("*.*;cron.none") then {
    action(type="omfwd" name="mos-log-keeper" target="%s" port="%d" protocol="%s"
        queue.type="LinkedList" queue.size="%d" queue.timeoutEnqueue="0"
        queue.timeoutShutdown="500" queue.saveOnShutdown="off"
        action.resumeRetryCount="-1" action.resumeInterval="30" action.reportSuspension="on")
}
`, title, c.Host, c.Port, c.Proto, queueLines)
}

func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// a daemon started by an init script keeps the pipe open
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return strings.TrimSpace(string(out)), err
}

func rsyslogRuns() bool {
	b, err := os.ReadFile(rsyslogPid)
	if err != nil {
		return false
	}
	comm, err := os.ReadFile("/proc/" + strings.TrimSpace(string(b)) + "/comm")
	return err == nil && strings.TrimSpace(string(comm)) == "rsyslogd"
}

func restartRsyslog() error {
	out, err := run(rsyslogRC, "restart")
	for i := 0; err == nil && i < 50; i++ {
		if rsyslogRuns() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("rsyslog did not start again: %s %v", out, err)
}

func put(rules string) error {
	if rules == "" {
		if err := os.Remove(rsyslogConf); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeFile(rsyslogConf, []byte(rules), 0o644)
}

// applySend makes rsyslog's file say what c says. Nothing is restarted where
// nothing differs.
func applySend(c Config) error {
	old, err := os.ReadFile(rsyslogConf)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	rules := sendRules(c)
	if string(old) == rules {
		return nil
	}
	if err := put(rules); err != nil {
		return err
	}
	undo := func(why error) error {
		if err := put(string(old)); err != nil {
			return errors.Join(why, fmt.Errorf("and the old file could not be put back: %w", err))
		}
		return why
	}
	if rules != "" {
		if out, err := run(rsyslogd, "-N1", "-f", rsyslogMain); err != nil {
			if len(out) > 600 {
				out = out[:600]
			}
			return undo(fmt.Errorf("rsyslog refuses its configuration, so the old one stays: %s", out))
		}
	}
	if err := restartRsyslog(); err != nil {
		why := undo(err)
		return errors.Join(why, restartRsyslog())
	}
	return nil
}

// suspended says whether rsyslog's last word about the receiver in its own log
// was that it cannot reach it.
func suspended() bool {
	f, _, err := openSource("syslog")
	if err != nil {
		return false
	}
	defer f.Close()
	if end, err := f.Seek(0, io.SeekEnd); err == nil {
		_, err = f.Seek(max(0, end-256<<10), io.SeekStart)
		if err != nil {
			return false
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, 256<<10))
	if err != nil {
		return false
	}
	down := false
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.Contains(l, " rsyslogd") {
			continue
		}
		switch {
		case strings.Contains(l, "rsyslogd: [origin"): // a new start of rsyslog
			down = false
		case strings.Contains(l, "action 'mos-log-keeper' suspended"):
			down = true
		case strings.Contains(l, "action 'mos-log-keeper' resumed"):
			down = false
		}
	}
	return down
}

func testLine(c Config) (string, error) {
	if !c.Send {
		return "", errors.New("sending is off: switch it on and save first, the test line goes the same way as every other line")
	}
	if b, err := os.ReadFile(rsyslogConf); err != nil || string(b) != sendRules(c) || !rsyslogRuns() {
		return "", errors.New("rsyslog is not running with the saved settings; save them again")
	}
	host, err := os.Hostname()
	if err != nil {
		host = "this server"
	}
	line := fmt.Sprintf("Test line from %s, %s", host, time.Now().Format("2006-01-02 15:04:05"))
	if out, err := run("/usr/bin/logger", "-t", "mos-log-keeper", "--", line); err != nil {
		return "", fmt.Errorf("the line could not be logged: %s %w", out, err)
	}
	to := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	if c.Proto == "udp" {
		return fmt.Sprintf("“%s” was handed to rsyslog for %s. UDP cannot confirm arrival: look for the line on the other machine.", line, to), nil
	}
	conn, err := net.DialTimeout("tcp", to, 3*time.Second)
	if err != nil {
		return "", fmt.Errorf("%s does not accept a connection (%v). The line waits in memory and is tried again every 30 seconds", to, err)
	}
	_ = conn.Close() // opened only to see that somebody listens
	return fmt.Sprintf("“%s” was handed to rsyslog, and %s accepts connections. That does not prove the line arrived: look for it there.", line, to), nil
}
