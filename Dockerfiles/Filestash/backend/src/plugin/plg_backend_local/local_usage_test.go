package plg_backend_local

import (
	"reflect"
	"syscall"
	"testing"
)

func TestLocalUsage(t *testing.T) {
	const gb = 1 << 30
	// blocks, free and available in GB, with the quota on tank/media.
	sizes := map[string][3]uint64{
		"/mnt/jet/media":                      {100, 60, 60},
		"/mnt/jet/my files":                   {70, 60, 60},
		"/mnt/tank/media":                     {500, 200, 200},
		"/mnt/tank/backups":                   {1300, 1000, 1000},
		"/mnt/tank/backups/old":               {1300, 1000, 1000},
		"/srv":                                {50, 30, 20},
		"/mnt/gone":                           {10, 5, 5},
		"/mnt/tank/media/.zfs/snapshot/daily": {400, 0, 0},
	}
	statfs := func(path string, fs *syscall.Statfs_t) error {
		size, ok := sizes[path]
		if !ok {
			return syscall.ENOENT
		}
		*fs = syscall.Statfs_t{Frsize: gb, Bsize: 1, Blocks: size[0], Bfree: size[1], Bavail: size[2]}
		return nil
	}
	mounts := `1 0 0:10 / / rw - overlay overlay rw
2 1 0:20 /mnt/jet /mnt/jet rw - zfs jet/containers/root rw
3 2 0:21 / /mnt/jet/media rw shared:1 - zfs jet/media rw
4 2 0:22 / /mnt/jet/my\040files rw - zfs jet/files rw
5 1 0:20 /mnt/tank /mnt/tank rw - zfs jet/containers/root rw
6 5 0:31 / /mnt/tank/media rw - zfs tank/media rw
7 5 0:32 / /mnt/tank/backups rw - zfs tank/backups rw
8 7 0:32 / /mnt/tank/backups/old rw - zfs tank/backups rw
9 1 0:40 / /mnt/tmp rw - tmpfs tmpfs rw
10 1 0:50 / /mnt/tanker rw - zfs other/data rw
11 6 0:33 / /mnt/tank/media/.zfs/snapshot/daily ro - zfs tank/media@daily ro
12 1 0:60 / /mnt/gone/data rw - zfs lost/data rw
`
	for root, want := range map[string][]volume{
		"/mnt/":      {{"jet", 50 * gb, 110 * gb}, {"tank", 600 * gb, 1600 * gb}},
		"/mnt/tank/": {{"tank", 600 * gb, 1600 * gb}},
		"/srv/":      {{"", 20 * gb, 40 * gb}},
		"/missing/":  {},
		// An unreadable dataset is no reason to report the overlay instead.
		"/mnt/gone/": {},
	} {
		if got := measure(root, mounts, statfs); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: expected %v, got %v", root, want, got)
		}
	}
}
