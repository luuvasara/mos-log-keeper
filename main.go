package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type keptFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type kept struct {
	ID      string     `json:"id"`
	Place   string     `json:"place"` // pool or stick
	Started time.Time  `json:"started"`
	Copied  time.Time  `json:"copied"`
	Size    int64      `json:"size"`
	Ended   string     `json:"ended"` // running, clean, began or unclean
	Files   []keptFile `json:"files"`
}

type status struct {
	Settings Config   `json:"settings"`
	Pools    []string `json:"pools"`
	Path     string   `json:"path"`
	FreeMB   int64    `json:"free_mb"`
	Problem  string   `json:"problem"`
	Target   string   `json:"target_problem"`
	Starts   []kept   `json:"starts"`
	Send     string   `json:"send"` // off, running, suspended or broken
	Damaged  string   `json:"damaged"`
}

// places are where kept starts may be: the chosen one, and the stick if it was
// used before.
func places(c Config) []Config {
	var out []Config
	if c.Pool != "" {
		out = append(out, Config{Keep: "pool", Pool: c.Pool})
	}
	return append(out, Config{Keep: "stick"})
}

func getStatus() status {
	c, err := loadConfig()
	st := status{Settings: c, Pools: pools(), Starts: []kept{}, Send: "off"}
	if st.Pools == nil {
		st.Pools = []string{}
	}
	if err != nil {
		st.Damaged = err.Error()
	}
	st.Problem = readProblem().Text
	if c.Keep != "off" {
		st.Path = placePath(c)
	}
	boot, err := bootID()
	if err != nil {
		st.Damaged = err.Error()
	}
	ended := map[string]string{}
	for _, e := range ends() {
		ended[e.Boot] = e.How
	}
	for _, where := range places(c) {
		// reading is not writing: an absent folder is not made here
		p, err := openPlace(where, false)
		if err != nil {
			if where.Keep == c.Keep {
				st.Target = err.Error()
			}
			continue
		}
		if p == nil {
			continue
		}
		if where.Keep == c.Keep {
			if free, err := p.free(); err == nil {
				st.FreeMB = free >> 20
			}
		}
		all, err := startsIn(p)
		p.Close()
		if err != nil {
			st.Target = err.Error()
			continue
		}
		// newest first, by the running number: a clock set back does not reorder them
		slices.Reverse(all)
		for _, s := range all {
			k := kept{ID: s.ID, Place: where.Keep, Started: s.Meta.Started, Copied: s.Meta.Copied, Size: s.Size, Files: []keptFile{}, Ended: "unclean"}
			switch {
			case s.Meta.Boot == boot:
				k.Ended = "running"
			case ended[s.Meta.Boot] == "done":
				k.Ended = "clean"
			case ended[s.Meta.Boot] == "began":
				k.Ended = "began"
			}
			for _, src := range sources {
				if n, ok := s.Files[src[0]]; ok {
					k.Files = append(k.Files, keptFile{src[0], n})
				}
			}
			st.Starts = append(st.Starts, k)
		}
	}
	if c.Send {
		b, err := os.ReadFile(rsyslogConf)
		switch {
		case err != nil || string(b) != sendRules(c) || !rsyslogRuns():
			st.Send = "broken"
		case suspended():
			st.Send = "suspended"
		default:
			st.Send = "running"
		}
	}
	return st
}

func save(words []string) (string, error) {
	c, err := parseSave(words)
	if err != nil {
		return "", err
	}
	if c.Keep == "pool" && !slices.Contains(pools(), c.Pool) {
		return "", fmt.Errorf("MOS has no pool named %s", c.Pool)
	}
	unlock, err := lock(true)
	if err != nil {
		return "", err
	}
	defer unlock()
	old, _ := loadConfig() // a damaged file gives the defaults, and is replaced now
	if c.Keep == "pool" {
		p, err := openPlace(c, true)
		if err != nil {
			return "", err
		}
		p.Close()
	}
	// rsyslog first: if it refuses, nothing at all is changed
	if err := applySend(c); err != nil {
		return "", err
	}
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		return "", errors.Join(err, applySend(old))
	}
	if err := writeJSON(configPath(), c); err != nil {
		return "", errors.Join(fmt.Errorf("the settings could not be written to the stick: %w", err), applySend(old))
	}
	if err := hooks(c.Keep != "off"); err != nil {
		return "", err
	}
	if c.Keep == "off" {
		clearProblem()
		return "Saved. Logs already kept stay where they are.", nil
	}
	clearProblem()
	if err := copyNow(c, false); err != nil {
		return "Saved, but the first copy failed: " + err.Error(), nil
	}
	return "Saved, and a first copy was made in " + placePath(c) + ".", nil
}

