//go:build linux

package memlimit

import "golang.org/x/sys/unix"

// hostPhysicalMemory reads the installed RAM (sysinfo totalram × unit)
// for the N% form of the memory-limit grammar. It is the host's (or VM's) RAM, not a
// container cgroup limit — ceilingOf lowers it to cgroup v2
// memory.max.
func hostPhysicalMemory() (uint64, error) {
	var si unix.Sysinfo_t
	if err := unix.Sysinfo(&si); err != nil {
		return 0, err
	}
	return uint64(si.Totalram) * uint64(si.Unit), nil
}
