// Package userfs implements Unraid-style "user shares": a FUSE union
// filesystem that presents one merged view over N backend directories
// with priority ordering (mergerfs-like semantics).
//
// Lookup/Getattr resolve to the first backend that has the entry.
// Readdir merges all backends, deduped by name (first occurrence wins).
// Creates land on the first backend with enough free space (Unraid
// default: cache first, then disk1, disk2, ...), falling back to the
// first backend. Unlink/Rmdir remove from every backend. Rename renames
// in place when source and destination share a backend, otherwise
// copies then deletes. Statfs aggregates across backends.
package userfs

import (
	"context"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// Mount mounts a union filesystem at mpt over dirs (priority order,
// highest priority first). Backends that do not exist (or are not
// directories) are skipped gracefully. Returns the running server;
// the caller must call server.Unmount() (or Unmount(s)) to tear down.
func Mount(mpt string, dirs []string) (*fuse.Server, error) {
	if err := os.MkdirAll(mpt, 0o755); err != nil {
		return nil, err
	}

	root := &UnionRoot{
		backends: make([]*backend, 0, len(dirs)),
	}
	root.nextIno.Store(1 << 62)

	for _, d := range dirs {
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		st, err := os.Stat(abs)
		if err != nil || !st.IsDir() {
			// Skip missing or non-directory backends gracefully.
			continue
		}
		root.backends = append(root.backends, &backend{path: abs})
	}

	opts := &fs.Options{
		MountOptions: fuse.MountOptions{
			FsName:      "fuse.usershare",
			AllowOther:  true,
			DirectMount: true,
		},
		EntryTimeout:    ptrDur(time.Second),
		AttrTimeout:     ptrDur(time.Second),
		NegativeTimeout: ptrDur(100 * time.Millisecond),
	}

	return fs.Mount(mpt, root, opts)
}

// Unmount tears down a server previously returned by Mount.
func Unmount(s *fuse.Server) error {
	if s == nil {
		return nil
	}
	s.Unmount()
	return nil
}

func ptrDur(d time.Duration) *time.Duration { return &d }

// backend is one priority-ordered backend directory of a union.
type backend struct {
	path string
}

// freeBytes reports the free space (Bfree * Frsize) of a backend.
func (b *backend) freeBytes() uint64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(b.path, &st); err != nil {
		return 0
	}
	if st.Frsize == 0 {
		return 0
	}
	return uint64(st.Bfree) * uint64(st.Frsize)
}

// UnionRoot is the root node of a union mount.
type UnionRoot struct {
	fs.Inode

	backends []*backend
	nextIno  atomic.Uint64
}

// UnionNode is a node inside a union mount. It resolves its backing
// path by scanning the backends in priority order.
type UnionNode struct {
	fs.Inode

	root *UnionRoot
	name string
}

// --- helpers ---

func (r *UnionRoot) newIno() uint64 { return r.nextIno.Add(1) }

// backendForName returns the first backend whose path has entry name.
func (r *UnionRoot) backendForName(name string) (*backend, string, syscall.Stat_t, bool) {
	for _, b := range r.backends {
		p := filepath.Join(b.path, name)
		var st syscall.Stat_t
		if err := syscall.Lstat(p, &st); err == nil {
			return b, p, st, true
		}
	}
	return nil, "", syscall.Stat_t{}, false
}

// pickBackend chooses the backend to create new content in: the first
// backend (priority order) with at least size free bytes; if none has
// enough space, the first backend is used (Unraid default behavior).
func (r *UnionRoot) pickBackend(size uint64) *backend {
	if len(r.backends) == 0 {
		return nil
	}
	for _, b := range r.backends {
		if b.freeBytes() >= size {
			return b
		}
	}
	return r.backends[0]
}

// nodePath returns the absolute backing path of this node in the
// first backend that has it.
func (n *UnionNode) nodePath() string {
	_, p, _, ok := n.root.backendForName(n.name)
	if !ok {
		// Fall back to the parent-relative path via the first backend.
		if len(n.root.backends) > 0 {
			return filepath.Join(n.root.backends[0].path, n.name)
		}
	}
	return p
}

