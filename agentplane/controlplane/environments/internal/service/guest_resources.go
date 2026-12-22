package service

import (
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

type GuestResources interface {
	ResourceSample(*identitypb.EnvironmentTarget, string) (*environmentruntimepb.RuntimeResources, string)
}

func (s *Service) guestReadings(target *identitypb.EnvironmentTarget, incarnation string) []*environmentpb.ResourceReading {
	memory := &environmentpb.ResourceReading{Id: "guest/memory", Label: "Guest RAM"}
	rows := []*environmentpb.ResourceReading{memory}
	if s.guestResources == nil {
		return rows
	}
	sample, boot := s.guestResources.ResourceSample(target, incarnation)
	now := time.Now()
	if boot == "" || sample.GetSampledAt() == nil ||
		sample.SampledAt.AsTime().Before(now.Add(-30*time.Second)) || sample.SampledAt.AsTime().After(now.Add(5*time.Second)) {
		return rows
	}
	if total, free := sample.GetMemoryTotalBytes(), sample.GetMemoryAvailableBytes(); total > 0 &&
		sample.MemoryAvailableBytes != nil && free >= 0 && free <= total {
		memory.SampledAt = sample.SampledAt
		memory.Resource = &environmentpb.ResourceReading_GuestMemory{
			GuestMemory: &environmentpb.GuestMemory{RuntimeBootId: boot, TotalBytes: total, AvailableBytes: free},
		}
		fraction := float64(free) / float64(total)
		if fraction <= .15 {
			memory.Warning = resourceWarning(memory, environmentpb.EnvironmentResourceWarning_REASON_LOW_MEMORY, fraction <= .05)
		}
	}
	seen := map[string]bool{}
	for _, fs := range sample.GetFilesystems() {
		label := map[string]string{"/": "Guest root", "/state": "Guest state", "/state/workspaces": "Guest workspace"}[fs.GetMount()]
		capacity, free := fs.GetCapacityBytes(), fs.GetAvailableBytes()
		if label == "" || seen[fs.Mount] || capacity <= 0 || free < 0 || free > capacity {
			continue
		}
		seen[fs.Mount] = true
		reading := &environmentpb.ResourceReading{
			Id: "guest/fs" + fs.Mount, Label: label, SampledAt: sample.SampledAt,
			Resource: &environmentpb.ResourceReading_GuestFilesystem{GuestFilesystem: &environmentpb.GuestFilesystem{
				RuntimeBootId: boot, Mount: fs.Mount, CapacityBytes: capacity, AvailableBytes: free,
				InodesFree: fs.InodesFree, InodesTotal: fs.InodesTotal,
			}},
		}
		reading.Warning = filesystemWarning(reading, capacity, free, fs.InodesTotal, fs.InodesFree)
		rows = append(rows, reading)
	}
	return rows
}
