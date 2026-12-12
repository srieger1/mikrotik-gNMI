package model

import (
	"context"
	"sync"
	"testing"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"

	"github.com/n4tash4/mikrotik-gNMI/internal/routeros"
)

type orderDevice struct {
	*fakeDevice
	omu      sync.Mutex
	started  []string
	finished map[string]bool
	early    []string
}

func (d *orderDevice) Rows(ctx context.Context, res string) ([]Row, error) {
	cpu := res == routeros.CPUResources[0] || res == routeros.CPUResources[1]
	d.omu.Lock()
	if !cpu {
		for _, c := range routeros.CPUResources {
			if !d.finished[c] {
				d.early = append(d.early, res)
			}
		}
	}
	d.started = append(d.started, res)
	d.omu.Unlock()
	time.Sleep(5 * time.Millisecond)
	rows, err := d.fakeDevice.Rows(ctx, res)
	d.omu.Lock()
	d.finished[res] = true
	d.omu.Unlock()
	return rows, err
}

func TestPrefetchReadsCPUResourcesBeforeAnythingElse(t *testing.T) {
	d := &orderDevice{fakeDevice: fixture(), finished: map[string]bool{}}
	get(t, d, pb.GetRequest_ALL, "/system/cpus", "/interfaces", "/system/state")
	if len(d.started) < 3 {
		t.Fatalf("only %v were read", d.started)
	}
	if len(d.early) != 0 {
		t.Errorf("read before the CPU resources finished: %v", d.early)
	}
	if !d.finished["system/resource"] {
		t.Error("system/resource was not read")
	}
}
