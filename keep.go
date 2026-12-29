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
	"maps"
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
// log that was emptied and has grown past it again is told apart by them. Len is
// how long the kept file was then: what is beyond it was never recorded.
type mark struct {
	Ino uint64 `json:"ino"`
	Off int64  `json:"off"`
	Sum uint32 `json:"sum,omitempty"`
	Len int64  `json:"len,omitempty"`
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
		b, err := p.root.ReadFile(path.Join(e.Name(), "meta.json"))
		switch {
		case err == nil:
			if err := json.Unmarshal(b, &s.Meta); err != nil {
				fmt.Fprintln(os.Stderr, e.Name(), "has a damaged meta.json:", err)
				s.Meta = meta{}
			}
		case !errors.Is(err, fs.ErrNotExist):
			// not "a start without one": nothing may be added or deleted on such a guess
			return nil, fmt.Errorf("a kept start could not be read: %w", err)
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

func seenPath() string    { return filepath.Join(runDir, "seen.json") }
func copyingPath() string { return filepath.Join(runDir, "copying") }

var errNotPlain = errors.New("not a plain file")

func openSource(rel string) (*os.File, *syscall.Stat_t, error) {
	f, err := os.OpenFile(filepath.Join(logDir, rel), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		if err != nil {
			return nil, nil, errors.Join(err, f.Close())
		}
		return nil, nil, errors.Join(fmt.Errorf("%s is %w", rel, errNotPlain), f.Close())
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
		m := s.Files[src[0]]
		if m.Ino != st.Ino || m.Off != fi.Size() {
			return true
		}
		// emptied and grown back to the same size: the last bytes tell
		if sum, err := sourceSum(src[1], m.Off); err != nil || sum != m.Sum {
			return true
		}
	}
	return false
}

func sourceSum(rel string, off int64) (uint32, error) {
	f, _, err := openSource(rel)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return sumBefore(f, off)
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
		// without its meta.json (a write that failed) the folder's name still says whose it is
		if s.Meta.Boot == id || s.Meta.Boot == "" && strings.HasSuffix(s.ID, "-"+id[:8]) {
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
	// false where meta.json is gone or damaged: what is kept then is all there is
	recorded := cur.Meta.Boot != ""
	if !recorded {
		cur.Meta = meta{Boot: id, Started: time.Now().UTC()}
	}
	if cur.Meta.Files == nil {
		cur.Meta.Files = map[string]mark{}
	}
	// lines added by a copy that could not be recorded are copied again: take them off first
	stale := false
	for name, size := range cur.Files {
		if !recorded {
			break
		}
		// shorter than recorded: cut to the cap, and the record of it was lost
		stale = stale || size < cur.Meta.Files[name].Len
		if most := cur.Meta.Files[name].Len; size > most {
			if err := truncate(p, path.Join(cur.ID, name), most); err != nil {
				return err
			}
			cur.Size -= size - most
			cur.Files[name] = most
		}
	}
	if stale {
		if err := record(p, cur.ID, cur.Meta); err != nil {
			return err
		}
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
	// sources that could not be read now: the others are copied, and the copy still counts as failed
	var missed []error
	for _, src := range sources {
		f, st, err := openSource(src[1])
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if errors.Is(err, errNotPlain) || errors.Is(err, syscall.ELOOP) {
			// not a log: nothing to try again, and it must not cost the others
			fmt.Fprintln(os.Stderr, "not copied:", err)
			continue
		}
		if err != nil {
			missed = append(missed, fmt.Errorf("not copied: %w", err))
			continue
		}
		t := piece{name: src[0], f: f, m: mark{Ino: st.Ino, Off: st.Size}}
		if t.m.Sum, err = sumBefore(f, st.Size); err != nil {
			missed = append(missed, fmt.Errorf("not copied, %s changed while it was read: %w", src[1], err))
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
	// A start over the cap on its own is cut after the append, file by file, each
	// written anew beside the old one: the largest of those needs room as well.
	spare := int64(0)
	if total := cur.Size + incoming; total > limit {
		grown := map[string]int64{}
		maps.Copy(grown, cur.Files)
		for _, t := range todo {
			grown[t.name] += t.m.Off - t.from + int64(len(t.note))
		}
		for _, n := range grown {
			spare = max(spare, trimmed(n, total, limit))
		}
	}
	if free-incoming-spare < floor() {
		return fmt.Errorf("only %d MB are free at %s: nothing is written below %d MB, so that Log Keeper never fills it", free>>20, p.Path, floor()>>20)
	}

	switch err := p.root.Mkdir(cur.ID, 0o700); {
	case err == nil:
		// a new folder is recorded before anything goes into it
		if err := errors.Join(syncDir(p, "."), record(p, cur.ID, cur.Meta)); err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrExist):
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
	cur.Meta.Copied = time.Now().UTC()
	// recorded before and after the cut: each time the lengths are those of the files
	if err := record(p, cur.ID, cur.Meta); err != nil {
		return err
	}
	cut, err := trim(p, cur.ID, limit)
	if err == nil && cut {
		err = record(p, cur.ID, cur.Meta)
	}
	return errors.Join(append(missed, err)...)
}

// record writes meta.json with how long each kept file is now.
func record(p *Place, id string, m meta) error {
	for name, at := range m.Files {
		fi, err := p.root.Lstat(path.Join(id, name))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			at.Len = 0
		case err != nil:
			return err
		default:
			at.Len = fi.Size()
		}
		m.Files[name] = at
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return p.replace(path.Join(id, "meta.json"), bytes.NewReader(b))
}

func truncate(p *Place, name string, size int64) error {
	f, err := p.root.OpenFile(name, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Truncate(size), f.Close())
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
	if err := p.root.Rename(tmp, name); err != nil {
		return err
	}
	return syncDir(p, path.Dir(name))
}

// syncDir writes out a folder's entries: without it a power cut can take a new
// or renamed file, synced or not.
func syncDir(p *Place, name string) error {
	d, err := p.root.Open(name)
	if err != nil {
		return err
	}
	err = d.Sync()
	if errors.Is(err, syscall.EINVAL) {
		err = nil // a file system that cannot
	}
	return errors.Join(err, d.Close())
}

// trimmed is what trim leaves of one file of a start that is over the cap.
func trimmed(size, total, limit int64) int64 {
	return int64(float64(size) * float64(limit) * 0.75 / float64(total))
}

// trim cuts the oldest lines of this start when it alone is over the cap, down to
// three quarters of it so that this does not happen at every copy. The end of a
// log is what tells why a server stopped.
func trim(p *Place, id string, limit int64) (bool, error) {
	sizes, total := map[string]int64{}, int64(0)
	for _, s := range sources {
		if fi, err := p.root.Lstat(path.Join(id, s[0])); err == nil {
			sizes[s[0]] = fi.Size()
			total += fi.Size()
		}
	}
	if total <= limit {
		return false, nil
	}
	for name, size := range sizes {
		keep := trimmed(size, total, limit)
		f, err := p.root.Open(path.Join(id, name))
		if err != nil {
			return false, err
		}
		tail, err := io.ReadAll(io.NewSectionReader(f, size-keep, keep))
		if err = errors.Join(err, f.Close()); err != nil {
			return false, err
		}
		if i := bytes.IndexByte(tail, '\n'); i >= 0 {
			tail = tail[i+1:]
		}
		head := "[Log Keeper: older lines were cut here to stay under the size cap]\n"
		if err := p.replace(path.Join(id, name), io.MultiReader(strings.NewReader(head), bytes.NewReader(tail))); err != nil {
			return false, err
		}
	}
	return true, nil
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
			// a sum that cannot be read now stays 0, and the next check looks again
			sum, err := sourceSum(src[1], fi.Size())
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
			files[src[0]] = mark{Ino: fi.Sys().(*syscall.Stat_t).Ino, Off: fi.Size(), Sum: sum}
		}
	}
	s.Tried = time.Now()
	// says since when, to the checks that find the lock taken
	if err := os.WriteFile(copyingPath(), nil, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	err := copyLogs(c)
	if err := os.Remove(copyingPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(os.Stderr, err)
	}
	if err == nil {
		s.Files, s.OK = files, s.Tried
		clearProblem()
	} else {
		noteProblem(err)
	}
	return errors.Join(err, writeJSON(seenPath(), s))
}
