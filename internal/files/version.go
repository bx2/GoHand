package files

import "golang.org/x/sys/unix"

// Version is a cache key for a local file, not a substitute for validating
// newly read content. Include ctime to detect in-place edits with restored
// mtime and inode to detect atomic replacement. Never cache stat failures.
type Version struct {
	device, inode     uint64
	size              int64
	modified, changed unix.Timespec
}

func FileVersion(path string) Version {
	var st unix.Stat_t
	if unix.Lstat(path, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return Version{}
	}
	return Version{uint64(st.Dev), uint64(st.Ino), st.Size, st.Mtim, st.Ctim}
}

func (v Version) Matches(path string) bool { return v != (Version{}) && v == FileVersion(path) }
