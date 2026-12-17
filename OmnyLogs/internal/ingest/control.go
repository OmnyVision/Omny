package ingest

import (
	"context"
	"errors"

	"google.golang.org/grpc"
)

// Only the three background workers receive this context. Enforce the
// boundary at the connection, including future streaming RPCs.
type workerContext struct{}

type backgroundControl struct{ grpc.ClientConnInterface }

func allowControl(ctx context.Context) error {
	if ctx.Value(workerContext{}) != true {
		metrics.Add("request_control_attempts", 1)
		return errors.New("control RPC outside background worker")
	}
	metrics.Add("background_control_attempts", 1)
	return nil
}
func (c backgroundControl) Invoke(ctx context.Context, method string, in, out any, opts ...grpc.CallOption) error {
	if err := allowControl(ctx); err != nil {
		return err
	}
	return c.ClientConnInterface.Invoke(ctx, method, in, out, opts...)
}
func (c backgroundControl) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	if err := allowControl(ctx); err != nil {
		return nil, err
	}
	return c.ClientConnInterface.NewStream(ctx, desc, method, opts...)
}
