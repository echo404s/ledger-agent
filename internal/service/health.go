// Package service implements application use cases and orchestration. It does
// not know about HTTP status codes or concrete database drivers.
package service

import (
	"context"
	"time"
)

// Pinger is the persistence capability required by HealthService. The
// interface belongs to the consumer so the service stays independent of DAO
// implementation details and is easy to test.
type Pinger interface {
	Ping(ctx context.Context) error
}

// HealthService decides how readiness is probed, including the timeout budget.
type HealthService struct {
	database Pinger
	timeout  time.Duration
}

// NewHealthService constructs the readiness use case.
func NewHealthService(database Pinger, timeout time.Duration) *HealthService {
	return &HealthService{database: database, timeout: timeout}
}

// Check returns nil only when the database answers within the configured
// readiness timeout.
func (s *HealthService) Check(ctx context.Context) error {
	probeCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.database.Ping(probeCtx)
}