func fillOut(out *fuse.EntryOut, st *syscall.Stat_t, ino uint64) {
	out.Attr.FromStat(st)
	out.NodeId = ino
	out.Generation = 1
	out.EntryValid = 1
	out.AttrValid = 1
}

func (r *UnionRoot) childInode(ctx context.Context, parent *fs.Inode, name string, st *syscall.Stat_t) *fs.Inode {
	node := &UnionNode{root: r, name: name}
	attr := fs.StableAttr{
		Mode: uint32(st.Mode),
		Ino:  r.newIno(),
		Gen:  1,
	}
	return parent.NewInode(ctx, node, attr)
}

func modeToStatMode(m os.FileMode) uint32 {
	var ifmt uint32
	switch {
	case m.IsDir():
		ifmt = syscall.S_IFDIR
	case m&os.ModeSymlink != 0:
		ifmt = syscall.S_IFLNK
	default:
		ifmt = syscall.S_IFREG
	}
	return ifmt | uint32(m.Perm())
}

// visibleName applies minimal Unraid-style filtering: names starting
// with "+" or "." are hidden from directory listings.
func visibleName(name string) bool {
	if name == "." || name == ".." {
		return false
	}
	if len(name) > 0 && (name[0] == '+' || name[0] == '.') {
		return false
	}
	return true
}

// --- root directory operations ---

var _ = (fs.NodeLookuper)((*UnionRoot)(nil))

func (r *UnionRoot) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	b, _, st, ok := r.backendForName(name)
	_ = b
	if !ok {
		return nil, syscall.ENOENT
	}
	ino := r.newIno()
	fillOut(out, &st, ino)
	return r.childInode(ctx, r.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeGetattrer)((*UnionRoot)(nil))

func (r *UnionRoot) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	// Attributes of the union root come from the first backend.
	if len(r.backends) > 0 {
		var st syscall.Stat_t
		if err := syscall.Stat(r.backends[0].path, &st); err == nil {
			out.Attr.FromStat(&st)
			out.AttrValid = 1
			return syscall.Errno(0)
		}
	}
	// No backends: synthesize a directory.
	now := time.Now()
	out.Attr.Mode = syscall.S_IFDIR | 0o755
	out.Attr.Nlink = 2
	out.AttrValid = 1
	out.Attr.Atime = uint64(now.Unix())
	out.Attr.Mtime = uint64(now.Unix())
	out.Attr.Ctime = uint64(now.Unix())
	return syscall.Errno(0)
}

var _ = (fs.NodeReaddirer)((*UnionRoot)(nil))
var _ = (fs.NodeOpendirer)((*UnionRoot)(nil))

func (r *UnionRoot) Opendir(ctx context.Context) syscall.Errno { return 0 }

func (r *UnionRoot) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	return r.readdir(r.backends)
}

// readdir merges the listings of the given backends, deduped by name;
// the first occurrence (highest priority) wins.
func (r *UnionRoot) readdir(backends []*backend) (fs.DirStream, syscall.Errno) {
	seen := make(map[string]bool)
	var entries []fuse.DirEntry

	for _, b := range backends {
		d, err := os.ReadDir(b.path)
		if err != nil {
			continue
		}
		for _, de := range d {
			if !visibleName(de.Name()) || seen[de.Name()] {
				continue
			}
			seen[de.Name()] = true
			m := de.Type()
			entries = append(entries, fuse.DirEntry{
				Ino:  r.newIno(),
				Name: de.Name(),
				Mode: modeToStatMode(m),
			})
		}
	}
	return fs.NewListDirStream(entries), 0
}

var _ = (fs.NodeMkdirer)((*UnionRoot)(nil))

func (r *UnionRoot) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	b := r.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	p := filepath.Join(b.path, name)
	if err := syscall.Mkdir(p, mode); err != nil {
		return nil, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return nil, fs.ToErrno(err)
	}
	ino := r.newIno()
	fillOut(out, &st, ino)
	return r.childInode(ctx, r.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeMknoder)((*UnionRoot)(nil))

