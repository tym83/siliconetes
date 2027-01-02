package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tym83/siliconetes/pkg/devcard"
	resourceapi "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

const driverName = "gpu.siliconetes.io"

// Publisher turns the firmware's view of the slot into DRA objects: one pool per node, published
// as a devices slice plus (for MIG partitions) a shared-counters slice, and device taints.
type Publisher struct {
	cs         kubernetes.Interface
	node, pool string
	nodeUID    types.UID
	gen        int64
	partitions bool
	taintVia   string // "slice" (ResourceSlice device taints) or "rule" (DeviceTaintRule)
	taintTime  map[string]metav1.Time
	rules      map[string]bool
	log        *eventLog
}

func NewPublisher(cs kubernetes.Interface, node string, partitions bool, taintVia string, log *eventLog) *Publisher {
	return &Publisher{cs: cs, node: node, pool: node, partitions: partitions, taintVia: taintVia,
		taintTime: map[string]metav1.Time{}, rules: map[string]bool{}, log: log}
}

func (p *Publisher) slices() resourceV1Slices { return p.cs.ResourceV1().ResourceSlices() }

type resourceV1Slices = interface {
	Create(context.Context, *resourceapi.ResourceSlice, metav1.CreateOptions) (*resourceapi.ResourceSlice, error)
	Update(context.Context, *resourceapi.ResourceSlice, metav1.UpdateOptions) (*resourceapi.ResourceSlice, error)
	Get(context.Context, string, metav1.GetOptions) (*resourceapi.ResourceSlice, error)
	Delete(context.Context, string, metav1.DeleteOptions) error
	List(context.Context, metav1.ListOptions) (*resourceapi.ResourceSliceList, error)
}

// Init reads the node UID and the highest generation already published for this pool, so that
// generations keep increasing across restarts, and makes sure the DeviceClasses exist.
func (p *Publisher) Init(ctx context.Context) error {
	n, err := p.cs.CoreV1().Nodes().Get(ctx, p.node, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get node %s: %w", p.node, err)
	}
	p.nodeUID = n.UID
	l, err := p.slices().List(ctx, metav1.ListOptions{
		FieldSelector: "spec.driver=" + driverName + ",spec.nodeName=" + p.node})
	if err != nil {
		return fmt.Errorf("list slices: %w", err)
	}
	for _, s := range l.Items {
		if s.Spec.Pool.Generation > p.gen {
			p.gen = s.Spec.Pool.Generation
		}
	}
	return p.ensureClasses(ctx)
}

func (p *Publisher) ensureClasses(ctx context.Context) error {
	for name, typ := range map[string]string{driverName: "gpu", "mig." + driverName: "mig"} {
		dc := &resourceapi.DeviceClass{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: resourceapi.DeviceClassSpec{Selectors: []resourceapi.DeviceSelector{{CEL: &resourceapi.CELDeviceSelector{
				Expression: fmt.Sprintf(`device.driver == %q && device.attributes[%q].type == %q`, driverName, driverName, typ),
			}}}},
		}
		_, err := p.cs.ResourceV1().DeviceClasses().Create(ctx, dc, metav1.CreateOptions{})
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create DeviceClass %s: %w", name, err)
		}
	}
	return nil
}

func str(s string) resourceapi.DeviceAttribute    { return resourceapi.DeviceAttribute{StringValue: &s} }
func num(v int64) resourceapi.DeviceAttribute     { return resourceapi.DeviceAttribute{IntValue: &v} }
func boolAttr(b bool) resourceapi.DeviceAttribute { return resourceapi.DeviceAttribute{BoolValue: &b} }
func semver(s string) resourceapi.DeviceAttribute {
	return resourceapi.DeviceAttribute{VersionValue: &s}
}
func mib(v uint32) resource.Quantity { return *resource.NewQuantity(int64(v)<<20, resource.BinarySI) }

