package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tym83/siliconetes/pkg/devcard"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"
)

const cdiKind = driverName + "/gpu"

// plugin is the kubelet side of the driver: it prepares allocated devices of this node's card by
// writing a CDI spec whose container edits inject the device identity as environment variables.
// The device is the emulated card, so there is no device node to pass into the container.
type plugin struct {
	fw     *devcard.Firmware
	pub    *Publisher
	cdiDir string
	log    *eventLog

	mu       sync.Mutex
	prepared map[types.UID]bool
	health   chan struct{}
}

type cdiSpec struct {
	Version string      `json:"cdiVersion"`
	Kind    string      `json:"kind"`
	Devices []cdiDevice `json:"devices"`
}
type cdiDevice struct {
	Name  string   `json:"name"`
	Edits cdiEdits `json:"containerEdits"`
}
type cdiEdits struct {
	Env []string `json:"env"`
}

func (p *plugin) specPath(uid types.UID) string {
	return filepath.Join(p.cdiDir, "siliconetes-gpu-"+string(uid)+".json")
}

func (p *plugin) PrepareResourceClaims(ctx context.Context, claims []*resourceapi.ResourceClaim) (map[types.UID]kubeletplugin.PrepareResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[types.UID]kubeletplugin.PrepareResult{}
	for _, c := range claims {
		out[c.UID] = p.prepare(c)
	}
	return out, nil
}

func (p *plugin) prepare(c *resourceapi.ResourceClaim) kubeletplugin.PrepareResult {
	card, _, _ := p.fw.Snapshot()
	if card == nil {
		return kubeletplugin.PrepareResult{Err: fmt.Errorf("no card in the slot")}
	}
	devs, _ := p.pub.Devices(card)
	byName := map[string]bool{}
	for _, d := range devs {
		byName[d.Name] = true
	}
	spec := cdiSpec{Version: "0.5.0", Kind: cdiKind}
	var res kubeletplugin.PrepareResult
	for _, r := range c.Status.Allocation.Devices.Results {
		if r.Driver != driverName || r.Pool != p.pub.pool {
			continue
		}
		if !byName[r.Device] {
			return kubeletplugin.PrepareResult{Err: fmt.Errorf("device %s is not on the card", r.Device)}
		}
		if i := strings.Index(r.Device, "-mig-"); i > 0 {
			prof := migProfileOf(r.Device)
			n, cyc, err := p.fw.SetMIG(prof)
			if err != nil {
				return kubeletplugin.PrepareResult{Err: err}
			}
			p.log.Printf("mig-configured claim=%s/%s device=%s profile=%d instances=%d cycles=%d",
				c.Namespace, c.Name, r.Device, prof, n, cyc)
		}
		name := string(c.UID) + "-" + r.Device
		spec.Devices = append(spec.Devices, cdiDevice{Name: name, Edits: cdiEdits{Env: []string{
			"SILICONETES_GPU=" + r.Device,
			"SILICONETES_GPU_UUID=" + card.UUID,
			"SILICONETES_GPU_PRODUCT=" + card.Product,
			fmt.Sprintf("SILICONETES_GPU_SLOT=%d", card.Slot),
		}}})
		res.Devices = append(res.Devices, kubeletplugin.Device{Requests: []string{r.Request},
			PoolName: r.Pool, DeviceName: r.Device, CDIDeviceIDs: []string{cdiKind + "=" + name}})
	}
	b, _ := json.MarshalIndent(spec, "", "  ")
	if err := os.MkdirAll(p.cdiDir, 0o755); err != nil {
		return kubeletplugin.PrepareResult{Err: err}
	}
	if err := os.WriteFile(p.specPath(c.UID), b, 0o644); err != nil {
		return kubeletplugin.PrepareResult{Err: err}
	}
	p.prepared[c.UID] = true
	p.log.Printf("claim-prepared claim=%s/%s devices=%d cdi=%s", c.Namespace, c.Name, len(res.Devices), p.specPath(c.UID))
	return res
}

func migProfileOf(dev string) uint32 {
	for id, m := range devcard.MIGProfiles {
		if strings.Contains(dev, "-mig-"+strings.ReplaceAll(m.Name, ".", "-")+"-") {
			return id
		}
	}
	return 0
}

func (p *plugin) UnprepareResourceClaims(ctx context.Context, claims []kubeletplugin.NamespacedObject) (map[types.UID]error, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[types.UID]error{}
	for _, c := range claims {
		err := os.Remove(p.specPath(c.UID))
		if os.IsNotExist(err) {
			err = nil
		}
		delete(p.prepared, c.UID)
		out[c.UID] = err
		p.log.Printf("claim-unprepared claim=%s uid=%s", c.NamespacedName, c.UID)
	}
	return out, nil
}

func (p *plugin) HandleError(ctx context.Context, err error, msg string) {
	p.log.Printf("plugin-error msg=%q err=%q", msg, err)
}

// WatchHealthStatus reports the card's devices to the kubelet: healthy when no taint condition
// holds, unhealthy with the conditions as the message otherwise.
func (p *plugin) WatchHealthStatus(ctx context.Context, reports chan<- kubeletplugin.DeviceHealthReport) error {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		card, h, _ := p.fw.Snapshot()
		var rep kubeletplugin.DeviceHealthReport
		if card != nil {
			devs, _ := p.pub.Devices(card)
			st, msg := kubeletplugin.HealthStatusHealthy, ""
			if conds := h.Conditions(); len(conds) > 0 {
				st = kubeletplugin.HealthStatusUnhealthy
				for _, c := range conds {
					msg += c.Key + "=" + c.Value + " "
				}
			}
			for _, d := range devs {
				rep.Devices = append(rep.Devices, kubeletplugin.DeviceHealth{PoolName: p.pub.pool,
					DeviceName: d.Name, Health: st, LastUpdated: time.Now(), Message: strings.TrimSpace(msg)})
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case reports <- rep:
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-p.health:
		}
	}
}
