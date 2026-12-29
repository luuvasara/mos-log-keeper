// Log Keeper for MOS: keeps a copy of the server's logs, which live in memory,
// and can send new lines to another machine through MOS's rsyslog.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The places of a MOS server. They are variables so that the test build can give
// them others (go build -ldflags "-X main.name=value"); the released one has none.
var (
	title       = "Log Keeper"
	selfPath    = "/usr/bin/plugins/mos-log-keeper"
	pluginDir   = "/boot/optional/plugins/log-keeper"
	stickDir    = "/boot"
	mntDir      = "/mnt"
	logDir      = "/var/log"
	runDir      = "/run/mos-log-keeper"
	poolsFiles  = "/boot/config/pools.json:/boot/config/vpools.json"
	bootIDFile  = "/proc/sys/kernel/random/boot_id"
	rsyslogConf = "/etc/rsyslog.d/90-mos-log-keeper.conf"
	rsyslogMain = "/etc/rsyslog.conf"
	cronFile    = "/etc/cron.d/mos-log-keeper"
	initFile    = "/etc/init.d/mos-log-keeper"
	rcDirs      = "/etc/rc0.d:/etc/rc6.d"
	notifySock  = "/run/mos-notify.sock"
	floorMB     = "500" // free space that is always left on the pool or the stick
)

// Config is what the page saves, on the stick.
type Config struct {
	Keep   string `json:"keep"`  // off, pool or stick
	Pool   string `json:"pool"`  // with keep=pool
	Every  int    `json:"every"` // minutes between copies; 0: at start and shutdown only
	CapMB  int    `json:"cap"`   // all kept starts together
	Starts int    `json:"starts"`
	Send   bool   `json:"send"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Proto  string `json:"proto"` // udp or tcp
}

// Both parts are off until somebody switches them on.
func defaults() Config {
	return Config{Keep: "off", Every: 15, CapMB: 200, Starts: 10, Port: 514, Proto: "udp"}
}

func configPath() string { return filepath.Join(pluginDir, "config.json") }

func loadConfig() (Config, error) {
	c := defaults()
	b, err := os.ReadFile(configPath())
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return defaults(), fmt.Errorf("the settings file %s is damaged (%v); save the settings again", configPath(), err)
	}
	if err := c.check(); err != nil {
		return defaults(), fmt.Errorf("the settings file %s holds something this version does not take (%v); save the settings again", configPath(), err)
	}
	return c, nil
}

// The choices and limits of each place. The stick is flash and small, so it gets
// fewer of both.
var (
	poolEvery  = []int{0, 1, 5, 15, 60, 360}
	stickEvery = []int{0, 60, 360, 1440}
	poolName   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`) // MOS's own rule for a pool's name
	hostName   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_-]{0,62})(\.[A-Za-z0-9_-]{1,63})*\.?$`)
)

func (c Config) check() error {
	switch c.Keep {
	case "off":
	case "pool", "stick":
		every, least, most := poolEvery, 10, 10000
		if c.Keep == "stick" {
			every, least, most = stickEvery, 1, 100
		}
		if c.Keep == "pool" && !poolName.MatchString(c.Pool) {
			return errors.New("choose a pool: the copy is kept in the folder log-keeper on it")
		}
		if !slices.Contains(every, c.Every) {
			return fmt.Errorf("minutes between copies must be one of %v here (0: at start and shutdown only)", every)
		}
		if c.CapMB < least || c.CapMB > most {
			return fmt.Errorf("the size cap must be %d to %d MB here, ex. %d", least, most, map[string]int{"pool": 200, "stick": 20}[c.Keep])
		}
		if c.Starts < 1 || c.Starts > 50 {
			return errors.New("the number of starts to keep must be 1 to 50, ex. 10")
		}
	default:
		return errors.New("keep must be off, pool or stick")
	}
	if c.Proto != "udp" && c.Proto != "tcp" {
		return errors.New("the protocol must be udp or tcp (the MOS image has no TLS for rsyslog)")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("the port must be 1 to 65535; syslog receivers usually listen on 514")
	}
	if (c.Send || c.Host != "") && !validHost(c.Host) {
		return errors.New("give the other machine as a host name or an IP address, ex. logs.lan or 192.0.2.10")
	}
	return nil
}

// validHost keeps everything out that could mean something in rsyslog's file.
func validHost(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == ""
	}
	return len(h) <= 253 && hostName.MatchString(h)
}

// parseSave builds a Config from the page's key=value words.
func parseSave(words []string) (Config, error) {
	c := defaults()
	for _, w := range words {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			return c, fmt.Errorf("not a setting: %q", w)
		}
		var err error
		number := func() int {
			var n int
			n, err = strconv.Atoi(v)
			return n
		}
		switch k {
		case "keep":
			c.Keep = v
		case "pool":
			c.Pool = v
		case "every":
			c.Every = number()
		case "cap":
			c.CapMB = number()
		case "starts":
			c.Starts = number()
		case "send":
			c.Send = v == "on"
		case "host":
			c.Host = strings.TrimSpace(v)
		case "port":
			c.Port = number()
		case "proto":
			c.Proto = v
		default:
			return c, fmt.Errorf("not a setting: %q", k)
		}
		if err != nil {
			return c, fmt.Errorf("%s needs a whole number, not %q", k, v)
		}
	}
	return c, c.check()
}

// pools are the names MOS knows, from its two lists.
func pools() []string {
	var names []string
	for _, f := range strings.Split(poolsFiles, ":") {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var list []struct {
			Name string `json:"name"`
		}
		if err == nil {
			err = json.Unmarshal(b, &list)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "the pool list could not be read:", f, err)
			continue
		}
		for _, p := range list {
			if poolName.MatchString(p.Name) && !slices.Contains(names, p.Name) {
				names = append(names, p.Name)
			}
		}
	}
	return names
}

// writeFile puts a whole file in place, or leaves the old one.
func writeFile(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp) // the reason that matters is the one returned
	}
	return err
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFile(path, b, 0o600)
}

// lockWait is how long a command waits for another one to finish.
const lockWait = 30 * time.Second

// lock takes the one lock of the program. Without wait it gives up at once.
func lock(wait bool) (func(), error) {
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return nil, err
	}
	name := filepath.Join(runDir, "lock")
	for end := time.Now().Add(lockWait); ; time.Sleep(200 * time.Millisecond) {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
		if errors.Is(err, fs.ErrNotExist) {
			err = os.MkdirAll(runDir, 0o700) // taken away by an uninstall meanwhile
			if err == nil {
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			// a lock on a file that is no longer there keeps nobody out
			held, err1 := f.Stat()
			there, err2 := os.Stat(name)
			if err1 == nil && err2 == nil && os.SameFile(held, there) {
				return func() { _ = f.Close() }, nil // closing gives the lock up
			}
			err = syscall.EWOULDBLOCK
		}
		_ = f.Close()
		if !wait || !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(end) {
			if wait {
				err = fmt.Errorf("another copy is still running (a disk that does not answer?): %w", err)
			}
			return nil, err
		}
	}
}

func bootID() (string, error) {
	b, err := os.ReadFile(bootIDFile)
	id := strings.ReplaceAll(strings.TrimSpace(string(b)), "-", "")
	if err == nil && !regexp.MustCompile(`^[0-9a-f]{8,}$`).MatchString(id) {
		err = errors.New("the kernel gave no boot id")
	}
	return id, err
}