// Devices builds the DRA devices of one card: the whole GPU and, with partitions, its MIG
// instances, all consuming one counter set so that the scheduler never over-allocates the card.
func (p *Publisher) Devices(c *devcard.Card) ([]resourceapi.Device, []resourceapi.CounterSet) {
	base := fmt.Sprintf("gpu%d", c.Slot)
	counterSet := base + "-counters"
	var groups []string
	for _, g := range c.Desc.Groups {
		groups = append(groups, g.String())
	}
	common := func() map[resourceapi.QualifiedName]resourceapi.DeviceAttribute {
		return map[resourceapi.QualifiedName]resourceapi.DeviceAttribute{
			"productName":     str(c.Product),
			"vendorID":        str(fmt.Sprintf("0x%04x", c.Desc.Vendor)),
			"deviceID":        str(fmt.Sprintf("0x%04x", c.Desc.Device)),
			"pciClass":        str(fmt.Sprintf("0x%06x", c.Desc.ClassCode)),
			"archID":          str(fmt.Sprintf("0x%08x", c.ArchID)),
			"firmwareVersion": semver(fmt.Sprintf("%d.%d.0", c.Desc.FWVersion>>8, c.Desc.FWVersion&0xFF)),
			"slot":            num(int64(c.Slot)),
			"functionClass":   str(devcard.ClassName(c.Desc.Class)),
			"apiGroups":       str(strings.Join(groups, ",")),
			"linkWidth":       num(int64(c.LinkWidth)),
		}
	}
	whole := resourceapi.Device{Name: base, Attributes: common(), Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{
		"memory":    {Value: mib(c.MemoryMiB)},
		"migSlices": {Value: *resource.NewQuantity(int64(c.MIGSlices), resource.DecimalSI)},
	}}
	whole.Attributes["type"] = str("gpu")
	whole.Attributes["uuid"] = str(c.UUID)
	whole.Attributes["migCapable"] = boolAttr(c.MIGSlices > 0)
	if !p.partitions || c.MIGSlices == 0 {
		return []resourceapi.Device{whole}, nil
	}
	consume := func(slices, mem uint32) []resourceapi.DeviceCounterConsumption {
		sq, mq := resource.NewQuantity(int64(slices), resource.DecimalSI), mib(mem)
		return []resourceapi.DeviceCounterConsumption{{CounterSet: counterSet, Counters: map[string]resourceapi.CounterRequirement{
			"slices": {Value: sq},
			"memory": {Value: &mq},
		}}}
	}
	whole.ConsumesCounters = consume(c.MIGSlices, c.MemoryMiB)
	devs := []resourceapi.Device{whole}
	for _, prof := range []uint32{1, 2, 3} {
		m := devcard.MIGProfiles[prof]
		for i := uint32(0); i < m.Instances; i++ {
			d := resourceapi.Device{
				Name:       fmt.Sprintf("%s-mig-%s-%d", base, strings.ReplaceAll(m.Name, ".", "-"), i),
				Attributes: common(),
				Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{
					"memory": {Value: mib(m.MiB)},
				},
				ConsumesCounters: consume(m.Slices, m.MiB),
			}
			d.Attributes["type"] = str("mig")
			d.Attributes["profile"] = str(m.Name)
			d.Attributes["migProfileID"] = num(int64(prof))
			d.Attributes["parentUUID"] = str(c.UUID)
			devs = append(devs, d)
		}
	}
	cs := []resourceapi.CounterSet{{Name: counterSet, Counters: map[string]resourceapi.Counter{
		"slices": {Value: *resource.NewQuantity(int64(c.MIGSlices), resource.DecimalSI)},
		"memory": {Value: mib(c.MemoryMiB)},
	}}}
	return devs, cs
}

func (p *Publisher) taints(conds []devcard.Condition) []resourceapi.DeviceTaint {
	var ts []resourceapi.DeviceTaint
	live := map[string]bool{}
	for _, c := range conds {
		k := c.Key + "=" + c.Effect
		live[k] = true
		t, ok := p.taintTime[k]
		if !ok {
			t = metav1.NewTime(time.Now())
			p.taintTime[k] = t
		}
		ts = append(ts, resourceapi.DeviceTaint{Key: c.Key, Value: c.Value,
			Effect: resourceapi.DeviceTaintEffect(c.Effect), TimeAdded: &t})
	}
	for k := range p.taintTime {
		if !live[k] {
			delete(p.taintTime, k)
		}
	}
	return ts
}

