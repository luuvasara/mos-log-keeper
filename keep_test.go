package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsTaken(t *testing.T) {
	for _, words := range [][]string{
		{"keep=off"},
		{"keep=pool", "pool=tank", "every=15", "cap=200", "starts=10"},
		{"keep=stick", "every=360", "cap=20", "starts=5"},
		{"keep=off", "send=on", "host=logs.lan", "port=514", "proto=tcp"},
		{"keep=off", "send=on", "host=192.0.2.10"},
		{"keep=off", "send=on", "host=2001:db8::1", "proto=udp"},
	} {
		if _, err := parseSave(words); err != nil {
			t.Error(words, err)
		}
	}
}

func TestSettingsRefused(t *testing.T) {
	for _, words := range [][]string{
		{"keep=ram"},
		{"keep=pool", "pool=../boot", "cap=200"},
		{"keep=pool", "pool=", "cap=200"},
		{"keep=pool", "pool=tank", "every=2"},
		{"keep=pool", "pool=tank", "cap=5"},
		{"keep=stick", "every=1", "cap=20"},
		{"keep=stick", "every=360", "cap=500"},
		{"keep=pool", "pool=tank", "cap=200", "starts=0"},
		{"keep=off", "send=on"},
		{"keep=off", "send=on", `host=a" port="1`},
		{"keep=off", "send=on", "host=-x"},
		{"keep=off", "send=on", "host=fe80::1%eth0"},
		{"keep=off", "send=on", "host=logs.lan", "port=0"},
		{"keep=off", "send=on", "host=logs.lan", "proto=tls"},
		{"keep=off", "port=abc"},
		{"nonsense=1"},
	} {
		if _, err := parseSave(words); err == nil {
			t.Error("taken:", words)
		}
	}
}

func TestRules(t *testing.T) {
	if sendRules(defaults()) != "" {
		t.Error("sending is off by default")
	}
	c, err := parseSave([]string{"keep=off", "send=on", "host=logs.lan", "port=601", "proto=tcp"})
	if err != nil {
		t.Fatal(err)
	}
	r := sendRules(c)
	for _, want := range []string{`target="logs.lan" port="601" protocol="tcp"`, `queue.size="5000"`, `queue.timeoutEnqueue="0"`, "cron.none"} {
		if !strings.Contains(r, want) {
			t.Error("missing", want)
		}
	}
}

func TestDefaultsAreOff(t *testing.T) {
	if d := defaults(); d.Keep != "off" || d.Send {
		t.Error("both parts must be off by default")
	}
}

func TestPoolNames(t *testing.T) {
	// MOS's rule, services/pools/pool-helpers.js: letters, numbers, underscores, hyphens, up to 255
	for _, name := range []string{"tank", "_cache", "-x", "a", strings.Repeat("p", 255)} {
		if !poolName.MatchString(name) {
			t.Error("a name MOS allows is refused:", name)
		}
	}
	for _, name := range []string{"", ".", "..", "a b", "a/b", strings.Repeat("p", 256)} {
		if poolName.MatchString(name) {
			t.Error("taken:", name)
		}
	}
}

// The folder that was checked is opened; by the time it is closed to others its
// name may lead elsewhere. What was opened is changed, and nothing else.
func TestPrivateChangesTheOpenedFolder(t *testing.T) {
	name := filepath.Join(t.TempDir(), "log-keeper")
	if err := os.Mkdir(name, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(name, name+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(name, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := private(root); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]os.FileMode{name + ".moved": 0o700, name: 0o755} {
		fi, err := os.Stat(folder)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", folder, got, want)
		}
	}
}
