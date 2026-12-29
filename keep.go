package main

// The copying. Nothing is held open on the pool between two copies, so the pool
// can always be unmounted; rsyslog itself never writes there.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// What is kept: the name of the copy and the file under /var/log. auth has the
// sign-ins, which MOS writes there and not into syslog.
var sources = [][2]string{
	{"syslog", "syslog"}, {"auth", "auth"}, {"cron", "cron"}, {"mergerfs", "mergerfs"}, {"api", "api"},
	{"boot", "boot"}, {"docker", "docker"}, {"nginx-error", "nginx/error.log"},
}

func known(name string) bool {
	return slices.ContainsFunc(sources, func(s [2]string) bool { return s[0] == name })
}

// mark is how far a log was copied. Sum is of the bytes just before that point: a
// log that was emptied and has grown past it again is told apart by them.
type mark struct {
	Ino uint64 `json:"ino"`
	Off int64  `json:"off"`
	Sum uint32 `json:"sum,omitempty"`
}

func sumBefore(f io.ReaderAt, off int64) (uint32, error) {
	b := make([]byte, min(off, 128))
	if _, err := f.ReadAt(b, off-int64(len(b))); err != nil {
		return 0, err
	}
	return crc32.ChecksumIEEE(b), nil
}

// meta is what a kept start says about itself.
type meta struct {
	Boot    string          `json:"boot"`
	Started time.Time       `json:"started"`
	Copied  time.Time       `json:"copied"`
	Files   map[string]mark `json:"files"`
}

var startName = regexp.MustCompile(`^([0-9]{5,9})-([0-9]{8}-[0-9]{6})-([0-9a-f]{8})$`)

type start struct {
	ID    string
	Seq   int
	Size  int64
	Files map[string]int64
	Meta  meta
}

// startsIn lists the kept starts, oldest first. Folders of other names are not ours.
func startsIn(p *Place) ([]start, error) {
	entries, err := fs.ReadDir(p.root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var out []start
	for _, e := range entries {
		m := startName.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}
		seq, _ := strconv.Atoi(m[1]) // the expression allows digits only
		s := start{ID: e.Name(), Seq: seq, Files: map[string]int64{}}
		if b, err := p.root.ReadFile(path.Join(e.Name(), "meta.json")); err == nil {
			if err := json.Unmarshal(b, &s.Meta); err != nil {
				fmt.Fprintln(os.Stderr, e.Name(), "has a damaged meta.json:", err)
				s.Meta = meta{}
			}
		}
		for _, src := range sources {
			if fi, err := p.root.Lstat(path.Join(e.Name(), src[0])); err == nil && fi.Mode().IsRegular() {
				s.Files[src[0]] = fi.Size()
				s.Size += fi.Size()
			}
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b start) int { return a.Seq - b.Seq })
	return out, nil
}