func (r *UnionRoot) Mknod(ctx context.Context, name string, mode, rdev uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	b := r.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	p := filepath.Join(b.path, name)
	if err := syscall.Mknod(p, mode, int(rdev)); err != nil {
		return nil, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return nil, fs.ToErrno(err)
	}
	ino := r.newIno()
	fillOut(out, &st, ino)
	return r.childInode(ctx, r.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeSymlinker)((*UnionRoot)(nil))

func (r *UnionRoot) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	b := r.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	p := filepath.Join(b.path, name)
	if err := syscall.Symlink(target, p); err != nil {
		return nil, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		syscall.Unlink(p)
		return nil, fs.ToErrno(err)
	}
	ino := r.newIno()
	fillOut(out, &st, ino)
	return r.childInode(ctx, r.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeLinker)((*UnionRoot)(nil))

func (r *UnionRoot) Link(ctx context.Context, target fs.InodeEmbedder, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	tn, ok := target.(*UnionNode)
	if !ok {
		return nil, syscall.EXDEV
	}
	src := tn.nodePath()
	if _, err := os.Lstat(src); err != nil {
		return nil, syscall.ENOENT
	}
	b := r.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	dst := filepath.Join(b.path, name)
	if err := os.Link(src, dst); err != nil {
		if err.(*os.PathError).Err == syscall.EXDEV {
			// Cross-device: copy instead.
			if cerr := copyFile(src, dst); cerr != nil {
				return nil, fs.ToErrno(cerr)
			}
		} else {
			return nil, fs.ToErrno(err)
		}
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(dst, &st); err != nil {
		return nil, fs.ToErrno(err)
	}
	ino := r.newIno()
	fillOut(out, &st, ino)
	return r.childInode(ctx, r.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeCreater)((*UnionRoot)(nil))

func (r *UnionRoot) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	b := r.pickBackend(0)
	if b == nil {
		return nil, nil, 0, syscall.ENOENT
	}
	p := filepath.Join(b.path, name)
	f, err := os.OpenFile(p, int(flags)|os.O_CREATE, os.FileMode(mode))
	if err != nil {
		return nil, nil, 0, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		f.Close()
		return nil, nil, 0, fs.ToErrno(err)
	}
	f.Close()
	ino := r.newIno()
	fillOut(out, &st, ino)
	node := r.childInode(ctx, r.EmbeddedInode(), name, &st)

	fh, err := os.OpenFile(p, int(flags), os.FileMode(mode))
	if err != nil {
		return node, nil, 0, fs.ToErrno(err)
	}
	return node, fs.NewLoopbackFileFromOS(fh), 0, 0
}

var _ = (fs.NodeUnlinker)((*UnionRoot)(nil))

func (r *UnionRoot) Unlink(ctx context.Context, name string) syscall.Errno {
	return removeAllBackends(r, name, false)
}

var _ = (fs.NodeRmdirer)((*UnionRoot)(nil))

func (r *UnionRoot) Rmdir(ctx context.Context, name string) syscall.Errno {
	return removeAllBackends(r, name, true)
}

// removeAllBackends removes name from every backend that has it. If
// dirOnly is true, only directories are removed (rmdir semantics).
func removeAllBackends(r *UnionRoot, name string, dirOnly bool) syscall.Errno {
	found := false
	for _, b := range r.backends {
		p := filepath.Join(b.path, name)
		var st syscall.Stat_t
		if err := syscall.Lstat(p, &st); err != nil {
			continue
		}
		if dirOnly && st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			continue
		}
		if err := syscall.Unlink(p); err != nil {
			if dirOnly {
				if err := syscall.Rmdir(p); err != nil {
					continue
				}
			}
		}
		found = true
	}
	if !found {
		return syscall.ENOENT
	}
	return 0
}

var _ = (fs.NodeRenamer)((*UnionRoot)(nil))

func (r *UnionRoot) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	return renameInUnion(r, name, newParent, newName, flags)
}

var _ = (fs.NodeStatfser)((*UnionRoot)(nil))