func (p *Publisher) slice(name string) *resourceapi.ResourceSlice {
	return &resourceapi.ResourceSlice{
		ObjectMeta: metav1.ObjectMeta{Name: name, OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "v1", Kind: "Node", Name: p.node, UID: p.nodeUID, Controller: ptr.To(true)}}},
		Spec: resourceapi.ResourceSliceSpec{Driver: driverName, NodeName: ptr.To(p.node),
			Pool: resourceapi.ResourcePool{Name: p.pool, Generation: p.gen}},
	}
}

func (p *Publisher) apply(ctx context.Context, want *resourceapi.ResourceSlice) error {
	cur, err := p.slices().Get(ctx, want.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = p.slices().Create(ctx, want, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	want.ResourceVersion = cur.ResourceVersion
	_, err = p.slices().Update(ctx, want, metav1.UpdateOptions{})
	return err
}

// Publish writes the pool at a new generation: card == nil publishes an empty pool (unplugged).
func (p *Publisher) Publish(ctx context.Context, c *devcard.Card, conds []devcard.Condition, reason string) error {
	p.gen++
	devName, cntName := p.pool+"-"+driverName+"-devices", p.pool+"-"+driverName+"-counters"
	var devs []resourceapi.Device
	var counters []resourceapi.CounterSet
	if c != nil {
		devs, counters = p.Devices(c)
	}
	if p.taintVia == "slice" {
		ts := p.taints(conds)
		for i := range devs {
			devs[i].Taints = ts
		}
	}
	n := int64(1)
	if len(counters) > 0 {
		n = 2
	}
	ds := p.slice(devName)
	ds.Spec.Pool.ResourceSliceCount = n
	ds.Spec.Devices = devs
	if err := p.apply(ctx, ds); err != nil {
		return fmt.Errorf("write %s: %w", devName, err)
	}
	if n == 2 {
		cs := p.slice(cntName)
		cs.Spec.Pool.ResourceSliceCount = n
		cs.Spec.SharedCounters = counters
		if err := p.apply(ctx, cs); err != nil {
			return fmt.Errorf("write %s: %w", cntName, err)
		}
	} else if err := p.slices().Delete(ctx, cntName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete %s: %w", cntName, err)
	}
	var keys []string
	for _, c := range conds {
		keys = append(keys, c.Key+"="+c.Value+":"+c.Effect)
	}
	sort.Strings(keys)
	p.log.Printf("slice-published reason=%s generation=%d devices=%d taints=%s", reason, p.gen, len(devs),
		strings.Join(append([]string{}, keys...), ","))
	if p.taintVia == "rule" {
		return p.syncRules(ctx, conds)
	}
	return nil
}

// syncRules mirrors the conditions as DeviceTaintRules that select every device of the pool.
func (p *Publisher) syncRules(ctx context.Context, conds []devcard.Condition) error {
	api := p.cs.ResourceV1().DeviceTaintRules()
	want := map[string]bool{}
	for _, t := range p.taints(conds) {
		name := p.pool + "-" + strings.NewReplacer("/", "-", ".", "-").Replace(t.Key)
		want[name] = true
		r := &resourceapi.DeviceTaintRule{ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: resourceapi.DeviceTaintRuleSpec{
				DeviceSelector: &resourceapi.DeviceTaintSelector{Driver: ptr.To(driverName), Pool: ptr.To(p.pool)},
				Taint:          t,
			}}
		cur, err := api.Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			_, err = api.Create(ctx, r, metav1.CreateOptions{})
		case err == nil:
			r.ResourceVersion = cur.ResourceVersion
			_, err = api.Update(ctx, r, metav1.UpdateOptions{})
		}
		if err != nil {
			return fmt.Errorf("DeviceTaintRule %s: %w", name, err)
		}
		p.log.Printf("taint-rule-applied name=%s key=%s effect=%s", name, t.Key, t.Effect)
	}
	for name := range p.rules {
		if !want[name] {
			if err := api.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			p.log.Printf("taint-rule-deleted name=%s", name)
		}
	}
	p.rules = want
	return nil
}
