// Package audit logs one line per gRPC request: who asked, for which device,
// what operations on which paths, and the result. It never reads the password
// and never logs values.
package audit

import (
	"context"
	"log/slog"
	"strings"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/n4tash4/mikrotik-gNMI/internal/metrics"
	"github.com/n4tash4/mikrotik-gNMI/internal/model"
	"github.com/n4tash4/mikrotik-gNMI/internal/routeros"
)

// request is what the log line says about one call.
type request struct {
	user, peer, target, rpc string
	ops                     []string
	start                   time.Time
	rest                    *routeros.Counter
}

func newRequest(ctx context.Context, rpc string) (*request, context.Context) {
	r := &request{rpc: rpc, start: time.Now()}
	ctx, r.rest = routeros.WithCounter(ctx)
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get("username"); len(v) > 0 {
			r.user = v[0]
		}
		if v := md.Get("target"); len(v) > 0 {
			r.target = v[0]
		}
	}
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		r.peer = p.Addr.String()
	}
	return r, ctx
}

func (r *request) attrs() []any {
	return []any{
		"user", r.user, "peer", r.peer, "target", r.target, "rpc", r.rpc,
		"ops", strings.Join(r.ops, ","),
	}
}

func (r *request) done(l *slog.Logger, m *metrics.Metrics, err error) {
	code := status.Code(err).String()
	m.RPC(r.target, r.rpc, code)
	l.Info("request", append(r.attrs(), "code", code, "duration", time.Since(r.start).Round(time.Millisecond),
		"rest_calls", r.rest.Calls(), "rest_ms", r.rest.Elapsed().Milliseconds())...)
}

func join(prefix, p *pb.Path) string {
	return model.PathString(&pb.Path{Elem: append(append([]*pb.PathElem{}, prefix.GetElem()...), p.GetElem()...)})
}

// describe sets the target and operations from a gNMI request body. Only
// paths are read, never values.
func (r *request) describe(req any) {
	switch m := req.(type) {
	case *pb.GetRequest:
		r.target = m.GetPrefix().GetTarget()
		paths := m.GetPath()
		if len(paths) == 0 {
			paths = []*pb.Path{{}}
		}
		for _, p := range paths {
			r.ops = append(r.ops, "get:"+join(m.GetPrefix(), p))
		}
	case *pb.SetRequest:
		r.target = m.GetPrefix().GetTarget()
		for _, p := range m.GetDelete() {
			r.ops = append(r.ops, "delete:"+join(m.GetPrefix(), p))
		}
		for _, u := range m.GetReplace() {
			r.ops = append(r.ops, "replace:"+join(m.GetPrefix(), u.GetPath()))
		}
		for _, u := range m.GetUpdate() {
			r.ops = append(r.ops, "update:"+join(m.GetPrefix(), u.GetPath()))
		}
	case *pb.SubscribeRequest:
		list := m.GetSubscribe()
		if list == nil {
			return
		}
		r.target = list.GetPrefix().GetTarget()
		for _, s := range list.GetSubscription() {
			mode := list.GetMode().String()
			if list.GetMode() == pb.SubscriptionList_STREAM {
				mode += "/" + s.GetMode().String()
			}
			r.ops = append(r.ops, "subscribe:"+mode+":"+join(list.GetPrefix(), s.GetPath()))
		}
	}
}

// Unary logs each unary call when it finishes.
func Unary(l *slog.Logger, m *metrics.Metrics) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		r, ctx := newRequest(ctx, info.FullMethod)
		r.describe(req)
		resp, err := h(ctx, req)
		r.done(l, m, err)
		return resp, err
	}
}

type stream struct {
	grpc.ServerStream
	l     *slog.Logger
	m     *metrics.Metrics
	r     *request
	ctx   context.Context
	first bool
	sub   *subscription
}

type subscription struct{ target, mode string }

func (s *stream) Context() context.Context { return s.ctx }

// RecvMsg reads the target and subscriptions from the first Subscribe message
// and logs a start line, because a stream can last for days.
func (s *stream) RecvMsg(m any) error {
	err := s.ServerStream.RecvMsg(m)
	if err == nil && !s.first {
		s.first = true
		s.r.describe(m)
		if req, ok := m.(*pb.SubscribeRequest); ok && req.GetSubscribe() != nil {
			s.sub = &subscription{s.r.target, req.GetSubscribe().GetMode().String()}
			s.m.Subscription(s.sub.target, s.sub.mode, 1)
		}
		s.l.Info("start", s.r.attrs()...)
	}
	return err
}

// Stream logs each streaming call when it starts and when it finishes.
func Stream(l *slog.Logger, m *metrics.Metrics) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		r, ctx := newRequest(ss.Context(), info.FullMethod)
		w := &stream{ServerStream: ss, l: l, m: m, r: r, ctx: ctx}
		err := h(srv, w)
		if w.sub != nil {
			m.Subscription(w.sub.target, w.sub.mode, -1)
		}
		w.r.done(l, m, err)
		return err
	}
}