func (r *UnionRoot) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	// Aggregate across all live backends.
	var got bool
	for _, b := range r.backends {
		var st syscall.Statfs_t
		if err := syscall.Statfs(b.path, &st); err != nil {
			continue
		}
		out.Blocks += uint64(st.Blocks)
		out.Bfree += uint64(st.Bfree)
		out.Bavail += uint64(st.Bavail)
		out.Files += uint64(st.Files)
		out.Ffree += uint64(st.Ffree)
		if !got {
			out.Bsize = uint32(st.Bsize)
			out.Frsize = uint32(st.Frsize)
			out.NameLen = uint32(st.Namelen)
			got = true
		}
	}
	if !got {
		return syscall.EIO
	}
	return 0
}

// --- node (non-root) operations ---

var _ = (fs.NodeLookuper)((*UnionNode)(nil))

func (n *UnionNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	_, _, st, ok := n.root.backendForName(filepath.Join(n.name, name))
	if !ok {
		return nil, syscall.ENOENT
	}
	ino := n.root.newIno()
	fillOut(out, &st, ino)
	return n.root.childInode(ctx, n.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeGetattrer)((*UnionNode)(nil))

func (n *UnionNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	p := n.nodePath()
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return fs.ToErrno(err)
	}
	out.Attr.FromStat(&st)
	out.AttrValid = 1
	return 0
}

var _ = (fs.NodeOpener)((*UnionNode)(nil))

func (n *UnionNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	// Directories are handled by Opendir/Readdir.
	var st syscall.Stat_t
	p := n.nodePath()
	if err := syscall.Lstat(p, &st); err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFDIR {
		return nil, 0, 0
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	return fs.NewLoopbackFileFromOS(f), 0, 0
}

var _ = (fs.NodeOpendirer)((*UnionNode)(nil))

func (n *UnionNode) Opendir(ctx context.Context) syscall.Errno { return 0 }

var _ = (fs.NodeReaddirer)((*UnionNode)(nil))

func (n *UnionNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	// Merge the subdirectories of this node across all backends.
	var subs []*backend
	for _, b := range n.root.backends {
		p := filepath.Join(b.path, n.name)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			subs = append(subs, &backend{path: p})
		}
	}
	sub := &UnionRoot{backends: subs}
	sub.nextIno.Store(n.root.nextIno.Load())
	return sub.readdir(subs)
}

var _ = (fs.NodeMkdirer)((*UnionNode)(nil))