// remove takes away the files this program writes and then the folder. A folder
// holding anything else stays.
func (p *Place) remove(id string) error {
	names := []string{"meta.json", "meta.json.new"}
	for _, s := range sources {
		names = append(names, s[0], s[0]+".new")
	}
	for _, n := range names {
		if err := p.root.Remove(path.Join(id, n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := p.root.Remove(id); err != nil {
		if errors.Is(err, syscall.ENOTEMPTY) {
			fmt.Fprintln(os.Stderr, id, "holds files that are not Log Keeper's and stays")
			return nil
		}
		return err
	}
	return nil
}

// seen is what the sources looked like at the last copy, kept in memory so that
// a copy with nothing new does not touch the pool, or wake its disk, at all.
type seen struct {
	Target string          `json:"target"`
	Files  map[string]mark `json:"files"`
	Tried  time.Time       `json:"tried"`
	OK     time.Time       `json:"ok"`
}

func seenPath() string { return filepath.Join(runDir, "seen.json") }

func openSource(rel string) (*os.File, *syscall.Stat_t, error) {
	f, err := os.OpenFile(filepath.Join(logDir, rel), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, errors.Join(err, fmt.Errorf("%s is not a plain file", rel))
	}
	return f, fi.Sys().(*syscall.Stat_t), nil
}

// news says whether there is something worth writing. The cron log alone is not:
// it grows each minute from this plugin's own check.
func news(s seen) bool {
	for _, src := range sources {
		if src[0] == "cron" {
			continue
		}
		fi, err := os.Lstat(filepath.Join(logDir, src[1]))
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		st := fi.Sys().(*syscall.Stat_t)
		if m := s.Files[src[0]]; m.Ino != st.Ino || m.Off != fi.Size() {
			return true
		}
	}
	return false
}

// copyLogs appends what is new to this start's folder. The caller holds the lock.
func copyLogs(c Config) error {
	id, err := bootID()
	if err != nil {
		return err
	}
	p, err := openPlace(c, true)
	if err != nil {
		return err
	}
	defer p.Close()
	all, err := startsIn(p)
	if err != nil {
		return err
	}
	var cur start
	for _, s := range all {
		if s.Meta.Boot == id {
			cur = s
		}
	}
	if cur.ID == "" {
		seq := 1
		if len(all) > 0 {
			seq = all[len(all)-1].Seq + 1
		}
		now := time.Now().UTC()
		cur = start{ID: fmt.Sprintf("%05d-%s-%s", seq, now.Format("20060102-150405"), id[:8]), Seq: seq, Meta: meta{Boot: id, Started: now}}
	}
	if cur.Meta.Files == nil {
		cur.Meta.Files = map[string]mark{}
	}
	limit := int64(c.CapMB) << 20

	type piece struct {
		name string
		f    *os.File
		m    mark
		from int64
		note string
	}
	var todo []piece
	defer func() {
		for _, t := range todo {
			_ = t.f.Close() // only read
		}
	}()
	incoming := int64(0)
	for _, src := range sources {
		f, st, err := openSource(src[1])
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			// one odd file under /var/log must not cost the others
			fmt.Fprintln(os.Stderr, "not copied:", err)
			continue
		}
		t := piece{name: src[0], f: f, m: mark{Ino: st.Ino, Off: st.Size}}
		if t.m.Sum, err = sumBefore(f, st.Size); err != nil {
			fmt.Fprintln(os.Stderr, "not copied, it changed while it was read:", src[1], err)
			_ = f.Close() // only read
			continue
		}
		if old, ok := cur.Meta.Files[src[0]]; ok {
			same := old.Ino == st.Ino && old.Off <= st.Size
			if same {
				sum, err := sumBefore(f, old.Off)
				same = err == nil && sum == old.Sum
			}
			if same {
				t.from = old.Off
			} else {
				t.note = "[Log Keeper: this log was started anew]\n"
			}
		}
		if most := limit / 2; st.Size-t.from > most {
			t.note += fmt.Sprintf("[Log Keeper: %d bytes left out here, more than the size cap of %d MB holds]\n", st.Size-most-t.from, c.CapMB)
			t.from = st.Size - most
		}
		todo = append(todo, t)
		incoming += st.Size - t.from + int64(len(t.note))
	}

	// Room is made before anything is written: first too many starts, then too many bytes.
	older := slices.DeleteFunc(slices.Clone(all), func(s start) bool { return s.ID == cur.ID })
	size := cur.Size + incoming
	for _, s := range older {
		size += s.Size
	}
	for len(older) > 0 && (len(older)+1 > c.Starts || size > limit) {
		if err := p.remove(older[0].ID); err != nil {
			return err
		}
		size -= older[0].Size
		older = older[1:]
	}
	free, err := p.free()
	if err != nil {
		return err
	}
	if free-incoming < floor() {
		return fmt.Errorf("only %d MB are free at %s: nothing is written below %d MB, so that Log Keeper never fills it", free>>20, p.Path, floor()>>20)
	}

	if err := p.root.Mkdir(cur.ID, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	for _, t := range todo {
		if t.m.Off > t.from || t.note != "" {
			if err := appendTo(p, path.Join(cur.ID, t.name), t.note, io.NewSectionReader(t.f, t.from, t.m.Off-t.from)); err != nil {
				return err
			}
		}
		cur.Meta.Files[t.name] = t.m
	}
	if err := trim(p, cur.ID, limit); err != nil {
		return err
	}
	cur.Meta.Copied = time.Now().UTC()
	b, err := json.Marshal(cur.Meta)
	if err != nil {
		return err
	}
	return p.replace(path.Join(cur.ID, "meta.json"), bytes.NewReader(b))
}

func appendTo(p *Place, name, note string, r io.Reader) error {
	f, err := p.root.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.MultiReader(strings.NewReader(note), r))
	// synced, or a power cut takes what the page says was copied
	return errors.Join(err, f.Sync(), f.Close())
}

// replace writes a whole file beside the old one and renames it over.
func (p *Place) replace(name string, r io.Reader) error {
	tmp := name + ".new"
	f, err := p.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return errors.Join(err, p.root.Remove(tmp))
	}
	return p.root.Rename(tmp, name)
}

// trim cuts the oldest lines of this start when it alone is over the cap, down to
// three quarters of it so that this does not happen at every copy. The end of a
// log is what tells why a server stopped.
func trim(p *Place, id string, limit int64) error {
	sizes, total := map[string]int64{}, int64(0)
	for _, s := range sources {
		if fi, err := p.root.Lstat(path.Join(id, s[0])); err == nil {
			sizes[s[0]] = fi.Size()
			total += fi.Size()
		}
	}
	if total <= limit {
		return nil
	}
	for name, size := range sizes {
		keep := int64(float64(size) * float64(limit) * 0.75 / float64(total))
		f, err := p.root.Open(path.Join(id, name))
		if err != nil {
			return err
		}
		tail, err := io.ReadAll(io.NewSectionReader(f, size-keep, keep))
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		if i := bytes.IndexByte(tail, '\n'); i >= 0 {
			tail = tail[i+1:]
		}
		head := "[Log Keeper: older lines were cut here to stay under the size cap]\n"
		if err := p.replace(path.Join(id, name), io.MultiReader(strings.NewReader(head), bytes.NewReader(tail))); err != nil {
			return err
		}
	}
	return nil
}

// copyNow copies and keeps the account of it: what was seen, and what went wrong.
func copyNow(c Config, onlyNews bool) error {
	var s seen
	if err := readJSON(seenPath(), &s); err != nil {
		s = seen{}
	}
	target := placePath(c)
	if s.Target != target {
		s = seen{Target: target}
	}
	if onlyNews && !s.OK.IsZero() && !news(s) && readProblem().Text == "" {
		return nil
	}
	// taken before the copy: a line that arrives during it is news next time
	files := map[string]mark{}
	for _, src := range sources {
		if fi, err := os.Lstat(filepath.Join(logDir, src[1])); err == nil && fi.Mode().IsRegular() {
			files[src[0]] = mark{Ino: fi.Sys().(*syscall.Stat_t).Ino, Off: fi.Size()}
		}
	}
	s.Tried = time.Now()
	err := copyLogs(c)
	if err == nil {
		s.Files, s.OK = files, s.Tried
		clearProblem()
	} else {
		noteProblem(err)
	}
	return errors.Join(err, writeJSON(seenPath(), s))
}
