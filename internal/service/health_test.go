package service

import (
	"context"
	"errors"
	"testing"
	"time"
)

type pingerFunc func(context.Context) error

func (f pingerFunc) Ping(ctx context.Context) error { return f(ctx) }

func TestHealthServiceCheckSuccess(t *testing.T) {
	svc := NewHealthService(pingerFunc(func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("readiness probe has no deadline")
		}
		return nil
	}), time.Second)
	if err := svc.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
}

func TestHealthServicePropagatesDatabaseError(t *testing.T) {
	want := errors.New("database offline")
	svc := NewHealthService(pingerFunc(func(context.Context) error { return want }), time.Second)
	if err := svc.Check(context.Background()); !errors.Is(err, want) {
		t.Fatalf("Check error = %v, want %v", err, want)
	}
}

func TestHealthServiceEnforcesTimeout(t *testing.T) {
	svc := NewHealthService(pingerFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}), 10*time.Millisecond)
	err := svc.Check(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Check error = %v, want context deadline exceeded", err)
	}
}