// openKept opens one file of one kept start for reading.
func openKept(where, id, name string) (*os.File, func(), error) {
	c, err := loadConfig()
	if err != nil {
		return nil, nil, err
	}
	if !startName.MatchString(id) || !known(name) || (where != "pool" && where != "stick") {
		return nil, nil, errors.New("no such kept log")
	}
	c.Keep = where
	p, err := openPlace(c, false)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, nil, errors.New("no such kept log")
	}
	f, err := p.root.Open(path.Join(id, name))
	if errors.Is(err, fs.ErrNotExist) {
		p.Close()
		return nil, nil, errors.New("that log is not kept any more; reload the page")
	}
	if err != nil {
		p.Close()
		return nil, nil, err
	}
	return f, func() { _ = f.Close(); p.Close() }, nil
}

func tail(where, id, name string, most int64) ([]byte, int64, error) {
	f, done, err := openKept(where, id, name)
	if err != nil {
		return nil, 0, err
	}
	defer done()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	b, err := io.ReadAll(io.NewSectionReader(f, max(0, fi.Size()-most), most))
	return b, fi.Size(), err
}

func page(args []string) (any, error) {
	switch {
	case args[0] == "status" && len(args) == 1:
		return getStatus(), nil
	case args[0] == "save":
		text, err := save(args[1:])
		return map[string]string{"text": text}, err
	case args[0] == "copy" && len(args) == 1:
		unlock, err := lock(true)
		if err != nil {
			return nil, err
		}
		defer unlock()
		c, err := loadConfig() // after the wait: a save may have been at work
		if err != nil {
			return nil, err
		}
		if c.Keep == "off" {
			return nil, errors.New("keeping a copy is off: choose a pool or the stick and save first")
		}
		return map[string]string{"text": "Copied to " + placePath(c) + "."}, copyNow(c, false)
	case args[0] == "test" && len(args) == 1:
		c, err := loadConfig()
		if err != nil {
			return nil, err
		}
		text, err := testLine(c)
		return map[string]string{"text": text}, err
	case args[0] == "view" && len(args) == 4:
		b, size, err := tail(args[1], args[2], args[3], 64<<10)
		if err != nil {
			return nil, err
		}
		lines := strings.SplitAfter(string(b), "\n")
		if len(lines) > 201 {
			lines = lines[len(lines)-201:]
		}
		text := strings.Join(lines, "")
		if !utf8.ValidString(text) {
			text = strings.ToValidUTF8(text, "?")
		}
		return map[string]any{"text": text, "size": size}, nil
	case args[0] == "get" && len(args) == 4:
		// MOS takes at most 10 MB of an answer
		b, size, err := tail(args[1], args[2], args[3], 4<<20)
		if err != nil {
			return nil, err
		}
		c, err := loadConfig()
		if err != nil {
			return nil, err
		}
		c.Keep = args[1]
		return map[string]any{"b64": base64.StdEncoding.EncodeToString(b), "size": size, "sent": len(b),
			"path": filepath.Join(placePath(c), args[2], args[3])}, nil
	}
	return nil, errors.New("commands: status, save KEY=VALUE..., copy, test, view|get PLACE START FILE, tick, start, boot-wait, stop began|done, remove")
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{""}
	}
	var err error
	switch {
	case args[0] == "tick" && len(args) == 1:
		err = tick()
	case args[0] == "start" && len(args) == 1:
		err = boot()
	case args[0] == "boot-wait" && len(args) == 1:
		err = bootWait()
	case args[0] == "stop" && len(args) == 2 && (args[1] == "began" || args[1] == "done"):
		err = stop(args[1])
	case args[0] == "remove" && len(args) == 1:
		err = removeAll()
	default:
		// MOS drops what a failed command printed, so the page's refusals are an answer.
		answer, pageErr := page(args)
		if pageErr != nil {
			answer = map[string]string{"error": pageErr.Error()}
		}
		err = json.NewEncoder(os.Stdout).Encode(answer)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
