package transfer

import (
	"fmt"
	"math"
	"math/bits"

	"golang.org/x/sys/unix"
)

func (SystemDisk) FreeBytes(folder string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(folder, &stat); err != nil {
		return 0, fmt.Errorf("free space of %s: %w", folder, err)
	}
	size := stat.Frsize
	if size == 0 { // Old file systems report only the block size.
		size = stat.Bsize
	}
	high, free := bits.Mul64(stat.Bavail, uint64(size))
	if high != 0 || free > math.MaxInt64 { // Network file systems may report no limit.
		return math.MaxInt64, nil
	}
	return int64(free), nil
}