func (n *UnionNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	b := n.root.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	p := filepath.Join(b.path, n.name, name)
	if err := syscall.Mkdir(p, mode); err != nil {
		return nil, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return nil, fs.ToErrno(err)
	}
	ino := n.root.newIno()
	fillOut(out, &st, ino)
	return n.root.childInode(ctx, n.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeMknoder)((*UnionNode)(nil))

func (n *UnionNode) Mknod(ctx context.Context, name string, mode, rdev uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	b := n.root.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	p := filepath.Join(b.path, n.name, name)
	if err := syscall.Mknod(p, mode, int(rdev)); err != nil {
		return nil, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return nil, fs.ToErrno(err)
	}
	ino := n.root.newIno()
	fillOut(out, &st, ino)
	return n.root.childInode(ctx, n.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeSymlinker)((*UnionNode)(nil))

func (n *UnionNode) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	b := n.root.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	p := filepath.Join(b.path, n.name, name)
	if err := syscall.Symlink(target, p); err != nil {
		return nil, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		syscall.Unlink(p)
		return nil, fs.ToErrno(err)
	}
	ino := n.root.newIno()
	fillOut(out, &st, ino)
	return n.root.childInode(ctx, n.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeLinker)((*UnionNode)(nil))

func (n *UnionNode) Link(ctx context.Context, target fs.InodeEmbedder, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	tn, ok := target.(*UnionNode)
	if !ok {
		return nil, syscall.EXDEV
	}
	src := tn.nodePath()
	if _, err := os.Lstat(src); err != nil {
		return nil, syscall.ENOENT
	}
	b := n.root.pickBackend(0)
	if b == nil {
		return nil, syscall.ENOENT
	}
	dst := filepath.Join(b.path, n.name, name)
	if err := os.Link(src, dst); err != nil {
		if pe, isPE := err.(*os.PathError); isPE && pe.Err == syscall.EXDEV {
			if cerr := copyFile(src, dst); cerr != nil {
				return nil, fs.ToErrno(cerr)
			}
		} else {
			return nil, fs.ToErrno(err)
		}
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(dst, &st); err != nil {
		return nil, fs.ToErrno(err)
	}
	ino := n.root.newIno()
	fillOut(out, &st, ino)
	return n.root.childInode(ctx, n.EmbeddedInode(), name, &st), 0
}

var _ = (fs.NodeCreater)((*UnionNode)(nil))

func (n *UnionNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	b := n.root.pickBackend(0)
	if b == nil {
		return nil, nil, 0, syscall.ENOENT
	}
	dir := filepath.Join(b.path, n.name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, 0, fs.ToErrno(err)
	}
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, int(flags)|os.O_CREATE, os.FileMode(mode))
	if err != nil {
		return nil, nil, 0, fs.ToErrno(err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		f.Close()
		return nil, nil, 0, fs.ToErrno(err)
	}
	f.Close()
	ino := n.root.newIno()
	fillOut(out, &st, ino)
	node := n.root.childInode(ctx, n.EmbeddedInode(), name, &st)

	fh, err := os.OpenFile(p, int(flags), os.FileMode(mode))
	if err != nil {
		return node, nil, 0, fs.ToErrno(err)
	}
	return node, fs.NewLoopbackFileFromOS(fh), 0, 0
}

var _ = (fs.NodeUnlinker)((*UnionNode)(nil))

func (n *UnionNode) Unlink(ctx context.Context, name string) syscall.Errno {
	return removeInDir(n.root, filepath.Join(n.name, name), false)
}

var _ = (fs.NodeRmdirer)((*UnionNode)(nil))

func (n *UnionNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	return removeInDir(n.root, filepath.Join(n.name, name), true)
}

// removeInDir removes rel (a path relative to the union root) from
// every backend that has it.
func removeInDir(r *UnionRoot, rel string, dirOnly bool) syscall.Errno {
	found := false
	for _, b := range r.backends {
		p := filepath.Join(b.path, rel)
		var st syscall.Stat_t
		if err := syscall.Lstat(p, &st); err != nil {
			continue
		}
		if dirOnly && st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			continue
		}
		if st.Mode&syscall.S_IFMT == syscall.S_IFDIR {
			if err := syscall.Rmdir(p); err != nil {
				continue
			}
		} else {
			if err := syscall.Unlink(p); err != nil {
				continue
			}
		}
		found = true
	}
	if !found {
		return syscall.ENOENT
	}
	return 0
}

var _ = (fs.NodeRenamer)((*UnionNode)(nil))

func (n *UnionNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	rel := filepath.Join(n.name, name)
	return renameInUnion(n.root, rel, newParent, newName, flags)
}

var _ = (fs.NodeSetattrer)((*UnionNode)(nil))

func (n *UnionNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	p := n.nodePath()

	if m, ok := in.GetMode(); ok {
		if err := syscall.Chmod(p, m); err != nil {
			return fs.ToErrno(err)
		}
	}
	uid, uok := in.GetUID()
	gid, gok := in.GetGID()
	if uok || gok {
		suid, sgid := -1, -1
		if uok {
			suid = int(uid)
		}
		if gok {
			sgid = int(gid)
		}
		if err := syscall.Lchown(p, suid, sgid); err != nil {
			return fs.ToErrno(err)
		}
	}
	if size, ok := in.GetSize(); ok {
		if err := syscall.Truncate(p, int64(size)); err != nil {
			return fs.ToErrno(err)
		}
	}

	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return fs.ToErrno(err)
	}
	out.Attr.FromStat(&st)
	out.AttrValid = 1
	return 0
}

func (n *UnionNode) Truncate(ctx context.Context, size int64, fh fs.FileHandle) syscall.Errno {
	if err := syscall.Truncate(n.nodePath(), int64(size)); err != nil {
		return fs.ToErrno(err)
	}
	return 0
}

var _ = (fs.NodeGetxattrer)((*UnionNode)(nil))

func (n *UnionNode) Getxattr(ctx context.Context, attr string, dest []byte) (uint32, syscall.Errno) {
	p := n.nodePath()
	size, err := unix.Lgetxattr(p, attr, dest)
	if err != nil {
		return 0, fs.ToErrno(err)
	}
	return uint32(size), 0
}

var _ = (fs.NodeSetxattrer)((*UnionNode)(nil))

func (n *UnionNode) Setxattr(ctx context.Context, attr string, data []byte, flags uint32) syscall.Errno {
	p := n.nodePath()
	return fs.ToErrno(unix.Lsetxattr(p, attr, data, 0))
}

var _ = (fs.NodeListxattrer)((*UnionNode)(nil))

func (n *UnionNode) Listxattr(ctx context.Context, dest []byte) (uint32, syscall.Errno) {
	p := n.nodePath()
	size, err := unix.Listxattr(p, dest)
	if err != nil {
		return 0, fs.ToErrno(err)
	}
	return uint32(size), 0
}

var _ = (fs.NodeRemovexattrer)((*UnionNode)(nil))

func (n *UnionNode) Removexattr(ctx context.Context, attr string) syscall.Errno {
	return fs.ToErrno(unix.Lremovexattr(n.nodePath(), attr))
}

var _ = (fs.NodeReadlinker)((*UnionNode)(nil))

func (n *UnionNode) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	for _, b := range n.root.backends {
		p := filepath.Join(b.path, n.name)
		t, err := os.Readlink(p)
		if err == nil {
			return []byte(t), 0
		}
	}
	return nil, syscall.ENOENT
}

