package bootstrap

import "context"

// Stage represents one initialization stage.
type Stage interface {
	Name() string
	Initialize(ctx context.Context) error
	Cleanup(ctx context.Context) error
}
