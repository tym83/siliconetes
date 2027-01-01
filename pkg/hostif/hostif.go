// Package hostif is the host interface of the storage subsystem: the etcd v3 gRPC services that
// kube-apiserver speaks. It reuses the kine server bridge and normalizes the request shapes that
// newer kube-apiserver releases send (optimistic put/delete without a failure branch,
// serializable reads) before they reach the bridge.
package hostif

import (
	"context"

	"github.com/k3s-io/kine/pkg/server"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
)

type kv struct {
	etcdserverpb.UnimplementedKVServer
	b *server.KVServerBridge
}

// Serve registers the etcd v3 services of the bridge on gs.
func Serve(gs *grpc.Server, b *server.KVServerBridge) {
	etcdserverpb.RegisterLeaseServer(gs, b)
	etcdserverpb.RegisterWatchServer(gs, b)
	etcdserverpb.RegisterKVServer(gs, &kv{b: b})
	etcdserverpb.RegisterClusterServer(gs, b)
	etcdserverpb.RegisterMaintenanceServer(gs, b)
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(gs, hs)
	reflection.Register(gs)
}

func (k *kv) Range(ctx context.Context, r *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
	// one consistent copy of the state: a serializable read equals a linearizable one
	r.Serializable = false
	return k.b.Range(ctx, r)
}

func (k *kv) Put(ctx context.Context, r *etcdserverpb.PutRequest) (*etcdserverpb.PutResponse, error) {
	return k.b.Put(ctx, r)
}

func (k *kv) DeleteRange(ctx context.Context, r *etcdserverpb.DeleteRangeRequest) (*etcdserverpb.DeleteRangeResponse, error) {
	return k.b.DeleteRange(ctx, r)
}

func (k *kv) Compact(ctx context.Context, r *etcdserverpb.CompactionRequest) (*etcdserverpb.CompactionResponse, error) {
	return k.b.Compact(ctx, r)
}

func (k *kv) Txn(ctx context.Context, t *etcdserverpb.TxnRequest) (*etcdserverpb.TxnResponse, error) {
	stripped := false
	// OptimisticPut / OptimisticDelete with GetOnFailure=false carry no failure branch
	if len(t.Compare) == 1 && t.Compare[0].Target == etcdserverpb.Compare_MOD &&
		t.Compare[0].Result == etcdserverpb.Compare_EQUAL && len(t.Success) == 1 && len(t.Failure) == 0 &&
		(t.Success[0].GetRequestPut() != nil || t.Success[0].GetRequestDeleteRange() != nil) {
		t.Failure = []*etcdserverpb.RequestOp{{Request: &etcdserverpb.RequestOp_RequestRange{
			RequestRange: &etcdserverpb.RangeRequest{Key: t.Compare[0].Key}}}}
		stripped = true
	}
	for _, op := range append(append([]*etcdserverpb.RequestOp{}, t.Success...), t.Failure...) {
		if rr := op.GetRequestRange(); rr != nil {
			rr.Serializable = false
		}
	}
	resp, err := k.b.Txn(ctx, t)
	if err == nil && stripped && !resp.Succeeded {
		resp.Responses = nil
	}
	return resp, err
}
