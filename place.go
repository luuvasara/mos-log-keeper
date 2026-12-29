package main

// Where the copies are kept. The one thing that must never happen is a write
// under /mnt while the pool is not mounted: it would fill the server's memory and
// hide under the pool later. So the folder is opened first, and what is then
// checked and written is that opened folder, not the name again.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const folder = "log-keeper"

// errNotMounted is told apart because it passes by itself after a start.
var errNotMounted = errors.New("not mounted")

func dev(fi fs.FileInfo) uint64 { return uint64(fi.Sys().(*syscall.Stat_t).Dev) }

// mountType is the file system mounted exactly at path, or "".
func mountType(path string) (string, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	typ := ""
	for _, l := range strings.Split(string(b), "\n") {
		before, after, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(before), strings.Fields(after)
		if ok && len(f) > 4 && len(g) > 0 && f[4] == path {
			typ = g[0] // the last one is on top
		}
	}
	return typ, nil
}

// openMounted opens a folder and refuses it unless a real file system is mounted there.
func openMounted(path, parent string) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNotMounted
	}
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.Root, error) { _ = root.Close(); return nil, err }
	typ, err := mountType(path)
	if err != nil {
		return fail(err)
	}
	here, err1 := root.Stat(".")
	above, err2 := os.Stat(parent)
	if err := errors.Join(err1, err2); err != nil {
		return fail(err)
	}
	if slices.Contains([]string{"", "tmpfs", "ramfs", "rootfs", "overlay", "devtmpfs"}, typ) || dev(here) == dev(above) {
		return fail(errNotMounted)
	}
	return root, nil
}

// Place is the folder log-keeper on the pool or the stick, opened.
type Place struct {
	root *os.Root // the folder log-keeper
	base *os.Root // the pool or stick it is on
	Path string   // its name, for people
}

func (p *Place) Close() {
	_ = p.root.Close()
	_ = p.base.Close()
}

func placePath(c Config) string {
	if c.Keep == "stick" {
		return filepath.Join(stickDir, folder)
	}
	return filepath.Join(mntDir, c.Pool, folder)
}

// openPlace returns nil and no error where the folder does not exist and make is false.
func openPlace(c Config, create bool) (*Place, error) {
	var base *os.Root
	var err error
	what := "the stick"
	if c.Keep == "stick" {
		base, err = openMounted(stickDir, "/")
	} else {
		what = "the pool " + c.Pool
		if !slices.Contains(pools(), c.Pool) {
			return nil, fmt.Errorf("MOS has no pool named %s; choose another on the page", c.Pool)
		}
		base, err = openMounted(filepath.Join(mntDir, c.Pool), mntDir)
	}
	if errors.Is(err, errNotMounted) {
		return nil, fmt.Errorf("%s is %w, so nothing is written: the files would land in the server's memory", what, errNotMounted)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	path := placePath(c)
	fail := func(err error) (*Place, error) { _ = base.Close(); return nil, err }
	was, err := base.Lstat(folder)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return fail(nil)
		}
		if err := base.Mkdir(folder, 0o700); err != nil {
			return fail(err)
		}
		was, err = base.Lstat(folder)
	}
	if err != nil {
		return fail(err)
	}
	// Somebody who can write to the pool's top folder must not choose where root writes.
	if st := was.Sys().(*syscall.Stat_t); !was.IsDir() || st.Uid != uint32(os.Geteuid()) || was.Mode().Perm()&0o022 != 0 {
		return fail(fmt.Errorf("%s is refused: it must be a folder of root's that others cannot write (it holds private data); move it away and save again", path))
	}
	root, err := base.OpenRoot(folder)
	if err != nil {
		return fail(err)
	}
	is, err := root.Stat(".")
	if err == nil && !os.SameFile(is, was) {
		err = fmt.Errorf("%s was replaced while it was opened", path)
	}
	if err == nil && is.Mode().Perm() != 0o700 && c.Keep == "pool" {
		err = private(root)
	}
	if err != nil {
		_ = root.Close()
		return fail(err)
	}
	return &Place{root: root, base: base, Path: path}, nil
}

// private closes the opened folder to other users. By its handle, not its name:
// the name may lead elsewhere by now.
func private(root *os.Root) error { return root.Chmod(".", 0o700) }

// free is the space a normal user could still use, in bytes.
func (p *Place) free() (int64, error) {
	f, err := p.root.Open(".")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var s syscall.Statfs_t
	if err := syscall.Fstatfs(int(f.Fd()), &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

func floor() int64 {
	n, err := strconv.ParseInt(floorMB, 10, 64)
	if err != nil {
		n = 500
	}
	return n << 20
}
