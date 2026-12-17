package ingest

import (
	"context"
	"testing"

	"google.golang.org/grpc"
)

type countedControl struct{ calls int }

func (c *countedControl) Invoke(context.Context, string, any, any, ...grpc.CallOption) error {
	c.calls++
	return nil
}
func (c *countedControl) NewStream(context.Context, *grpc.StreamDesc, string, ...grpc.CallOption) (grpc.ClientStream, error) {
	c.calls++
	return nil, nil
}

func TestAutonomousNoControlRPC(t *testing.T) {
	raw := new(countedControl)
	c := backgroundControl{raw}
	if err := c.Invoke(t.Context(), "lookup", nil, nil); err == nil {
		t.Fatal("unary allowed")
	}
	if _, err := c.NewStream(t.Context(), nil, "fetch"); err == nil || raw.calls != 0 {
		t.Fatal("stream allowed")
	}
	worker := context.WithValue(t.Context(), workerContext{}, true)
	if err := c.Invoke(worker, "changes", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NewStream(worker, nil, "fetch"); err != nil || raw.calls != 2 {
		t.Fatal("worker blocked")
	}
}
