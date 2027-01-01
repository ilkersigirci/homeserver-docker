package plg_search_local

import (
	"errors"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/mickael-kerjean/filestash/server/common"
)

// Use the pool's in-memory OpenZFS statistics. Never open a mount or a
// block device to find out if a deferred scan can run.
type poolActivity struct {
	created, sampled, lastRead int64
	arc, direct                uint64
	failed                     bool
}

// Keep the evidence of activity short-lived compared with the idle timeout.
const activityWindow = 2 * time.Minute

func (p *poolActivity) active(pool string) bool {
	dir := path.Join("/proc/spl/kstat/zfs", pool)
	history, err := os.ReadFile(path.Join(dir, "txgs"))
	if err != nil {
		return p.unavailable(pool, err)
	}
	stats, err := os.ReadFile(path.Join(dir, "iostats"))
	if err != nil {
		return p.unavailable(pool, err)
	}
	active, err := p.observe(string(stats), string(history), noSecondaryCache)
	if err != nil {
		return p.unavailable(pool, err)
	}
	return active
}

func (p *poolActivity) unavailable(pool string, err error) bool {
	if !p.failed {
		Log.Warning("search: waiting for ZFS activity statistics pool=%s error=%s", pool, err)
	}
	*p = poolActivity{failed: true}
	return false
}

var errStats = errors.New("invalid OpenZFS pool statistics")

func statValue(rows, name string) (uint64, error) {
	for line := range strings.Lines(rows) {
		if !strings.HasPrefix(line, name) {
			continue
		}
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == name {
			return strconv.ParseUint(f[2], 10, 64)
		}
	}
	return 0, errStats
}

// An ARC miss can be served by L2ARC. Check only on a new miss and
// conservatively ignore this signal if the host cache size is unknown.
func noSecondaryCache() bool {
	stats, err := os.ReadFile("/proc/spl/kstat/zfs/arcstats")
	if err != nil {
		return false
	}
	size, err := statValue(string(stats), "l2_size")
	return err == nil && size == 0
}

func (p *poolActivity) observe(stats, history string, noL2 func() bool) (bool, error) {
	// Kstat creation and sampling times and TXG births share the kernel's
	// nanosecond clock, even across a container restart.
	header, rows, _ := strings.Cut(stats, "\n")
	fields := strings.Fields(header)
	if len(fields) != 7 {
		return false, errStats
	}
	created, err := strconv.ParseInt(fields[5], 10, 64)
	sampled, stampErr := strconv.ParseInt(fields[6], 10, 64)
	if err != nil || stampErr != nil || created <= 0 || sampled < created {
		return false, errStats
	}
	arc, err := statValue(rows, "arc_read_count")
	direct, directErr := statValue(rows, "direct_read_count")
	if err != nil || directErr != nil {
		return false, errStats
	}
	synced, err := recentSync(history, sampled)
	if err != nil {
		return false, err
	}
	// The first sample, a counter reset or a long gap only sets a baseline.
	next := poolActivity{created: created, sampled: sampled, arc: arc, direct: direct}
	if created == p.created && sampled > p.sampled && sampled-p.sampled <= int64(activityWindow) &&
		arc >= p.arc && direct >= p.direct {
		next.lastRead = p.lastRead
		if direct > p.direct || arc > p.arc && noL2() {
			next.lastRead = p.sampled
		}
	}
	*p = next
	return synced || (p.lastRead > 0 && sampled-p.lastRead <= int64(activityWindow)), nil
}

// A completed TXG accounts for writes including metadata-only moves and
// deletions. Empty TXGs keep advancing even on an idle pool.
func recentSync(history string, sampled int64) (bool, error) {
	header, rows, _ := strings.Cut(history, "\n")
	if !strings.HasPrefix(strings.Join(strings.Fields(header), " "), "txg birth state ndirty nread nwritten ") {
		return false, errStats
	}
	for _, line := range slices.Backward(strings.Split(strings.TrimSpace(rows), "\n")) {
		f := strings.Fields(line)
		if len(f) < 6 {
			return false, errStats
		}
		if f[2] != "C" {
			continue
		}
		birth, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil || birth <= 0 || birth > sampled {
			return false, errStats
		}
		if sampled-birth > int64(activityWindow) {
			break
		}
		read, err := strconv.ParseUint(f[4], 10, 64)
		written, writeErr := strconv.ParseUint(f[5], 10, 64)
		if err != nil || writeErr != nil {
			return false, errStats
		}
		if read > 0 || written > 0 {
			return true, nil
		}
	}
	return false, nil
}