// --- rename / copy machinery ---

// renameInUnion renames rel (relative to the union root) to newName
// under newParent. If source and destination resolve to the same
// backend, rename happens there; otherwise the entry is copied to the
// destination backend and then deleted from all backends.
func renameInUnion(r *UnionRoot, rel string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	srcParentRel := filepath.Dir(rel)
	srcName := filepath.Base(rel)

	// Locate the source in each backend.
	type loc struct {
		b    *backend
		path string
		st   syscall.Stat_t
	}
	var srcs []loc
	for _, b := range r.backends {
		p := filepath.Join(b.path, srcParentRel, srcName)
		var st syscall.Stat_t
		if err := syscall.Lstat(p, &st); err == nil {
			srcs = append(srcs, loc{b: b, path: p, st: st})
		}
	}
	if len(srcs) == 0 {
		return syscall.ENOENT
	}

	// Determine the destination backend and path.
	var dstB *backend
	switch np := newParent.(type) {
	case *UnionNode:
		// Destination parent lives under some backend; use the first
		// backend that has the parent directory.
		for _, b := range r.backends {
			p := filepath.Join(b.path, np.name)
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				dstB = &backend{path: p}
				break
			}
		}
	case *UnionRoot:
		dstB = r.pickBackend(0)
	}
	if dstB == nil {
		return syscall.ENOENT
	}
	dstPath := filepath.Join(dstB.path, newName)

	// Same-backend fast path: if the source lives in the destination
	// backend (or only in one backend which is the destination),
	// rename in place.
	for _, s := range srcs {
		if s.b.path == dstB.path {
			if err := syscall.Rename(s.path, dstPath); err != nil {
				return fs.ToErrno(err)
			}
			return 0
		}
	}

	// Cross-backend: copy from the highest-priority source, then
	// delete the source from every backend.
	src := srcs[0]
	if err := copyTree(src.path, dstPath); err != nil {
		return fs.ToErrno(err)
	}
	for _, s := range srcs {
		if s.st.Mode&syscall.S_IFMT == syscall.S_IFDIR {
			syscall.Rmdir(s.path)
		} else {
			syscall.Unlink(s.path)
		}
	}
	return 0
}

// copyTree copies src to dst, recursively for directories.
func copyTree(src, dst string) error {
	var st syscall.Stat_t
	if err := syscall.Lstat(src, &st); err != nil {
		return err
	}
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		if err := os.MkdirAll(dst, os.FileMode(st.Mode)&os.ModePerm); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	case syscall.S_IFLNK:
		t, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(t, dst)
	default:
		return copyFile(src, dst)
	}
}

// copyFile copies a regular file, preserving permissions.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(src, &st); err == nil {
		os.Chmod(dst, os.FileMode(st.Mode)&os.ModePerm)
	}
	return out.Close()
}
