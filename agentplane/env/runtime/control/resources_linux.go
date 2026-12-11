package control

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type resourceSampler struct {
	sample atomic.Pointer[environmentruntimepb.RuntimeResources]
	busy   atomic.Bool
}

// A slow filesystem must not delay authenticated lifecycle heartbeats. Share at
// most one background sample across observers; a stalled probe only loses telemetry.
func (s *resourceSampler) latest() *environmentruntimepb.RuntimeResources {
	sample := s.sample.Load()
	if (sample == nil || time.Since(sample.GetSampledAt().AsTime()) >= forwardHeartbeatInterval) &&
		s.busy.CompareAndSwap(false, true) {
		go func() {
			defer s.busy.Store(false)
			s.sample.Store(sampleResources())
		}()
	}
	return sample
}

// Telemetry is best-effort. Only measure actual mounts, so an unmounted workspace
// never looks like a second filesystem with the state filesystem's capacity.
func sampleResources() *environmentruntimepb.RuntimeResources {
	sample := &environmentruntimepb.RuntimeResources{SampledAt: timestamppb.Now()}
	if contents, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(contents), "\n") {
			fields := strings.Fields(line)
			if len(fields) != 3 || fields[2] != "kB" {
				continue
			}
			value, err := strconv.ParseInt(fields[1], 10, 53)
			if err != nil || value < 0 {
				continue
			}
			bytes := value * 1024
			switch fields[0] {
			case "MemTotal:":
				sample.MemoryTotalBytes = &bytes
			case "MemAvailable:":
				sample.MemoryAvailableBytes = &bytes
			}
		}
	}

	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return sample
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	seen := map[string]bool{}
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 6 {
			continue
		}
		mount := fields[4]
		if seen[mount] || (mount != "/" && mount != "/state" && mount != "/state/workspaces") ||
			!strings.Contains(","+fields[5]+",", ",rw,") {
			continue
		}
		seen[mount] = true
		var fs syscall.Statfs_t
		if err := syscall.Statfs(mount, &fs); err != nil || fs.Blocks == 0 || fs.Bsize <= 0 {
			continue
		}
		item := &environmentruntimepb.RuntimeFilesystem{
			Mount: mount, CapacityBytes: int64(fs.Blocks) * int64(fs.Bsize), AvailableBytes: int64(fs.Bavail) * int64(fs.Bsize),
		}
		if fs.Files > 0 {
			total, free := int64(fs.Files), int64(fs.Ffree)
			item.InodesTotal, item.InodesFree = &total, &free
		}
		sample.Filesystems = append(sample.Filesystems, item)
	}
	return sample
}
